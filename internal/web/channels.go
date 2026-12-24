package web

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/mattermost/mattermost/server/public/model"
	"golang.org/x/sync/errgroup"

	"matterbox/internal/mm"
	"matterbox/internal/safeterm"
	"matterbox/internal/ui"
)

const (
	channelFiles  = 50
	indexPageSize = 200
	indexTimeout  = 30 * time.Minute
	dayMillis     = 24 * 60 * 60 * 1000
)

func (s *Server) channelRoutes() {
	s.api("POST /channels", s.createChannel)
	s.api("PATCH /channels/{id}", s.patchChannel)
	s.api("DELETE /channels/{id}", s.archiveChannel)
	s.api("POST /channels/{id}/view", s.viewChannel)
	s.api("POST /channels/view-all", s.viewAll)
	s.api("POST /channels/{id}/mute", s.muteChannel)
	s.api("POST /channels/{id}/join", s.joinChannel)
	s.api("POST /channels/{id}/leave", s.leaveChannel)
	s.api("POST /channels/{id}/members", s.addMembers)
	s.api("GET /channels/{id}/info", s.channelInfo)
	s.api("POST /channels/{id}/index", s.indexChannel)
	s.api("PUT /channels/{id}/own-name", s.putOwnName)
	s.api("GET /teams/{id}/joinable", s.joinable)
	s.api("GET /channel-by-name", s.channelByName)
	s.api("POST /dm", s.openDM)
}

func (s *Server) viewChannel(r *http.Request) (any, error) {
	for _, id := range s.hub.sources(r.PathValue("id")) {
		if err := s.hub.markRead(r.Context(), id); err != nil {
			return nil, err
		}
	}
	return nil, nil
}

// unreadChannels lists the channels with something new; muted ones only when
// asked for.
func (h *hub) unreadChannels(withMuted bool) []string {
	h.mu.RLock()
	defer h.mu.RUnlock()
	var ids []string
	for id := range h.channels {
		if h.unread[id]+h.mentions[id] > 0 && (withMuted || !isMuted(h.members[id])) {
			ids = append(ids, id)
		}
	}
	return ids
}

func (s *Server) viewAll(r *http.Request) (any, error) {
	in, err := body[struct {
		Muted bool `json:"muted"`
	}](r)
	if err != nil {
		return nil, err
	}
	ids := s.hub.unreadChannels(in.Muted)
	errs := make([]error, len(ids))
	var g errgroup.Group
	g.SetLimit(upstreamCalls)
	for i, id := range ids {
		g.Go(func() error {
			errs[i] = s.hub.markRead(r.Context(), id)
			return nil // the others go on
		})
	}
	_ = g.Wait()
	errs = slices.DeleteFunc(errs, func(err error) bool { return err == nil })
	if len(errs) > 0 {
		return nil, httpError{http.StatusBadGateway, fmt.Sprintf("%d of %d channels could not be marked read: %v", len(errs), len(ids), errs[0])}
	}
	return map[string]int{"count": len(ids)}, nil
}

func (s *Server) muteChannel(r *http.Request) (any, error) {
	in, err := body[toggle](r)
	if err != nil {
		return nil, err
	}
	id := r.PathValue("id")
	if err := s.client.SetChannelMuted(r.Context(), s.hub.self().Id, id, in.On); err != nil {
		return nil, err
	}
	s.hub.mu.Lock()
	if mb := s.hub.members[id]; mb != nil {
		if mb.NotifyProps == nil {
			mb.NotifyProps = model.StringMap{}
		}
		mb.NotifyProps[model.MarkUnreadNotifyProp] = model.ChannelMarkUnreadAll
		if in.On {
			mb.NotifyProps[model.MarkUnreadNotifyProp] = model.ChannelMarkUnreadMention
		}
	}
	s.hub.mu.Unlock()
	s.hub.sendState(id)
	return nil, nil
}

type channelForm struct {
	TeamID      string  `json:"team_id"`
	Name        *string `json:"name"`
	DisplayName *string `json:"display_name"`
	Header      *string `json:"header"`
	Purpose     *string `json:"purpose"`
	Private     *bool   `json:"private"`
}

func channelType(private bool) model.ChannelType {
	if private {
		return model.ChannelTypePrivate
	}
	return model.ChannelTypeOpen
}

func (s *Server) createChannel(r *http.Request) (any, error) {
	in, err := body[channelForm](r)
	if err != nil {
		return nil, err
	}
	name := strings.TrimSpace(deref(in.DisplayName, ""))
	if name == "" || in.TeamID == "" {
		return nil, badRequest("a channel needs a team and a name")
	}
	ch, err := s.client.CreateChannel(r.Context(), &model.Channel{
		TeamId: in.TeamID, DisplayName: name, Name: deref(in.Name, ""), Purpose: deref(in.Purpose, ""), Header: deref(in.Header, ""),
		Type: channelType(deref(in.Private, false)),
	})
	if err != nil {
		return nil, err
	}
	s.hub.adopt(r.Context(), ch)
	return map[string]string{"id": ch.Id}, nil
}

func (s *Server) patchChannel(r *http.Request) (any, error) {
	in, err := body[channelForm](r)
	if err != nil {
		return nil, err
	}
	ctx, id := r.Context(), r.PathValue("id")
	ch, ok := s.hub.channel(id)
	if !ok {
		return nil, notFound("no such channel")
	}
	if in.Name != nil || in.DisplayName != nil || in.Header != nil || in.Purpose != nil {
		if ch, err = s.client.PatchChannel(ctx, id, &model.ChannelPatch{Name: in.Name, DisplayName: in.DisplayName, Header: in.Header, Purpose: in.Purpose}); err != nil {
			return nil, err
		}
	}
	if in.Private != nil && channelType(*in.Private) != ch.Type {
		if ch, err = s.client.UpdateChannelPrivacy(ctx, id, channelType(*in.Private)); err != nil {
			return nil, err
		}
	}
	s.hub.adopt(ctx, ch)
	return nil, nil
}

// putOwnName names a group DM for this user alone, in the terminal too; an empty
// name brings back the list of its members.
func (s *Server) putOwnName(r *http.Request) (any, error) {
	in, err := body[struct {
		Name string `json:"name"`
	}](r)
	if err != nil {
		return nil, err
	}
	ch, ok := s.hub.channel(r.PathValue("id"))
	if !ok || ch.Type != model.ChannelTypeGroup {
		return nil, badRequest("only a group conversation can be named")
	}
	s.hub.mu.Lock()
	names, err := ui.SetGroupName(ch.Id, in.Name)
	if err == nil {
		s.hub.groupNames = names
	}
	s.hub.mu.Unlock()
	if err != nil {
		return nil, err
	}
	s.hub.out.send("sidebar", s.hub.sidebar())
	return nil, nil
}

func (s *Server) archiveChannel(r *http.Request) (any, error) {
	if err := s.client.ArchiveChannel(r.Context(), r.PathValue("id")); err != nil {
		return nil, err
	}
	s.hub.drop(r.PathValue("id"))
	return nil, nil
}

func (s *Server) joinChannel(r *http.Request) (any, error) {
	ch, err := s.client.JoinChannel(r.Context(), r.PathValue("id"), s.hub.self().Id)
	if err != nil {
		return nil, err
	}
	s.hub.adopt(r.Context(), ch)
	return map[string]string{"id": ch.Id}, nil
}

func (s *Server) leaveChannel(r *http.Request) (any, error) {
	if err := s.client.RemoveChannelMember(r.Context(), r.PathValue("id"), s.hub.self().Id); err != nil {
		return nil, err
	}
	s.hub.drop(r.PathValue("id"))
	return nil, nil
}

func (s *Server) addMembers(r *http.Request) (any, error) {
	in, err := body[struct {
		Users []string `json:"users"`
	}](r)
	if err != nil {
		return nil, err
	}
	for _, name := range in.Users {
		name = strings.TrimPrefix(strings.TrimSpace(name), "@")
		if name == "" {
			continue
		}
		u, err := s.client.UserByUsername(r.Context(), name)
		if err != nil {
			return nil, err
		}
		if err := s.client.AddChannelMember(r.Context(), r.PathValue("id"), u.Id); err != nil {
			return nil, err
		}
	}
	return nil, nil
}

type infoView struct {
	Members []person   `json:"members"`
	Pinned  []postView `json:"pinned"`
	Files   []fileView `json:"files"`
}

func (s *Server) channelInfo(r *http.Request) (any, error) {
	ctx, id := r.Context(), r.PathValue("id")
	users, err := s.client.ChannelUsers(ctx, id)
	if err != nil {
		return nil, err
	}
	s.hub.remember(users)
	ids := make([]string, len(users))
	for i, u := range users {
		ids[i] = u.Id
	}
	s.hub.fetchStatuses(ctx, ids)
	v := infoView{Members: []person{}, Files: []fileView{}}
	for _, uid := range ids {
		if p, ok := s.hub.person(uid); ok && !p.Inactive {
			v.Members = append(v.Members, p)
		}
	}
	slices.SortFunc(v.Members, func(a, b person) int { return strings.Compare(a.Username, b.Username) })
	pinned, err := s.client.PinnedPosts(ctx, id)
	if err != nil {
		return nil, err
	}
	v.Pinned = s.views(ctx, oldestFirst(pinned))
	if s.store != nil {
		files, err := s.store.ChannelFiles(id, channelFiles)
		if err != nil {
			s.log.Warn("list channel files", "channel", id, "error", err)
		}
		for _, f := range files {
			v.Files = append(v.Files, toFileView(f))
		}
	}
	return v, nil
}

type joinableChannel struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Label    string `json:"label"`
	Purpose  string `json:"purpose,omitempty"`
	LastPost int64  `json:"last_post_at"`
}

func (s *Server) joinable(r *http.Request) (any, error) {
	channels, err := s.client.PublicChannelsForTeam(r.Context(), r.PathValue("id"))
	if err != nil {
		return nil, err
	}
	out := []joinableChannel{}
	for _, ch := range channels {
		if _, joined := s.hub.channel(ch.Id); !joined {
			out = append(out, joinableChannel{ID: ch.Id, Name: ch.Name, Label: safeterm.Line(ch.DisplayName), Purpose: safeterm.Line(ch.Purpose), LastPost: ch.LastPostAt})
		}
	}
	slices.SortFunc(out, func(a, b joinableChannel) int {
		return strings.Compare(strings.ToLower(a.Label), strings.ToLower(b.Label))
	})
	return out, nil
}

// channelByName resolves a ~link to a channel the user may not be in yet.
func (s *Server) channelByName(r *http.Request) (any, error) {
	q := r.URL.Query()
	ch, err := s.client.ChannelByName(r.Context(), q.Get("team"), q.Get("name"))
	if err != nil {
		return nil, err
	}
	_, joined := s.hub.channel(ch.Id)
	return map[string]any{"id": ch.Id, "label": safeterm.Line(ch.DisplayName), "joined": joined}, nil
}

// openDM opens the direct or group conversation with "@a" or "@a,@b".
func (s *Server) openDM(r *http.Request) (any, error) {
	in, err := body[struct {
		Users string `json:"users"`
	}](r)
	if err != nil {
		return nil, err
	}
	ch, err := mm.ResolveRecipients(r.Context(), s.client, s.hub.self().Id, in.Users)
	if err != nil {
		return nil, badRequest(err.Error())
	}
	s.hub.adopt(r.Context(), ch)
	return map[string]string{"id": ch.Id}, nil
}

// indexChannel pulls days of a channel's history into the local cache, in the
// background; the browsers follow along through "index" events.
func (s *Server) indexChannel(r *http.Request) (any, error) {
	in, err := body[struct {
		Days int `json:"days"`
	}](r)
	if err != nil {
		return nil, err
	}
	id := r.PathValue("id")
	if s.store == nil {
		return nil, unavailable("indexing needs the local message cache")
	}
	if in.Days < 0 {
		return nil, badRequest("give a number of days, or 0 for everything")
	}
	var cutoff int64
	if in.Days > 0 {
		cutoff = time.Now().UnixMilli() - int64(in.Days)*dayMillis
	}
	if !s.indexing.CompareAndSwap(false, true) {
		return nil, httpError{http.StatusConflict, "another channel is being indexed"}
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), indexTimeout)
	go func() {
		defer cancel()
		defer s.indexing.Store(false)
		count, err := s.backfill(ctx, id, cutoff)
		done := map[string]any{"channel_id": id, "count": count, "done": true}
		if err != nil {
			s.log.Warn("index channel", "channel", id, "error", err)
			done["error"] = err.Error()
		}
		s.hub.out.send("index", done)
	}()
	return nil, nil
}

// backfill pages back from the latest message until cutoff. Not from the oldest
// one in the cache: that may be a single old message a link led to, with
// nothing between it and today.
func (s *Server) backfill(ctx context.Context, id string, cutoff int64) (count int, err error) {
	cursor, oldest := "", int64(0)
	for cursor == "" || oldest > cutoff {
		var pl *model.PostList
		if cursor == "" {
			pl, err = s.client.Posts(ctx, id, indexPageSize)
		} else {
			pl, err = s.client.PostsBefore(ctx, id, cursor, indexPageSize)
		}
		if err != nil {
			return count, err
		}
		posts := oldestFirst(pl)
		if len(posts) == 0 {
			break
		}
		s.hub.cache(posts...)
		cursor, oldest = posts[0].Id, posts[0].CreateAt
		count += len(posts)
		s.hub.out.send("index", map[string]any{"channel_id": id, "count": count, "oldest": oldest})
	}
	return count, nil
}

// channelsMatching resolves a search's team: and in: values to channel ids; nil
// means everywhere, an empty list nowhere.
func (h *hub) channelsMatching(team, in string) []string {
	if team == "" && in == "" {
		return nil
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	teams := map[string]bool{"": team == ""}
	for _, t := range h.teams {
		teams[t.Id] = team == "" || strings.EqualFold(t.DisplayName, team) || strings.EqualFold(t.Name, team)
	}
	ids := []string{}
	for id, ch := range h.channels {
		if teams[ch.TeamId] && (in == "" || h.isNamed(ch, in)) {
			ids = append(ids, id)
		}
	}
	return ids
}

func (h *hub) isNamed(ch *model.Channel, name string) bool {
	if ch.Type == model.ChannelTypeDirect {
		return strings.EqualFold(cmp.Or(h.people[h.partnerID(ch)].Username, h.me.Username), name)
	}
	if ch.Type == model.ChannelTypeGroup && strings.EqualFold(ui.GroupName(ch, h.me.Username, h.groupNames), name) {
		return true
	}
	return strings.EqualFold(ch.DisplayName, name) || ch.Type != model.ChannelTypeGroup && strings.EqualFold(ch.Name, name)
}

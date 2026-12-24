// Package demo is a small Mattermost server that lives in memory, filled with a
// fictional company. `matterbox web --demo` runs against it, so the web client
// can be tried and tested without an account, and nothing done there reaches a
// real server.
//
// It answers the API calls internal/mm makes, plus the Jira, code host, grammar
// and language model calls the clients can make, and no more than that.
package demo

import (
	"cmp"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/mattermost/mattermost/server/public/model"

	"matterbox/internal/forge"
)

// Token is the login the demo server accepts.
const Token = "demo"

// Options configure a demo server.
type Options struct {
	// Live makes the colleagues talk: replies to direct messages, and now and
	// then something new in a channel. Tests leave it off.
	Live bool
}

// Server is a running demo server.
type Server struct {
	URL string
	// Forge is the demo's code host.
	Forge forge.Provider

	opt  Options
	http *http.Server
	stop chan struct{}

	mu       sync.Mutex
	clock    int64 // the newest timestamp handed out: posts never share one
	me       string
	users    map[string]*model.User
	statuses map[string]string
	teams    []*model.Team
	channels map[string]*model.Channel
	members  map[string]map[string]*model.ChannelMember // channel, then user
	posts    map[string]*model.Post
	order    map[string][]string // a channel's post ids, oldest first
	saved    map[string]bool
	follows  map[string]bool
	drafts   map[string]*model.Draft
	files    map[string]*file
	emoji    map[string]*file // custom emoji by id; info.Name is its name
	issues   map[string]*issue
	sockets  map[*socket]bool
}

type file struct {
	info *model.FileInfo
	data []byte
}

type socket struct {
	mu   sync.Mutex
	conn *websocket.Conn
	seq  int64
}

// Start runs a demo server on a free loopback port.
func Start(opt Options) (*Server, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	s := &Server{
		URL: "http://" + ln.Addr().String(), opt: opt, stop: make(chan struct{}),
		users: map[string]*model.User{}, statuses: map[string]string{}, channels: map[string]*model.Channel{},
		members: map[string]map[string]*model.ChannelMember{}, posts: map[string]*model.Post{}, order: map[string][]string{},
		saved: map[string]bool{}, follows: map[string]bool{}, drafts: map[string]*model.Draft{}, files: map[string]*file{}, emoji: map[string]*file{},
		issues: map[string]*issue{}, sockets: map[*socket]bool{},
	}
	s.seed()
	mux := http.NewServeMux()
	s.routes(mux)
	s.serviceRoutes(mux)
	// A username path would be ambiguous beside /users/{user}/teams.
	byName := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if name, ok := strings.CutPrefix(r.URL.Path, "/api/v4/users/username/"); ok {
			r.URL.Path = "/api/v4/usernames/" + name
		}
		mux.ServeHTTP(w, r)
	})
	s.http = &http.Server{Handler: byName, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = s.http.Serve(ln) }()
	if opt.Live {
		go s.live()
	}
	return s, nil
}

// Close stops the server.
func (s *Server) Close() {
	close(s.stop)
	_ = s.http.Close()
	s.mu.Lock()
	defer s.mu.Unlock()
	for c := range s.sockets {
		_ = c.conn.Close()
	}
}

func (s *Server) now() int64 {
	s.clock = max(s.clock+1, time.Now().UnixMilli())
	return s.clock
}

// apiError is an answer other than 200.
type apiError struct {
	code int
	msg  string
}

func (e apiError) Error() string { return e.msg }

var errMissing = apiError{http.StatusNotFound, "Unable to find it."}

func writeJSON(w http.ResponseWriter, v any, err error) {
	w.Header().Set("Content-Type", "application/json")
	if err != nil {
		code := http.StatusInternalServerError
		if ae, ok := errors.AsType[apiError](err); ok {
			code = ae.code
		}
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(map[string]any{"id": "demo.error", "message": err.Error(), "status_code": code})
		return
	}
	if v == nil {
		v = map[string]string{"status": "OK"}
	}
	_ = json.NewEncoder(w).Encode(v)
}

// read decodes a request body, leaving v's zero value on a malformed one.
func read[T any](r *http.Request) T {
	var v T
	_ = json.NewDecoder(r.Body).Decode(&v)
	return v
}

func (s *Server) routes(mux *http.ServeMux) {
	// api registers a call that runs under the lock.
	api := func(pattern string, h func(r *http.Request) (any, error)) {
		method, path, _ := strings.Cut(pattern, " ")
		mux.HandleFunc(method+" /api/v4"+path, func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "BEARER "+Token && r.Header.Get("Authorization") != "Bearer "+Token {
				writeJSON(w, nil, apiError{http.StatusUnauthorized, "Invalid or expired session, please login again."})
				return
			}
			s.mu.Lock()
			v, err := h(r)
			if err == nil {
				b, merr := json.Marshal(v) // before another call changes it
				v, err = json.RawMessage(b), merr
				if string(b) == "null" {
					v = nil
				}
			}
			s.mu.Unlock()
			writeJSON(w, v, err)
		})
	}
	mux.HandleFunc("GET /api/v4/websocket", s.serveSocket)
	s.userRoutes(api, mux)
	s.channelRoutes(api)
	s.postRoutes(api)
	s.fileRoutes(api, mux)
}

type register = func(pattern string, h func(r *http.Request) (any, error))

func (s *Server) userRoutes(api register, mux *http.ServeMux) {
	api("GET /users/me", func(*http.Request) (any, error) { return s.users[s.me], nil })
	api("GET /users/{user}/teams", func(*http.Request) (any, error) { return s.teams, nil })
	api("GET /usernames/{name}", func(r *http.Request) (any, error) {
		for _, u := range s.users {
			if strings.EqualFold(u.Username, r.PathValue("name")) {
				return u, nil
			}
		}
		return nil, errMissing
	})
	api("POST /users/ids", func(r *http.Request) (any, error) {
		out := []*model.User{}
		for _, id := range read[[]string](r) {
			if u := s.users[id]; u != nil {
				out = append(out, u)
			}
		}
		return out, nil
	})
	api("GET /users", func(r *http.Request) (any, error) {
		out := []*model.User{}
		if page := r.URL.Query().Get("page"); page != "" && page != "0" {
			return out, nil
		}
		for id := range s.members[r.URL.Query().Get("in_channel")] {
			out = append(out, s.users[id])
		}
		return out, nil
	})
	api("GET /users/autocomplete", func(r *http.Request) (any, error) {
		name := strings.ToLower(r.URL.Query().Get("name"))
		out := &model.UserAutocomplete{Users: []*model.User{}}
		for _, id := range slices.Sorted(maps.Keys(s.users)) {
			u := s.users[id]
			if strings.HasPrefix(u.Username, name) || strings.Contains(strings.ToLower(u.GetFullName()), name) {
				out.Users = append(out.Users, u)
			}
		}
		return out, nil
	})
	api("POST /users/status/ids", func(r *http.Request) (any, error) {
		out := []*model.Status{}
		for _, id := range read[[]string](r) {
			out = append(out, &model.Status{UserId: id, Status: cmp.Or(s.statuses[id], model.StatusOffline)})
		}
		return out, nil
	})
	api("PUT /users/{user}/status", func(r *http.Request) (any, error) {
		st := read[model.Status](r)
		s.statuses[s.me] = st.Status
		s.emit(model.WebsocketEventStatusChange, "", map[string]any{"user_id": s.me, "status": st.Status})
		return st, nil
	})
	api("PUT /users/{user}/status/custom", func(r *http.Request) (any, error) {
		cs := read[model.CustomStatus](r)
		return nil, s.users[s.me].SetCustomStatus(&cs)
	})
	api("DELETE /users/{user}/status/custom", func(*http.Request) (any, error) {
		s.users[s.me].ClearCustomStatus()
		return nil, nil
	})
	api("GET /users/{user}/preferences/{category}", func(*http.Request) (any, error) {
		out := model.Preferences{}
		for id := range s.saved {
			out = append(out, model.Preference{UserId: s.me, Category: model.PreferenceCategoryFlaggedPost, Name: id, Value: "true"})
		}
		return out, nil
	})
	setSaved := func(on bool) func(r *http.Request) (any, error) {
		return func(r *http.Request) (any, error) {
			for _, p := range read[model.Preferences](r) {
				if on {
					s.saved[p.Name] = true
				} else {
					delete(s.saved, p.Name)
				}
			}
			return nil, nil
		}
	}
	api("PUT /users/{user}/preferences", setSaved(true))
	api("POST /users/{user}/preferences/delete", setSaved(false))
	mux.HandleFunc("GET /api/v4/users/{user}/image", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		u := s.users[r.PathValue("user")]
		s.mu.Unlock()
		if u == nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(avatar(u.Username))
	})
	api("GET /users/{user}/teams/{team}/drafts", func(*http.Request) (any, error) {
		return slices.Collect(maps.Values(s.drafts)), nil
	})
	api("POST /drafts", func(r *http.Request) (any, error) {
		d := read[model.Draft](r)
		d.UserId, d.UpdateAt = s.me, s.now()
		s.drafts[d.ChannelId+d.RootId] = &d
		s.emitJSON(model.WebsocketEventDraftUpdated, d.ChannelId, "draft", &d, nil)
		return &d, nil
	})
	dropDraft := func(r *http.Request) (any, error) {
		d := &model.Draft{UserId: s.me, ChannelId: r.PathValue("channel"), RootId: r.PathValue("root"), UpdateAt: s.now()}
		delete(s.drafts, d.ChannelId+d.RootId)
		s.emitJSON(model.WebsocketEventDraftDeleted, d.ChannelId, "draft", d, nil)
		return nil, nil
	}
	api("DELETE /users/{user}/channels/{channel}/drafts", dropDraft)
	api("DELETE /users/{user}/channels/{channel}/drafts/{root}", dropDraft)
	api("GET /users/{user}/teams/{team}/threads/{thread}", func(r *http.Request) (any, error) {
		if !s.follows[r.PathValue("thread")] {
			return nil, errMissing
		}
		return &model.ThreadResponse{PostId: r.PathValue("thread")}, nil
	})
	follow := func(on bool) func(r *http.Request) (any, error) {
		return func(r *http.Request) (any, error) {
			s.follows[r.PathValue("thread")] = on
			s.emit(model.WebsocketEventThreadFollowChanged, "", map[string]any{"thread_id": r.PathValue("thread"), "state": on})
			return nil, nil
		}
	}
	api("PUT /users/{user}/teams/{team}/threads/{thread}/following", follow(true))
	api("DELETE /users/{user}/teams/{team}/threads/{thread}/following", follow(false))
}

func (s *Server) channelRoutes(api register) {
	api("GET /users/{user}/channels", func(*http.Request) (any, error) {
		out := []*model.Channel{}
		for id, ch := range s.channels {
			if s.members[id][s.me] != nil {
				out = append(out, ch)
			}
		}
		return out, nil
	})
	api("GET /users/{user}/channel_members", func(r *http.Request) (any, error) {
		out := []*model.ChannelMember{}
		if page := r.URL.Query().Get("page"); page != "" && page != "0" && page != "-1" {
			return out, nil
		}
		for _, ms := range s.members {
			if mb := ms[s.me]; mb != nil {
				out = append(out, mb)
			}
		}
		return out, nil
	})
	api("GET /channels/{channel}", s.withChannel(func(_ *http.Request, ch *model.Channel) (any, error) { return ch, nil }))
	api("GET /channels/{channel}/members/{user}", s.withChannel(func(r *http.Request, ch *model.Channel) (any, error) {
		if mb := s.members[ch.Id][r.PathValue("user")]; mb != nil {
			return mb, nil
		}
		return nil, errMissing
	}))
	api("POST /channels", func(r *http.Request) (any, error) {
		in := read[model.Channel](r)
		if in.Name == "" {
			in.Name = strings.Trim(strings.Map(slug, strings.ToLower(in.DisplayName)), "-")
		}
		for _, ch := range s.channels {
			if ch.TeamId == in.TeamId && ch.Name == in.Name {
				return nil, apiError{http.StatusBadRequest, "A channel with that name already exists on the same team."}
			}
		}
		ch := s.addChannel(in.TeamId, in.Type, in.Name, in.DisplayName, in.Purpose, s.me)
		ch.Header = in.Header
		return ch, nil
	})
	api("PUT /channels/{channel}/patch", s.withChannel(func(r *http.Request, ch *model.Channel) (any, error) {
		patch := read[model.ChannelPatch](r)
		ch.Patch(&patch)
		s.emitJSON(model.WebsocketEventChannelUpdated, ch.Id, "channel", ch, nil)
		return ch, nil
	}))
	api("PUT /channels/{channel}/privacy", s.withChannel(func(r *http.Request, ch *model.Channel) (any, error) {
		ch.Type = model.ChannelType(read[map[string]string](r)["privacy"])
		return ch, nil
	}))
	api("DELETE /channels/{channel}", s.withChannel(func(_ *http.Request, ch *model.Channel) (any, error) {
		delete(s.channels, ch.Id)
		s.emit(model.WebsocketEventChannelDeleted, ch.Id, map[string]any{"channel_id": ch.Id})
		return nil, nil
	}))
	api("POST /channels/{channel}/members", s.withChannel(func(r *http.Request, ch *model.Channel) (any, error) {
		user, _ := read[map[string]any](r)["user_id"].(string)
		if s.users[user] == nil {
			return nil, errMissing
		}
		return s.join(ch.Id, user), nil
	}))
	api("DELETE /channels/{channel}/members/{user}", s.withChannel(func(r *http.Request, ch *model.Channel) (any, error) {
		delete(s.members[ch.Id], r.PathValue("user"))
		return nil, nil
	}))
	api("PUT /channels/{channel}/members/{user}/notify_props", s.withChannel(func(r *http.Request, ch *model.Channel) (any, error) {
		mb := s.members[ch.Id][s.me]
		maps.Copy(mb.NotifyProps, read[map[string]string](r))
		s.emitJSON(model.WebsocketEventChannelMemberUpdated, ch.Id, "channelMember", mb, nil)
		return nil, nil
	}))
	api("POST /channels/members/{user}/view", func(r *http.Request) (any, error) {
		id := read[model.ChannelView](r).ChannelId
		s.markRead(id, s.me)
		s.emit(model.WebsocketEventMultipleChannelsViewed, "", map[string]any{"channel_times": map[string]int64{id: s.now()}})
		return &model.ChannelViewResponse{Status: "OK"}, nil
	})
	dm := func(typ model.ChannelType) func(r *http.Request) (any, error) {
		return func(r *http.Request) (any, error) { return s.conversation(typ, read[[]string](r)), nil }
	}
	api("POST /channels/direct", dm(model.ChannelTypeDirect))
	api("POST /channels/group", dm(model.ChannelTypeGroup))
	api("GET /teams/{team}/channels", func(r *http.Request) (any, error) {
		out := []*model.Channel{}
		for _, ch := range s.channels {
			if ch.TeamId == r.PathValue("team") && ch.Type == model.ChannelTypeOpen && r.URL.Query().Get("page") == "0" {
				out = append(out, ch)
			}
		}
		return out, nil
	})
	api("GET /teams/name/{team}/channels/name/{channel}", func(r *http.Request) (any, error) {
		for _, t := range s.teams {
			for _, ch := range s.channels {
				if t.Name == r.PathValue("team") && ch.TeamId == t.Id && ch.Name == r.PathValue("channel") {
					return ch, nil
				}
			}
		}
		return nil, errMissing
	})
	api("GET /teams/{team}/commands/autocomplete", func(*http.Request) (any, error) {
		return []*model.Command{
			{Trigger: "away", AutoComplete: true, AutoCompleteDesc: "Set your status away"},
			{Trigger: "poll", AutoComplete: true, AutoCompleteHint: `"Question" "Answer 1" "Answer 2"`, AutoCompleteDesc: "Start a poll"},
			{Trigger: "standup", AutoComplete: true, AutoCompleteDesc: "Fill in today's stand-up"},
		}, nil
	})
	api("POST /commands/execute", s.execute)
}

func slug(r rune) rune {
	if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
		return r
	}
	return '-'
}

func (s *Server) withChannel(h func(r *http.Request, ch *model.Channel) (any, error)) func(r *http.Request) (any, error) {
	return func(r *http.Request) (any, error) {
		if ch := s.channels[r.PathValue("channel")]; ch != nil {
			return h(r, ch)
		}
		return nil, errMissing
	}
}

func (s *Server) addChannel(team string, typ model.ChannelType, name, display, purpose string, users ...string) *model.Channel {
	ch := &model.Channel{Id: model.NewId(), TeamId: team, Type: typ, Name: name, DisplayName: display, Purpose: purpose, CreateAt: s.now(), CreatorId: s.me}
	s.channels[ch.Id], s.members[ch.Id] = ch, map[string]*model.ChannelMember{}
	for _, u := range users {
		s.join(ch.Id, u)
	}
	return ch
}

func (s *Server) join(channel, user string) *model.ChannelMember {
	mb := s.members[channel][user]
	if mb == nil {
		mb = &model.ChannelMember{ChannelId: channel, UserId: user, NotifyProps: model.GetDefaultChannelNotifyProps(), LastViewedAt: s.now()}
		s.members[channel][user] = mb
	}
	return mb
}

// conversation finds or opens the DM or group between these users.
func (s *Server) conversation(typ model.ChannelType, users []string) *model.Channel {
	slices.Sort(users)
	name, display := strings.Join(users, "__"), ""
	if typ == model.ChannelTypeGroup {
		names := make([]string, len(users))
		for i, id := range users {
			names[i] = s.users[id].Username
		}
		slices.Sort(names)
		display = strings.Join(names, ", ")
	}
	for _, ch := range s.channels {
		if ch.Name == name {
			return ch
		}
	}
	return s.addChannel("", typ, name, display, "", users...)
}

func (s *Server) markRead(channel, user string) {
	ch, mb := s.channels[channel], s.members[channel][user]
	if ch == nil || mb == nil {
		return
	}
	mb.MsgCount, mb.MsgCountRoot, mb.MentionCount, mb.MentionCountRoot = ch.TotalMsgCount, ch.TotalMsgCountRoot, 0, 0
	mb.LastViewedAt = s.now()
}

func (s *Server) postRoutes(api register) {
	api("GET /channels/{channel}/posts", s.withChannel(s.listPosts))
	api("GET /channels/{channel}/pinned", s.withChannel(func(_ *http.Request, ch *model.Channel) (any, error) {
		return s.postList(slices.DeleteFunc(slices.Clone(s.order[ch.Id]), func(id string) bool { return !s.posts[id].IsPinned })), nil
	}))
	api("GET /users/{user}/posts/flagged", func(r *http.Request) (any, error) {
		if r.URL.Query().Get("page") != "0" {
			return s.postList(nil), nil
		}
		ids := slices.Collect(maps.Keys(s.saved))
		slices.SortFunc(ids, func(a, b string) int { return cmp.Compare(s.posts[a].CreateAt, s.posts[b].CreateAt) })
		return s.postList(ids), nil
	})
	api("POST /posts", func(r *http.Request) (any, error) {
		in := read[model.Post](r)
		in.UserId = s.me
		p := s.addPost(&in)
		s.answerLater(p)
		return p, nil
	})
	api("GET /posts/{post}", s.withPost(func(_ *http.Request, p *model.Post) (any, error) { return p, nil }))
	api("GET /posts/{post}/thread", s.withPost(func(_ *http.Request, p *model.Post) (any, error) {
		root := cmp.Or(p.RootId, p.Id)
		ids := slices.DeleteFunc(slices.Clone(s.order[p.ChannelId]), func(id string) bool { return id != root && s.posts[id].RootId != root })
		return s.postList(ids), nil
	}))
	api("PUT /posts/{post}/patch", s.withPost(func(r *http.Request, p *model.Post) (any, error) {
		if msg := read[model.PostPatch](r).Message; msg != nil {
			p.Message = *msg
			p.EditAt = s.now()
			p.UpdateAt = p.EditAt
		}
		s.emitPost(model.WebsocketEventPostEdited, p, nil)
		return p, nil
	}))
	api("DELETE /posts/{post}", s.withPost(func(_ *http.Request, p *model.Post) (any, error) {
		p.DeleteAt = s.now()
		s.emitPost(model.WebsocketEventPostDeleted, p, nil)
		s.order[p.ChannelId] = slices.DeleteFunc(s.order[p.ChannelId], func(id string) bool { return id == p.Id || s.posts[id].RootId == p.Id })
		return nil, nil
	}))
	pin := func(on bool) func(*http.Request, *model.Post) (any, error) {
		return func(_ *http.Request, p *model.Post) (any, error) {
			p.IsPinned = on
			s.emitPost(model.WebsocketEventPostEdited, p, nil)
			return nil, nil
		}
	}
	api("POST /posts/{post}/pin", s.withPost(pin(true)))
	api("POST /posts/{post}/unpin", s.withPost(pin(false)))
	api("POST /users/{user}/posts/{post}/set_unread", s.withPost(s.setUnread))
	api("GET /posts/{post}/files/info", s.withPost(func(_ *http.Request, p *model.Post) (any, error) { return p.Metadata.Files, nil }))
	api("GET /posts/{post}/reactions", s.withPost(func(_ *http.Request, p *model.Post) (any, error) { return p.Metadata.Reactions, nil }))
	api("POST /reactions", func(r *http.Request) (any, error) {
		re := read[model.Reaction](r)
		p := s.posts[re.PostId]
		if p == nil {
			return nil, errMissing
		}
		s.react(p, s.me, re.EmojiName)
		return re, nil
	})
	api("DELETE /users/{user}/posts/{post}/reactions/{emoji}", s.withPost(func(r *http.Request, p *model.Post) (any, error) {
		p.Metadata.Reactions = slices.DeleteFunc(p.Metadata.Reactions, func(x *model.Reaction) bool {
			return x.UserId == s.me && x.EmojiName == r.PathValue("emoji")
		})
		s.emitJSON(model.WebsocketEventReactionRemoved, p.ChannelId, "reaction", model.Reaction{UserId: s.me, PostId: p.Id, EmojiName: r.PathValue("emoji")}, nil)
		return nil, nil
	}))
	api("POST /posts/{post}/actions/{action}", s.withPost(s.act))
	api("POST /actions/dialogs/submit", s.submitDialog)
}

func (s *Server) withPost(h func(r *http.Request, p *model.Post) (any, error)) func(r *http.Request) (any, error) {
	return func(r *http.Request) (any, error) {
		if p := s.posts[r.PathValue("post")]; p != nil && p.DeleteAt == 0 {
			return h(r, p)
		}
		return nil, errMissing
	}
}

// postList is Mattermost's answer for ids given oldest first.
// Posts are all messages, for filling a message cache.
func (s *Server) Posts() []*model.Post {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*model.Post, 0, len(s.posts))
	for _, p := range s.posts {
		out = append(out, p.Clone())
	}
	return out
}

// postList is a list as Mattermost sends it: without the reply counts, which it
// leaves out of a channel's messages.
func (s *Server) postList(ids []string) *model.PostList {
	pl := model.NewPostList()
	for _, id := range slices.Backward(ids) {
		p := s.posts[id].Clone()
		p.ReplyCount = 0
		pl.AddPost(p)
		pl.AddOrder(id)
	}
	return pl
}

func (s *Server) listPosts(r *http.Request, ch *model.Channel) (any, error) {
	q, ids := r.URL.Query(), s.order[ch.Id]
	size, err := strconv.Atoi(q.Get("per_page"))
	if err != nil || size <= 0 {
		size = 60
	}
	from, to := 0, len(ids)
	if since, _ := strconv.ParseInt(q.Get("since"), 10, 64); since > 0 {
		// What changed since, wherever it stands. The deleted ones are among the
		// posts but not in the order, as with Mattermost.
		pl := s.postList(slices.DeleteFunc(slices.Clone(ids), func(id string) bool { return s.posts[id].UpdateAt <= since }))
		for _, p := range s.posts {
			if p.ChannelId == ch.Id && p.DeleteAt > since {
				pl.AddPost(p.Clone())
			}
		}
		return pl, nil
	}
	switch before, after := q.Get("before"), q.Get("after"); {
	case before != "":
		to = max(slices.Index(ids, before), 0)
		from = max(to-size, 0)
	case after != "":
		from = slices.Index(ids, after) + 1
		to = min(from+size, len(ids))
	default:
		page, _ := strconv.Atoi(q.Get("page"))
		to = max(len(ids)-page*size, 0)
		from = max(to-size, 0)
	}
	pl := s.postList(ids[from:to])
	if from > 0 {
		pl.PrevPostId = ids[from-1]
	}
	if to < len(ids) {
		pl.NextPostId = ids[to]
	}
	return pl, nil
}

// addPost stores and announces a message; CreateAt may be set by the seed.
func (s *Server) addPost(p *model.Post) *model.Post {
	p.Id = model.NewId()
	if p.CreateAt == 0 {
		p.CreateAt = s.now()
	}
	p.UpdateAt = p.CreateAt
	p.Metadata = &model.PostMetadata{}
	for _, id := range p.FileIds {
		if f := s.files[id]; f != nil {
			f.info.PostId, f.info.ChannelId = p.Id, p.ChannelId
			p.Metadata.Files = append(p.Metadata.Files, f.info)
		}
	}
	for link, card := range cards {
		if strings.Contains(p.Message, link) {
			p.Metadata.Embeds = append(p.Metadata.Embeds, &model.PostEmbed{Type: model.PostEmbedOpengraph, URL: link, Data: card})
		}
	}
	s.posts[p.Id] = p
	s.order[p.ChannelId] = append(s.order[p.ChannelId], p.Id)
	ch := s.channels[p.ChannelId]
	ch.LastPostAt = p.CreateAt
	if root := s.posts[p.RootId]; root != nil {
		root.ReplyCount++
		s.follows[root.Id] = s.follows[root.Id] || root.UserId == s.me || p.UserId == s.me
	}
	if p.IsSystemMessage() {
		return p
	}
	ch.TotalMsgCount++
	if p.RootId == "" {
		ch.TotalMsgCountRoot++
	}
	mentions := []string{}
	if mb := s.members[p.ChannelId][s.me]; p.UserId != s.me && mb != nil {
		if ch.Type == model.ChannelTypeDirect || strings.Contains(p.Message, "@"+s.users[s.me].Username) || strings.Contains(p.Message, "@channel") {
			mentions = append(mentions, s.me)
			mb.MentionCount++
			mb.MentionCountRoot++
		}
	} else {
		s.markRead(p.ChannelId, p.UserId)
	}
	b, _ := json.Marshal(mentions)
	s.emitPost(model.WebsocketEventPosted, p, map[string]any{"mentions": string(b), "channel_type": string(ch.Type)})
	return p
}

func (s *Server) react(p *model.Post, user, emoji string) {
	re := &model.Reaction{UserId: user, PostId: p.Id, EmojiName: emoji, CreateAt: s.now()}
	p.Metadata.Reactions = append(p.Metadata.Reactions, re)
	s.emitJSON(model.WebsocketEventReactionAdded, p.ChannelId, "reaction", re, nil)
}

func (s *Server) setUnread(_ *http.Request, p *model.Post) (any, error) {
	ch, mb := s.channels[p.ChannelId], s.members[p.ChannelId][s.me]
	ids := s.order[ch.Id]
	unread := int64(len(ids) - slices.Index(ids, p.Id))
	mb.MsgCount, mb.LastViewedAt = max(ch.TotalMsgCount-unread, 0), p.CreateAt-1
	mb.MsgCountRoot = max(ch.TotalMsgCountRoot-unread, 0)
	s.emit(model.WebsocketEventPostUnread, ch.Id, map[string]any{
		"msg_count": mb.MsgCount, "msg_count_root": mb.MsgCountRoot, "mention_count": 0, "mention_count_root": 0, "last_viewed_at": mb.LastViewedAt, "post_id": p.Id,
	})
	return nil, nil
}

func (s *Server) fileRoutes(api register, mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v4/files", func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(64 << 20); err != nil {
			writeJSON(w, nil, apiError{http.StatusBadRequest, err.Error()})
			return
		}
		out := &model.FileUploadResponse{FileInfos: []*model.FileInfo{}, ClientIds: []string{}}
		for _, h := range r.MultipartForm.File["files"] {
			f, err := h.Open()
			if err != nil {
				writeJSON(w, nil, err)
				return
			}
			b, err := io.ReadAll(f)
			_ = f.Close()
			if err != nil {
				writeJSON(w, nil, err)
				return
			}
			s.mu.Lock()
			out.FileInfos = append(out.FileInfos, s.files[s.addFile(h.Filename, b)].info)
			s.mu.Unlock()
		}
		writeJSON(w, out, nil)
	})
	api("GET /files/{file}/info", func(r *http.Request) (any, error) {
		if f := s.files[r.PathValue("file")]; f != nil {
			return f.info, nil
		}
		return nil, errMissing
	})
	serve := func(from map[string]*file) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			s.mu.Lock()
			f := from[r.PathValue("file")]
			s.mu.Unlock()
			if f == nil {
				writeJSON(w, nil, errMissing)
				return
			}
			w.Header().Set("Content-Type", http.DetectContentType(f.data))
			_, _ = w.Write(f.data)
		}
	}
	mux.HandleFunc("GET /api/v4/files/{file}", serve(s.files))
	mux.HandleFunc("GET /api/v4/files/{file}/preview", serve(s.files))
	mux.HandleFunc("GET /api/v4/emoji/{file}/image", serve(s.emoji))
	custom := func(keep func(name string) bool) []*model.Emoji {
		out := []*model.Emoji{}
		for id, e := range s.emoji {
			if keep(e.info.Name) {
				out = append(out, &model.Emoji{Id: id, Name: e.info.Name})
			}
		}
		return out
	}
	api("GET /emoji", func(r *http.Request) (any, error) {
		return custom(func(string) bool { return r.URL.Query().Get("page") == "0" }), nil
	})
	api("POST /emoji/names", func(r *http.Request) (any, error) {
		names := read[[]string](r)
		return custom(func(n string) bool { return slices.Contains(names, n) }), nil
	})
}

// addFile stores an upload and returns its id.
func (s *Server) addFile(name string, data []byte) string {
	info := model.NewInfo(name)
	info.Id, info.CreatorId, info.Size, info.CreateAt = model.NewId(), s.me, int64(len(data)), s.now()
	if w, h, ok := imageSize(data); ok {
		info.Width, info.Height, info.HasPreviewImage = w, h, true
	}
	s.files[info.Id] = &file{info: info, data: data}
	return info.Id
}

const (
	pingEvery = 25 * time.Second
	pingWait  = 5 * time.Second
)

var upgrader = websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}

func (s *Server) serveSocket(w http.ResponseWriter, r *http.Request) {
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	c := &socket{conn: conn}
	c.send(model.WebsocketEventHello, &model.WebsocketBroadcast{}, map[string]any{"connection_id": model.NewId(), "server_version": "demo"})
	s.mu.Lock()
	s.sockets[c] = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.sockets, c)
		s.mu.Unlock()
		_ = conn.Close()
	}()
	// A client that hears no ping for a minute takes the connection for dead.
	gone := make(chan struct{})
	defer close(gone)
	go func() {
		beat := time.NewTicker(pingEvery)
		defer beat.Stop()
		for {
			select {
			case <-gone:
				return
			case <-beat.C:
				_ = conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(pingWait))
			}
		}
	}()
	for {
		if _, _, err := conn.ReadMessage(); err != nil {
			return
		}
	}
}

func (c *socket) send(event model.WebsocketEventType, to *model.WebsocketBroadcast, data map[string]any) {
	c.mu.Lock()
	defer c.mu.Unlock()
	_ = c.conn.WriteJSON(map[string]any{"event": event, "data": data, "broadcast": to, "seq": c.seq})
	c.seq++
}

func (s *Server) emit(event model.WebsocketEventType, channel string, data map[string]any) {
	for c := range s.sockets {
		c.send(event, &model.WebsocketBroadcast{ChannelId: channel, UserId: s.me}, data)
	}
}

// emitJSON sends v the way Mattermost does: as a JSON string under key.
func (s *Server) emitJSON(event model.WebsocketEventType, channel, key string, v any, extra map[string]any) {
	b, err := json.Marshal(v)
	if err != nil {
		return
	}
	data := map[string]any{key: string(b)}
	maps.Copy(data, extra)
	s.emit(event, channel, data)
}

func (s *Server) emitPost(event model.WebsocketEventType, p *model.Post, extra map[string]any) {
	s.emitJSON(event, p.ChannelId, "post", p, extra)
}

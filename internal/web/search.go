package web

import (
	"cmp"
	"context"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mattermost/mattermost/server/public/model"

	"matterbox/internal/embed"
	"matterbox/internal/safeterm"
	"matterbox/internal/semindex"
	"matterbox/internal/store"
	"matterbox/internal/ui"
)

const (
	searchPage    = 30
	searchMax     = 300
	searchContext = 2
	feedContext   = 2
	feedMax       = 50
	feedFallback  = 8 // messages shown of a channel never viewed
	statsWindow   = 7 * 24 * time.Hour
	statsChannels = 12
	sqlMaxRows    = 1000
)

func (s *Server) searchRoutes() {
	s.api("GET /search", s.getSearch)
	s.api("GET /search-prefix", s.searchPrefix)
	s.api("GET /feed", s.getFeed)
	s.api("GET /stats", s.getStats)
	s.api("POST /sql", s.runSQL)
}

type searchView struct {
	Hits  []locatedPost `json:"hits"`
	More  bool          `json:"more"`
	Terms []string      `json:"terms"`
	Mode  string        `json:"mode"` // keyword or semantic
	Note  string        `json:"note,omitempty"`
}

func (s *Server) getSearch(r *http.Request) (any, error) {
	if s.store == nil {
		return nil, unavailable("search needs the local message cache")
	}
	q := ui.ParseSearch(r.URL.Query().Get("q"))
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	limit = min(max(limit, searchPage), searchMax)
	v := searchView{Hits: []locatedPost{}, Terms: orEmpty(strings.Fields(strings.ReplaceAll(q.Text, `"`, " "))), Mode: "keyword"}
	if q.Text == "" {
		return v, nil
	}
	hits, mode, err := s.search(r.Context(), q, limit)
	if err != nil {
		return nil, err
	}
	if q.Semantic && mode == "keyword" {
		v.Note = "Semantic search is not configured, so these are keyword matches."
	}
	v.Hits, v.More, v.Mode = s.locatedHits(r.Context(), hits), len(hits) == limit && limit < searchMax, mode
	return v, nil
}

func (s *Server) search(ctx context.Context, q ui.SearchQuery, limit int) (hits []store.SearchHit, mode string, err error) {
	scope := s.hub.channelsMatching(q.Team, q.In)
	now := s.now()
	if !q.Semantic || now.Embed == nil {
		hits, err = s.store.Search(q.Text, scope, limit, searchContext)
		return hits, "keyword", err
	}
	vec, err := now.Embed.EmbedOne(ctx, embed.QueryText(q.Text))
	if err != nil {
		s.log.Warn("embed search query", "error", err)
		return nil, "", unavailable("semantic search is unavailable: is the embeddings server up? (scripts/llama-embeddings.sh)")
	}
	tag := semindex.ModelTag(now.cfg.Embeddings.Model, now.cfg.Embeddings.Dim)
	hits, _, err = s.store.SearchHybrid(q.Text, vec, tag, store.HybridScope{ChannelIDs: scope}, limit, 0, searchContext)
	return hits, "semantic", err
}

// searchPrefix is the team:/in: scope that limits a search to one channel.
func (s *Server) searchPrefix(r *http.Request) (any, error) {
	h := s.hub
	h.mu.RLock()
	defer h.mu.RUnlock()
	ch := h.channels[r.URL.Query().Get("channel")]
	if ch == nil {
		return map[string]string{"prefix": ""}, nil
	}
	in := ch.Name
	switch ch.Type {
	case model.ChannelTypeDirect:
		in = cmp.Or(h.people[h.partnerID(ch)].Username, h.me.Username)
	case model.ChannelTypeGroup:
		in = ui.GroupName(ch, h.me.Username, h.groupNames)
	}
	prefix := "in:" + ui.QuoteModifier(in) + " "
	for _, t := range h.teams {
		if t.Id == ch.TeamId {
			prefix = "team:" + ui.QuoteModifier(t.DisplayName) + " " + prefix
		}
	}
	return map[string]string{"prefix": prefix}, nil
}

// feedEntry is one unread channel. One without messages still has a count on
// the server, left by a message that is gone.
type feedEntry struct {
	ChannelID string     `json:"channel_id"`
	Path      string     `json:"path"`
	Mention   bool       `json:"mention,omitempty"`
	Muted     bool       `json:"muted,omitempty"`
	Unread    int        `json:"unread"`
	Context   []postView `json:"context"`
	Posts     []postView `json:"posts"`
}

type unreadChannel struct {
	state          channelState
	context, posts []*model.Post
}

func (u unreadChannel) lastActivity() int64 {
	if n := len(u.posts); n > 0 {
		return u.posts[n-1].CreateAt
	}
	return u.state.LastPostAt
}

func (s *Server) getFeed(r *http.Request) (any, error) {
	ctx := r.Context()
	entries := s.unreadMessages(ctx, r.URL.Query().Get("muted") != "")
	out := make([]feedEntry, 0, len(entries))
	for _, u := range entries {
		out = append(out, feedEntry{
			ChannelID: u.state.ID, Path: s.hub.path(u.state.ID), Mention: u.state.Mentions > 0, Muted: u.state.Muted, Unread: u.state.Unread,
			Context: s.views(ctx, u.context), Posts: s.views(ctx, u.posts),
		})
	}
	return out, nil
}

// unreadMessages collects what is new in every unread channel: mentions first,
// then the latest activity, muted channels last.
func (s *Server) unreadMessages(ctx context.Context, withMuted bool) []unreadChannel {
	// The server's read boundary, which other clients move too.
	if members, err := s.client.ChannelMembers(ctx, s.hub.self().Id); err == nil {
		s.hub.mu.Lock()
		for i := range members {
			if mb := s.hub.members[members[i].ChannelId]; mb != nil {
				mb.LastViewedAt = members[i].LastViewedAt
			}
		}
		s.hub.mu.Unlock()
	}
	var out []unreadChannel
	for _, id := range s.hub.unreadChannels(withMuted) {
		u, err := s.unreadIn(ctx, id)
		if err != nil {
			s.log.Warn("load unread messages", "channel", id, "error", err)
			continue
		}
		out = append(out, u)
	}
	slices.SortStableFunc(out, func(a, b unreadChannel) int {
		return cmp.Or(
			compareBool(a.state.Muted, b.state.Muted),
			compareBool(b.state.Mentions > 0, a.state.Mentions > 0),
			cmp.Compare(b.lastActivity(), a.lastActivity()),
		)
	})
	return out
}

// compareBool sorts false before true.
func compareBool(a, b bool) int {
	switch {
	case a == b:
		return 0
	case b:
		return -1
	}
	return 1
}

func (s *Server) unreadIn(ctx context.Context, id string) (unreadChannel, error) {
	s.hub.mu.RLock()
	u := unreadChannel{state: s.hub.state(id)}
	s.hub.mu.RUnlock()
	at := s.hub.lastViewed(id)
	var pl *model.PostList
	var err error
	if at > 0 {
		pl, err = s.client.PostsSince(ctx, id, at)
	} else {
		pl, err = s.client.Posts(ctx, id, feedFallback)
	}
	if err != nil {
		return u, err
	}
	posts := slices.DeleteFunc(oldestFirst(pl), func(p *model.Post) bool {
		return p.DeleteAt != 0 || p.IsSystemMessage() || p.CreateAt <= at
	})
	if len(posts) == 0 {
		return u, nil
	}
	s.hub.cache(posts...)
	limit := feedMax
	if u.state.Unread > 0 {
		limit = min(limit, u.state.Unread)
	}
	u.posts = posts[max(len(posts)-limit, 0):]
	if s.store != nil {
		if u.context, err = s.store.BeforeInChannel(id, u.posts[0].CreateAt, feedContext, false); err != nil {
			s.log.Warn("load feed context", "channel", id, "error", err)
		}
	}
	return u, nil
}

type statRow struct {
	ChannelID string `json:"channel_id"`
	Path      string `json:"path"`
	Count     int    `json:"count"`
}

// getStats counts the user's own messages of the last week per channel.
func (s *Server) getStats(*http.Request) (any, error) {
	if s.store == nil {
		return nil, unavailable("message stats need the local message cache")
	}
	rows, err := s.store.AuthoredCountsByChannel(s.hub.self().Id, since(statsWindow), 0, statsChannels)
	if err != nil {
		return nil, err
	}
	out := []statRow{}
	for _, r := range rows {
		out = append(out, statRow{ChannelID: r.ChannelID, Path: s.hub.path(r.ChannelID), Count: r.Count})
	}
	return out, nil
}

// runSQL answers a read-only query on the message cache.
func (s *Server) runSQL(r *http.Request) (any, error) {
	if s.store == nil || !deref(s.now().cfg.SQLTab, false) {
		return nil, unavailable("the SQL view is off (sql_tab in the config)")
	}
	in, err := body[struct {
		Query string `json:"query"`
	}](r)
	if err != nil {
		return nil, err
	}
	res, err := s.store.RawQuery(r.Context(), in.Query, sqlMaxRows)
	if err != nil {
		return nil, badRequest(err.Error())
	}
	for _, row := range res.Rows {
		for i, v := range row {
			switch x := v.(type) {
			case []byte:
				row[i] = safeterm.Text(string(x))
			case string:
				row[i] = safeterm.Text(x)
			}
		}
	}
	return map[string]any{"columns": orEmpty(res.Columns), "rows": orEmpty(res.Rows), "truncated": res.Truncated}, nil
}

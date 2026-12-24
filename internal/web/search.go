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
	"golang.org/x/sync/errgroup"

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
	// upstreamCalls is how many requests one page may have under way at once.
	upstreamCalls = 6
	// namesWait is how long found messages wait for the names of their authors.
	namesWait = 700 * time.Millisecond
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
	words := ui.SplitSearch(q.Text, time.Now())
	v := searchView{Hits: []locatedPost{}, Terms: slices.Concat([]string{}, words.Words, words.Phrases), Mode: "keyword"}
	if words.BadDate != "" {
		v.Note = "“" + words.BadDate + "” is not a date: write it as 2026-01-31, today or yesterday."
		return v, nil
	}
	if q.Text == "" {
		return v, nil
	}
	authors, missing := s.authorsNamed(r.Context(), words.From)
	if missing != "" {
		v.Note = "Nobody is called @" + missing + "."
		return v, nil
	}
	hits, mode, err := s.search(r.Context(), q, words, authors, limit)
	if err != nil {
		return nil, err
	}
	if q.Semantic && mode == "keyword" {
		v.Note = "Semantic search is not configured, so these are keyword matches."
	}
	v.Hits, v.More, v.Mode = s.locatedHits(r.Context(), hits), len(hits) == limit && limit < searchMax, mode
	return v, nil
}

// authorsNamed are the ids of the people of from:, nil for anybody. missing is a
// name nobody has.
func (s *Server) authorsNamed(ctx context.Context, names []string) (ids []string, missing string) {
	s.hub.mu.RLock()
	byName := map[string]string{"me": s.hub.me.Id}
	for id, p := range s.hub.people {
		byName[strings.ToLower(p.Username)] = id
	}
	s.hub.mu.RUnlock()
	for _, name := range names {
		id := byName[name]
		if id == "" {
			u, err := s.client.UserByUsername(ctx, name)
			if err != nil {
				return nil, name
			}
			id = u.Id
		}
		ids = append(ids, id)
	}
	return ids, ""
}

func (s *Server) search(ctx context.Context, q ui.SearchQuery, words ui.SearchWords, authors []string, limit int) (hits []store.SearchHit, mode string, err error) {
	scope := s.hub.channelsMatching(q.Team, q.In)
	now := s.now()
	text := strings.Join(slices.Concat(words.Phrases, words.Words), " ")
	spec := store.SearchSpec{AllOf: words.Words, Phrases: words.Phrases, NoneOf: words.Not, ChannelIDs: scope, AuthorIDs: authors, After: words.After, Before: words.Before}
	switch {
	case text == "" && authors == nil && words.After == 0 && words.Before == 0:
		return nil, "keyword", nil // everything, or everything but a word, is no search
	case text == "":
		hits, err = s.store.Latest(spec, limit, searchContext)
		return hits, "keyword", err
	case !q.Semantic || now.Embed == nil:
		hits, _, err = s.store.SearchSpec(spec, limit, 0, searchContext)
		return hits, "keyword", err
	}
	vec, err := now.Embed.EmbedOne(ctx, embed.QueryText(text))
	if err != nil {
		s.log.Warn("embed search query", "error", err)
		return nil, "", unavailable("semantic search is unavailable: is the embeddings server up? (scripts/llama-embeddings.sh)")
	}
	tag := semindex.ModelTag(now.cfg.Embeddings.Model, now.cfg.Embeddings.Dim)
	hits, _, err = s.store.SearchHybrid(text, vec, tag, store.HybridScope{ChannelIDs: scope, AuthorIDs: authors, After: words.After, Before: words.Before, NoneOf: words.Not}, limit, 0, searchContext)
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
	// Roots are the messages that Posts answer, as far as they are not in it.
	Roots []postView `json:"roots,omitempty"`
	// First is the first unread message, which Posts lacks when there are many.
	First string `json:"first"`
	// Failed says that the messages could not be loaded; the channel is unread
	// all the same.
	Failed bool `json:"failed,omitempty"`
}

type unreadChannel struct {
	state                 channelState
	context, posts, roots []*model.Post
	first                 string
	failed                bool
}

func (u unreadChannel) lastActivity() int64 {
	if n := len(u.posts); n > 0 {
		return u.posts[n-1].CreateAt
	}
	return u.state.LastPostAt
}

func (s *Server) getFeed(r *http.Request) (any, error) {
	ctx := r.Context()
	q := r.URL.Query()
	entries := s.unreadMessages(ctx, q.Get("muted") != "", q["channel"]...)
	out := make([]feedEntry, 0, len(entries))
	for _, u := range entries {
		out = append(out, feedEntry{
			ChannelID: u.state.ID, Path: s.hub.path(u.state.ID), Mention: u.state.Mentions > 0, Muted: u.state.Muted, Unread: u.state.Unread,
			Context: s.views(ctx, u.context), Posts: s.views(ctx, u.posts), Roots: s.views(ctx, u.roots), First: u.first, Failed: u.failed,
		})
	}
	return out, nil
}

// unreadMessages collects what is new in every unread channel: mentions first,
// then the latest activity, muted channels last. With only, just those channels.
func (s *Server) unreadMessages(ctx context.Context, withMuted bool, only ...string) []unreadChannel {
	ids := s.hub.unreadChannels(withMuted)
	if len(only) > 0 {
		ids = slices.DeleteFunc(ids, func(id string) bool { return !slices.Contains(only, id) })
	} else if members, err := s.client.ChannelMembers(ctx, s.hub.self().Id); err == nil {
		// The server's read boundary, which other clients move too.
		s.hub.mu.Lock()
		for i := range members {
			if mb := s.hub.members[members[i].ChannelId]; mb != nil {
				mb.LastViewedAt = members[i].LastViewedAt
			}
		}
		s.hub.mu.Unlock()
	}
	found := make([]*unreadChannel, len(ids))
	var g errgroup.Group
	g.SetLimit(upstreamCalls)
	for i, id := range ids {
		g.Go(func() error {
			u, err := s.unreadIn(ctx, id)
			if err != nil {
				s.log.Warn("load unread messages", "channel", id, "error", err)
				u.failed = true
			}
			found[i] = &u
			return nil
		})
	}
	_ = g.Wait()
	var out []unreadChannel
	for _, u := range found {
		if u != nil {
			out = append(out, *u)
		}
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
	u.posts = lastFromOthers(posts, s.hub.self().Id, limit)
	if len(u.posts) == 0 {
		return u, nil
	}
	u.first = u.posts[0].Id
	if at > 0 {
		u.first = lastFromOthers(posts, s.hub.self().Id, len(posts))[0].Id
	}
	u.roots = s.answered(ctx, pl, u.posts)
	if s.store != nil {
		if u.context, err = s.store.BeforeInChannel(id, u.posts[0].CreateAt, feedContext, false); err != nil {
			s.log.Warn("load feed context", "channel", id, "error", err)
		}
	}
	return u, nil
}

// lastFromOthers is the end of posts, with at most limit messages that aren't
// mine. My own in between stay, for the others may answer them. When all are
// mine, because I marked them unread, it has the last of those.
func lastFromOthers(posts []*model.Post, me string, limit int) []*model.Post {
	from, left := len(posts), limit
	for i := len(posts) - 1; i >= 0 && left > 0; i-- {
		if !isOwn(posts[i], me) {
			from = i
			left--
		}
	}
	if from == len(posts) {
		from = max(len(posts)-limit, 0)
	}
	return posts[from:]
}

// isOwn: a message of my own, which is never unread. One of a webhook I made
// has my id too, but is.
func isOwn(p *model.Post, me string) bool {
	return p.UserId == me && p.GetProp("from_webhook") != "true"
}

// answered finds the messages that posts answer and that aren't among them:
// Mattermost sends most along, and the cache may have the others.
func (s *Server) answered(ctx context.Context, pl *model.PostList, posts []*model.Post) []*model.Post {
	seen := map[string]bool{"": true}
	for _, p := range posts {
		seen[p.Id] = true
	}
	var out []*model.Post
	for _, p := range posts {
		if seen[p.RootId] {
			continue
		}
		seen[p.RootId] = true
		root := pl.Posts[p.RootId]
		if root == nil && s.store != nil {
			root, _ = s.store.Post(p.RootId)
		}
		if root == nil {
			var err error
			if root, err = s.client.Post(ctx, p.RootId); err != nil {
				s.log.Warn("load the message that was answered", "post", p.RootId, "error", err)
				continue
			}
		}
		out = append(out, root)
	}
	return out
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

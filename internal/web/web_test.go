package web

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mattermost/mattermost/server/public/model"

	"github.com/cornedor/adf/media"

	"matterbox/internal/config"
	"matterbox/internal/demo"
	"matterbox/internal/forge"
	"matterbox/internal/jira"
	"matterbox/internal/languagetool"
	"matterbox/internal/mm"
	"matterbox/internal/store"
	"matterbox/internal/ui"
)

// client drives the API the way the page does.
type client struct {
	t    *testing.T
	base string
	srv  *Server
}

func newClient(t *testing.T) *client {
	t.Helper()
	return newClientVia(t, func(server string) string { return server })
}

// newClientVia lets a test come between the web server and Mattermost: via gets
// the address of one and answers what the other is to use.
func newClientVia(t *testing.T, via func(server string) string) *client {
	t.Helper()
	t.Setenv(config.DirEnv, t.TempDir())
	up, err := demo.Start(demo.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(up.Close)
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	up.Configure(cfg)
	st, err := store.Open(filepath.Join(t.TempDir(), "messages.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	keys, err := ui.KeybindingsList(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	if err := config.Save(cfg); err != nil { // the settings change the file
		t.Fatal(err)
	}
	connect := func(cfg *config.Config) Services {
		sv := Services{
			Forges: []forge.Provider{up.Forge},
			Jira:   jira.New(jira.Config{BaseURL: cfg.Jira.BaseURL, Email: cfg.Jira.Email, APIToken: cfg.Jira.APIToken, Projects: cfg.Jira.Projects}),
		}
		if cfg.LanguageToolEnabled() {
			sv.Grammar = languagetool.New(cfg.LanguageTool.ServerURL, "auto", false, 5*time.Second)
		}
		return sv
	}
	srv, err := New(ctx, Options{
		Client: mm.New(via(up.URL), demo.Token), Config: cfg, Store: st, Keys: keys, Demo: true, Services: connect(cfg), Connect: connect, TelegramBase: up.URL + "/telegram",
	})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	return &client{t: t, base: ts.URL, srv: srv}
}

func (c *client) request(method, path string, in any) (int, []byte) {
	c.t.Helper()
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			c.t.Fatal(err)
		}
		body = strings.NewReader(string(b))
	}
	req, err := http.NewRequestWithContext(c.t.Context(), method, c.base+"/api"+path, body)
	if err != nil {
		c.t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		c.t.Fatal(err)
	}
	return resp.StatusCode, b
}

// call expects a 200 and decodes the answer.
func call[T any](c *client, method, path string, in any) T {
	c.t.Helper()
	code, b := c.request(method, path, in)
	if code != http.StatusOK {
		c.t.Fatalf("%s %s: %d %s", method, path, code, b)
	}
	var v T
	if err := json.Unmarshal(b, &v); err != nil {
		c.t.Fatalf("%s %s: %v in %s", method, path, err, b)
	}
	return v
}

func (c *client) channel(label string) channelView {
	c.t.Helper()
	for _, ch := range call[sessionView](c, "GET", "/session", nil).Channels {
		if ch.Label == label {
			return ch
		}
	}
	c.t.Fatalf("no channel %q", label)
	return channelView{}
}

func (c *client) posts(channel string) []postView {
	c.t.Helper()
	return call[pageView](c, "GET", "/channels/"+channel+"/posts", nil).Posts
}

func find(t *testing.T, posts []postView, text string) postView {
	t.Helper()
	i := slices.IndexFunc(posts, func(p postView) bool { return strings.Contains(p.Text, text) })
	if i < 0 {
		t.Fatalf("no message with %q", text)
	}
	return posts[i]
}

// events follows the live stream; wait returns the next event of a type.
func (c *client) events() (wait func(kind string) json.RawMessage) {
	c.t.Helper()
	req, err := http.NewRequestWithContext(c.t.Context(), "GET", c.base+"/api/events", nil)
	if err != nil {
		c.t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	type message struct {
		Type string          `json:"type"`
		Data json.RawMessage `json:"data"`
	}
	ch := make(chan message, 100)
	go func() {
		defer resp.Body.Close()
		sc := bufio.NewScanner(resp.Body)
		sc.Buffer(nil, 4<<20)
		for sc.Scan() {
			if data, ok := strings.CutPrefix(sc.Text(), "data: "); ok {
				var m message
				if json.Unmarshal([]byte(data), &m) == nil {
					ch <- m
				}
			}
		}
	}()
	return func(kind string) json.RawMessage {
		c.t.Helper()
		timeout := time.After(5 * time.Second)
		for {
			select {
			case m := <-ch:
				if m.Type == kind {
					return m.Data
				}
			case <-timeout:
				c.t.Fatalf("no %q event", kind)
			}
		}
	}
}

func (c *client) waitConnected() {
	c.t.Helper()
	for range 200 {
		if c.srv.hub.isConnected() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	c.t.Fatal("the upstream connection did not open")
}

func TestSessionListsTabsAndUnread(t *testing.T) {
	c := newClient(t)
	s := call[sessionView](c, "GET", "/session", nil)
	var names []string
	for _, tab := range s.Tabs {
		names = append(names, tab.Name)
	}
	if want := []string{"Direct messages", "Harbor", "Off duty", "Planner"}; !slices.Equal(names, want) {
		t.Errorf("tabs = %v, want %v", names, want)
	}
	if len(s.Drafts) != 1 {
		t.Errorf("drafts = %v, want one, though the server returns it for each team", s.Drafts)
	}
	if len(s.Effects) == 0 || len(s.Keys) == 0 {
		t.Error("the session lacks the effects or the keys")
	}
}

func TestLocalTeamShowsCombinedDMsAliasesAndPlaceholders(t *testing.T) {
	c := newClient(t)
	s := call[sessionView](c, "GET", "/session", nil)
	i := slices.IndexFunc(s.Tabs, func(tab tabView) bool { return tab.Kind == "local" })
	var labels []string
	for _, id := range s.Tabs[i].Channels {
		labels = append(labels, s.Channels[id].Type+":"+s.Channels[id].Label)
	}
	want := []string{"combined:Planner crew", "D:mira", "G:jonas, lars", "O:planner", "O:Incidents", "localdm:jonas", "localdm:lars"}
	if !slices.Equal(labels, want) {
		t.Errorf("rows = %v, want %v", labels, want)
	}
	if ch := c.channel("planner"); ch.DisplayName == "" || ch.DisplayName == ch.Label {
		t.Errorf("the aliased channel's own name is %q", ch.DisplayName)
	}
}

func TestPagingReachesTheStartWithoutGaps(t *testing.T) {
	c := newClient(t)
	id := c.channel("planner").ID
	page := call[pageView](c, "GET", "/channels/"+id+"/posts", nil)
	seen := map[string]bool{}
	for {
		for _, p := range page.Posts {
			if seen[p.ID] {
				t.Fatalf("message %s came twice", p.ID)
			}
			seen[p.ID] = true
		}
		if !page.MoreBefore {
			break
		}
		page = call[pageView](c, "GET", "/channels/"+id+"/posts?before="+page.Posts[0].ID, nil)
	}
	if n := len(seen); n < 140 {
		t.Errorf("read %d messages, want the whole history of 140 and more", n)
	}
}

func TestCombinedChannelPagesWithoutGaps(t *testing.T) {
	c := newClient(t)
	planner, mira := c.channel("planner").ID, c.channel("mira").ID
	want := map[string]bool{}
	for _, id := range []string{planner, mira} {
		page := call[pageView](c, "GET", "/channels/"+id+"/posts", nil)
		for {
			for _, p := range page.Posts {
				want[p.ID] = true
			}
			if !page.MoreBefore {
				break
			}
			page = call[pageView](c, "GET", "/channels/"+id+"/posts?before="+page.Posts[0].ID, nil)
		}
	}
	base := "/channels/" + url.PathEscape("combined:Planner crew") + "/posts"
	page := call[pageView](c, "GET", base, nil)
	oldest := map[string]string{}
	seen := map[string]bool{}
	last := int64(1 << 62)
	for range 20 {
		if n := len(page.Posts); n > 0 && page.Posts[n-1].CreateAt > last {
			t.Fatal("an older page holds a newer message")
		}
		for _, p := range slices.Backward(page.Posts) {
			seen[p.ID] = true
			oldest[p.ChannelID] = p.ID
			last = p.CreateAt
		}
		if !page.MoreBefore {
			break
		}
		var anchors []string
		for ch, id := range oldest {
			anchors = append(anchors, ch+":"+id)
		}
		page = call[pageView](c, "GET", base+"?before="+url.QueryEscape(strings.Join(anchors, ",")), nil)
	}
	if len(seen) != len(want) {
		t.Errorf("the combined channel showed %d messages, its conversations hold %d", len(seen), len(want))
	}
	if code, _ := c.request("POST", base, newPost{Message: "hi"}); code != http.StatusBadRequest {
		t.Errorf("posting to a combined channel answered %d, want 400", code)
	}
}

// history reads a channel to its beginning, page by page, as the page does: an
// anchor per conversation, and the time of the oldest message for the rest.
func (c *client) history(id string) map[string]bool {
	return c.walk(id, call[pageView](c, "GET", "/channels/"+url.PathEscape(id)+"/posts", nil), "before")
}

func (c *client) walk(id string, page pageView, dir string) map[string]bool {
	c.t.Helper()
	seen, anchors, at := map[string]bool{}, map[string]string{}, int64(0)
	for range 30 {
		posts := slices.Clone(page.Posts)
		if dir == "before" {
			slices.Reverse(posts)
		}
		for _, p := range posts {
			if at != 0 && (dir == "before") != (p.CreateAt < at) {
				c.t.Fatalf("paging %s: message %s is out of order", dir, p.ID)
			}
			seen[p.ID], anchors[p.ChannelID], at = true, p.ID, p.CreateAt
		}
		if more := map[string]bool{"before": page.MoreBefore, "after": page.MoreAfter}[dir]; !more {
			return seen
		}
		anchor := anchors[id]
		if strings.HasPrefix(id, combinedPrefix) {
			var pairs []string
			for ch, post := range anchors {
				pairs = append(pairs, ch+":"+post)
			}
			anchor = strings.Join(pairs, ",")
		}
		page = call[pageView](c, "GET", fmt.Sprintf("/channels/%s/posts?%s=%s&at=%d", url.PathEscape(id), dir, url.QueryEscape(anchor), at), nil)
	}
	c.t.Fatal("paging never ends")
	return nil
}

// A conversation that was quiet while another filled the first page has nothing
// on screen to page from.
func TestCombinedChannelReachesAQuietConversation(t *testing.T) {
	c := newClient(t)
	planner, mira := c.channel("planner").ID, c.channel("mira").ID
	for range pageSize + 10 {
		call[postView](c, "POST", "/channels/"+mira+"/posts", newPost{Message: "busy"})
	}
	combined := combinedPrefix + "Planner crew"
	want := c.history(planner)
	first := slices.Collect(maps.Keys(want))[0]
	maps.Copy(want, c.history(mira))
	if got := c.history(combined); !maps.Equal(got, want) {
		t.Errorf("scrolling up showed %d messages, the conversations hold %d", len(got), len(want))
	}

	page := call[pageView](c, "GET", "/channels/"+url.PathEscape(combined)+"/posts?around="+first, nil)
	got := c.walk(combined, page, "after")
	maps.Copy(got, c.walk(combined, page, "before"))
	if !got[first] || !maps.Equal(got, want) {
		t.Errorf("both ways from one message showed %d messages, the conversations hold %d", len(got), len(want))
	}
}

// After a reconnect the counts are read while messages wait on the socket: one
// that is in the count already doesn't count twice.
func TestUnreadCountsAMessageOnce(t *testing.T) {
	c := newClient(t)
	c.waitConnected()
	ch := c.channel("Incidents")
	posts := c.posts(ch.ID)
	last := posts[len(posts)-1]
	arrive := func(id string, at int64) int {
		ev := model.NewWebSocketEvent(model.WebsocketEventPosted, "", ch.ID, "", nil, "")
		b, err := json.Marshal(&model.Post{Id: id, ChannelId: ch.ID, UserId: last.UserID, CreateAt: at, Message: "hi"})
		if err != nil {
			t.Fatal(err)
		}
		ev.Add("post", string(b))
		c.srv.hub.handle(t.Context(), ev)
		return c.channel("Incidents").Unread
	}
	if got := arrive(last.ID, last.CreateAt); got != ch.Unread {
		t.Errorf("a counted message made %d unread of %d", got, ch.Unread)
	}
	if got := arrive(model.NewId(), last.CreateAt+1); got != ch.Unread+1 {
		t.Errorf("a new message made %d unread of %d", got, ch.Unread)
	}
}

func TestSendEditReactDeleteArriveLive(t *testing.T) {
	c := newClient(t)
	c.waitConnected()
	wait := c.events()
	id := c.channel("Incidents").ID

	sent := call[postView](c, "POST", "/channels/"+id+"/posts", newPost{Message: `Fixed \shimmer{for good}`})
	if sent.Text != "Fixed for good" || !strings.Contains(sent.HTML, `class="fx fx-shimmer"`) || sent.Source != `Fixed \shimmer{for good}` {
		t.Errorf("sent = %+v, want the effect rendered and its source kept", sent)
	}
	var live struct {
		Post postView `json:"post"`
	}
	if err := json.Unmarshal(wait("post"), &live); err != nil || live.Post.ID != sent.ID {
		t.Errorf("live post = %+v (%v), want %s", live, err, sent.ID)
	}
	edited := call[postView](c, "PUT", "/posts/"+sent.ID, newPost{Message: "Fixed, really"})
	if edited.Text != "Fixed, really" || edited.EditAt == 0 {
		t.Errorf("edited = %+v", edited)
	}
	wait("post_edited")
	history := call[[]revisionView](c, "GET", "/posts/"+sent.ID+"/history", nil)
	if len(history) != 2 || history[0].Text != "Fixed for good" || history[1].Text != "Fixed, really" {
		t.Errorf("history = %+v, want the first version and the current one", history)
	}
	call[any](c, "POST", "/posts/"+sent.ID+"/reactions", map[string]any{"emoji": "tada", "on": true})
	var reaction struct {
		Mine  bool   `json:"mine"`
		Glyph string `json:"glyph"`
	}
	if err := json.Unmarshal(wait("reaction"), &reaction); err != nil || !reaction.Mine || reaction.Glyph == "" {
		t.Errorf("reaction = %+v (%v)", reaction, err)
	}
	call[any](c, "DELETE", "/posts/"+sent.ID, nil)
	var gone postView
	if err := json.Unmarshal(wait("post_deleted"), &gone); err != nil || gone.Text != "" || gone.DeleteAt == 0 {
		t.Errorf("deleted = %+v (%v), want a tombstone without its text", gone, err)
	}
}

func TestNestedReplyKeepsItsParentThroughAnEdit(t *testing.T) {
	c := newClient(t)
	root := find(t, c.posts(c.channel("planner").ID), "New grid for the week view")
	thread := call[threadView](c, "GET", "/posts/"+root.ID+"/thread", nil)
	answered := find(t, thread.Posts, "Drop the third column")
	if r := find(t, thread.Posts, "Agreed."); r.ParentID != answered.ID {
		t.Errorf("parent = %q, want %q", r.ParentID, answered.ID)
	}
	reply := call[postView](c, "POST", "/channels/"+root.ChannelID+"/posts", newPost{Message: "Yes", RootID: root.ID, ParentID: answered.ID})
	reply = call[postView](c, "PUT", "/posts/"+reply.ID, newPost{Message: "Yes!"})
	if reply.ParentID != answered.ID || reply.Text != "Yes!" {
		t.Errorf("after the edit: parent %q, text %q", reply.ParentID, reply.Text)
	}
	flat := call[postView](c, "POST", "/channels/"+root.ChannelID+"/posts", newPost{Message: "Ok", RootID: root.ID, ParentID: root.ID})
	if flat.ParentID != "" {
		t.Error("a reply to the root must not name it as its parent")
	}
}

func TestReadStateFollowsOtherClients(t *testing.T) {
	c := newClient(t)
	c.waitConnected()
	ch := c.channel("Incidents")
	if ch.Unread != 1 {
		t.Fatalf("unread = %d, want 1", ch.Unread)
	}
	call[any](c, "POST", "/channels/"+ch.ID+"/view", nil)
	if n := c.channel("Incidents").Unread; n != 0 {
		t.Errorf("unread after viewing = %d", n)
	}
	wait := c.events()
	posts := c.posts(ch.ID)
	call[any](c, "POST", "/posts/"+posts[len(posts)-1].ID+"/unread", nil)
	wait("channel")
	if n := c.channel("Incidents").Unread; n < 1 {
		t.Errorf("unread after marking = %d, want at least 1", n)
	}
}

func TestFeedPutsMentionsFirstAndHidesMuted(t *testing.T) {
	c := newClient(t)
	feed := call[[]feedEntry](c, "GET", "/feed", nil)
	if len(feed) != 4 || !feed[0].Mention || !feed[1].Mention || feed[2].Mention {
		t.Fatalf("feed = %+v, want 4 channels, the two mentions first", feed)
	}
	call[any](c, "POST", "/channels/"+feed[0].ChannelID+"/mute", toggle{On: true})
	if n := len(call[[]feedEntry](c, "GET", "/feed", nil)); n != 3 {
		t.Errorf("feed has %d channels after muting one, want 3", n)
	}
	all := call[[]feedEntry](c, "GET", "/feed?muted=1", nil)
	if len(all) != 4 || !all[3].Muted {
		t.Errorf("with muted: %d channels, want 4 with the muted one last", len(all))
	}
	if n := call[map[string]int](c, "POST", "/channels/view-all", map[string]bool{"muted": true})["count"]; n != 4 {
		t.Errorf("marked %d channels read, want 4", n)
	}
}

// The dot beside a message needs the presence of its author, who may be nobody
// the user has a direct message with.
func TestPresenceOfAuthorsOnScreen(t *testing.T) {
	c := newClient(t)
	s := call[sessionView](c, "GET", "/session", nil)
	partners := map[string]bool{s.Me: true}
	for _, ch := range s.Channels {
		partners[ch.Partner] = true
	}
	wait := c.events()
	authors := map[string]bool{}
	for _, ch := range s.Channels {
		if ch.Type != "O" {
			continue
		}
		for _, p := range c.posts(ch.ID) {
			if p.Kind == "" && !p.Bot && !partners[p.UserID] {
				authors[p.UserID] = true
			}
		}
	}
	if len(authors) == 0 {
		t.Skip("every author is a partner")
	}
	got := map[string]string{}
	for id := range authors {
		for got[id] == "" {
			if err := json.Unmarshal(wait("statuses"), &got); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestPageCountsRepliesTheServerLeftOut(t *testing.T) {
	c := newClient(t)
	replies := map[string]int64{}
	posts := c.posts(c.channel("planner").ID)
	for _, p := range posts {
		if p.RootID != "" {
			replies[p.RootID]++
		}
	}
	if len(replies) == 0 {
		t.Fatal("no thread in the channel")
	}
	for _, p := range posts {
		if p.Replies != replies[p.ID] {
			t.Errorf("message %q says %d replies, want %d", p.ID, p.Replies, replies[p.ID])
		}
	}
}

func TestAnsweringMovesTheReadMarker(t *testing.T) {
	c := newClient(t)
	c.waitConnected()
	planner := c.channel("planner")
	wait := c.events()
	sent := call[postView](c, "POST", "/channels/"+planner.ID+"/posts", newPost{Message: "On it"})
	var st channelState
	for st.ID != planner.ID || st.LastPostAt < sent.CreateAt {
		if err := json.Unmarshal(wait("channel"), &st); err != nil {
			t.Fatal(err)
		}
	}
	if st.LastViewed < sent.CreateAt || st.Unread != 0 {
		t.Errorf("after my message: read up to %d with %d unread, want %d and none", st.LastViewed, st.Unread, sent.CreateAt)
	}
}

func TestReadElsewhereMovesTheReadMarker(t *testing.T) {
	c := newClient(t)
	h, id := c.srv.hub, c.channel("planner").ID
	ch, _ := h.channel(id)
	view := func(at int64) {
		ev := model.NewWebSocketEvent(model.WebsocketEventMultipleChannelsViewed, "", "", h.self().Id, nil, "")
		ev.Add("channel_times", map[string]any{id: float64(at)})
		h.onViewed(ev)
	}
	view(ch.LastPostAt - 1)
	if h.lastViewed(id) != ch.LastPostAt-1 || h.sidebar().Channels[id].Unread == 0 {
		t.Errorf("read up to %d of %d, with %d unread: the newest message should keep its badge", h.lastViewed(id), ch.LastPostAt, h.sidebar().Channels[id].Unread)
	}
	for range 2 { // also when nothing is unread any more
		ch.LastPostAt += 10
		view(ch.LastPostAt)
		if h.lastViewed(id) != ch.LastPostAt || h.sidebar().Channels[id].Unread != 0 {
			t.Errorf("read up to %d, want %d and nothing unread", h.lastViewed(id), ch.LastPostAt)
		}
	}
}

func TestReconnectReadsTheAccountAgain(t *testing.T) {
	c := newClient(t)
	c.waitConnected()
	wait := c.events()
	h := c.srv.hub
	h.mu.Lock()
	h.unread, h.channels = map[string]int{}, map[string]*model.Channel{}
	ws := h.ws
	h.mu.Unlock()
	ws.Close()
	wait("resync")
	if len(h.sidebar().Channels) == 0 {
		t.Error("no channels after the connection came back")
	}
}

func TestEventsStartWithTheAuthorsOnScreen(t *testing.T) {
	c := newClient(t)
	author := ""
	for _, p := range c.posts(c.channel("planner").ID) {
		if p.Kind == "" && !p.Bot {
			author = p.UserID
		}
	}
	var people []person
	if err := json.Unmarshal(c.events()("people"), &people); err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(people, func(p person) bool { return p.ID == author }) {
		t.Errorf("the stream starts with %d people, without the author %q shown before it opened", len(people), author)
	}
}

func TestSearchScopesToTeamAndChannel(t *testing.T) {
	c := newClient(t)
	planner, incidents := c.channel("planner"), c.channel("Incidents")
	c.posts(planner.ID)
	c.posts(incidents.ID)
	search := func(q string) searchView {
		return call[searchView](c, "GET", "/search?q="+url.QueryEscape(q), nil)
	}
	if hits := search("tide feed").Hits; len(hits) < 2 {
		t.Fatalf("found %d messages, want the ones in both channels", len(hits))
	}
	prefix := call[map[string]string](c, "GET", "/search-prefix?channel="+incidents.ID, nil)["prefix"]
	if prefix != "team:Harbor in:incidents " {
		t.Errorf("prefix = %q", prefix)
	}
	for _, h := range search(prefix + "tide feed").Hits {
		if h.Post.ChannelID != incidents.ID {
			t.Errorf("a hit from %s, outside the scope", h.Path)
		}
	}
	if hits := search("in:nowhere tide").Hits; len(hits) != 0 {
		t.Errorf("an unknown channel found %d messages, want none", len(hits))
	}
	if note := search("~tide").Note; note == "" {
		t.Error("a semantic search without embeddings must say that it fell back to keywords")
	}
}

func stream(t *testing.T, c *client, path string, in any) []map[string]any {
	t.Helper()
	code, b := c.request("POST", path, in)
	if code != http.StatusOK {
		t.Fatalf("%s: %d %s", path, code, b)
	}
	var out []map[string]any
	for line := range strings.Lines(string(b)) {
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatal(err)
		}
		if m["error"] != nil {
			t.Fatalf("%s: %v", path, m["error"])
		}
		out = append(out, m)
	}
	return out
}

func TestAskStreamsStepsAndFollowsUp(t *testing.T) {
	c := newClient(t)
	c.posts(c.channel("Incidents").ID)
	got := stream(t, c, "/ask", map[string]string{"question": "why did the feed stop?"})
	last := got[len(got)-1]
	if len(got) < 3 || got[1]["step"] == nil || !strings.Contains(last["answer"].(string), "<strong>08:12</strong>") {
		t.Fatalf("answer = %v", got)
	}
	again := stream(t, c, "/ask", map[string]any{"question": "who fixed the feed?", "follow": last["follow"]})
	if again[len(again)-1]["answer"] == nil {
		t.Errorf("follow-up = %v", again)
	}
}

func TestSummaryStreamsThinkingThenTheAnswer(t *testing.T) {
	c := newClient(t)
	got := stream(t, c, "/summary", map[string]any{"channel_id": c.channel("planner").ID, "minutes": 60 * 48})
	thinking := slices.ContainsFunc(got, func(m map[string]any) bool { return m["thinking"] != nil })
	last := got[len(got)-1]
	if !thinking || last["done"] != true || !strings.Contains(last["html"].(string), `class="mention me"`) {
		t.Errorf("summary ends with %v, thinking %v", last, thinking)
	}
	feed := stream(t, c, "/summary", map[string]any{})
	if feed[len(feed)-1]["done"] != true {
		t.Errorf("feed summary = %v", feed)
	}
}

func TestCommands(t *testing.T) {
	c := newClient(t)
	c.waitConnected()
	wait := c.events()
	id := c.channel("planner").ID
	run := func(text string) commandResult {
		return call[commandResult](c, "POST", "/channels/"+id+"/command", newPost{Message: text})
	}
	if got := run("/shrug no idea").Post; got == nil || !strings.HasPrefix(got.Text, "no idea ¯") {
		t.Errorf("/shrug posted %+v", got)
	}
	if got := run("/rainbow party").Post; got == nil || !strings.Contains(got.HTML, "fx-rainbow") {
		t.Errorf("/rainbow posted %+v", got)
	}
	run("/me waves")
	run(`/poll "Tea?" "Yes" "No"`)
	if got := run("/away").Text; !strings.Contains(got, "away") {
		t.Errorf("/away answered %q", got)
	}
	run("/standup")
	var d dialogView
	if err := json.Unmarshal(wait("dialog"), &d); err != nil || d.CallbackID != "standup" || len(d.Elements) != 3 {
		t.Errorf("dialog = %+v (%v)", d, err)
	}
	posts := c.posts(id)
	me := find(t, posts, "waves")
	if me.Kind != "me" {
		t.Errorf("/me is a %q message", me.Kind)
	}
	call[postView](c, "PUT", "/posts/"+me.ID, newPost{Message: "jumps"})
	if got := call[postView](c, "GET", "/posts/"+me.ID, nil); got.Text != "jumps" || got.Kind != "me" {
		t.Errorf("the edited /me says %q (%s)", got.Text, got.Kind)
	}
	if raw, err := c.srv.client.Post(t.Context(), me.ID); err != nil || raw.Message != "*jumps*" {
		t.Errorf("other clients read %q (%v), want it in asterisks", raw.Message, err)
	}
	poll := posts[slices.IndexFunc(posts, func(p postView) bool { return len(p.Attachments) > 0 && p.Attachments[0].Title == "Tea?" })]
	call[any](c, "POST", "/posts/"+poll.ID+"/action", map[string]string{"action_id": "vote0"})
	if name := call[postView](c, "GET", "/posts/"+poll.ID, nil).Attachments[0].Actions[0].Name; name != "Yes (1)" {
		t.Errorf("after voting the button says %q", name)
	}
	if code, _ := c.request("POST", "/channels/"+id+"/command", newPost{Message: "/nonsense"}); code != http.StatusNotFound {
		t.Errorf("an unknown command answered %d, want 404", code)
	}
}

func TestFilesAreServedSafely(t *testing.T) {
	c := newClient(t)
	id := c.channel("planner").ID
	upload := func(name, content string) fileView {
		resp, err := http.Post(c.base+"/api/channels/"+id+"/files?name="+url.QueryEscape(name), "application/octet-stream", strings.NewReader(content))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var f fileView
		if err := json.NewDecoder(resp.Body).Decode(&f); err != nil {
			t.Fatal(err)
		}
		return f
	}
	for name, want := range map[string]string{"page.html": "text/plain; charset=utf-8", "logo.svg": "image/svg+xml", "photo.jxl": "image/jxl", "tool.exe": "application/octet-stream"} {
		f := upload(name, "<script>alert(1)</script>")
		resp, err := http.Get(c.base + "/api/files/" + f.ID)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if got := resp.Header.Get("Content-Type"); got != want {
			t.Errorf("%s is served as %q, want %q", name, got, want)
		}
		if !strings.Contains(resp.Header.Get("Content-Security-Policy"), "sandbox") {
			t.Errorf("%s has no sandbox", name)
		}
	}
	// A drawing that would freeze the page isn't shown; it can be read and saved.
	heavy := upload("heavy.svg", "<svg>"+strings.Repeat("<rect/>", maxSVGCost+1)+"</svg>")
	for query, want := range map[string]int{"?image=1": http.StatusUnprocessableEntity, "?source=1": http.StatusOK, "?download=1": http.StatusOK} {
		if code, _ := c.request("GET", "/files/"+heavy.ID+query, nil); code != want {
			t.Errorf("a heavy drawing%s answered %d, want %d", query, code, want)
		}
	}
	posts := c.posts(id)
	files := find(t, posts, "The model of the new crane").Files
	i := slices.IndexFunc(files, func(f fileView) bool { return f.Kind == "model" })
	if code, b := c.request("GET", "/files/"+files[i].ID+"/model?color=ff8800", nil); code != http.StatusOK || http.DetectContentType(b) != "image/png" {
		t.Errorf("the 3D model answered %d", code)
	}
}

func TestReferencePanel(t *testing.T) {
	c := newClient(t)
	post := find(t, c.posts(c.channel("planner").ID), "Planned for this sprint")
	var labels []string
	for _, r := range post.Refs {
		labels = append(labels, r.Label)
	}
	if want := []string{"HARB-128", "HARB-131", "harbor/planner!42"}; !slices.Equal(labels, want) {
		t.Fatalf("refs = %v, want %v", labels, want)
	}
	call[any](c, "PUT", "/jira/HARB-128", map[string]string{"transition": "4"})
	call[any](c, "PUT", "/jira/HARB-128", map[string]string{"points": "8"})
	call[any](c, "POST", "/jira/HARB-128/comments", map[string]any{"text": "Done."})
	is := call[issueView](c, "GET", "/jira/HARB-128", nil)
	if is.Status != "Done" || is.Points != "8" || len(is.Comments) != 2 {
		t.Errorf("issue = %+v", is)
	}
	// The page draws the documents itself, so it gets them as Jira has them.
	if !strings.Contains(string(is.Description), `"type":"doc"`) || !strings.Contains(string(is.Comments[1].Doc), `"text":"Done."`) || is.Site == "" {
		t.Errorf("site %q, description %s, comment %s", is.Site, is.Description, is.Comments[1].Doc)
	}
	mr := "/forge/0/42"
	diff := call[diffResponse](c, "GET", mr+"/diff?repo=harbor/planner", nil)
	if len(diff.Files) != 3 || diff.Files[0].Added != 9 || len(diff.Threads) != 2 {
		t.Errorf("diff has %d files, first adds %d, %d threads", len(diff.Files), diff.Files[0].Added, len(diff.Threads))
	}
	call[any](c, "POST", mr+"/notes?repo=harbor/planner", map[string]any{"body": "Nice", "path": "docs/feed.md", "new_line": 3, "refs": diff.Refs})
	call[any](c, "POST", mr+"/threads/t1/resolve?repo=harbor/planner", toggle{On: true})
	threads := call[[]reviewThread](c, "GET", mr+"/threads?repo=harbor/planner", nil)
	if len(threads) != 3 || !threads[0].Resolved {
		t.Errorf("threads = %+v", threads)
	}
	call[any](c, "POST", mr+"/approve?repo=harbor/planner", nil)
	call[any](c, "POST", mr+"/merge?repo=harbor/planner", map[string]string{})
	if ch := call[changeView](c, "GET", mr+"?repo=harbor/planner", nil); ch.State != forge.StateMerged || !ch.Approvals.Approved {
		t.Errorf("merge request = %+v", ch)
	}
}

func TestChannelManagement(t *testing.T) {
	c := newClient(t)
	tabs := call[sessionView](c, "GET", "/session", nil).Tabs
	if tabs[0].Kind != "dm" {
		t.Errorf("the first tab is %q, want the direct messages", tabs[0].Name)
	}
	team := tabs[1].ID
	made := call[map[string]string](c, "POST", "/channels", map[string]any{"team_id": team, "display_name": "Night shift", "private": true})["id"]
	call[any](c, "PATCH", "/channels/"+made, map[string]any{"header": "Coffee is **ready**", "private": false})
	if ch := c.channel("Night shift"); ch.Type != "O" || ch.Header != "Coffee is <strong>ready</strong>" {
		t.Errorf("channel = %+v", ch)
	}
	call[any](c, "POST", "/channels/"+made+"/members", map[string]any{"users": []string{"@lars"}})
	if n := len(call[infoView](c, "GET", "/channels/"+made+"/info", nil).Members); n != 2 {
		t.Errorf("the channel has %d members, want 2", n)
	}
	open := call[[]joinableChannel](c, "GET", "/teams/"+team+"/joinable", nil)
	if len(open) != 2 {
		t.Fatalf("joinable = %+v, want 2", open)
	}
	call[any](c, "POST", "/channels/"+open[0].ID+"/join", nil)
	c.channel(open[0].Label)
	call[any](c, "POST", "/channels/"+open[0].ID+"/leave", nil)
	if n := len(call[[]joinableChannel](c, "GET", "/teams/"+team+"/joinable", nil)); n != 2 {
		t.Errorf("after leaving, %d joinable channels, want 2", n)
	}
	call[any](c, "DELETE", "/channels/"+made, nil)
	dm := call[map[string]string](c, "POST", "/dm", map[string]string{"users": "@aiko"})["id"]
	if ch := c.channel("aiko"); ch.ID != dm || ch.Type != "D" {
		t.Errorf("direct message = %+v", ch)
	}
}

func TestDraftsStatusTemplatesAndPrefs(t *testing.T) {
	c := newClient(t)
	id := c.channel("Incidents").ID
	call[any](c, "PUT", "/drafts", draftView{ChannelID: id, Message: "half a thought"})
	if n := len(call[sessionView](c, "GET", "/session", nil).Drafts); n != 2 {
		t.Errorf("%d drafts, want 2", n)
	}
	call[any](c, "PUT", "/drafts", draftView{ChannelID: id})
	if n := len(call[sessionView](c, "GET", "/session", nil).Drafts); n != 1 {
		t.Errorf("%d drafts after clearing, want 1", n)
	}
	call[any](c, "PUT", "/custom-status", map[string]any{"emoji": ":coffee:", "text": "Break", "minutes": 30})
	call[any](c, "PUT", "/status", map[string]string{"status": "dnd"})
	s := call[sessionView](c, "GET", "/session", nil)
	if me := s.People[s.Me]; me.Status != "dnd" || me.Custom == nil || me.Custom.Text != "Break" || me.Custom.Glyph == "" {
		t.Errorf("me = %+v", me)
	}
	call[any](c, "PUT", "/templates", map[string]string{"name": "standup", "body": "Yesterday:"})
	if got := call[map[string]string](c, "GET", "/templates", nil)["standup"]; got != "Yesterday:" {
		t.Errorf("template = %q", got)
	}
	call[any](c, "PUT", "/prefs", map[string]string{"theme.id": "nord", "theme.accent": "teal"})
	call[any](c, "PUT", "/prefs", map[string]string{"theme.accent": ""})
	if got := call[sessionView](c, "GET", "/session", nil).Prefs; len(got) != 1 || got["theme.id"] != "nord" {
		t.Errorf("prefs = %v, want only the theme", got)
	}
}

func TestSQLOnlyReads(t *testing.T) {
	c := newClient(t)
	c.posts(c.channel("Incidents").ID)
	res := call[map[string]any](c, "POST", "/sql", map[string]string{"query": "SELECT count(*) AS n FROM posts"})
	if n := res["rows"].([]any)[0].([]any)[0].(float64); n == 0 {
		t.Error("no messages in the cache")
	}
	if code, _ := c.request("POST", "/sql", map[string]string{"query": "DELETE FROM posts"}); code != http.StatusBadRequest {
		t.Errorf("a DELETE answered %d, want 400", code)
	}
	c.request("POST", "/sql", map[string]string{"query": "PRAGMA query_only=0; DELETE FROM posts"})
	again := call[map[string]any](c, "POST", "/sql", map[string]string{"query": "SELECT count(*) AS n FROM posts"})
	if !reflect.DeepEqual(again["rows"], res["rows"]) {
		t.Errorf("a second statement changed the cache: %v, was %v", again["rows"], res["rows"])
	}
}

// A link to a channel or thread opens the page, whatever the id looks like.
func TestPageAddresses(t *testing.T) {
	c := newClient(t)
	for path, want := range map[string]int{
		"/": http.StatusOK, "/feed": http.StatusOK, "/c/localdm:j.vale": http.StatusOK, "/c/abc/t/def?p=1": http.StatusOK,
		"/js/app.js": http.StatusOK, "/js/missing.js": http.StatusNotFound,
		"/adf/js/rte.js": http.StatusOK, "/adf/css/content.css": http.StatusOK, "/adf/js/missing.js": http.StatusNotFound,
	} {
		resp, err := http.Get(c.base + path)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != want {
			t.Errorf("%s: %d, want %d", path, resp.StatusCode, want)
		}
	}
}

// The page names its files with their version, so the browser can keep them, and
// lists every module it will import.
func TestPageFilesAreKept(t *testing.T) {
	c := newClient(t)
	get := func(path string) (string, string) {
		t.Helper()
		resp, err := http.Get(c.base + path)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		b, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("%s: %d %v", path, resp.StatusCode, err)
		}
		return string(b), resp.Header.Get("Cache-Control")
	}
	page, caching := get("/feed")
	if caching != "no-cache" {
		t.Errorf("the page itself is kept: %q", caching)
	}
	modules := regexp.MustCompile(`rel="modulepreload" href="([^"]+)"`).FindAllStringSubmatch(page, -1)
	if len(modules) < 50 {
		t.Errorf("only %d modules are listed", len(modules))
	}
	for _, m := range modules {
		if _, caching := get(m[1]); !strings.Contains(caching, "immutable") {
			t.Errorf("%s: %q", m[1], caching)
		}
	}
	if m := regexp.MustCompile(`(?:href|src)="/(?:adf/)?(?:css|js)/[^"]*"`).FindString(page); m != "" {
		t.Errorf("without a version: %s", m)
	}
	if _, caching := get("/v/before/js/app.js"); caching != "no-cache" {
		t.Errorf("the file for a page from before an update: %q", caching)
	}
}

// The sheets of the Jira renderer style .md and .pill too: only in its own box.
func TestJiraStylesStayInTheirBox(t *testing.T) {
	c := newClient(t)
	for _, name := range []string{"content.css", "editor.css"} {
		resp, err := http.Get(c.base + "/adf/css/" + name)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if !strings.HasPrefix(string(b), ".adf-doc {") || !strings.HasSuffix(string(b), "}\n") {
			t.Errorf("%s is not nested: %.60s", name, b)
		}
	}
}

func TestJiraFiles(t *testing.T) {
	c := newClient(t)
	refs := media.Refs(call[issueView](c, "GET", "/jira/HARB-131", nil).Description)
	if len(refs) != 2 {
		t.Fatalf("files = %+v", refs)
	}
	get := func(key, id string) *http.Response {
		req, _ := http.NewRequestWithContext(t.Context(), "GET", c.base+jiraMediaPath+key+"/"+id, nil)
		req.Header.Set("Sec-Fetch-Dest", "image") // as an <img> asks for it
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp
	}
	picture, table := get("HARB-131", refs[0].ID), get("HARB-131", refs[1].ID)
	if picture.StatusCode != http.StatusOK || picture.Header.Get("Content-Type") != "image/png" || picture.Header.Get("Cache-Control") != pictureCache {
		t.Errorf("the picture answered %d, %v", picture.StatusCode, picture.Header)
	}
	if d := table.Header.Get("Content-Disposition"); table.StatusCode != http.StatusOK || !strings.Contains(d, "cranes.csv") {
		t.Errorf("the table answered %d as %q", table.StatusCode, d)
	}
	// An issue shows its own files only, and an error is not kept.
	if other := get("HARB-128", refs[0].ID); other.StatusCode != http.StatusNotFound || other.Header.Get("Cache-Control") != "" {
		t.Errorf("a file of another issue answered %d, %v", other.StatusCode, other.Header)
	}
}

func TestFilled(t *testing.T) {
	for doc, want := range map[string]string{`null`: "", ``: "", `{"type":"doc","content":[]}`: "", `{"type":"doc","content":[{}]}`: `{"type":"doc","content":[{}]}`} {
		if got := filled(json.RawMessage(doc)); string(got) != want {
			t.Errorf("filled(%s) = %s", doc, got)
		}
	}
}

// Offsets count as the browser does: 🚀 is two.
func TestHighlightSpans(t *testing.T) {
	c := newClient(t)
	got := call[[]span](c, "POST", "/highlight", map[string]string{"lang": "go", "code": `x := "🚀" // y`})
	want := []span{{0.0, 1.0, "hl-nx"}, {2.0, 4.0, "hl-o"}, {5.0, 9.0, "hl-s"}, {10.0, 14.0, "hl-c1"}}
	got = slices.DeleteFunc(got, func(s span) bool { return s[2] == "hl-w" })
	if !reflect.DeepEqual(got, want) {
		t.Errorf("spans = %v, want %v", got, want)
	}
	if got := call[[]span](c, "POST", "/highlight", map[string]string{"lang": "go", "code": "a\r\n// b"}); !slices.Contains(got, span{3.0, 7.0, "hl-c1"}) {
		t.Errorf("a line break of two characters: %v", got)
	}
	if got := call[[]span](c, "POST", "/highlight", map[string]string{"lang": "go", "code": strings.Repeat("a ", maxHighlight)}); len(got) != 0 {
		t.Errorf("over the limit: %d spans", len(got))
	}
	start := time.Now()
	call[[]span](c, "POST", "/highlight", map[string]string{"lang": "markdown", "code": strings.Repeat("[a", 20000)})
	if d := time.Since(start); d > 5*highlightTime {
		t.Errorf("took %v", d)
	}
	if got := call[[]span](c, "POST", "/highlight", map[string]string{"lang": "no such", "code": "x"}); len(got) != 0 {
		t.Errorf("unknown language: %v", got)
	}
}

func TestGuards(t *testing.T) {
	c := newClient(t)
	c.srv.opt.Token, c.srv.opt.AllowedHosts = "secret", []string{"chat.example"}
	try := func(edit func(*http.Request)) int {
		req, err := http.NewRequest("GET", c.base+"/api/session", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.AddCookie(&http.Cookie{Name: demoCookie, Value: "secret"})
		edit(req)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		return resp.StatusCode
	}
	for name, tc := range map[string]struct {
		edit func(*http.Request)
		want int
	}{
		"own page":      {func(*http.Request) {}, http.StatusOK},
		"no cookie":     {func(r *http.Request) { r.Header.Del("Cookie") }, http.StatusUnauthorized},
		"other origin":  {func(r *http.Request) { r.Header.Set("Origin", "https://evil.example") }, http.StatusForbidden},
		"cross site":    {func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") }, http.StatusForbidden},
		"rebound host":  {func(r *http.Request) { r.Host = "evil.example" }, http.StatusForbidden},
		"wrong cookie":  {func(r *http.Request) { r.Header.Set("Cookie", demoCookie+"=guess") }, http.StatusUnauthorized},
		"named host":    {func(r *http.Request) { r.Host = "chat.example:8485" }, http.StatusOK},
		"as a picture":  {func(r *http.Request) { r.Header.Set("Sec-Fetch-Dest", "image") }, http.StatusForbidden},
		"loopback name": {func(r *http.Request) { r.Host = "localhost:8485" }, http.StatusOK},
	} {
		if got := try(tc.edit); got != tc.want {
			t.Errorf("%s: %d, want %d", name, got, tc.want)
		}
	}
}

func TestPicturesLoadAsPictures(t *testing.T) {
	c := newClient(t)
	req, err := http.NewRequest("GET", c.base+"/api/avatar/"+c.srv.hub.self().Id, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Sec-Fetch-Dest", "image")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("avatar: %d, want it to load", resp.StatusCode)
	}
}

func TestListenRefusesOtherMachines(t *testing.T) {
	for name, l := range map[string]Listen{
		"without --remote":      {Addr: "0.0.0.0:0"},
		"without a certificate": {Addr: "0.0.0.0:0", Remote: true},
		"every address":         {Addr: ":0"},
	} {
		if err := Serve(t.Context(), l, http.NotFoundHandler(), func(net.Addr) { t.Errorf("%s: it listens", name) }); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestDemoKeepsTheRealSignIn(t *testing.T) {
	names := map[string]bool{}
	for _, isDemo := range []bool{true, false} {
		c := newClient(t)
		c.srv.opt.Token, c.srv.opt.Demo = "secret", isDemo
		rec := httptest.NewRecorder()
		c.srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, c.base+"/?token=secret", nil))
		for _, cookie := range rec.Result().Cookies() {
			names[cookie.Name] = true
		}
	}
	if len(names) != 2 {
		t.Errorf("the demo and the real page sign in with cookies %v, want one each", names)
	}
}

func TestLaunchCodeSignsInOnce(t *testing.T) {
	c := newClient(t)
	c.srv.opt.Token = "secret"
	old, code := c.srv.LaunchCode(), c.srv.LaunchCode()
	browser := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	for i, step := range []struct {
		code string
		want int
	}{{old, http.StatusUnauthorized}, {"", http.StatusUnauthorized}, {code, http.StatusSeeOther}, {code, http.StatusUnauthorized}} {
		resp, err := browser.Get(c.base + "/feed?launch=" + step.code)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != step.want {
			t.Errorf("visit %d: %d, want %d", i+1, resp.StatusCode, step.want)
		}
		if loc := resp.Header.Get("Location"); step.want == http.StatusSeeOther && (loc != "/feed" || len(resp.Cookies()) != 1) {
			t.Errorf("signing in led to %q with cookies %v", loc, resp.Cookies())
		}
	}
}

func TestJiraFileRefused(t *testing.T) {
	const id = "aaaaaaaa-0000-4000-8000-000000000001"
	for name, tc := range map[string]struct {
		status, size, want int
	}{
		"too large": {http.StatusOK, maxJiraFile + 1, http.StatusRequestEntityTooLarge},
		"no access": {http.StatusForbidden, 0, http.StatusBadGateway},
	} {
		t.Run(name, func(t *testing.T) {
			mux := http.NewServeMux()
			mux.HandleFunc("GET /rest/api/3/issue/ABC-1", func(w http.ResponseWriter, _ *http.Request) {
				_, _ = io.WriteString(w, `{"key":"ABC-1","fields":{"attachment":[{"id":"1","filename":"a.png"}],"description":{"type":"doc","content":[{"type":"media","attrs":{"id":"`+id+`"}}]}}}`)
			})
			mux.HandleFunc("GET /rest/api/3/attachment/content/1", func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, "/file/"+id+"/binary", http.StatusSeeOther)
			})
			mux.HandleFunc("GET /file/", func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write(make([]byte, tc.size))
			})
			site := httptest.NewServer(mux)
			defer site.Close()
			s := &Server{log: slog.New(slog.DiscardHandler)}
			s.live.Store(&setup{cfg: &config.Config{}, Services: Services{Jira: jira.New(jira.Config{BaseURL: site.URL, Email: "a@b.test", APIToken: "t"})}})
			r := httptest.NewRequest("GET", jiraMediaPath+"ABC-1/"+id, nil)
			r.SetPathValue("key", "ABC-1")
			r.SetPathValue("media", id)
			w := httptest.NewRecorder()
			s.serveJiraMedia(w, r)
			if w.Code != tc.want || w.Header().Get("Cache-Control") != "" {
				t.Errorf("answered %d, %v", w.Code, w.Header())
			}
		})
	}
}

func TestFeedKnowsWhereUnreadStartsAndWhatWasAnswered(t *testing.T) {
	c := newClient(t)
	id := c.channel("Incidents").ID
	call[any](c, "POST", "/channels/"+id+"/view", nil)
	posts := c.posts(id)
	root := call[postView](c, "POST", "/channels/"+id+"/posts", map[string]string{"message": "one"})
	reply := call[postView](c, "POST", "/channels/"+id+"/posts", map[string]string{"message": "two", "root_id": root.ID})
	if reply.RootID != root.ID {
		t.Fatalf("reply = %+v", reply)
	}
	wait := c.events()
	from := posts[len(posts)-1]
	call[any](c, "POST", "/posts/"+from.ID+"/unread", nil)
	wait("channel")

	feed := call[[]feedEntry](c, "GET", "/feed?channel="+id, nil)
	if len(feed) != 1 || feed[0].ChannelID != id {
		t.Fatalf("feed of one channel = %+v", feed)
	}
	if feed[0].First != from.ID {
		t.Errorf("first unread = %q, want %q", feed[0].First, from.ID)
	}
	if n := len(call[[]feedEntry](c, "GET", "/feed", nil)); n < 2 {
		t.Errorf("the whole feed has %d channels", n)
	}
}

func TestLastFromOthers(t *testing.T) {
	var posts []*model.Post
	for i, user := range strings.Split("a me b me c me", " ") {
		posts = append(posts, &model.Post{Id: strconv.Itoa(i), UserId: user})
	}
	for limit, want := range map[int]int{0: 0, 1: 2, 2: 4, 3: 6, 9: 6} {
		if got := lastFromOthers(posts, "me", limit); len(got) != want {
			t.Errorf("limit %d: %d messages, want %d", limit, len(got), want)
		}
	}
	mine := []*model.Post{{Id: "1", UserId: "me"}, {Id: "2", UserId: "me"}}
	if got := lastFromOthers(mine, "me", 1); len(got) != 1 || got[0].Id != "2" {
		t.Errorf("only my own: %v, want the last", got)
	}
	mine[0].AddProp("from_webhook", "true")
	if got := lastFromOthers(mine, "me", 1); len(got) != 2 {
		t.Errorf("a webhook of mine: %d messages, want it and what follows", len(got))
	}
}

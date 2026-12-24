package web

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/mattermost/mattermost/server/public/model"

	"matterbox/internal/demo"
)

// between is a Mattermost that a test can hold up or make refuse: step is asked
// for every request and answers true when it has dealt with it.
type between struct {
	t    *testing.T
	real string
	step atomic.Pointer[func(w http.ResponseWriter, r *http.Request) bool]
}

func (b *between) via(server string) string {
	b.real = server
	u, err := url.Parse(server)
	if err != nil {
		b.t.Fatal(err)
	}
	proxy := httputil.NewSingleHostReverseProxy(u)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if step := b.step.Load(); step == nil || !(*step)(w, r) {
			proxy.ServeHTTP(w, r)
		}
	}))
	b.t.Cleanup(ts.Close)
	return ts.URL
}

func (b *between) on(step func(w http.ResponseWriter, r *http.Request) bool) { b.step.Store(&step) }

// direct is a request the web server does not know about.
func (b *between) direct(method, path, body string) []byte {
	b.t.Helper()
	req, err := http.NewRequestWithContext(b.t.Context(), method, b.real+"/api/v4"+path, strings.NewReader(body))
	if err != nil {
		b.t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+demo.Token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		b.t.Fatal(err)
	}
	defer resp.Body.Close()
	out, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode > 299 {
		b.t.Fatalf("%s %s: %d %v %s", method, path, resp.StatusCode, err, out)
	}
	return out
}

func eventually(t *testing.T, what string, is func() bool) {
	t.Helper()
	for range 500 {
		if is() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("it stays untrue that " + what)
}

// Every open tab has a stream, and a browser has six connections to a host: only
// a WebSocket leaves them for the rest.
func TestEventsOverAWebSocket(t *testing.T) {
	c := newClient(t)
	c.waitConnected()
	address := strings.Replace(c.base, "http", "ws", 1) + "/api/events"
	conn, _, err := websocket.DefaultDialer.DialContext(t.Context(), address, http.Header{"Origin": {c.base}})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	next := func(kind string) {
		t.Helper()
		_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		for {
			var ev struct {
				Type string `json:"type"`
			}
			if err := conn.ReadJSON(&ev); err != nil {
				t.Fatalf("no %q event: %v", kind, err)
			}
			if ev.Type == kind {
				return
			}
		}
	}
	next("hello")
	call[postView](c, "POST", "/channels/"+c.channel("Builds").ID+"/posts", map[string]string{"message": "over the socket"})
	next("post")

	if _, resp, err := websocket.DefaultDialer.DialContext(t.Context(), address, http.Header{"Origin": {"https://elsewhere.example"}}); err == nil || resp.StatusCode != http.StatusForbidden {
		t.Errorf("another site may listen: %v", err)
	}
}

func TestSearchOperators(t *testing.T) {
	c := newClient(t)
	builds := c.channel("Builds").ID
	for _, text := range []string{"zebra crossing is painted", "crossing the zebra"} {
		call[postView](c, "POST", "/channels/"+builds+"/posts", map[string]string{"message": text})
	}
	c.posts(builds)
	me := call[sessionView](c, "GET", "/session", nil)
	name := me.People[me.Me].Username
	today := time.Now().Format(time.DateOnly)
	for q, want := range map[string]int{
		"zebra": 2, `"zebra crossing"`: 1, "zebra -painted": 1, "zebra from:" + name: 2, "zebra from:me -painted": 1, "zebra from:mira": 0,
		"zebra on:" + today: 2, "zebra before:" + today: 0, "zebra after:yesterday": 2, "zebra after:2020-01-01 before:2099-01-01 in:builds": 2,
		"zebra & 🎉": 2, "& !": 0, "-painted": 0, `"zebra from:mira"`: 0, `zebra -"crossing is"`: 1,
	} {
		if got := call[searchView](c, "GET", "/search?q="+url.QueryEscape(q), nil); len(got.Hits) != want {
			t.Errorf("%s: %d hits, want %d (%s)", q, len(got.Hits), want, got.Note)
		}
	}
	// Without words it is everything of that person, the latest first.
	mine := call[searchView](c, "GET", "/search?q="+url.QueryEscape("from:me in:builds"), nil)
	if len(mine.Hits) < 2 || mine.Hits[0].Post.Text != "crossing the zebra" {
		t.Errorf("from: alone: %+v", mine.Hits)
	}
	for _, h := range call[searchView](c, "GET", "/search?q="+url.QueryEscape("from:me -painted in:builds"), nil).Hits {
		if strings.Contains(h.Post.Text, "painted") {
			t.Errorf("-painted finds %q", h.Post.Text)
		}
	}
	for q, want := range map[string]string{"zebra from:nobody-here": "nobody-here", "zebra on:someday": "someday"} {
		if got := call[searchView](c, "GET", "/search?q="+url.QueryEscape(q), nil); !strings.Contains(got.Note, want) {
			t.Errorf("%s: note %q", q, got.Note)
		}
	}
}

// What the cache has comes at once, also when Mattermost says nothing.
func TestCacheDoesNotWait(t *testing.T) {
	b := &between{t: t}
	c := newClientVia(t, b.via)
	builds := c.channel("Builds").ID
	posts := c.posts(builds)
	c.srv.hub.mu.Lock()
	clear(c.srv.hub.people)
	c.srv.hub.mu.Unlock()
	release := make(chan struct{})
	b.on(func(_ http.ResponseWriter, r *http.Request) bool {
		select {
		case <-release:
		case <-r.Context().Done():
		}
		return false
	})
	defer close(release)
	start := time.Now()
	page := call[pageView](c, "GET", "/channels/"+builds+"/posts?cached=1", nil)
	if len(page.Posts) == 0 {
		t.Error("nothing in the cache")
	}
	word, _, _ := strings.Cut(posts[0].Text, " ")
	call[searchView](c, "GET", "/search?q="+url.QueryEscape(word), nil)
	if took := time.Since(start); took > time.Second {
		t.Errorf("the cache waited %s", took)
	}
	s := call[sessionView](c, "GET", "/session", nil)
	if took := time.Since(start); took > draftsWait+time.Second {
		t.Errorf("the session waited %s", took)
	}
	if s.Drafts != nil {
		t.Errorf("drafts that are not known: %v", s.Drafts)
	}
}

// A list of drafts that comes late says nothing about what was typed meanwhile.
func TestLateDrafts(t *testing.T) {
	b := &between{t: t}
	c := newClientVia(t, b.via)
	builds, team := c.channel("Builds").ID, c.srv.hub.teams[0].Id
	b.direct("POST", "/drafts", `{"channel_id":"`+builds+`","message":"old text"}`)
	release := make(chan struct{})
	b.on(func(w http.ResponseWriter, r *http.Request) bool {
		if !strings.HasSuffix(r.URL.Path, "/teams/"+team+"/drafts") {
			return false
		}
		old := b.direct("GET", "/users/me/teams/"+team+"/drafts", "")
		<-release
		_, _ = w.Write(old)
		return true
	})
	wait := c.events()
	if s := call[sessionView](c, "GET", "/session", nil); s.Drafts != nil {
		t.Errorf("drafts that are not known: %v", s.Drafts)
	}
	off := c.channel("Off-topic").ID
	c.request("PUT", "/drafts", map[string]string{"channel_id": builds, "message": "new text"})
	c.request("PUT", "/drafts", map[string]string{"channel_id": off, "message": "typed meanwhile"})
	close(release)
	var list []draftView
	if err := json.Unmarshal(wait("drafts"), &list); err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, d := range list {
		got[d.ChannelID] = d.Message
	}
	if got[builds] != "new text" || got[off] != "typed meanwhile" {
		t.Errorf("%v", got)
	}
}

func TestDraftsOfTheOtherTeams(t *testing.T) {
	b := &between{t: t}
	c := newClientVia(t, b.via)
	b.on(func(w http.ResponseWriter, r *http.Request) bool {
		if !strings.HasSuffix(r.URL.Path, "/teams/"+c.srv.hub.teams[1].Id+"/drafts") {
			return false
		}
		http.Error(w, `{"message":"no"}`, http.StatusForbidden)
		return true
	})
	wait := c.events()
	if s := call[sessionView](c, "GET", "/session", nil); s.Drafts != nil {
		t.Errorf("part of the drafts passes for all: %v", s.Drafts)
	}
	var list []draftView
	if err := json.Unmarshal(wait("drafts"), &list); err != nil || len(list) == 0 {
		t.Errorf("%v %v", err, list)
	}
}

// Who asked first may leave: the others still get the picture.
func TestSharedDownloadGoesOn(t *testing.T) {
	b := &between{t: t}
	c := newClientVia(t, b.via)
	asked, release := make(chan struct{}, 9), make(chan struct{})
	b.on(func(_ http.ResponseWriter, r *http.Request) bool {
		if strings.HasSuffix(r.URL.Path, "/image") {
			asked <- struct{}{}
			<-release
		}
		return false
	})
	path := "/avatar/" + c.srv.hub.self().Id
	ctx, leave := context.WithCancel(t.Context())
	req, err := http.NewRequestWithContext(ctx, "GET", c.base+"/api"+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	gone := make(chan struct{})
	go func() {
		defer close(gone)
		if resp, err := http.DefaultClient.Do(req); err == nil {
			resp.Body.Close()
		}
	}()
	<-asked
	code := make(chan int)
	go func() { n, _ := c.request("GET", path, nil); code <- n }()
	time.Sleep(50 * time.Millisecond)
	leave()
	<-gone
	time.Sleep(50 * time.Millisecond)
	close(release)
	if n := <-code; n != http.StatusOK {
		t.Errorf("the second got %d", n)
	}
}

var anyTag = regexp.MustCompile(`<[^>]*>`)

func TestSlowCodeIsNotColoured(t *testing.T) {
	prose := strings.Repeat("The quick brown fox jumps over the lazy dog and runs on ", 300)
	for lang, code := range map[string]string{"java": prose, "markdown": strings.Repeat("[a", 8000), "go": "func main() {\r\n\tprintln(1)\r\n}"} {
		start := time.Now()
		out := highlight(code, lang)
		if took := time.Since(start); took > time.Second {
			t.Errorf("%s took %s", lang, took)
		}
		if plain := anyTag.ReplaceAllString(out, ""); strings.TrimRight(plain, "\n") != strings.TrimRight(strings.ReplaceAll(code, "\r\n", "\n"), "\n") {
			t.Errorf("%s: the text changed: %.80q", lang, plain)
		}
	}
	if !strings.Contains(highlight("func main() {}", "go"), "<span") {
		t.Error("ordinary code has no colours")
	}
}

// Nobody says afterwards which messages were deleted while there was no
// connection. What is written to the cache before the channel is opened again
// must not hide them.
func TestDeletedWhileAway(t *testing.T) {
	for name, first := range map[string]func(c *client, b *between, channel string, kept postView){
		"channel": func(*client, *between, string, postView) {},
		"thread": func(c *client, b *between, channel string, kept postView) {
			b.direct("POST", "/posts", `{"channel_id":"`+channel+`","root_id":"`+kept.ID+`","message":"newer"}`)
			call[threadView](c, "GET", "/posts/"+kept.ID+"/thread", nil)
		},
		"refused": func(c *client, b *between, channel string, _ postView) {
			b.direct("POST", "/posts", `{"channel_id":"`+channel+`","message":"newer"}`)
			asked := make(chan struct{}, 1)
			b.on(func(w http.ResponseWriter, r *http.Request) bool {
				if r.URL.Query().Get("since") == "" {
					return false
				}
				w.WriteHeader(http.StatusForbidden)
				asked <- struct{}{}
				return true
			})
			c.posts(channel)
			<-asked
			eventually(c.t, "the sweep may be done again", func() bool {
				c.srv.hub.mu.RLock()
				defer c.srv.hub.mu.RUnlock()
				return !c.srv.hub.swept[channel]
			})
			b.on(func(http.ResponseWriter, *http.Request) bool { return false })
		},
	} {
		t.Run(name, func(t *testing.T) {
			b := &between{t: t}
			var isDown atomic.Bool
			isDown.Store(true)
			b.on(func(w http.ResponseWriter, r *http.Request) bool {
				if !isDown.Load() || !strings.HasSuffix(r.URL.Path, "/websocket") {
					return false
				}
				w.WriteHeader(http.StatusServiceUnavailable)
				return true
			})
			c := newClientVia(t, b.via)
			id := c.channel("Off-topic").ID
			gone := call[postView](c, "POST", "/channels/"+id+"/posts", map[string]string{"message": "to be deleted"})
			kept := call[postView](c, "POST", "/channels/"+id+"/posts", map[string]string{"message": "stays"})
			c.posts(id)
			eventually(t, "the first sweep is over", func() bool {
				c.srv.hub.mu.RLock()
				defer c.srv.hub.mu.RUnlock()
				return c.srv.hub.since[id] > 0
			})
			b.direct("DELETE", "/posts/"+gone.ID, "")
			isDown.Store(false)
			c.waitConnected()
			inCache := func() bool {
				page := call[pageView](c, "GET", "/channels/"+id+"/posts?cached=1", nil)
				return slices.ContainsFunc(page.Posts, func(p postView) bool { return p.ID == gone.ID })
			}
			if !inCache() {
				t.Fatal("it is not in the cache to begin with")
			}
			first(c, b, id, kept)
			c.posts(id)
			eventually(t, "the deleted message left the cache", func() bool { return !inCache() })
		})
	}
}

func TestMarkAllReadGoesOn(t *testing.T) {
	b := &between{t: t}
	c := newClientVia(t, b.via)
	unread := c.srv.hub.unreadChannels(true)
	if len(unread) < 2 {
		t.Fatalf("%d unread channels", len(unread))
	}
	b.on(func(w http.ResponseWriter, r *http.Request) bool {
		if !strings.HasSuffix(r.URL.Path, "/view") {
			return false
		}
		body, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(strings.NewReader(string(body)))
		if !strings.Contains(string(body), unread[0]) {
			return false
		}
		http.Error(w, `{"message":"not this one","status_code":403}`, http.StatusForbidden)
		return true
	})
	if code, body := c.request("POST", "/channels/view-all", map[string]bool{"muted": true}); code != http.StatusBadGateway || !strings.Contains(string(body), "1 of") {
		t.Errorf("%d %s", code, body)
	}
	if left := c.srv.hub.unreadChannels(true); !slices.Equal(left, unread[:1]) {
		t.Errorf("still unread: %v, want only %s", left, unread[0])
	}
}

// Another client may have given a draft files and a priority.
func TestDraftKeepsWhatIsNotShown(t *testing.T) {
	b := &between{t: t}
	c := newClientVia(t, b.via)
	builds := c.channel("Builds").ID
	b.direct("POST", "/drafts", `{"channel_id":"`+builds+`","message":"half","file_ids":["f1"],"priority":{"priority":"urgent"}}`)
	call[sessionView](c, "GET", "/session", nil)
	c.request("PUT", "/drafts", map[string]string{"channel_id": builds, "message": "whole"})
	var drafts []*model.Draft
	if err := json.Unmarshal(b.direct("GET", "/users/me/teams/"+c.srv.hub.teams[0].Id+"/drafts", ""), &drafts); err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(drafts, func(d *model.Draft) bool { return d.ChannelId == builds })
	if i < 0 || drafts[i].Message != "whole" || len(drafts[i].FileIds) != 1 || drafts[i].Priority["priority"] != "urgent" {
		t.Errorf("%+v", drafts)
	}
}

func TestIndexStartsAtTheLatest(t *testing.T) {
	c := newClient(t)
	id := c.channel("Off-topic").ID
	old := &model.Post{Id: model.NewId(), ChannelId: id, UserId: c.srv.hub.self().Id, Message: "a link led here", CreateAt: time.Now().AddDate(-1, 0, 0).UnixMilli()}
	if err := c.srv.store.UpsertMany([]*model.Post{old}); err != nil {
		t.Fatal(err)
	}
	wait := c.events()
	if code, body := c.request("POST", "/channels/"+id+"/index", map[string]int{"days": 30}); code != http.StatusOK {
		t.Fatalf("%d %s", code, body)
	}
	for {
		var ev struct {
			Done  bool `json:"done"`
			Count int  `json:"count"`
		}
		if err := json.Unmarshal(wait("index"), &ev); err != nil {
			t.Fatal(err)
		}
		if ev.Done {
			if ev.Count == 0 {
				t.Error("nothing was fetched")
			}
			return
		}
	}
}

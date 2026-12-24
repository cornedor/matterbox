package web

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mattermost/mattermost/server/public/model"

	"matterbox/internal/layouts"
	"matterbox/internal/mm"
)

func TestLayoutsAreKeptAndSentToOtherBrowsers(t *testing.T) {
	c := newClient(t)
	planner, incidents := c.channel("planner").ID, c.channel("Incidents").ID
	c.waitConnected()
	wait := c.events()
	stage := layouts.Stage{ID: "l1", Name: "Release", At: 5, Tree: &layouts.Node{
		Ratio: 0.4, A: &layouts.Node{Panel: &layouts.Panel{Kind: "channel", ID: planner}}, B: &layouts.Node{Panel: &layouts.Panel{Kind: "channel", ID: incidents}},
	}}
	call[any](c, "PUT", "/layouts", map[string]any{"from": "tab", "stages": map[string]any{"l1": stage}})
	var sent struct{ From string }
	if err := json.Unmarshal(wait("layouts"), &sent); err != nil || sent.From != "tab" {
		t.Errorf("event from %q, %v", sent.From, err)
	}
	type session struct {
		Layouts map[string]layouts.Stage `json:"layouts"`
	}
	if got := call[session](c, "GET", "/session", nil).Layouts["l1"]; got.Name != "Release" || got.Tree == nil || got.Tree.Ratio != 0.4 {
		t.Errorf("kept %+v", got)
	}
	call[any](c, "PUT", "/layouts", map[string]any{"stages": map[string]any{"l1": nil}})
	if got := call[session](c, "GET", "/session", nil).Layouts; len(got) != 0 {
		t.Errorf("a closed layout stays: %v", got)
	}
	if code, _ := c.request("PUT", "/layouts", map[string]any{"stages": map[string]any{"l2": map[string]any{"id": "l2", "tree": map[string]any{"panel": map[string]any{"kind": "page", "id": "x"}}}}}); code != http.StatusBadRequest {
		t.Errorf("a panel of an unknown kind answered %d", code)
	}
}

func TestOwnNameOfAGroup(t *testing.T) {
	c := newClient(t)
	group := c.channel("jonas, lars")
	path := "/channels/" + group.ID + "/own-name"
	call[any](c, "PUT", path, map[string]string{"name": "Carpool"})
	if got := c.channel("Carpool"); got.ID != group.ID || got.OwnName != "Carpool" {
		t.Errorf("named %+v", got)
	}
	call[any](c, "PUT", path, map[string]string{"name": ""})
	if got := c.channel("jonas, lars"); got.OwnName != "" {
		t.Errorf("the name stays: %+v", got)
	}
	if code, _ := c.request("PUT", "/channels/"+c.channel("planner").ID+"/own-name", map[string]string{"name": "x"}); code != http.StatusBadRequest {
		t.Errorf("naming a channel answered %d", code)
	}
}

func TestLinkPreviews(t *testing.T) {
	c := newClient(t)
	card := func(url string, images ...map[string]string) *model.PostEmbed {
		return &model.PostEmbed{Type: model.PostEmbedOpengraph, URL: url, Data: map[string]any{"title": "A page", "images": images}}
	}
	for name, tt := range map[string]struct {
		embed *model.PostEmbed
		want  []string // the image of every card
	}{
		"without an image":        {embed: card("https://example.com/a"), want: []string{""}},
		"the secure image first":  {embed: card("https://example.com/a", map[string]string{"url": "http://example.com/a.png", "secure_url": "https://example.com/b.png"}), want: []string{"https://example.com/b.png"}},
		"no image without TLS":    {embed: card("https://example.com/a", map[string]string{"url": "http://example.com/a.png"}), want: []string{""}},
		"the next image that can": {embed: card("https://example.com/a", map[string]string{"url": "data:image/png,x"}, map[string]string{"url": "https://example.com/c.png"}), want: []string{"https://example.com/c.png"}},
		"a ticket has a chip":     {embed: card(c.srv.opt.Jira.BaseURL() + "/browse/HARB-128"), want: nil},
	} {
		t.Run(name, func(t *testing.T) {
			var got []string
			for _, v := range c.srv.previews([]*model.PostEmbed{tt.embed}) {
				got = append(got, v.Image)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestLargeFilePassesOnlyTheAskedPart(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "", time.Time{}, strings.NewReader("0123456789"))
	}))
	defer up.Close()
	s := &Server{client: mm.New(up.URL, "token"), log: slog.New(slog.DiscardHandler)}
	for ranges, want := range map[string]struct {
		code int
		body string
	}{"": {http.StatusOK, "0123456789"}, "bytes=3-5": {http.StatusPartialContent, "345"}} {
		r, w := httptest.NewRequest("GET", "/api/files/x", nil), httptest.NewRecorder()
		if ranges != "" {
			r.Header.Set("Range", ranges)
		}
		s.passFile(w, r, "x")
		body, err := io.ReadAll(w.Result().Body)
		if err != nil || w.Code != want.code || string(body) != want.body || w.Header().Get("Accept-Ranges") != "bytes" {
			t.Errorf("%q: %d %q %v", ranges, w.Code, body, w.Header())
		}
	}
}

func TestFailedFileIsNotKeptByTheBrowser(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/info") {
			_, _ = io.WriteString(w, `{"id":"x","name":"a.png","mime_type":"image/png","size":10}`)
			return
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer up.Close()
	s := &Server{client: mm.New(up.URL, "token"), log: slog.New(slog.DiscardHandler), files: newFileCache()}
	r, w := httptest.NewRequest("GET", "/api/files/x", nil), httptest.NewRecorder()
	r.SetPathValue("id", "x")
	s.serveFile(w, r)
	if w.Code < 400 || w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Content-Disposition") != "" {
		t.Errorf("%d %v", w.Code, w.Header())
	}
}

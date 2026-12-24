package jira

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cornedor/adf/media"
)

const (
	mediaA = "aaaaaaaa-0000-4000-8000-000000000001"
	mediaB = "bbbbbbbb-0000-4000-8000-000000000002"
	mediaC = "cccccccc-0000-4000-8000-000000000003" // named in ABC-1, attached elsewhere
)

// mediaSite is a Jira whose issue ABC-1 has attachments 1 and 2, and the media
// service it redirects to. lookups counts the redirects.
func mediaSite(t *testing.T) (c *Client, service *httptest.Server, lookups *atomic.Int32) {
	t.Helper()
	service = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if a := r.Header.Get("Authorization"); a != "" {
			t.Errorf("the media service got the sign-in %q", a)
		}
		_, _ = io.WriteString(w, "content of "+r.URL.Path)
	}))
	t.Cleanup(service.Close)
	lookups = &atomic.Int32{}
	files := map[string]string{"1": mediaA, "2": mediaB}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /rest/api/3/field", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "[]") })
	mux.HandleFunc("GET /rest/api/3/issue/ABC-1", func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.URL.Query().Get("fields"), "attachment") {
			t.Error("the attachments were not asked for")
		}
		file := `{"type":"media","attrs":{"type":"file","id":"%s"}}`
		_, _ = fmt.Fprintf(w, `{"key":"ABC-1","fields":{"summary":"s","description":{"type":"doc","content":[{"type":"mediaGroup","content":[`+file+`,`+file+`]}]},
			"comment":{"total":1,"comments":[{"body":{"type":"doc","content":[{"type":"mediaSingle","content":[`+file+`]}]}}]},"attachment":[{"id":"1","filename":"a.png"},{"id":"2","filename":"b.png"}]}}`, mediaA, mediaC, mediaB)
	})
	mux.HandleFunc("GET /rest/api/3/attachment/content/{id}", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "" {
			t.Error("Jira was asked without a sign-in")
		}
		lookups.Add(1)
		// Another host name: Go sends the sign-in along to the same one.
		to := strings.Replace(service.URL, "127.0.0.1", "localhost", 1)
		http.Redirect(w, r, fmt.Sprintf("%s/file/%s/binary?token=secret", to, files[r.PathValue("id")]), http.StatusSeeOther)
	})
	site := httptest.NewServer(mux)
	t.Cleanup(site.Close)
	return New(Config{BaseURL: site.URL, Email: "me@x.test", APIToken: "tok"}), service, lookups
}

func TestOpenMedia(t *testing.T) {
	c, _, lookups := mediaSite(t)
	name, body, err := c.OpenMedia(t.Context(), "ABC-1", mediaB)
	if err != nil {
		t.Fatal(err)
	}
	defer body.Close()
	b, err := io.ReadAll(body)
	if err != nil || name != "b.png" || string(b) != "content of /file/"+mediaB+"/binary" {
		t.Errorf("got %q: %q, %v", name, b, err)
	}
	if _, _, err := c.OpenMedia(t.Context(), "ABC-1", mediaC); !errors.Is(err, media.ErrNotFound) {
		t.Errorf("a file of another issue: %v", err)
	}
	before := lookups.Load()
	if _, _, err := c.OpenMedia(t.Context(), "ABC-1", "made up"); !errors.Is(err, media.ErrNotFound) || lookups.Load() != before {
		t.Errorf("a file no text names: %v after %d requests", err, lookups.Load()-before)
	}
}

// A document asks for all its pictures at once.
func TestOpenMediaLooksEachAttachmentUpOnce(t *testing.T) {
	c, _, lookups := mediaSite(t)
	var wg sync.WaitGroup
	for range 6 {
		wg.Go(func() {
			if _, err := c.findMedia(t.Context(), "ABC-1", []string{"1", "2"}, mediaA); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if n := lookups.Load(); n != 2 {
		t.Errorf("%d lookups for 2 attachments", n)
	}
}

// What is known needs no turn, and a waiting picture stops with its reader.
func TestOpenMediaBesideASlowLookup(t *testing.T) {
	c, _, _ := mediaSite(t)
	if _, err := c.findMedia(t.Context(), "ABC-1", []string{"1"}, mediaA); err != nil {
		t.Fatal(err)
	}
	v, _ := c.mediaTurns.Load("ABC-1")
	v.(chan struct{}) <- struct{}{} // a lookup that never ends
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if _, err := c.findMedia(ctx, "ABC-1", []string{"1", "2"}, mediaB); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("a picture that waits: %v", err)
	}
	if _, err := c.findMedia(t.Context(), "ABC-1", []string{"1", "2"}, mediaA); err != nil {
		t.Errorf("a known picture: %v", err)
	}
	if _, err := c.findMedia(t.Context(), "ABC-2", []string{"2"}, mediaB); err != nil {
		t.Errorf("a picture of another issue: %v", err)
	}
}

func TestOpenMediaKeepsTheSignedLinkOutOfErrors(t *testing.T) {
	c, service, _ := mediaSite(t)
	service.Close()
	_, _, err := c.OpenMedia(t.Context(), "ABC-1", mediaA)
	if err == nil || strings.Contains(err.Error(), "secret") {
		t.Errorf("err = %v", err)
	}
}

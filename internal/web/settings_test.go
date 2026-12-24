package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"matterbox/internal/config"
	"matterbox/internal/demo"
	"matterbox/internal/forge"
	"matterbox/internal/forge/gitlab"
)

type anyMap = map[string]any

// refused expects a request to fail with a status and a message that has text.
func (c *client) refused(method, path string, in any, code int, text string) {
	c.t.Helper()
	got, b := c.request(method, path, in)
	if got != code || !strings.Contains(string(b), text) {
		c.t.Errorf("%s %s %v: %d %s, want %d with %q", method, path, in, got, b, code, text)
	}
}

func TestSettingsNeverShowASecret(t *testing.T) {
	c := newClient(t)
	const token = "s3cret-token"
	call[configView](c, "PATCH", "/config", anyMap{"jira.api_token": token, "gitlab.token": token, "github.token": token, "summary.api_key": token, "embeddings.api_key": token, "giphy.api_key": token})
	if _, b := c.request("GET", "/config", nil); strings.Contains(string(b), token) {
		t.Error("a token is in the settings")
	}
	v := call[configView](c, "GET", "/config", nil)
	if !v.Secrets["jira.api_token"].Set || v.Secrets["telegram.bot_token"].Set {
		t.Errorf("secrets: %+v", v.Secrets)
	}
	for _, path := range notHere {
		if textAt(v.Values, path) != "" {
			t.Errorf("%s is shown but can't be changed", path)
		}
	}
	if got := v.Values["mark_read_delay_seconds"]; got == nil || got != v.Defaults["mark_read_delay_seconds"] {
		t.Errorf("a default is missing: %v", got)
	}
}

func TestSettingTakesEffectAtOnce(t *testing.T) {
	c := newClient(t)
	wait := c.events()
	v := call[configView](c, "PATCH", "/config", anyMap{"summary.model": "other", "language_tool.enabled": false, "keybindings.bindings": anyMap{"mark_read": "x"}})
	if textAt(v.Values, "summary.model") != "other" {
		t.Errorf("values: %v", v.Values["summary"])
	}
	var ev configEvent
	if err := json.Unmarshal(wait("config"), &ev); err != nil {
		t.Fatal(err)
	}
	if ev.Settings.Grammar {
		t.Error("the grammar check is still on")
	}
	s := call[sessionView](c, "GET", "/session", nil)
	for _, k := range s.Keys {
		if k.ID == "mark_read" && (len(k.Keys) != 1 || k.Keys[0] != "x" || !k.Changed || len(k.Default) == 0) {
			t.Errorf("the key did not change: %+v", k)
		}
	}
	call[configView](c, "PATCH", "/config", anyMap{"combined_channels": []anyMap{{"name": "Two", "members": []string{"jonas"}}}, "summary.model": nil})
	if c.channel("Two").Type != "combined" {
		t.Error("the combined channel is not in the sidebar")
	}
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	if want := config.Default().Summary.Model; cfg.Summary.Model != want {
		t.Errorf("null gives %q, want the default %q", cfg.Summary.Model, want)
	}
}

func TestSettingsRefuseWhatIsWrong(t *testing.T) {
	c := newClient(t)
	for path, v := range map[string]any{
		"server_url": "https://elsewhere.example", "rules": []any{}, "telemetry.anonymous_id": "x", "nope": 1, "jira": anyMap{"base_url": "https://elsewhere.example"},
		"ai_search.max_steps": "many", "giphy.rendition": "huge", "keybindings.bindings": anyMap{"no_such_action": "x"},
	} {
		c.refused("PATCH", "/config", anyMap{path: v}, http.StatusBadRequest, "")
	}
	// Nothing of a change is kept when a part of it is wrong.
	c.refused("PATCH", "/config", anyMap{"summary.model": "half", "nope": 1}, http.StatusBadRequest, "no such setting")
	if v := call[configView](c, "GET", "/config", nil); textAt(v.Values, "summary.model") == "half" {
		t.Error("half a change was saved")
	}
}

func TestSavedSecretStaysWithItsAddress(t *testing.T) {
	c := newClient(t)
	elsewhere := anyMap{"jira.base_url": "https://elsewhere.example"}
	c.refused("PATCH", "/config", elsewhere, http.StatusBadRequest, "saved token")
	c.refused("POST", "/connections/jira/test", elsewhere, http.StatusBadRequest, "saved token")
	c.refused("PATCH", "/config", anyMap{"summary.endpoint": "http://127.0.0.1:1", "summary.api_key": nil, "gitlab.base_url": "http://git.harbor.example"}, http.StatusBadRequest, "saved token")

	// Not in two steps either: without an address the token is gone.
	v := call[configView](c, "PATCH", "/config", anyMap{"jira.base_url": ""})
	if v.Secrets["jira.api_token"].Set {
		t.Error("the token outlives its address")
	}
	v = call[configView](c, "PATCH", "/config", anyMap{"jira.base_url": "https://elsewhere.example", "jira.api_token": "typed"})
	if !v.Secrets["jira.api_token"].Set {
		t.Error("a typed token goes with a new address")
	}
	// The same server under another path is the same address.
	call[configView](c, "PATCH", "/config", anyMap{"jira.base_url": "https://elsewhere.example/"})

	t.Setenv("GITLAB_TOKEN", "from-the-environment")
	c.refused("PATCH", "/config", anyMap{"gitlab.base_url": "https://elsewhere.example"}, http.StatusBadRequest, "GITLAB_TOKEN")
	c.refused("PATCH", "/config", anyMap{"gitlab.base_url": ""}, http.StatusBadRequest, "GITLAB_TOKEN")
	// The variable goes before a typed token, so that one doesn't open the way.
	c.refused("POST", "/connections/gitlab/test", anyMap{"gitlab.base_url": "https://elsewhere.example", "gitlab.token": "x"}, http.StatusBadRequest, "GITLAB_TOKEN")
	c.srv.opt.Remote = true
	t.Setenv("JIRA_API_TOKEN", "from-the-environment")
	c.refused("PATCH", "/config", anyMap{"jira.base_url": "https://other.example", "jira.api_token": "x"}, http.StatusBadRequest, "JIRA_API_TOKEN")
}

func TestConnections(t *testing.T) {
	c := newClient(t)
	test := func(name string, in anyMap) testView {
		t.Helper()
		return call[testView](c, "POST", "/connections/"+name+"/test", in)
	}
	if v := test("jira", nil); !v.OK || v.Who == "" || len(v.Choices) != 2 || v.Choices[0].ID != demo.JiraProject {
		t.Errorf("jira: %+v", v)
	}
	if v := test("jira", anyMap{"jira.email": ""}); v.OK || v.Hint == "" {
		t.Errorf("jira without an email: %+v", v)
	}
	if v := test("jira", anyMap{"jira.base_url": "http://127.0.0.1:1", "jira.api_token": "x"}); v.OK || !strings.Contains(v.Hint, "running") {
		t.Errorf("jira that isn't there: %+v", v)
	}
	if v := test("gitlab", nil); !v.OK || len(v.Warnings) != 2 {
		t.Errorf("a token that can only read and ends soon: %+v", v)
	}
	if v := test("summary", anyMap{"summary.model": "missing"}); !v.OK || len(v.Choices) != 2 || len(v.Warnings) != 1 {
		t.Errorf("model: %+v", v)
	}
	if v := test("language_tool", nil); !v.OK {
		t.Errorf("grammar: %+v", v)
	}
	if v := test("telegram", nil); v.OK {
		t.Errorf("telegram without a token: %+v", v)
	}
	if v := test("telegram", anyMap{"telegram.bot_token": "1:x"}); !v.OK || v.Who != "@harbor_demo_bot" || len(v.Choices) != 1 || v.Choices[0].ID != "4242" {
		t.Errorf("telegram: %+v", v)
	}
	if v := call[testView](c, "POST", "/connections/telegram/hello", anyMap{"telegram.bot_token": "1:x", "telegram.chat_id": "4242"}); !v.OK {
		t.Errorf("hello: %+v", v)
	}
	if cfg, err := config.Load(); err != nil || cfg.Telegram.BotToken != "" {
		t.Errorf("a test saved what was typed: %v", err)
	}
	c.refused("POST", "/connections/nope/test", nil, http.StatusNotFound, "no such")
}

func TestGlabSignInIsEnough(t *testing.T) {
	c := newClient(t)
	no := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusUnauthorized) }))
	defer no.Close()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "config.yml"), []byte("hosts:\n  \""+strings.TrimPrefix(no.URL, "http://")+"\":\n    token: from-glab\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GLAB_CONFIG_DIR", dir)
	t.Setenv("GITLAB_TOKEN", "")
	v := call[configView](c, "PATCH", "/config", anyMap{"gitlab.base_url": no.URL, "gitlab.token": nil})
	if s := v.Secrets["gitlab.token"]; !s.Set || s.From != "glab" {
		t.Errorf("%+v", s)
	}
	c.srv.opt.Connect = func(cfg *config.Config) Services {
		return Services{Forges: []forge.Provider{gitlab.New(gitlab.Config{BaseURL: cfg.GitLab.BaseURL, Token: "from-glab"})}}
	}
	if v := call[testView](c, "POST", "/connections/gitlab/test", nil); v.OK || !strings.Contains(v.Hint, "glab auth login") {
		t.Errorf("a sign-in of glab that is refused: %+v", v)
	}
	if v := call[testView](c, "POST", "/connections/gitlab/test", anyMap{"gitlab.token": "typed"}); v.OK || strings.Contains(v.Hint, "glab") {
		t.Errorf("a typed token that is refused: %+v", v)
	}
}

func TestSuggestReadsTheMessages(t *testing.T) {
	c := newClient(t)
	ch := c.channel("Builds")
	for _, text := range []string{"see https://harbor.atlassian.net/browse/HARB-1", "and https://harbor.atlassian.net/browse/HARB-2 https://git.harbor.example/a/b/-/merge_requests/3"} {
		post := call[postView](c, "POST", "/channels/"+ch.ID+"/posts", anyMap{"message": text})
		p, err := c.srv.client.Post(t.Context(), post.ID)
		if err != nil {
			t.Fatal(err)
		}
		if err := c.srv.store.Upsert(p); err != nil {
			t.Fatal(err)
		}
	}
	v := call[suggestView](c, "GET", "/connections/suggest", nil)
	if len(v.Jira) != 1 || v.Jira[0] != (suggestion{"https://harbor.atlassian.net", 2}) || len(v.Projects) != 1 || v.Projects[0].Value != "HARB" || len(v.GitLab) != 1 || v.GitLab[0].Value != "https://git.harbor.example" {
		t.Errorf("%+v", v)
	}
}

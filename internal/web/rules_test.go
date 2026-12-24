package web

import (
	"net/http"
	"strings"
	"testing"

	"matterbox/internal/config"
)

func saveRules(t *testing.T, rules ...config.RuleConfig) {
	t.Helper()
	if _, err := config.Update(func(cfg *config.Config) error { cfg.Rules = rules; return nil }); err != nil {
		t.Fatal(err)
	}
}

var logRule = anyMap{"name": "builds", "match": anyMap{"channel": []string{"Builds"}}, "actions": []anyMap{{"type": "log"}}}

func TestRulesAreWrittenAndCheckedAsAWhole(t *testing.T) {
	c := newClient(t)
	v := call[rulesView](c, "GET", "/rules", nil)
	if len(v.Rules) != 0 || v.Daemon.IsRunning || v.Daemon.Start == "" {
		t.Errorf("without rules: %+v", v)
	}
	v = call[rulesView](c, "PUT", "/rules", anyMap{"was": v.Was, "rules": []any{logRule}})
	if len(v.Rules) != 1 || v.Rules[0].Rule["name"] != "builds" {
		t.Fatalf("%+v", v.Rules)
	}
	c.refused("PUT", "/rules", anyMap{"was": "old", "rules": []any{}}, http.StatusConflict, "in the meantime")
	broken := anyMap{"name": "broken", "match": anyMap{"message": "("}, "actions": []anyMap{{"type": "log"}}}
	c.refused("PUT", "/rules", anyMap{"was": v.Was, "rules": []any{logRule, broken}}, http.StatusBadRequest, "broken")
	c.refused("PUT", "/rules", anyMap{"was": v.Was, "rules": []any{anyMap{"name": "typo", "match": anyMap{"chanel": "x"}, "actions": []anyMap{{"type": "log"}}}}}, http.StatusBadRequest, "chanel")
	broken["disabled"] = true
	v = call[rulesView](c, "PUT", "/rules", anyMap{"was": v.Was, "rules": []any{logRule, broken}})
	if v.Rules[1].Error == "" {
		t.Error("a broken rule that is off is kept, and says so")
	}
	if got := call[map[string]string](c, "POST", "/rules/check", broken); got["error"] == "" {
		t.Error("the check passes a broken rule")
	}
}

func TestRuleSecretsAndRemote(t *testing.T) {
	c := newClient(t)
	hook := config.RuleConfig{Name: "hook", Actions: []config.RuleActionConfig{{Type: "webhook", URL: "https://hooks.example/a", Headers: map[string]string{"Authorization": "Bearer s3cret", "X-Api-Key": "$KEY", "X-Kind": "chat"}}}}
	saveRules(t, hook)
	v := call[rulesView](c, "GET", "/rules", nil)
	headers := func(r anyMap) anyMap { return r["actions"].([]any)[0].(anyMap)["headers"].(anyMap) }
	if h := headers(v.Rules[0].Rule); !strings.HasPrefix(h["Authorization"].(string), mask) || h["X-Api-Key"] != "$KEY" || h["X-Kind"] != "chat" {
		t.Errorf("headers: %v", h)
	}
	rule := v.Rules[0].Rule
	rule["name"] = "renamed"
	v = call[rulesView](c, "PUT", "/rules", anyMap{"was": v.Was, "rules": []any{rule}})
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Rules[0].Actions[0].Headers["Authorization"]; got != "Bearer s3cret" {
		t.Errorf("the key became %q", got)
	}
	rule["actions"].([]any)[0].(anyMap)["url"] = "https://elsewhere.example"
	c.refused("PUT", "/rules", anyMap{"was": v.Was, "rules": []any{rule}}, http.StatusBadRequest, "again")

	c.srv.opt.Remote = true
	rule = v.Rules[0].Rule
	rule["disabled"] = true
	v = call[rulesView](c, "PUT", "/rules", anyMap{"was": v.Was, "rules": []any{logRule, rule}}) // moved and turned off: fine
	c.refused("PUT", "/rules", anyMap{"was": v.Was, "rules": []any{anyMap{"name": "sh", "match": anyMap{}, "actions": []anyMap{{"type": "exec", "command": []string{"id"}}}}}}, http.StatusForbidden, "--remote")
}

func TestRulesKeepTheirOwnKeys(t *testing.T) {
	c := newClient(t)
	hook := func(name, key string) config.RuleConfig {
		return config.RuleConfig{Name: name, Actions: []config.RuleActionConfig{{Type: "webhook", URL: "https://hooks.example/a", Headers: map[string]string{"Authorization": key}}}}
	}
	saveRules(t, hook("a", "KEY-A"), hook("b", "KEY-B"))
	c.srv.opt.Remote = true
	v := call[rulesView](c, "GET", "/rules", nil)
	v.Rules[0].Rule["disabled"] = true
	call[rulesView](c, "PUT", "/rules", anyMap{"was": v.Was, "rules": []any{v.Rules[1].Rule, v.Rules[0].Rule}})
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{"KEY-B", "KEY-A"} {
		if got := cfg.Rules[i].Actions[0].Headers["Authorization"]; got != want {
			t.Errorf("rule %s has %s", cfg.Rules[i].Name, got)
		}
	}
}

func TestRulesAreTriedWithoutRunning(t *testing.T) {
	c := newClient(t)
	stop := anyMap{"name": "stop", "stop": true, "match": anyMap{"channel": "Ops*"}, "actions": []anyMap{{"type": "log"}}}
	got := call[[]verdict](c, "POST", "/rules/test", anyMap{"rules": []any{stop, logRule}, "probe": anyMap{"message": "hi", "channel": "Ops room", "author": "mira"}})
	if len(got) != 2 || !got[0].Matched || !got[1].Unreached || got[1].Why != "channel" {
		t.Errorf("%+v", got)
	}
	c.refused("POST", "/rules/test", anyMap{"probe": anyMap{"kind": "nope"}}, http.StatusBadRequest, "nope")

	builds := c.channel("Builds")
	posts := c.posts(builds.ID)
	for _, p := range posts {
		full, err := c.srv.client.Post(t.Context(), p.ID)
		if err != nil {
			t.Fatal(err)
		}
		if err := c.srv.store.Upsert(full); err != nil {
			t.Fatal(err)
		}
	}
	h := call[historyView](c, "POST", "/rules/history", logRule)
	if h.Tried == 0 || h.Count != h.Tried || h.Matches[0].Author == "" || h.Matches[0].Channel == "" {
		t.Errorf("every message in Builds matches: %+v", h)
	}
	h = call[historyView](c, "POST", "/rules/history", stop)
	if h.Count != 0 || h.Why["channel"] != h.Tried {
		t.Errorf("no message matches, because of the channel: %+v", h)
	}
	got = call[[]verdict](c, "POST", "/rules/test", anyMap{"rules": []any{logRule}, "probe": anyMap{"post": posts[0].ID}})
	if !got[0].Matched {
		t.Errorf("a message that exists: %+v", got)
	}
	c.refused("POST", "/rules/history", anyMap{"name": "r", "on": "reaction", "match": anyMap{}, "actions": []anyMap{{"type": "log"}}}, http.StatusBadRequest, "new messages")
}

func TestRuleState(t *testing.T) {
	c := newClient(t)
	if got := call[map[string]string](c, "PUT", "/rules/state", anyMap{"key": "count", "value": "3"}); got["count"] != "3" {
		t.Errorf("%v", got)
	}
	if got := call[map[string]string](c, "PUT", "/rules/state", anyMap{"key": "count", "value": nil}); len(got) != 0 {
		t.Errorf("%v", got)
	}
}

package config

import (
	"os"
	"strings"
	"testing"
)

func TestSet(t *testing.T) {
	c := Default()
	for path, v := range map[string]any{"jira.projects": []any{"HARB"}, "mark_read_delay_seconds": 0.0, "listen.quiet_hours": "22:00-08:00", "mouse": false, "keybindings.bindings": map[string]any{"quit": []any{}}} {
		if err := c.Set(path, v); err != nil {
			t.Errorf("%s: %v", path, err)
		}
	}
	if c.Jira.Projects[0] != "HARB" || *c.MarkReadDelaySeconds != 0 || *c.Mouse || c.Keybindings.Bindings["quit"] == nil {
		t.Errorf("%+v", c)
	}
	if err := c.Set("mark_read_delay_seconds", nil); err != nil || *c.MarkReadDelaySeconds != defaultMarkReadDelaySeconds {
		t.Errorf("nil puts the default back: %v %d", err, *c.MarkReadDelaySeconds)
	}
	for path, v := range map[string]any{"nope": 1.0, "jira": map[string]any{}, "jira.nope": "x", "mouse": "yes", "mark_read_delay_seconds": 1.5, "listen.quiet_hours": "late", "image_click": "explode", "ai_search.max_steps": -1.0} {
		if err := c.Set(path, v); err == nil {
			t.Errorf("%s takes %v", path, v)
		}
	}
}

func TestUpdateKeepsTheFileOnAnError(t *testing.T) {
	t.Setenv(DirEnv, t.TempDir())
	if _, err := Update(func(c *Config) error { c.CodeTheme = "nord"; return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := Update(func(c *Config) error { c.CodeTheme = "dracula"; return os.ErrInvalid }); err == nil {
		t.Fatal("the error is lost")
	}
	if c, err := Load(); err != nil || c.CodeTheme != "nord" {
		t.Errorf("%v %q", err, c.CodeTheme)
	}
}

func TestARuleDropsWhatItTookOver(t *testing.T) {
	t.Setenv(DirEnv, t.TempDir())
	p, err := Path()
	if err != nil {
		t.Fatal(err)
	}
	const file = "rules:\n  - &r\n    name: a\n    disabled: true\n    actions: [{type: log}]\n  - <<: *r\n    name: b\n"
	if err := os.WriteFile(p, []byte(file), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Update(func(c *Config) error { c.Rules[1].Disabled = false; return nil }); err != nil {
		t.Fatal(err)
	}
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if !c.Rules[0].Disabled || c.Rules[1].Disabled || c.Rules[1].Name != "b" || len(c.Rules[1].Actions) != 1 {
		t.Errorf("%+v", c.Rules)
	}
}

func TestARuleMovesWithItsComment(t *testing.T) {
	t.Setenv(DirEnv, t.TempDir())
	p, err := Path()
	if err != nil {
		t.Fatal(err)
	}
	const file = "rules:\n  # the noisy one\n  - name: a\n    actions: [{type: log}]\n  # the quiet one\n  - name: b\n    actions: [{type: log}]\n"
	if err := os.WriteFile(p, []byte(file), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Update(func(c *Config) error {
		c.Rules[0], c.Rules[1] = c.Rules[1], c.Rules[0]
		c.Rules[0].Disabled = true
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	text := string(b)
	if quiet, noisy := strings.Index(text, "# the quiet one"), strings.Index(text, "# the noisy one"); quiet < 0 || noisy < quiet || !strings.Contains(text, "disabled: true") {
		t.Errorf("the comments did not move along:\n%s", text)
	}
}

func TestParseRule(t *testing.T) {
	r, err := ParseRule([]byte(`{"name":"a \"b\" 🎉 <x>","match":{"channel":"Ops","not":{"from_bot":true}},"actions":[{"type":"notify"}]}`))
	if err != nil || r.Name != `a "b" 🎉 <x>` || r.Match.Channel[0] != "Ops" || !*r.Match.Not.FromBot {
		t.Errorf("%+v %v", r, err)
	}
	if _, err := ParseRule([]byte(`{"match":{"chanel":"Ops"}}`)); err == nil {
		t.Error("a misspelled condition is taken")
	}
}

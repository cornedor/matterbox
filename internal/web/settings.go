package web

import (
	"cmp"
	"maps"
	"net/http"
	"net/url"
	"os"
	"runtime"
	"slices"
	"strings"

	"matterbox/internal/config"
	"matterbox/internal/control"
	"matterbox/internal/forge"
	"matterbox/internal/forge/github"
	"matterbox/internal/forge/gitlab"
	"matterbox/internal/ui"
)

// The settings page: config.yaml read and written one setting at a time, by
// dotted path. A secret goes in and never comes out.

func (s *Server) configRoutes() {
	s.api("GET /config", s.getConfig)
	s.api("PATCH /config", s.patchConfig)
}

// secret is a token or key in the config.
type secret struct {
	// at is the setting with the address the secret is for. The page can't send
	// a saved secret to another one: whoever gets hold of the page would only
	// have to name their own server to read it.
	at string
	// usual is the address when at is empty.
	usual string
	// env are the variables that win from the file.
	env []string
}

var secrets = map[string]secret{
	"jira.api_token":     {at: "jira.base_url", env: []string{"JIRA_API_TOKEN"}},
	"gitlab.token":       {at: "gitlab.base_url", env: []string{"GITLAB_TOKEN"}},
	"github.token":       {at: "github.base_url", usual: github.DefaultBaseURL, env: []string{"GITHUB_TOKEN", "GH_TOKEN"}},
	"summary.api_key":    {at: "summary.endpoint"},
	"embeddings.api_key": {at: "embeddings.endpoint"},
	"telegram.bot_token": {},
	"giphy.api_key":      {env: []string{"GIPHY_API_KEY"}},
}

// notHere are settings the page doesn't change: the server it is signed in to,
// what has an endpoint of its own, and leftovers.
var notHere = []string{"server_url", "rules", "team_order", "telemetry.anonymous_id", "keybindings.ctrl_arrow_nav", "animations.native_gif_protocol"}

type secretView struct {
	Set bool `json:"set"`
	// From is where it comes from when that isn't the config: a variable, or
	// the command line tool that is signed in.
	From string `json:"from,omitempty"`
}

type configView struct {
	Path     string                `json:"path"`
	Values   map[string]any        `json:"values"`
	Defaults map[string]any        `json:"defaults"`
	Secrets  map[string]secretView `json:"secrets"`
	Remote   bool                  `json:"remote"`
	OS       string                `json:"os"`
	Daemon   daemonView            `json:"daemon"`
	// Rules counts the rules that are on: with any, the built-in one is not.
	Rules int `json:"rules"`
}

func (s *Server) getConfig(*http.Request) (any, error) {
	cfg, err := config.Load()
	if err != nil {
		return nil, err
	}
	return s.configView(cfg)
}

func (s *Server) configView(cfg *config.Config) (v configView, err error) {
	v = configView{Secrets: map[string]secretView{}, Remote: s.opt.Remote, OS: runtime.GOOS, Daemon: askDaemon(cfg, control.VerbStatus)}
	if v.Path, err = config.Path(); err != nil {
		return v, err
	}
	for _, r := range cfg.Rules {
		if !r.Disabled {
			v.Rules++
		}
	}
	if v.Values, err = cfg.Plain(); err != nil {
		return v, err
	}
	if v.Defaults, err = config.Default().Plain(); err != nil {
		return v, err
	}
	for path, sec := range secrets {
		sv := secretView{Set: textAt(v.Values, path) != "", From: envSet(sec.env)}
		if !sv.Set && sv.From == "" {
			sv.From = toolToken(path, cfg)
		}
		sv.Set = sv.Set || sv.From != ""
		v.Secrets[path] = sv
	}
	for path := range secrets {
		remove(v.Values, path)
	}
	for _, path := range notHere {
		remove(v.Values, path)
		remove(v.Defaults, path)
	}
	return v, nil
}

func envSet(names []string) string {
	for _, n := range names {
		if os.Getenv(n) != "" {
			return n
		}
	}
	return ""
}

// toolToken names the command line tool whose sign-in is used without a token
// in the config.
func toolToken(path string, cfg *config.Config) string {
	switch host := forge.HostOf(forge.NormalizeBaseURL(cfg.GitLab.BaseURL)); {
	case path == "gitlab.token" && host != "" && gitlab.TokenFromGlab(host) != "":
		return "glab"
	case path == "github.token":
		if token, from := github.ResolveToken("", forge.HostOf(forge.NormalizeBaseURL(cmp.Or(cfg.GitHub.BaseURL, github.DefaultBaseURL)))); token != "" {
			return from
		}
	}
	return ""
}

// textAt is the string at a dotted path, "" when there is none.
func textAt(values map[string]any, path string) string {
	group, name, nested := strings.Cut(path, ".")
	if !nested {
		v, _ := values[group].(string)
		return v
	}
	m, _ := values[group].(map[string]any)
	return textAt(m, name)
}

func remove(values map[string]any, path string) {
	if group, name, nested := strings.Cut(path, "."); nested {
		if m, ok := values[group].(map[string]any); ok {
			remove(m, name)
		}
		return
	}
	delete(values, path)
}

// patchConfig changes settings by path; null puts a default back.
func (s *Server) patchConfig(r *http.Request) (any, error) {
	in, err := body[map[string]any](r)
	if err != nil {
		return nil, err
	}
	cfg, err := config.Update(s.change(in))
	if err != nil {
		return nil, err
	}
	if err := s.adopt(); err != nil {
		return nil, err
	}
	return s.configView(cfg)
}

// change sets settings of a config by path, or none of them when one can't be.
func (s *Server) change(in map[string]any) func(*config.Config) error {
	return func(cfg *config.Config) error {
		before, err := cfg.Plain()
		if err != nil {
			return err
		}
		for _, path := range slices.Sorted(maps.Keys(in)) {
			if slices.Contains(notHere, path) {
				return badRequest(path + " is not changed here")
			}
			v := in[path]
			if t, ok := v.(string); ok && !strings.HasSuffix(path, "prompt") {
				v = strings.TrimSpace(t)
			}
			if err := cfg.Set(path, v); err != nil {
				return badRequest(err.Error())
			}
		}
		after, err := cfg.Plain()
		if err != nil {
			return err
		}
		for path, sec := range secrets {
			if sec.at == "" {
				continue
			}
			from, to := cmp.Or(textAt(before, sec.at), sec.usual), cmp.Or(textAt(after, sec.at), sec.usual)
			if origin(from) == origin(to) {
				continue
			}
			// The first address for a variable is fine, but not from another machine.
			// A token that is typed doesn't help: the variable goes before it.
			if name := envSet(sec.env); name != "" && (from != "" || s.opt.Remote) {
				return badRequest("The token in " + name + " goes with the address in config.yaml. Change them there")
			}
			_, typed := in[path]
			switch {
			case typed, textAt(after, path) == "":
			case to == "": // disconnected: the token goes too, or it would be there for the next address
				if err := cfg.Set(path, nil); err != nil {
					return err
				}
			default:
				return badRequest("The saved token is for " + cmp.Or(from, "another address") + ". Type the one for " + to + " as well")
			}
		}
		if slices.ContainsFunc(slices.Collect(maps.Keys(in)), func(p string) bool { return strings.HasPrefix(p, "keybindings.") }) {
			if err := ui.CheckKeybindings(cfg); err != nil {
				return badRequest(err.Error())
			}
		}
		return nil
	}
}

// origin is what of an address a secret is bound to: how, and to where.
func origin(address string) string {
	if address = strings.TrimSpace(address); address == "" {
		return ""
	}
	if !strings.Contains(address, "://") {
		address = "https://" + address
	}
	u, err := url.Parse(address)
	if err != nil {
		return address
	}
	return strings.ToLower(u.Scheme + "://" + u.Host)
}

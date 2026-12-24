package web

import (
	"os"
	"reflect"

	"matterbox/internal/config"
	"matterbox/internal/embed"
	"matterbox/internal/forge"
	"matterbox/internal/jira"
	"matterbox/internal/languagetool"
	"matterbox/internal/ui"
)

// Services are the outside systems config.yaml sets up.
type Services struct {
	Jira    *jira.Client
	Forges  []forge.Provider
	Embed   *embed.Client
	Grammar *languagetool.Client
}

// setup is the config in use with what was made from it. It is replaced as a
// whole when the settings change, never changed itself.
type setup struct {
	cfg *config.Config
	Services
	keys []ui.KeyBinding
}

func newSetup(cfg *config.Config, sv Services, keys []ui.KeyBinding) *setup {
	if key := os.Getenv("GIPHY_API_KEY"); key != "" {
		cfg.Giphy.APIKey = key
	}
	return &setup{cfg: cfg, Services: sv, keys: keys}
}

// now is the setup in use. A handler that needs parts that belong together
// asks once.
func (s *Server) now() *setup { return s.live.Load() }

// configEvent tells the browsers what a change of the config changed for them.
type configEvent struct {
	Settings settingsView `json:"settings"`
	Keys     []keyView    `json:"keys"`
	Kaomoji  []ui.Kaomoji `json:"kaomoji"`
}

// adopt puts the config as it is on disk into use, without a restart: the
// connections are made again when theirs changed, and every browser is told.
func (s *Server) adopt() error {
	s.adoptMu.Lock()
	defer s.adoptMu.Unlock()
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	old := s.now()
	cfg.ServerURL = old.cfg.ServerURL // where the client is signed in
	sv := old.Services
	parts := func(c *config.Config) any { return []any{c.Jira, c.GitLab, c.GitHub, c.Embeddings, c.LanguageTool} }
	if s.opt.Connect != nil && !reflect.DeepEqual(parts(old.cfg), parts(cfg)) {
		sv = s.opt.Connect(cfg)
	}
	keys, err := ui.KeybindingsList(cfg)
	if err != nil { // a hand edit; the settings refuse one
		s.log.Warn("keybindings in the config", "error", err)
		keys = old.keys
	}
	next := newSetup(cfg, sv, keys)
	s.live.Store(next)
	if !reflect.DeepEqual(old.cfg.Jira, cfg.Jira) {
		s.render.forget() // which keys are links
	}
	s.hub.mu.Lock()
	s.hub.combined, s.hub.localTeams = newCombined(cfg.CombinedChannels), newLocalTeams(cfg.LocalTeams)
	s.hub.mu.Unlock()
	s.hub.out.send("config", configEvent{Settings: s.settings(), Keys: keyViews(keys), Kaomoji: ui.Kaomojis(cfg.KaomojiOptions)})
	s.hub.out.send("sidebar", s.hub.sidebar())
	return nil
}

func keyViews(keys []ui.KeyBinding) []keyView {
	out := make([]keyView, 0, len(keys))
	for _, k := range keys {
		out = append(out, keyView{ID: k.ID, Desc: k.Desc, Keys: orEmpty(k.Keys), Default: orEmpty(k.Default), Changed: k.Overridden})
	}
	return out
}

package web

import (
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"sync"

	"matterbox/internal/config"
	"matterbox/internal/effects"
	"matterbox/internal/layouts"
	"matterbox/internal/ui"
)

const prefsFile = "web_prefs.json"

func (s *Server) sessionRoutes() {
	s.mux.HandleFunc("GET /api/events", s.serveEvents)
	s.api("GET /session", s.getSession)
	s.api("PUT /prefs", putPrefs)
	s.api("PUT /team-order", s.putTeamOrder)
	s.api("PUT /layouts", s.putLayouts)
}

type settingsView struct {
	Reactions        []string `json:"reactions"`
	MarkReadDelay    int      `json:"mark_read_delay"`
	GroupSeconds     int      `json:"group_seconds"`
	CollapseLines    int      `json:"collapse_lines"`
	CollapsePreview  int      `json:"collapse_preview"`
	DateSeparators   bool     `json:"date_separators"`
	CustomStatus     bool     `json:"custom_status"`
	FeedShowMuted    bool     `json:"feed_show_muted"`
	VimNav           string   `json:"vim_nav"`
	SummaryAvailable bool     `json:"summary"`
	AskAvailable     bool     `json:"ask"`
	SemanticSearch   bool     `json:"semantic"`
	Grammar          bool     `json:"grammar"`
	SQL              bool     `json:"sql"`
	Cache            bool     `json:"cache"`
	Jira             bool     `json:"jira"`
	Forges           []string `json:"forges"`
}

type keyView struct {
	ID      string   `json:"id"`
	Desc    string   `json:"desc"`
	Keys    []string `json:"keys"`
	Changed bool     `json:"changed,omitempty"`
}

type effectView struct {
	ID   byte   `json:"id"`
	Name string `json:"name"`
	Desc string `json:"desc"`
}

type sessionView struct {
	sidebarView
	Me        string            `json:"me"`
	ServerURL string            `json:"server_url"`
	Demo      bool              `json:"demo"`
	Version   string            `json:"version"`
	Settings  settingsView      `json:"settings"`
	Keys      []keyView         `json:"keys"`
	Effects   []effectView      `json:"effects"`
	Kaomoji   []ui.Kaomoji      `json:"kaomoji"`
	Prefs     map[string]string `json:"prefs"`
	Opens     map[string]int    `json:"opens"`
	Drafts    []draftView       `json:"drafts"`

	Layouts map[string]*layouts.Stage `json:"layouts"`
}

func deref[T any](p *T, fallback T) T {
	if p == nil {
		return fallback
	}
	return *p
}

func (s *Server) getSession(r *http.Request) (any, error) {
	prefs, err := loadPrefs()
	if err != nil {
		s.log.Warn("load web preferences", "error", err)
	}
	stages, err := layouts.Load()
	if err != nil {
		s.log.Warn("load layouts", "error", err)
	}
	s.hub.readGroupNames()
	v := sessionView{
		sidebarView: s.hub.sidebar(), Me: s.hub.self().Id, ServerURL: s.cfg.ServerURL, Demo: s.opt.Demo, Version: s.opt.Version,
		Settings: s.settings(), Kaomoji: ui.Kaomojis(s.cfg.KaomojiOptions), Prefs: prefs, Opens: ui.ChannelOpens(), Drafts: s.drafts(r.Context()), Layouts: stages,
	}
	for _, k := range s.opt.Keys {
		v.Keys = append(v.Keys, keyView{ID: k.ID, Desc: k.Desc, Keys: orEmpty(k.Keys), Changed: k.Overridden})
	}
	for _, e := range effects.All() {
		v.Effects = append(v.Effects, effectView{ID: e.ID, Name: e.Name, Desc: e.Desc})
	}
	return v, nil
}

func (s *Server) settings() settingsView {
	c := s.cfg
	hasModel := c.Summary.Endpoint != "" && c.Summary.Model != ""
	v := settingsView{
		Reactions: orEmpty(c.Reactions), MarkReadDelay: deref(c.MarkReadDelaySeconds, 5), GroupSeconds: deref(c.GroupMessageSeconds, 120),
		CollapseLines: deref(c.CollapseLongMessages, 12), CollapsePreview: deref(c.CollapsePreviewLines, 0),
		DateSeparators: deref(c.DateSeparators, true), CustomStatus: deref(c.CustomStatus, true), FeedShowMuted: deref(c.FeedShowMuted, false),
		VimNav:           c.Keybindings.VimNav,
		SummaryAvailable: hasModel, AskAvailable: hasModel && s.store != nil, SemanticSearch: s.opt.Embed != nil && s.store != nil,
		Grammar: s.opt.Grammar != nil, SQL: deref(c.SQLTab, false) && s.store != nil, Cache: s.store != nil,
		Jira: s.opt.Jira != nil && s.opt.Jira.Enabled(), Forges: []string{},
	}
	for _, f := range s.opt.Forges {
		if f.Enabled() {
			v.Forges = append(v.Forges, f.Name())
		}
	}
	return v
}

var prefsMu sync.Mutex

func loadPrefs() (map[string]string, error) {
	prefs := map[string]string{}
	p, err := config.File(prefsFile)
	if err != nil {
		return prefs, err
	}
	b, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return prefs, nil
	}
	if err != nil {
		return prefs, err
	}
	return prefs, json.Unmarshal(b, &prefs)
}

// putPrefs merges display choices (theme, font, panel width…) into the file
// that makes them follow the user to another browser; an empty value resets one.
func putPrefs(r *http.Request) (any, error) {
	in, err := body[map[string]string](r)
	if err != nil {
		return nil, err
	}
	prefsMu.Lock()
	defer prefsMu.Unlock()
	prefs, err := loadPrefs()
	if err != nil {
		return nil, err
	}
	maps.Copy(prefs, in)
	maps.DeleteFunc(prefs, func(_, v string) bool { return v == "" })
	p, err := config.File(prefsFile)
	if err != nil {
		return nil, err
	}
	b, err := json.MarshalIndent(prefs, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return nil, err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, b, config.FileMode); err != nil {
		return nil, err
	}
	return nil, os.Rename(tmp, p)
}

// layoutsChange is what a browser changed: the stages by id, null for one that
// is gone. From names the browser, which need not hear of its own change.
type layoutsChange struct {
	From   string                    `json:"from"`
	Stages map[string]*layouts.Stage `json:"stages"`
}

func (s *Server) putLayouts(r *http.Request) (any, error) {
	in, err := body[layoutsChange](r)
	if err != nil {
		return nil, err
	}
	if err := layouts.Merge(in.Stages); errors.Is(err, layouts.ErrRefused) {
		return nil, badRequest(err.Error())
	} else if err != nil {
		return nil, err
	}
	s.hub.out.send("layouts", in)
	return nil, nil
}

// putTeamOrder saves the order of the real teams, shared with the TUI.
func (s *Server) putTeamOrder(r *http.Request) (any, error) {
	order, err := body[[]string](r)
	if err != nil {
		return nil, err
	}
	if err := config.SaveTeamOrder(order); err != nil {
		return nil, err
	}
	s.hub.mu.Lock()
	s.cfg.TeamOrder = order
	s.hub.mu.Unlock()
	s.hub.out.send("sidebar", s.hub.sidebar())
	return nil, nil
}

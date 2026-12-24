package web

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/mattermost/mattermost/server/public/model"
	"golang.org/x/sync/errgroup"

	"matterbox/internal/effects"
	"matterbox/internal/mm"
	"matterbox/internal/safeterm"
	"matterbox/internal/ui"
)

func (s *Server) composeRoutes() {
	s.api("GET /channels/{id}/commands", s.listCommands)
	s.api("POST /channels/{id}/command", s.runCommand)
	s.api("PUT /drafts", s.putDraft)
	s.api("POST /preview", s.preview)
	s.api("POST /paste", s.paste)
	s.api("POST /grammar", s.grammar)
	s.api("GET /templates", func(*http.Request) (any, error) { return ui.Templates(), nil })
	s.api("PUT /templates", putTemplate)
	s.api("POST /typing", s.typing)
}

type commandView struct {
	Name string `json:"name"`
	Args string `json:"args,omitempty"`
	Desc string `json:"desc,omitempty"`
}

// listCommands are the server's and its plugins' slash commands; the browser
// adds its own.
func (s *Server) listCommands(r *http.Request) (any, error) {
	cmds, err := s.client.AutocompleteCommands(r.Context(), s.hub.commandTeam(r.PathValue("id")))
	if err != nil {
		return nil, err
	}
	out := []commandView{}
	for _, c := range cmds {
		if c.Trigger != "" {
			out = append(out, commandView{Name: c.Trigger, Args: safeterm.Line(c.AutoCompleteHint), Desc: safeterm.Line(c.AutoCompleteDesc)})
		}
	}
	slices.SortFunc(out, func(a, b commandView) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

type commandResult struct {
	Post *postView `json:"post,omitempty"`
	// Text is the server's private answer, as HTML.
	Text string `json:"text,omitempty"`
	Goto string `json:"goto,omitempty"`
}

// runCommand runs a "/command". The ones that just compose a message (/shrug,
// /kaomoji, the text effects) are posted here; everything else is Mattermost's.
func (s *Server) runCommand(r *http.Request) (any, error) {
	in, err := body[newPost](r)
	if err != nil {
		return nil, err
	}
	ctx, channel := r.Context(), r.PathValue("id")
	name, args, ok := ui.ParseSlash(in.Message)
	if !ok {
		return nil, badRequest("not a command")
	}
	if text, ok, err := s.composed(name, args); ok || err != nil {
		if err != nil {
			return nil, err
		}
		p, err := s.sendPost(ctx, channel, in, text)
		if err != nil {
			return nil, err
		}
		v := s.view(ctx, p)
		return commandResult{Post: &v}, nil
	}
	resp, err := s.client.ExecuteCommand(ctx, channel, s.hub.commandTeam(channel), strings.TrimSpace("/"+name+" "+args))
	if err != nil {
		return nil, err
	}
	var out commandResult
	if resp != nil {
		out.Goto = webURL(resp.GotoLocation)
		if resp.ResponseType != model.CommandResponseTypeInChannel && resp.Text != "" {
			out.Text = s.render.message(resp.Text)
		}
	}
	return out, nil
}

// composed is the message a client-side command stands for.
func (s *Server) composed(name, args string) (text string, ok bool, err error) {
	switch name {
	case "shrug":
		return ui.KaomojiMessage(args, shrug), true, nil
	case "kaomoji":
		face, rest := ui.SplitFirstArg(args)
		for _, k := range ui.Kaomojis(s.now().cfg.KaomojiOptions) {
			if strings.EqualFold(k.Name, face) {
				return ui.KaomojiMessage(rest, k.Text), true, nil
			}
		}
		return "", true, badRequest("no kaomoji named " + face)
	}
	for _, e := range effects.All() {
		if e.Name != name {
			continue
		}
		if args = strings.TrimSpace(args); args == "" {
			return "", true, badRequest("usage: /" + name + " <text>")
		}
		return ui.WholeMessageEffect(e.ID, args), true, nil
	}
	return "", false, nil
}

// draftsWait is how long the first answer waits for the drafts.
const draftsWait = 2 * time.Second

type draftView struct {
	ChannelID string `json:"channel_id"`
	RootID    string `json:"root_id,omitempty"`
	Message   string `json:"message"`
	UpdateAt  int64  `json:"update_at,omitempty"`
}

func draftKey(channelID, rootID string) string { return channelID + ":" + rootID }

// keepDraft notes what a draft is now; nil when it is gone.
func (h *hub) keepDraft(key string, d *model.Draft) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.draftMove++
	h.draftMoves[key] = h.draftMove
	if d == nil {
		delete(h.drafts, key)
	} else {
		h.drafts[key] = d
	}
}

// drafts reads the unsent messages the server keeps for the user. The page takes
// away every draft that is not in the answer, so when not all are known in time
// that is nil. What is known comes in an event then, which only adds.
func (s *Server) drafts(ctx context.Context) []draftView {
	whole := make(chan bool, 1)
	go s.hub.within(context.WithoutCancel(ctx), resyncTimeout, func(ctx context.Context) { whole <- s.loadDrafts(ctx) })
	late := func() { s.hub.out.send("drafts", s.hub.draftViews()) }
	select {
	case isWhole := <-whole:
		if isWhole {
			return s.hub.draftViews()
		}
		time.AfterFunc(draftsWait, late) // the page may not listen yet
	case <-time.After(draftsWait):
		go func() { <-whole; late() }()
	}
	return nil
}

func (h *hub) draftViews() []draftView {
	h.mu.RLock()
	defer h.mu.RUnlock()
	out := []draftView{}
	for _, d := range h.drafts {
		if strings.TrimSpace(d.Message) != "" {
			out = append(out, draftView{ChannelID: d.ChannelId, RootID: d.RootId, Message: d.Message, UpdateAt: d.UpdateAt})
		}
	}
	return out
}

// loadDrafts asks every team. isWhole is false when one of them gave no answer.
func (s *Server) loadDrafts(ctx context.Context) (isWhole bool) {
	s.hub.mu.RLock()
	me, teams, start := s.hub.me.Id, slices.Clone(s.hub.teams), s.hub.draftMove
	s.hub.mu.RUnlock()
	lists := make([][]*model.Draft, len(teams))
	var failed atomic.Bool
	var g errgroup.Group
	g.SetLimit(upstreamCalls)
	for i, t := range teams {
		g.Go(func() (err error) {
			if lists[i], err = s.client.GetDrafts(ctx, me, t.Id); err != nil {
				s.log.Warn("load drafts", "team", t.Id, "error", err)
				failed.Store(true)
			}
			return nil // the others go on
		})
	}
	_ = g.Wait()
	known := map[string]*model.Draft{} // a DM's draft comes back under every team
	for _, d := range slices.Concat(lists...) {
		known[draftKey(d.ChannelId, d.RootId)] = d
	}
	s.hub.mu.Lock()
	defer s.hub.mu.Unlock()
	// What changed since the question is newer than the answer.
	for key, move := range s.hub.draftMoves {
		if move <= start {
			continue
		}
		delete(known, key)
		if d := s.hub.drafts[key]; d != nil {
			known[key] = d
		}
	}
	if failed.Load() {
		for key, d := range s.hub.drafts {
			if known[key] == nil {
				known[key] = d
			}
		}
	}
	s.hub.drafts = known
	return !failed.Load()
}

func (s *Server) putDraft(r *http.Request) (any, error) {
	in, err := body[draftView](r)
	if err != nil {
		return nil, err
	}
	key := draftKey(in.ChannelID, in.RootID)
	s.hub.mu.RLock()
	old := s.hub.drafts[key]
	s.hub.mu.RUnlock()
	// Files and a priority that another client gave it are not shown here, but
	// saving the text must not take them away.
	next := &model.Draft{ChannelId: in.ChannelID, RootId: in.RootID, Message: in.Message}
	if old != nil {
		next.FileIds, next.Priority, next.Props = old.FileIds, old.Priority, old.Props
	}
	save := func() error { _, err := s.client.SaveDraft(r.Context(), next); return err }
	if strings.TrimSpace(in.Message) == "" && len(next.FileIds) == 0 {
		next = nil
		save = func() error { return s.client.DeleteDraft(r.Context(), s.hub.self().Id, in.ChannelID, in.RootID) }
	}
	// Noted on both sides of the saving: a list read in between may lack it.
	s.hub.keepDraft(key, next)
	if err := save(); err != nil {
		return nil, err
	}
	s.hub.keepDraft(key, next)
	return nil, nil
}

type textBody struct {
	Text string `json:"text"`
}

func (s *Server) preview(r *http.Request) (any, error) {
	in, err := body[textBody](r)
	if err != nil {
		return nil, err
	}
	return map[string]string{"html": s.render.message(ui.CompileEffects(in.Text))}, nil
}

// paste improves pasted text: a Giphy link becomes the GIF, a box-drawing table
// a markdown one. The text comes back unchanged when there is nothing to do.
func (s *Server) paste(r *http.Request) (any, error) {
	in, err := body[textBody](r)
	if err != nil {
		return nil, err
	}
	if md, ok := ui.ExpandGiphy(r.Context(), s.now().cfg.Giphy, strings.TrimSpace(in.Text)); ok {
		return textBody{Text: md}, nil
	}
	text, _ := ui.PasteTables(in.Text)
	return textBody{Text: text}, nil
}

type grammarMatch struct {
	Offset       int      `json:"offset"` // in UTF-16 units, as JavaScript counts
	Length       int      `json:"length"`
	Message      string   `json:"message"`
	Replacements []string `json:"replacements"`
	Kind         string   `json:"kind"`
}

func (s *Server) grammar(r *http.Request) (any, error) {
	checker := s.now().Grammar
	if checker == nil {
		return nil, unavailable("the grammar check is off (language_tool in the config)")
	}
	in, err := body[textBody](r)
	if err != nil {
		return nil, err
	}
	matches, err := checker.Check(r.Context(), in.Text)
	if err != nil {
		return nil, err
	}
	out := []grammarMatch{}
	for _, m := range matches {
		out = append(out, grammarMatch{Offset: m.Offset, Length: m.Length, Message: m.Message, Replacements: orEmpty(m.Replacements), Kind: m.IssueType})
	}
	return out, nil
}

// putTemplate saves a composer template; an empty body deletes it.
func putTemplate(r *http.Request) (any, error) {
	in, err := body[struct {
		Name string `json:"name"`
		Body string `json:"body"`
	}](r)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(in.Name) == "" {
		return nil, badRequest("a template needs a name")
	}
	return ui.SetTemplate(in.Name, in.Body)
}

func (s *Server) typing(r *http.Request) (any, error) {
	in, err := body[draftView](r)
	if err != nil {
		return nil, err
	}
	s.hub.mu.RLock()
	ws := s.hub.ws
	s.hub.mu.RUnlock()
	// The driver numbers what it sends without a lock of its own.
	s.typingMu.Lock()
	defer s.typingMu.Unlock()
	mm.SendTyping(ws, in.ChannelID, in.RootID)
	return nil, nil
}

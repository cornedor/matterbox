package web

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mattermost/mattermost/server/public/model"

	"matterbox/internal/aisearch"
	"matterbox/internal/safeterm"
	"matterbox/internal/ui"
)

const (
	askSteps     = 32
	askTimeout   = 10 * time.Minute
	askSessions  = 20
	peopleTTL    = 30 * time.Minute
	summaryLimit = 10 * time.Minute
)

func (s *Server) assistantRoutes() {
	s.mux.HandleFunc("POST /api/ask", s.ask)
	s.mux.HandleFunc("POST /api/summary", s.summarize)
}

// conversations keeps the transcript of recent AI searches, so a follow-up
// question can build on the answer.
type conversations struct {
	mu       sync.Mutex
	byID     map[string][]aisearch.Message
	order    []string
	people   map[string]aisearch.Person
	peopleAt time.Time
}

func (c *conversations) get(id string) []aisearch.Message {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.byID[id])
}

func (c *conversations) put(history []aisearch.Message) string {
	id := model.NewId()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.byID == nil {
		c.byID = map[string][]aisearch.Message{}
	}
	c.byID[id] = history
	c.order = append(c.order, id)
	if len(c.order) > askSessions {
		delete(c.byID, c.order[0])
		c.order = c.order[1:]
	}
	return id
}

// ask runs the AI search and streams its steps, then the answer with the
// messages it rests on. follow names the conversation to continue.
func (s *Server) ask(w http.ResponseWriter, r *http.Request) {
	in, err := body[struct {
		Question string `json:"question"`
		Follow   string `json:"follow"`
	}](r)
	if err != nil {
		writeErr(w, err)
		return
	}
	question := strings.TrimSpace(strings.TrimRight(strings.TrimSpace(in.Question), "?"))
	if question == "" {
		writeErr(w, badRequest("ask something"))
		return
	}
	if !s.settings().AskAvailable {
		writeErr(w, unavailable("AI search needs a model (summary.endpoint and summary.model in the config) and the message cache"))
		return
	}
	history := s.asked.get(in.Follow)
	if len(history) == 0 {
		history = []aisearch.Message{{Role: "system", Content: s.askPrompt()}}
	}
	history = append(history, aisearch.Message{Role: "user", Content: question})

	timeout := cmp.Or(time.Duration(s.now().cfg.AISearch.TimeoutMinutes)*time.Minute, askTimeout)
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()
	out := newLines(w)
	out.send(map[string]string{"state": "running"})
	cfg := aisearch.Config{
		Store: s.store, Endpoint: s.now().cfg.Summary.Endpoint, APIKey: s.now().cfg.Summary.APIKey, Model: s.now().cfg.Summary.Model, MaxSteps: cmp.Or(s.now().cfg.AISearch.MaxSteps, askSteps),
		EmbedClient: s.now().Embed, EmbedModel: s.now().cfg.Embeddings.Model, EmbedDim: s.now().cfg.Embeddings.Dim,
	}
	updates := make(chan aisearch.Update, 8)
	go aisearch.Run(ctx, cfg, s.catalog(ctx), history, updates)
	for u := range updates {
		if u.HasStep {
			out.send(map[string]string{"step": safeterm.Line(u.Step.Label()), "result": safeterm.Line(u.Step.Result())})
		}
		if !u.Done {
			continue
		}
		if u.Err != nil {
			s.log.Warn("AI search", "error", u.Err)
			out.fail(u.Err)
			return
		}
		out.send(map[string]any{
			"answer": s.render.answer(u.Answer), "text": u.Answer, "tentative": u.Tentative, "hits": s.locatedHits(ctx, u.Hits), "follow": s.asked.put(u.History),
		})
	}
}

func (s *Server) askPrompt() string {
	var names []string
	s.hub.mu.RLock()
	for _, t := range s.hub.teams {
		names = append(names, cmp.Or(t.DisplayName, t.Name))
	}
	s.hub.mu.RUnlock()
	prompt := s.now().cfg.AISearch.Prompt
	if len(names) > 0 {
		prompt += "\n\nTeams you can search: " + strings.Join(names, ", ") + "."
	}
	return prompt + "\nToday is " + time.Now().Format("Monday, January 2, 2006") + "."
}

// catalog is what the model may look around in: channels, teams and people.
func (s *Server) catalog(ctx context.Context) aisearch.Catalog {
	s.hub.mu.RLock()
	me, teams := s.hub.me.Id, slices.Clone(s.hub.teams)
	channels := make([]*model.Channel, 0, len(s.hub.channels))
	names := make(map[string]string, len(s.hub.people))
	for _, ch := range s.hub.channels {
		channels = append(channels, ch)
	}
	for id, p := range s.hub.people {
		names[id] = p.Username
	}
	s.hub.mu.RUnlock()

	s.asked.mu.Lock()
	people, fresh := s.asked.people, time.Since(s.asked.peopleAt) < peopleTTL
	s.asked.mu.Unlock()
	if !fresh {
		if people = aisearch.ResolvePeople(ctx, s.client, me, channels, s.store); len(people) == 0 {
			people = aisearch.PeopleFromUsernames(names)
		} else {
			s.asked.mu.Lock()
			s.asked.people, s.asked.peopleAt = people, time.Now()
			s.asked.mu.Unlock()
		}
	}
	cat := aisearch.BuildCatalog(me, teams, channels, people)
	if counts, err := s.store.ChannelPostCounts(); err == nil {
		cat = cat.WithVolumes(counts)
	}
	return cat
}

// summarize streams a summary of a channel's last minutes, or of everything
// unread when no channel is given.
func (s *Server) summarize(w http.ResponseWriter, r *http.Request) {
	in, err := body[struct {
		ChannelID string `json:"channel_id"`
		Minutes   int    `json:"minutes"`
		Muted     bool   `json:"muted"`
	}](r)
	if err != nil {
		writeErr(w, err)
		return
	}
	if !s.settings().SummaryAvailable {
		writeErr(w, unavailable("summaries need a model: set summary.endpoint and summary.model in the config"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), summaryLimit)
	defer cancel()
	out := newLines(w)
	out.send(map[string]string{"state": "gathering"})
	transcript, count, err := s.transcript(ctx, in.ChannelID, time.Duration(in.Minutes)*time.Minute, in.Muted)
	if err != nil {
		out.fail(err)
		return
	}
	if count == 0 {
		out.send(map[string]any{"done": true, "count": 0, "html": "<p>There are no messages in this period.</p>"})
		return
	}
	out.send(map[string]any{"state": "thinking", "count": count})
	var answer strings.Builder
	err = ui.StreamSummary(ctx, s.now().cfg.Summary, s.hub.self().Username, transcript, func(content, thinking string) {
		answer.WriteString(content)
		if thinking != "" {
			out.send(map[string]string{"thinking": thinking})
		}
		if content != "" {
			out.send(map[string]string{"html": s.render.answer(ui.SummaryAnswer(answer.String()))})
		}
	})
	if err != nil {
		s.log.Warn("summarize", "error", err)
		out.fail(err)
		return
	}
	text := ui.SummaryAnswer(answer.String())
	out.send(map[string]any{"done": true, "count": count, "html": s.render.answer(text), "text": text})
}

func (s *Server) transcript(ctx context.Context, channelID string, window time.Duration, withMuted bool) (text string, count int, err error) {
	var b strings.Builder
	write := func(posts []*model.Post) (n int) {
		s.learnAuthors(ctx, posts)
		for _, p := range posts {
			if line := ui.SummaryLine(p, map[string]string{p.UserId: s.hub.username(p.UserId)}); line != "" {
				b.WriteString(line + "\n")
				n++
			}
		}
		return n
	}
	if channelID != "" {
		for _, id := range s.hub.sources(channelID) {
			pl, err := s.client.PostsCreatedSince(ctx, id, since(window))
			if err != nil {
				return "", 0, err
			}
			if channelID != id {
				fmt.Fprintf(&b, "\n## %s\n", s.hub.path(id))
			}
			count += write(oldestFirst(pl))
		}
		return b.String(), count, nil
	}
	for _, u := range s.unreadMessages(ctx, withMuted) {
		if len(u.posts) == 0 {
			continue
		}
		fmt.Fprintf(&b, "\n## %s\n", s.hub.path(u.state.ID))
		if len(u.context) > 0 {
			b.WriteString("(earlier context, already read)\n")
			write(u.context)
		}
		b.WriteString("(unread)\n")
		count += write(u.posts)
	}
	return b.String(), count, nil
}

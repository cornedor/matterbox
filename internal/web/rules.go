package web

import (
	"cmp"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mattermost/mattermost/server/public/model"

	"matterbox/internal/config"
	"matterbox/internal/control"
	"matterbox/internal/listen"
)

// The rules of `matterbox listen`: read, tried on messages and written. The
// daemon runs them; the page only asks it to read them again.

func (s *Server) ruleRoutes() {
	s.api("GET /rules", s.getRules)
	s.api("PUT /rules", s.putRules)
	s.api("POST /rules/check", s.checkRule)
	s.api("POST /rules/test", s.testRules)
	s.api("POST /rules/history", s.ruleHistory)
	s.api("PUT /rules/state", s.putRuleState)
}

const (
	historyPosts = 500
	// Each thread a `following` condition asks about is a request to the server.
	historyFollowing = 60
	historyShown     = 25
	mask             = "••••••••" // stands for a saved key, with a sign of which one behind it
)

type ruleView struct {
	Rule map[string]any `json:"rule"`
	// Error is why the rule can't run; the daemon refuses all of them for one.
	Error string    `json:"error,omitempty"`
	Fired int64     `json:"fired"`
	Last  int64     `json:"last,omitempty"`
	Next  time.Time `json:"next,omitzero"`
}

type rulesView struct {
	Rules []ruleView `json:"rules"`
	// Was goes back with a change, so that one made elsewhere isn't overwritten.
	Was string `json:"was"`
	// State is the ledger the rules keep.
	State    map[string]string `json:"state"`
	Daemon   daemonView        `json:"daemon"`
	Remote   bool              `json:"remote"`
	Telegram bool              `json:"telegram"`
}

func (s *Server) getRules(*http.Request) (any, error) {
	cfg, err := config.Load()
	if err != nil {
		return nil, err
	}
	return s.rulesView(cfg, control.VerbStatus)
}

func (s *Server) rulesView(cfg *config.Config, verb string) (v rulesView, err error) {
	v = rulesView{Rules: []ruleView{}, Was: rulesHash(cfg.Rules), State: map[string]string{}, Daemon: askDaemon(cfg, verb), Remote: s.opt.Remote,
		Telegram: cfg.Telegram.BotToken != "" && cfg.Telegram.ChatID != ""}
	for i, r := range cfg.Rules {
		rv := ruleView{}
		if rv.Rule, err = maskRule(r).Plain(); err != nil {
			return v, err
		}
		compiled, err := compileRule(r)
		if err != nil {
			rv.Error = err.Error()
		} else if at, ok := compiled.NextRun(time.Now()); ok {
			rv.Next = at
		}
		name := cmp.Or(r.Name, "rule "+strconv.Itoa(i+1))
		rv.Fired, rv.Last = s.metaNumber(listen.RuleStatKey(name, "count")), s.metaNumber(listen.RuleStatKey(name, "last"))
		v.Rules = append(v.Rules, rv)
	}
	if s.store != nil {
		if v.State, err = s.store.AllState(); err != nil {
			return v, err
		}
	}
	return v, nil
}

func (s *Server) metaNumber(key string) int64 {
	if s.store == nil {
		return 0
	}
	text, _, err := s.store.GetMeta(key)
	if err != nil {
		return 0
	}
	n, _ := strconv.ParseInt(text, 10, 64)
	return n
}

func rulesHash(rules []config.RuleConfig) string {
	b, _ := json.Marshal(rules) // plain structs
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:8])
}

// compileRule checks a rule the way the daemon does, also one that is off.
func compileRule(r config.RuleConfig) (listen.Rule, error) {
	r.Disabled = false
	rules, err := listen.CompileRules(listen.RuleSpecs([]config.RuleConfig{r}))
	if err != nil {
		return listen.Rule{}, err
	}
	return rules[0], nil
}

// isSecretHeader says that a webhook's header holds a key itself, rather than
// the name of a variable with one.
func isSecretHeader(name, value string) bool {
	if value == "" || strings.Contains(value, "$") {
		return false
	}
	name = strings.ToLower(name)
	return slices.ContainsFunc([]string{"auth", "token", "key", "secret", "cookie", "password", "signature"}, func(w string) bool { return strings.Contains(name, w) })
}

var maskKey = []byte(rand.Text())

// masked stands for a key on the page. Two keys look different, or one rule
// could get the key of another that calls the same address.
func masked(value string) string {
	m := hmac.New(sha256.New, maskKey)
	m.Write([]byte(value))
	return mask + " " + hex.EncodeToString(m.Sum(nil)[:4])
}

// maskRule hides the keys in the headers of webhooks.
func maskRule(r config.RuleConfig) config.RuleConfig {
	r.Actions = slices.Clone(r.Actions)
	for i, a := range r.Actions {
		headers := map[string]string{}
		for name, value := range a.Headers {
			if isSecretHeader(name, value) {
				value = masked(value)
			}
			headers[name] = value
		}
		if a.Headers != nil {
			r.Actions[i].Headers = headers
		}
	}
	return r
}

// unmask puts back the keys that were hidden, only for the address they were
// saved with.
func unmask(r *config.RuleConfig, saved []config.RuleConfig) error {
	for _, a := range r.Actions {
	header:
		for name, value := range a.Headers {
			if !strings.HasPrefix(value, mask) {
				continue
			}
			for _, old := range saved {
				for _, o := range old.Actions {
					if o.URL == a.URL && o.Headers[name] != "" && masked(o.Headers[name]) == value {
						a.Headers[name] = o.Headers[name]
						continue header
					}
				}
			}
			return badRequest("Type the value of the header " + name + " again: it was saved for another address")
		}
	}
	return nil
}

// runsOutside says that a rule starts programs or sends messages elsewhere.
func runsOutside(r config.RuleConfig) bool {
	return slices.ContainsFunc(r.Actions, func(a config.RuleActionConfig) bool { return a.Type == "exec" || a.Type == "webhook" })
}

// readRule reads a rule from the page.
func readRule(b []byte, saved []config.RuleConfig) (config.RuleConfig, error) {
	r, err := config.ParseRule(b)
	if err != nil {
		return r, badRequest("This is not a rule: " + err.Error())
	}
	return r, unmask(&r, saved)
}

func (s *Server) putRules(r *http.Request) (any, error) {
	in, err := body[struct {
		Was   string            `json:"was"`
		Rules []json.RawMessage `json:"rules"`
	}](r)
	if err != nil {
		return nil, err
	}
	cfg, err := config.Update(func(cfg *config.Config) error {
		if in.Was != rulesHash(cfg.Rules) {
			return httpError{http.StatusConflict, "The rules changed in the meantime, here or in config.yaml. Load them again"}
		}
		rules := make([]config.RuleConfig, 0, len(in.Rules))
		for i, raw := range in.Rules {
			rule, err := readRule(raw, cfg.Rules)
			if err != nil {
				return err
			}
			name := cmp.Or(rule.Name, "Rule "+strconv.Itoa(i+1))
			isSaved := slices.ContainsFunc(cfg.Rules, func(old config.RuleConfig) bool {
				old.Disabled = rule.Disabled
				return reflect.DeepEqual(old, rule)
			})
			// A rule that was broken already mustn't stand in the way of the rest.
			if _, err := compileRule(rule); err != nil && !rule.Disabled && !isSaved {
				return badRequest(name + ": " + err.Error())
			}
			if s.opt.Remote && runsOutside(rule) && !isSaved {
				return httpError{http.StatusForbidden, name + " runs a program or calls a webhook. With --remote such a rule can only be written in config.yaml"}
			}
			rules = append(rules, rule)
		}
		cfg.Rules = rules
		return nil
	})
	if err != nil {
		return nil, err
	}
	return s.rulesView(cfg, control.VerbReload)
}

// ruleBody is a rule that isn't saved.
func (s *Server) ruleBody(raw json.RawMessage) (config.RuleConfig, error) {
	cfg, err := config.Load()
	if err != nil {
		return config.RuleConfig{}, err
	}
	return readRule(raw, cfg.Rules)
}

func (s *Server) checkRule(r *http.Request) (any, error) {
	in, err := body[json.RawMessage](r)
	if err != nil {
		return nil, err
	}
	rule, err := s.ruleBody(in)
	if err == nil {
		var compiled listen.Rule
		if compiled, err = compileRule(rule); err == nil {
			at, _ := compiled.NextRun(time.Now())
			return struct {
				Next time.Time `json:"next,omitzero"`
			}{at}, nil
		}
	}
	return map[string]string{"error": err.Error()}, nil
}

// engine evaluates rules without a daemon: nothing it does here runs an action.
func (s *Server) engine(cfg *config.Config, rules []config.RuleConfig) (*listen.Engine, error) {
	if s.store == nil {
		return nil, unavailable("rules are tried on the message cache, and there is none")
	}
	compiled, err := listen.CompileRules(listen.RuleSpecs(rules))
	if err != nil {
		return nil, badRequest(err.Error())
	}
	is := func(b *bool) bool { return b != nil && *b }
	return listen.New(s.client, s.store, nil, nil, s.hub.self(), listen.Options{
		ServerURL: cfg.ServerURL, NotifyOnMention: is(cfg.Listen.NotifyOnMention), NotifyDMs: is(cfg.Listen.NotifyDMs), Rules: compiled,
	}, log.New(io.Discard, "", 0)), nil
}

// probeOf describes a message to the rules the way the daemon gets it.
func (s *Server) probeOf(p *model.Post) listen.ProbeSpec {
	spec := listen.ProbeSpec{Post: p, ChannelID: p.ChannelId, Author: s.hub.username(p.UserId), At: time.UnixMilli(p.CreateAt)}
	if ch, ok := s.hub.channel(p.ChannelId); ok {
		spec.Channel, spec.ChannelType, spec.TeamID = ch.DisplayName, typeWords[ch.Type], ch.TeamId
		spec.Team = s.hub.teamName(ch.TeamId)
	}
	return spec
}

var typeWords = map[model.ChannelType]string{model.ChannelTypeOpen: "public", model.ChannelTypePrivate: "private", model.ChannelTypeDirect: "dm", model.ChannelTypeGroup: "group"}

// teamName is a team's name in URLs, which the rules match on.
func (h *hub) teamName(id string) string {
	h.mu.RLock()
	defer h.mu.RUnlock()
	for _, t := range h.teams {
		if t.Id == id {
			return t.Name
		}
	}
	return ""
}

type probe struct {
	Post        string `json:"post"` // a message that exists; the rest describes one that doesn't
	Kind        string `json:"kind"`
	Message     string `json:"message"`
	Channel     string `json:"channel"`
	ChannelType string `json:"channel_type"`
	Team        string `json:"team"`
	Author      string `json:"author"`
	FromMe      bool   `json:"from_me"`
	Bot         bool   `json:"bot"`
	HasFile     bool   `json:"has_file"`
	Thread      bool   `json:"thread"`
	Following   bool   `json:"following"`
	Emoji       string `json:"emoji"`
	Reactor     string `json:"reactor"`
	At          int64  `json:"at"`
}

type verdict struct {
	Rule    string   `json:"rule"`
	Actions []string `json:"actions"`
	Matched bool     `json:"matched"`
	// Skipped is a rule for another kind of event.
	Skipped bool `json:"skipped,omitempty"`
	// Why names the first condition that failed.
	Why string `json:"why,omitempty"`
	// Gate is a limit that holds the rule back although it matches.
	Gate string `json:"gate,omitempty"`
	// Unreached is a rule behind one that matched and stops the rest.
	Unreached bool `json:"unreached,omitempty"`
}

// testRules tells for every rule what it would do with a message. Rules in the
// request are tried instead of the saved ones.
func (s *Server) testRules(r *http.Request) (any, error) {
	in, err := body[struct {
		Rules []json.RawMessage `json:"rules"`
		Probe probe             `json:"probe"`
	}](r)
	if err != nil {
		return nil, err
	}
	cfg, err := config.Load()
	if err != nil {
		return nil, err
	}
	rules := cfg.Rules
	if in.Rules != nil {
		rules = nil
		for _, raw := range in.Rules {
			rule, err := readRule(raw, cfg.Rules)
			if err != nil {
				return nil, err
			}
			rules = append(rules, rule)
		}
	}
	p := in.Probe
	if !listen.ValidEventKind(p.Kind) {
		return nil, badRequest("no such event: " + p.Kind)
	}
	if p.ChannelType != "" && !listen.ValidChannelType(p.ChannelType) {
		return nil, badRequest("no such kind of channel: " + p.ChannelType)
	}
	spec := listen.ProbeSpec{Message: p.Message, Channel: p.Channel, ChannelType: p.ChannelType, Team: p.Team, Author: p.Author, FromMe: p.FromMe, Bot: p.Bot, HasFile: p.HasFile, Thread: p.Thread}
	if p.Post != "" {
		post, err := s.client.Post(r.Context(), p.Post)
		if err != nil {
			return nil, err
		}
		s.learnAuthors(r.Context(), []*model.Post{post})
		spec = s.probeOf(post)
	}
	spec.Kind, spec.Emoji, spec.Reactor, spec.Following = p.Kind, p.Emoji, p.Reactor, p.Following
	if p.At > 0 {
		spec.At = time.UnixMilli(p.At)
	}
	eng, err := s.engine(cfg, rules)
	if err != nil {
		return nil, err
	}
	out, isStopped := []verdict{}, false
	for _, ex := range eng.Explain(spec) {
		out = append(out, verdict{Rule: ex.Rule, Actions: ex.Actions, Matched: ex.Matched, Skipped: ex.Skipped, Why: ex.Why, Gate: ex.Gate, Unreached: isStopped})
		isStopped = isStopped || ex.Matched && ex.Stop && ex.Gate == ""
	}
	return out, nil
}

type matchedPost struct {
	ID      string `json:"id"`
	At      int64  `json:"at"`
	Author  string `json:"author"`
	Channel string `json:"channel"`
	Text    string `json:"text"`
}

type historyView struct {
	Tried int   `json:"tried"`
	Since int64 `json:"since,omitempty"`
	Count int   `json:"count"`
	// Matches are the latest that matched, newest first.
	Matches []matchedPost `json:"matches"`
	// Why counts the condition that stopped each of the others.
	Why map[string]int `json:"why"`
}

// ruleHistory tries a rule on the latest messages in the cache, to see what it
// would have done before it is let loose.
func (s *Server) ruleHistory(r *http.Request) (any, error) {
	raw, err := body[json.RawMessage](r)
	if err != nil {
		return nil, err
	}
	rule, err := s.ruleBody(raw)
	if err != nil {
		return nil, err
	}
	rule.Disabled = false
	eng, err := s.engine(s.now().cfg, []config.RuleConfig{rule})
	if err != nil {
		return nil, err
	}
	limit := historyPosts
	if usesFollowing(rule.Match) {
		limit = historyFollowing
	}
	posts, err := s.store.RecentForChannels(s.hub.memberOf(), limit, false)
	if err != nil {
		return nil, err
	}
	posts = slices.DeleteFunc(posts, func(p *model.Post) bool { return p.IsSystemMessage() })
	slices.SortFunc(posts, func(a, b *model.Post) int { return cmp.Compare(b.CreateAt, a.CreateAt) })
	s.learnAuthors(r.Context(), posts)
	v := historyView{Tried: len(posts), Matches: []matchedPost{}, Why: map[string]int{}}
	for _, p := range posts {
		if err := r.Context().Err(); err != nil {
			return nil, err
		}
		v.Since = p.CreateAt
		ex := eng.Explain(s.probeOf(p))
		switch {
		case len(ex) == 0:
			return nil, errors.New("the rule could not be tried")
		case ex[0].Skipped:
			return nil, badRequest("Only a rule for new messages can be tried on old ones")
		case !ex[0].Matched:
			v.Why[ex[0].Why]++
			continue
		}
		v.Count++
		if len(v.Matches) < historyShown {
			v.Matches = append(v.Matches, matchedPost{ID: p.Id, At: p.CreateAt, Author: s.hub.username(p.UserId), Channel: s.hub.path(p.ChannelId), Text: firstLine(p)})
		}
	}
	return v, nil
}

func usesFollowing(m config.RuleMatchConfig) bool {
	return m.Following != nil || m.Not != nil && usesFollowing(*m.Not)
}

// memberOf are the ids of the channels the account is in.
func (h *hub) memberOf() []string {
	h.mu.RLock()
	defer h.mu.RUnlock()
	ids := make([]string, 0, len(h.members))
	for id := range h.members {
		if h.channels[id] != nil {
			ids = append(ids, id)
		}
	}
	return ids
}

const firstLineRunes = 200

func firstLine(p *model.Post) string {
	text := p.Message
	for _, a := range p.Attachments() {
		text = cmp.Or(text, a.Text, a.Title, a.Pretext, a.Fallback)
	}
	line, _, _ := strings.Cut(strings.TrimSpace(text), "\n")
	if r := []rune(line); len(r) > firstLineRunes {
		line = string(r[:firstLineRunes]) + "…"
	}
	return line
}

// putRuleState changes a value the rules remember; null forgets it.
func (s *Server) putRuleState(r *http.Request) (any, error) {
	in, err := body[struct {
		Key   string  `json:"key"`
		Value *string `json:"value"`
	}](r)
	if err != nil {
		return nil, err
	}
	if s.store == nil {
		return nil, unavailable("there is no message cache")
	}
	if in.Key == "" {
		return nil, badRequest("which value?")
	}
	if in.Value == nil {
		err = s.store.DeleteState(in.Key)
	} else {
		err = s.store.SetState(in.Key, *in.Value)
	}
	if err != nil {
		return nil, err
	}
	return s.store.AllState()
}

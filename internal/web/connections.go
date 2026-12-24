package web

import (
	"cmp"
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"matterbox/internal/chat"
	"matterbox/internal/config"
	"matterbox/internal/control"
	"matterbox/internal/forge"
	"matterbox/internal/telegram"
)

// Setting up an outside system: a connection is tried with what is typed,
// before anything is saved.

func (s *Server) connectionRoutes() {
	s.api("GET /connections/suggest", s.suggest)
	s.api("POST /connections/{name}/test", s.testConnection)
	s.api("POST /connections/telegram/hello", s.telegramHello)
}

const (
	testTimeout = 20 * time.Second
	tokenSoon   = 30 * 24 * time.Hour // a token that ends within this gets a warning
	suggestHits = 300
)

// testView is how a connection did. A server that says no is an answer here and
// not a failed request.
type testView struct {
	OK bool `json:"ok"`
	// Who is the account, bot or model that answered.
	Who      string   `json:"who,omitempty"`
	Detail   string   `json:"detail,omitempty"`
	Warnings []string `json:"warnings,omitempty"`
	// Choices are what the next step can pick from: projects, models, chats.
	Choices []choice `json:"choices,omitempty"`
	Error   string   `json:"error,omitempty"`
	Hint    string   `json:"hint,omitempty"`
}

var testers = map[string]func(*Server, context.Context, *config.Config) (testView, error){
	"jira": (*Server).testJira, "gitlab": (*Server).testGitLab, "github": (*Server).testGitHub, "telegram": (*Server).testTelegram,
	"summary": (*Server).testModel, "embeddings": (*Server).testEmbeddings, "language_tool": (*Server).testGrammar,
}

// typed is the config with the settings of the request, unsaved.
func (s *Server) typed(r *http.Request) (*config.Config, error) {
	in, err := body[map[string]any](r)
	if err != nil {
		return nil, err
	}
	cfg, err := config.Load()
	if err != nil {
		return nil, err
	}
	return cfg, s.change(in)(cfg)
}

func (s *Server) testConnection(r *http.Request) (any, error) {
	test, ok := testers[r.PathValue("name")]
	if !ok {
		return nil, notFound("no such connection")
	}
	cfg, err := s.typed(r)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(r.Context(), testTimeout)
	defer cancel()
	v, err := test(s, ctx, cfg)
	if err != nil {
		v.Error, v.Hint = err.Error(), cmp.Or(networkHint(err), v.Hint)
		return v, nil
	}
	v.OK, v.Hint = true, ""
	return v, nil
}

// networkHint says in plain words why a server could not be reached; "" when it
// answered.
func networkHint(err error) string {
	var dns *net.DNSError
	var cert *x509.UnknownAuthorityError
	var host x509.HostnameError
	switch {
	case errors.As(err, &dns):
		return "There is no server with this name. Check the address for a typo; a server inside a company network may need the VPN."
	case errors.Is(err, syscall.ECONNREFUSED):
		return "Nothing answers at this address and port. Is the server running?"
	case errors.As(err, &cert), errors.As(err, &host):
		return "This machine doesn't trust the server's certificate."
	case errors.Is(err, context.DeadlineExceeded):
		return "The server took too long. It may be starting up, or only be reachable over the VPN."
	}
	return ""
}

func (s *Server) connect(cfg *config.Config) (Services, error) {
	if s.opt.Connect == nil {
		return Services{}, unavailable("connections can't be tested here")
	}
	return s.opt.Connect(cfg), nil
}

func (s *Server) testJira(ctx context.Context, cfg *config.Config) (testView, error) {
	sv, err := s.connect(cfg)
	if err != nil {
		return testView{}, err
	}
	if !sv.Jira.Enabled() {
		return testView{Hint: "Jira needs all three: the address, your email and a token."}, errors.New("not complete yet")
	}
	v := testView{Hint: "Check that the email is the one you sign in to Atlassian with, and that the token was copied whole. A token with scopes doesn't work here: make a classic one."}
	me, err := sv.Jira.Myself(ctx)
	if err != nil {
		if strings.Contains(err.Error(), "not found") {
			v.Hint = "There is no Jira at this address. Copy it from the browser, up to and including .atlassian.net."
		}
		return v, err
	}
	v.Who = me.DisplayName
	projects, err := sv.Jira.Projects(ctx)
	if err != nil {
		v.Warnings = append(v.Warnings, "The list of projects did not load: "+err.Error())
	}
	v.Choices = choices(projects)
	return v, nil
}

// whoami is a code host that can say whose token it has.
type whoami interface {
	Whoami(ctx context.Context) (forge.Account, error)
}

func (s *Server) forgeNamed(cfg *config.Config, name string) (forge.Provider, error) {
	sv, err := s.connect(cfg)
	if err != nil {
		return nil, err
	}
	for _, f := range sv.Forges {
		if f.Name() == name {
			return f, nil
		}
	}
	return nil, errors.New(name + " is not available here")
}

func (s *Server) testGitLab(ctx context.Context, cfg *config.Config) (testView, error) {
	f, err := s.forgeNamed(cfg, "GitLab")
	if err != nil {
		return testView{}, err
	}
	if !f.Enabled() {
		return testView{Hint: "GitLab needs an address and a token. With glab signed in to this address you can leave the token empty."}, errors.New("not complete yet")
	}
	v := testView{Hint: "Check that the token was copied whole, hasn't expired, and has the read_api or api scope."}
	who, err := f.(whoami).Whoami(ctx)
	if err != nil {
		if toolToken("gitlab.token", cfg) != "" && cfg.GitLab.Token == "" && envSet(secrets["gitlab.token"].env) == "" {
			v.Hint = "This is the token of glab. Sign in again with glab auth login and choose Token: a sign-in through the browser doesn't work here."
		}
		var se *forge.StatusErr
		if errors.As(err, &se) && se.Code == http.StatusNotFound {
			v.Hint = "There is no GitLab at this address. Use only the first part, as in https://gitlab.com."
		}
		return v, err
	}
	v.Who = account(who)
	has := func(scope string) bool { return slices.Contains(who.Scopes, scope) }
	switch {
	case who.Scopes == nil:
	case has("api"):
		v.Detail = "The token can read, comment, approve and merge."
	case has("read_api"):
		v.Detail = "The token can read."
		v.Warnings = append(v.Warnings, "To comment, approve or merge from here, the token needs the api scope.")
	default:
		v.Warnings = append(v.Warnings, "The token has neither read_api nor api, so merge requests won't load.")
	}
	if left := time.Until(who.Expires); !who.Expires.IsZero() && left < tokenSoon {
		v.Warnings = append(v.Warnings, "The token stops working on "+who.Expires.Format("2 January 2006")+".")
	}
	return v, nil
}

func (s *Server) testGitHub(ctx context.Context, cfg *config.Config) (testView, error) {
	f, err := s.forgeNamed(cfg, "GitHub")
	if err != nil {
		return testView{}, err
	}
	if !f.AutoFetch() {
		return testView{Detail: "Without a token matterbox reads public repositories, 60 requests an hour, and can't show a status in the messages."}, nil
	}
	who, err := f.(whoami).Whoami(ctx)
	if err != nil {
		return testView{Hint: "Check that the token was copied whole and hasn't expired."}, err
	}
	return testView{Who: account(who)}, nil
}

func account(a forge.Account) string {
	if a.Name == "" || a.Name == a.Login {
		return "@" + a.Login
	}
	return a.Name + " (@" + a.Login + ")"
}

func (s *Server) telegram(cfg *config.Config) *telegram.Client {
	if s.opt.TelegramBase != "" {
		return telegram.NewWithBase(cfg.Telegram.BotToken, s.opt.TelegramBase)
	}
	return telegram.New(cfg.Telegram.BotToken)
}

func (s *Server) testTelegram(ctx context.Context, cfg *config.Config) (testView, error) {
	if cfg.Telegram.BotToken == "" {
		return testView{Hint: "Paste the token BotFather gave you."}, errors.New("not complete yet")
	}
	tg := s.telegram(cfg)
	me, err := tg.Me(ctx)
	if err != nil {
		return testView{Hint: "Copy the whole token from BotFather: numbers, a colon and a long code."}, err
	}
	v := testView{Who: "@" + me.Username}
	// Two readers of one bot's messages push each other out, so a running
	// daemon is left alone.
	if askDaemon(cfg, control.VerbStatus).IsRunning && cfg.Telegram.BotToken == s.now().cfg.Telegram.BotToken {
		v.Detail = "matterbox listen is reading this bot's messages, so the chats can't be listed."
		return v, nil
	}
	updates, err := tg.GetUpdates(ctx, 0, 0)
	if err != nil {
		v.Warnings = append(v.Warnings, "The bot's messages can't be read: another program is probably using this bot.")
		return v, nil
	}
	for _, u := range slices.Backward(updates) {
		if u.Message == nil {
			continue
		}
		c := choice{ID: fmt.Sprint(u.Message.Chat.ID), Name: u.Message.Chat.Title}
		if from := u.Message.From; c.Name == "" && from != nil {
			c.Name = strings.TrimSpace(from.FirstName + " @" + from.Username)
		}
		if !slices.ContainsFunc(v.Choices, func(o choice) bool { return o.ID == c.ID }) {
			v.Choices = append(v.Choices, c)
		}
	}
	return v, nil
}

func (s *Server) telegramHello(r *http.Request) (any, error) {
	cfg, err := s.typed(r)
	if err != nil {
		return nil, err
	}
	if cfg.Telegram.BotToken == "" || cfg.Telegram.ChatID == "" {
		return nil, badRequest("Telegram needs a token and a chat first")
	}
	if err := s.telegram(cfg).SendMessage(r.Context(), cfg.Telegram.ChatID, "matterbox can reach you here. Notifications of the rules you set up will arrive in this chat."); err != nil {
		return testView{Error: err.Error(), Hint: "A bot can't write first: open the chat with it in Telegram, press Start, and try again."}, nil
	}
	return testView{OK: true}, nil
}

func (s *Server) testModel(ctx context.Context, cfg *config.Config) (testView, error) {
	models, err := chat.New(cfg.Summary.Endpoint, cfg.Summary.APIKey, cfg.Summary.Model).Models(ctx)
	if err != nil {
		return testView{Hint: "The address has to be that of a server with an OpenAI-compatible API. A hosted one also needs a key."}, err
	}
	v := testView{Who: cfg.Summary.Model}
	for _, m := range models {
		v.Choices = append(v.Choices, choice{ID: m, Name: m})
	}
	if len(models) > 0 && !slices.Contains(models, cfg.Summary.Model) {
		v.Warnings = append(v.Warnings, "The server doesn't list the model "+cfg.Summary.Model+". Pick one of its own.")
	}
	return v, nil
}

func (s *Server) testEmbeddings(ctx context.Context, cfg *config.Config) (testView, error) {
	sv, err := s.connect(cfg)
	if err != nil {
		return testView{}, err
	}
	if sv.Embed == nil {
		return testView{Hint: "It needs an address and a model."}, errors.New("not complete yet")
	}
	vec, err := sv.Embed.EmbedOne(ctx, "hello")
	if err != nil {
		return testView{Hint: "This needs a server that runs an embedding model, not the one that writes summaries."}, err
	}
	return testView{Who: cfg.Embeddings.Model, Detail: fmt.Sprintf("The model answers with %d numbers per message.", len(vec))}, nil
}

func (s *Server) testGrammar(ctx context.Context, cfg *config.Config) (testView, error) {
	on := true
	cfg.LanguageTool.Enabled = &on // it is tried before it is turned on
	sv, err := s.connect(cfg)
	if err != nil {
		return testView{}, err
	}
	found, err := sv.Grammar.Check(ctx, "This are a test.")
	if err != nil {
		return testView{Hint: "The address ends in /v2. LanguageTool has to run somewhere: on this machine, or a server you may use."}, err
	}
	v := testView{Who: "LanguageTool"}
	if len(found) > 0 {
		v.Detail = "It found the mistake in “This are a test.”"
	}
	return v, nil
}

// suggestion is a value for a setting that the messages point to, with how
// often they do.
type suggestion struct {
	Value string `json:"value"`
	Count int    `json:"count"`
}

type suggestView struct {
	Email    string       `json:"email"`
	Jira     []suggestion `json:"jira"`
	Projects []suggestion `json:"projects"`
	GitLab   []suggestion `json:"gitlab"`
}

var (
	jiraLink   = regexp.MustCompile(`https://([\w-]+\.atlassian\.net)(?:/browse/([A-Z][A-Z0-9_]+)-\d+)?`)
	gitlabLink = regexp.MustCompile(`(https?://[\w.-]+(?::\d+)?)/[\w./-]+/-/(?:merge_requests|issues|pipelines)/\d+`)
)

// suggest looks for links to Jira and GitLab in the cached messages, so their
// addresses don't have to be typed.
func (s *Server) suggest(*http.Request) (any, error) {
	v := suggestView{Email: s.hub.self().Email}
	hosts, projects, gitlabs := map[string]int{}, map[string]int{}, map[string]int{}
	if s.store != nil {
		seen := map[string]bool{}
		for _, word := range []string{"atlassian.net", "merge_requests"} {
			hits, err := s.store.Search(word, nil, suggestHits, 0)
			if err != nil {
				return nil, err
			}
			for _, h := range hits {
				if seen[h.Match.Id] {
					continue
				}
				seen[h.Match.Id] = true
				for _, m := range jiraLink.FindAllStringSubmatch(h.Match.Message, -1) {
					hosts["https://"+m[1]]++
					if m[2] != "" {
						projects[m[2]]++
					}
				}
				for _, m := range gitlabLink.FindAllStringSubmatch(h.Match.Message, -1) {
					gitlabs[m[1]]++
				}
			}
		}
	}
	v.Jira, v.Projects, v.GitLab = mostCommon(hosts), mostCommon(projects), mostCommon(gitlabs)
	return v, nil
}

func mostCommon(counts map[string]int) []suggestion {
	out := make([]suggestion, 0, len(counts))
	for v, n := range counts {
		out = append(out, suggestion{v, n})
	}
	slices.SortFunc(out, func(a, b suggestion) int { return cmp.Or(b.Count-a.Count, strings.Compare(a.Value, b.Value)) })
	return out[:min(len(out), 8)]
}

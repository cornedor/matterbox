package cli

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"matterbox/internal/config"
	"matterbox/internal/demo"
	"matterbox/internal/embed"
	"matterbox/internal/forge"
	"matterbox/internal/forge/github"
	"matterbox/internal/forge/gitlab"
	"matterbox/internal/jira"
	"matterbox/internal/languagetool"
	"matterbox/internal/mm"
	"matterbox/internal/opener"
	"matterbox/internal/store"
	"matterbox/internal/ui"
	"matterbox/internal/web"
)

const (
	webAddr        = "127.0.0.1:8485"
	demoAddr       = "127.0.0.1:8486" // so the demo runs next to the real one
	webTokenFile   = "web_token"
	grammarTimeout = 10 * time.Second
)

type webFlags struct {
	listen web.Listen
	hosts  []string
	noOpen bool
	demo   bool
}

func newWebCmd() *cobra.Command {
	var f webFlags
	cmd := &cobra.Command{
		Use:   "web",
		Short: "Open matterbox in the browser",
		Long: "Serve matterbox as a web page and open it in the browser. It uses the same\n" +
			"login, config and message cache as the terminal UI, and both can run at once.\n\n" +
			"The page acts as you on Mattermost, so it listens on this machine only and\n" +
			"asks for the token in the URL it prints. The token stays the same between\n" +
			"runs; delete " + webTokenFile + " in the config directory for a new one.\n\n" +
			"  matterbox web\n" +
			"  matterbox web --demo                 # a made-up company, no account needed\n" +
			"  matterbox web --addr 0.0.0.0:8485 --remote --cert host.pem --key host.key \\\n" +
			"      --host chat.example.com          # reachable from other machines",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			if f.demo && !cmd.Flags().Changed("addr") {
				f.listen.Addr = demoAddr
			}
			return runWeb(ctx, f)
		},
	}
	cmd.Flags().StringVar(&f.listen.Addr, "addr", webAddr, "address to listen on (with --demo "+demoAddr+")")
	cmd.Flags().BoolVar(&f.listen.Remote, "remote", false, "allow an address other machines can reach (needs --cert and --key)")
	cmd.Flags().StringVar(&f.listen.CertFile, "cert", "", "TLS certificate file")
	cmd.Flags().StringVar(&f.listen.KeyFile, "key", "", "TLS key file")
	cmd.Flags().StringSliceVar(&f.hosts, "host", nil, "extra host name the page is opened under (repeatable)")
	cmd.Flags().BoolVar(&f.noOpen, "no-open", false, "only print the URL, don't open the browser")
	cmd.Flags().BoolVar(&f.demo, "demo", false, "run on a made-up company in memory instead of your account")
	return cmd
}

func runWeb(ctx context.Context, f webFlags) error {
	var opt web.Options
	var err error
	if f.demo {
		var cleanup func()
		if opt, cleanup, err = demoOptions(); cleanup != nil {
			defer cleanup()
		}
	} else {
		opt, err = accountOptions()
	}
	if err != nil {
		return err
	}
	if opt.Store != nil {
		defer opt.Store.Close()
	}
	if opt.Keys, err = ui.KeybindingsList(opt.Config); err != nil {
		return err
	}
	if opt.Token, err = webToken(); err != nil {
		return err
	}
	opt.Remote = f.listen.Remote
	opt.Version, opt.AllowedHosts = versionName(readBuildStamp()), f.hosts
	opt.Log = slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))
	if host, _, err := net.SplitHostPort(f.listen.Addr); err == nil && host != "" {
		opt.AllowedHosts = append(opt.AllowedHosts, host)
	}
	if host, _, err := net.SplitHostPort(f.listen.Addr); err == nil && len(f.hosts) == 0 && isAnyAddress(host) {
		return fmt.Errorf("%s is every address of this machine: pass --host with the name you open the page under", f.listen.Addr)
	}
	srv, err := web.New(ctx, opt)
	if err != nil {
		return err
	}
	err = web.Serve(ctx, f.listen, srv, func(addr net.Addr) {
		fmt.Println("matterbox is on", webURL(f, addr, "token", opt.Token))
		fmt.Println("Press ctrl+c to stop.")
		if f.noOpen {
			return
		}
		if err := opener.Open(webURL(f, addr, "launch", srv.LaunchCode())); err != nil {
			fmt.Fprintln(os.Stderr, "matterbox: could not open the browser:", err)
		}
	})
	if errors.Is(err, syscall.EADDRINUSE) {
		return fmt.Errorf("%s is in use: matterbox web may already be running; pass --addr for another port", f.listen.Addr)
	}
	return err
}

func isAnyAddress(host string) bool {
	ip := net.ParseIP(host)
	return host == "" || ip != nil && ip.IsUnspecified()
}

// webURL is the address of the page, with the parameter that signs the browser in.
func webURL(f webFlags, addr net.Addr, key, value string) string {
	u := url.URL{Scheme: "http", Host: addr.String(), Path: "/", RawQuery: url.Values{key: {value}}.Encode()}
	if f.listen.CertFile != "" {
		u.Scheme = "https"
	}
	if len(f.hosts) > 0 {
		_, port, _ := net.SplitHostPort(addr.String())
		name := f.hosts[0]
		if host, _, err := net.SplitHostPort(name); err == nil {
			name = host
		}
		u.Host = net.JoinHostPort(strings.Trim(name, "[]"), port)
	}
	return u.String()
}

// webToken returns the secret the browser signs in with. It is kept between
// runs, so an open tab and a bookmark survive a restart.
func webToken() (string, error) {
	p, err := config.File(webTokenFile)
	if err != nil {
		return "", err
	}
	b, err := os.ReadFile(p)
	if token := strings.TrimSpace(string(b)); err == nil && token != "" {
		return token, nil
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	token := rand.Text()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return "", err
	}
	return token, os.WriteFile(p, []byte(token+"\n"), 0o600)
}

func accountOptions() (web.Options, error) {
	cfg, client, err := dial()
	if err != nil {
		return web.Options{}, err
	}
	return web.Options{Client: client, Config: cfg, Store: openWebStore(cfg), Services: services(cfg), Connect: services}, nil
}

// services are the outside systems cfg sets up.
func services(cfg *config.Config) web.Services {
	opt := web.Services{Jira: jiraClient(cfg), Forges: forges(cfg)}
	if e := cfg.Embeddings; e.Endpoint != "" && e.Model != "" {
		opt.Embed = embed.New(e.Endpoint, e.APIKey, e.Model, e.Dim)
	}
	if cfg.LanguageToolEnabled() {
		picky := cfg.LanguageTool.Picky != nil && *cfg.LanguageTool.Picky
		opt.Grammar = languagetool.New(cfg.LanguageTool.ServerURL, cfg.LanguageTool.Language, picky, grammarTimeout)
	}
	return opt
}

// openWebStore opens the message cache; without it the page works, but has no
// search or history.
func openWebStore(cfg *config.Config) *store.Store {
	p, err := store.DefaultPath()
	if err == nil {
		var opts []store.Option
		if days := cfg.Search.RecencyHalfLifeDays; days > 0 {
			opts = append(opts, store.WithRecencyHalfLife(time.Duration(days*float64(24*time.Hour))))
		}
		var st *store.Store
		if st, err = store.Open(p, opts...); err == nil {
			return st
		}
	}
	fmt.Fprintln(os.Stderr, "matterbox: no message cache, so no search:", err)
	return nil
}

func jiraClient(cfg *config.Config) *jira.Client {
	j := jira.Config{BaseURL: cfg.Jira.BaseURL, Email: cfg.Jira.Email, APIToken: cfg.Jira.APIToken, Projects: cfg.Jira.Projects, StoryPointsField: cfg.Jira.StoryPointsField}
	if token := os.Getenv("JIRA_API_TOKEN"); token != "" {
		j.APIToken = token
	}
	return jira.New(j)
}

// forges are the code hosts, their tokens found where the terminal UI finds them.
func forges(cfg *config.Config) []forge.Provider {
	gl := gitlab.Config{BaseURL: cfg.GitLab.BaseURL, Token: cfg.GitLab.Token}
	if token := os.Getenv("GITLAB_TOKEN"); token != "" {
		gl.Token = token
	}
	if host := forge.HostOf(forge.NormalizeBaseURL(gl.BaseURL)); gl.Token == "" && host != "" {
		gl.Token = gitlab.TokenFromGlab(host)
	}
	gh := github.Config{BaseURL: cfg.GitHub.BaseURL, Token: cfg.GitHub.Token}
	base := gh.BaseURL
	if base == "" {
		base = github.DefaultBaseURL
	}
	gh.Token, _ = github.ResolveToken(gh.Token, forge.HostOf(forge.NormalizeBaseURL(base)))
	return []forge.Provider{gitlab.New(gl), github.New(gh)}
}

// demoOptions starts the demo company, with a config directory of its own so
// that nothing touches the user's settings.
func demoOptions() (web.Options, func(), error) {
	dir, err := os.MkdirTemp("", "matterbox-demo-")
	if err != nil {
		return web.Options{}, nil, err
	}
	srv, err := demo.Start(demo.Options{Live: true})
	if err != nil {
		_ = os.RemoveAll(dir)
		return web.Options{}, nil, err
	}
	cleanup := func() {
		srv.Close()
		_ = os.RemoveAll(dir)
	}
	if err := os.Setenv(config.DirEnv, dir); err != nil {
		return web.Options{}, cleanup, err
	}
	cfg, err := config.Load()
	if err != nil {
		return web.Options{}, cleanup, err
	}
	srv.Configure(cfg)
	if err := config.Save(cfg); err != nil { // the settings change the file
		return web.Options{}, cleanup, err
	}
	connect := func(cfg *config.Config) web.Services {
		sv := services(cfg)
		sv.Forges = []forge.Provider{srv.Forge}
		return sv
	}
	opt := web.Options{Client: mm.New(srv.URL, demo.Token), Config: cfg, Store: openWebStore(cfg), Demo: true, Services: connect(cfg), Connect: connect, TelegramBase: srv.URL + "/telegram"}
	if opt.Store != nil {
		// The demo starts with a history, so search works from the first minute.
		err = opt.Store.UpsertMany(srv.Posts())
	}
	return opt, cleanup, err
}

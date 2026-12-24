// Package web serves matterbox in a browser: a JSON API over internal/mm and
// the message cache, live events over SSE, and an embedded frontend that needs
// no build step (static/).
//
// It is a front-end for one person on their own machine: it acts on Mattermost
// with the saved login, so it listens on loopback unless told otherwise (Serve).
package web

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	stdembed "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	adfweb "github.com/cornedor/adf/web"
	"github.com/mattermost/mattermost/server/public/model"

	"matterbox/internal/config"
	"matterbox/internal/mm"
	"matterbox/internal/store"
	"matterbox/internal/ui"
)

//go:embed all:static
var staticFS stdembed.FS

const (
	apiTimeout   = 90 * time.Second
	maxBody      = 8 << 20
	gzipMinBytes = 1024
	tokenCookie  = "matterbox_token"
	// Browsers share cookies between ports, so the demo has its own: opening
	// it must not sign the browser out of the real page.
	demoCookie = "matterbox_demo_token"
	// tokenCookieAge keeps a browser signed in for a year, in seconds.
	tokenCookieAge = 365 * 24 * 60 * 60
)

// Options configure a Server.
type Options struct {
	Client *mm.Client
	Config *config.Config
	// Store is the local message cache; nil turns off what needs it (search,
	// feed context, edit history).
	Store *store.Store
	Keys  []ui.KeyBinding
	Demo  bool
	// Version labels the build in the about box.
	Version string
	// AllowedHosts are Host headers accepted besides loopback names: a
	// "host:port" matches exactly, a bare "host" on any port.
	AllowedHosts []string
	// Token, when set, must be exchanged (?token=) for a cookie before any
	// request is served.
	Token string

	Services
	// Connect makes the services of a config that changed; nil keeps the ones
	// above.
	Connect func(*config.Config) Services
	// TelegramBase is where the Telegram Bot API is; empty is the real one.
	TelegramBase string
	// Remote says that other machines can reach the page. It then can't set up
	// what runs programs on this one.
	Remote bool
	Log    *slog.Logger
}

// Server is the HTTP handler: the API under /api, the frontend elsewhere.
type Server struct {
	opt    Options
	client *mm.Client
	live   atomic.Pointer[setup]
	store  *store.Store
	hub    *hub
	render *renderer
	files  *fileCache
	log    *slog.Logger
	mux    *http.ServeMux
	// indexing is true while a channel's history is being pulled in.
	indexing atomic.Bool
	typingMu sync.Mutex
	adoptMu  sync.Mutex
	launch   launchCode
	done     <-chan struct{} // closed when the server stops
	asked    conversations
}

// New signs in, loads the teams and channels and returns a ready handler.
// Live updates run until ctx ends.
func New(ctx context.Context, opt Options) (*Server, error) {
	if opt.Log == nil {
		opt.Log = slog.New(slog.DiscardHandler)
	}
	s := &Server{opt: opt, client: opt.Client, store: opt.Store, log: opt.Log, mux: http.NewServeMux(), files: newFileCache(), done: ctx.Done()}
	s.live.Store(newSetup(opt.Config, opt.Services, opt.Keys))
	s.hub = newHub(s)
	s.render = newRenderer(s)
	if err := s.hub.load(ctx); err != nil {
		return nil, err
	}
	go s.hub.run(ctx)
	s.routes()
	return s, nil
}

func (s *Server) routes() {
	s.sessionRoutes()
	s.postRoutes()
	s.channelRoutes()
	s.peopleRoutes()
	s.composeRoutes()
	s.fileRoutes()
	s.searchRoutes()
	s.assistantRoutes()
	s.referenceRoutes()
	s.configRoutes()
	s.connectionRoutes()
	s.ruleRoutes()
	s.mux.HandleFunc("/api/", func(w http.ResponseWriter, _ *http.Request) { writeErr(w, notFound("no such endpoint")) })
	sub, err := fs.Sub(staticFS, "static")
	if err != nil {
		panic(err) // the embed directive names this directory
	}
	s.mux.Handle("/", assets(sub, adfweb.FS))
}

// handler is a JSON endpoint: the result is encoded, an error becomes {error}
// with a fitting status.
type handler func(r *http.Request) (any, error)

// api registers a JSON endpoint under a Go 1.22 mux pattern without its /api
// prefix ("GET /posts/{id}").
func (s *Server) api(pattern string, h handler) {
	method, p, _ := strings.Cut(pattern, " ")
	s.mux.HandleFunc(method+" /api"+p, func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), apiTimeout)
		defer cancel()
		v, err := h(r.WithContext(ctx))
		if err != nil {
			s.refuse(w, r, err)
			return
		}
		writeJSON(w, r, v)
	})
}

// body decodes the request's JSON into T.
func body[T any](r *http.Request) (T, error) {
	var v T
	if err := json.NewDecoder(io.LimitReader(r.Body, maxBody)).Decode(&v); err != nil && !errors.Is(err, io.EOF) {
		return v, badRequest("bad JSON: " + err.Error())
	}
	return v, nil
}

type httpError struct {
	code int
	msg  string
}

func (e httpError) Error() string { return e.msg }

func badRequest(msg string) error  { return httpError{http.StatusBadRequest, msg} }
func notFound(msg string) error    { return httpError{http.StatusNotFound, msg} }
func unavailable(msg string) error { return httpError{http.StatusServiceUnavailable, msg} }

// refuse logs and answers a request that failed.
func (s *Server) refuse(w http.ResponseWriter, r *http.Request, err error) {
	if !errors.Is(err, context.Canceled) { // the browser left
		s.log.Warn("request failed", "method", r.Method, "path", r.URL.Path, "error", err)
	}
	writeErr(w, err)
}

// writeErr answers with the error's own status: ours, Mattermost's for a
// request it refused, else 502.
func writeErr(w http.ResponseWriter, err error) {
	code, msg := http.StatusBadGateway, err.Error()
	var he httpError
	var ae *model.AppError
	switch {
	case errors.As(err, &he):
		code = he.code
	case errors.As(err, &ae) && ae.StatusCode >= 400 && ae.StatusCode < 500:
		code = ae.StatusCode
		if ae.Message != "" {
			msg = ae.Message
		}
	case errors.Is(err, context.DeadlineExceeded):
		code = http.StatusGatewayTimeout
	}
	h := w.Header()
	h.Set("Content-Type", "application/json")
	h.Del("Cache-Control") // a file sets its own headers before it fails
	h.Del("Content-Disposition")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

// writeJSON encodes v, gzipped when the client takes it and it is big enough
// to matter.
func writeJSON(w http.ResponseWriter, r *http.Request, v any) {
	if v == nil {
		v = map[string]bool{"ok": true}
	}
	b, err := json.Marshal(v)
	if err != nil {
		writeErr(w, err)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "application/json")
	h.Set("Cache-Control", "no-store")
	if len(b) < gzipMinBytes || !strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
		_, _ = w.Write(b)
		return
	}
	h.Set("Content-Encoding", "gzip")
	gz := gzip.NewWriter(w)
	_, _ = gz.Write(b)
	_ = gz.Close()
}

// hostAllowed: Host must be a loopback name or one the server was told about,
// which keeps a DNS-rebound page away from the API.
func (s *Server) hostAllowed(host string) bool {
	h := strings.ToLower(host)
	if isLoopbackHost(hostName(h)) {
		return true
	}
	for _, a := range s.opt.AllowedHosts {
		a = strings.ToLower(a)
		if a == h || strings.Trim(a, "[]") == hostName(h) {
			return true
		}
	}
	return false
}

// hostName is a Host header without its port and brackets.
func hostName(host string) string {
	if n, _, err := net.SplitHostPort(host); err == nil {
		host = n
	}
	return strings.Trim(host, "[]")
}

func isLoopbackHost(name string) bool {
	if name == "localhost" || strings.HasSuffix(name, ".localhost") {
		return true
	}
	ip := net.ParseIP(name)
	return ip != nil && ip.IsLoopback()
}

// launchCode signs a browser in once. Programs are started with their address
// on the command line, where other users of the machine can read it; a spent
// code tells them nothing, the token would.
type launchCode struct {
	mu   sync.Mutex
	code string
}

func (l *launchCode) take(got string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.code == "" || subtle.ConstantTimeCompare([]byte(got), []byte(l.code)) != 1 {
		return false
	}
	l.code = ""
	return true
}

// LaunchCode returns a new code for the ?launch= parameter, good for one visit;
// one given out before stops working.
func (s *Server) LaunchCode() string {
	s.launch.mu.Lock()
	defer s.launch.mu.Unlock()
	s.launch.code = rand.Text()
	return s.launch.code
}

func (s *Server) cookieName() string {
	if s.opt.Demo {
		return demoCookie
	}
	return tokenCookie
}

// tokenOK exchanges the token or a launch code in the URL for a cookie
// (redirecting to the clean URL), or accepts the cookie. It reports whether to
// go on.
func (s *Server) tokenOK(w http.ResponseWriter, r *http.Request) bool {
	same := func(got string) bool { return subtle.ConstantTimeCompare([]byte(got), []byte(s.opt.Token)) == 1 }
	q := r.URL.Query()
	if same(q.Get("token")) || s.launch.take(q.Get("launch")) {
		http.SetCookie(w, &http.Cookie{
			Name: s.cookieName(), Value: s.opt.Token, Path: "/", HttpOnly: true, MaxAge: tokenCookieAge,
			Secure: r.TLS != nil, SameSite: http.SameSiteStrictMode,
		})
		q.Del("token")
		q.Del("launch")
		// The path is cleaned to a single leading slash: "//host" would be a
		// redirect to another site.
		u := url.URL{Path: "/" + strings.TrimLeft(r.URL.Path, "/"), RawQuery: q.Encode()}
		http.Redirect(w, r, u.String(), http.StatusSeeOther)
		return false
	}
	if c, err := r.Cookie(s.cookieName()); err == nil && same(c.Value) {
		return true
	}
	http.Error(w, "open the URL with ?token= that matterbox printed at start", http.StatusUnauthorized)
	return false
}

// ServeHTTP guards against other sites driving the API from the browser: the
// Host must be ours, a request to the API must come from this origin, and with
// a Token every request needs its cookie.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !s.hostAllowed(r.Host) {
		http.Error(w, "unknown host refused", http.StatusForbidden)
		return
	}
	isRead := r.Method == http.MethodGet || r.Method == http.MethodHead
	if isAPI := strings.HasPrefix(r.URL.Path, "/api/"); isAPI || !isRead {
		if o := r.Header.Get("Origin"); o != "" {
			if u, err := url.Parse(o); err != nil || u.Host != r.Host {
				http.Error(w, "cross-origin request refused", http.StatusForbidden)
				return
			}
		}
		if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" && site != "none" {
			http.Error(w, "cross-site request refused", http.StatusForbidden)
			return
		}
	}
	if r.Header.Get("Sec-Fetch-Dest") == "image" && strings.HasPrefix(r.URL.Path, "/api/") && !isPicture(r.URL.Path) {
		http.Error(w, "not a picture", http.StatusForbidden)
		return
	}
	if s.opt.Token != "" && !s.tokenOK(w, r) {
		return
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	s.mux.ServeHTTP(w, r)
}

// isPicture tells the API paths that serve pictures. A message can hold an image
// with any address, which must not make its reader's browser call the rest.
func isPicture(path string) bool {
	return slices.ContainsFunc([]string{"/api/files/", "/api/emoji/", "/api/avatar/", jiraMediaPath}, func(p string) bool { return strings.HasPrefix(path, p) })
}

// csp allows images from anywhere over https because messages embed them; the
// rest stays on this origin.
const csp = "default-src 'self'; img-src 'self' https: data: blob:; media-src 'self' blob:; " +
	"style-src 'self' 'unsafe-inline'; connect-src 'self'; object-src 'none'; " +
	"frame-ancestors 'none'; base-uri 'none'; form-action 'self'"

// asset is one embedded file, read and compressed once at startup.
type asset struct {
	plain, gz   []byte
	etag, ctype string
}

var assetTypes = map[string]string{
	".js": "text/javascript; charset=utf-8", ".css": "text/css; charset=utf-8", ".html": "text/html; charset=utf-8",
	".svg": "image/svg+xml", ".webmanifest": "application/manifest+json", ".woff2": "font/woff2", ".png": "image/png",
}

func loadAssets(root fs.FS, edit func(p string, b []byte) []byte) map[string]*asset {
	files := map[string]*asset{}
	_ = fs.WalkDir(root, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := fs.ReadFile(root, p)
		if err != nil {
			return err
		}
		if edit != nil {
			b = edit(p, b)
		}
		files["/"+p] = newAsset(p, b)
		return nil
	})
	return files
}

func newAsset(p string, b []byte) *asset {
	sum := sha256.Sum256(b)
	a := &asset{plain: b, etag: `"` + hex.EncodeToString(sum[:8]) + `"`, ctype: assetTypes[path.Ext(p)]}
	if strings.HasPrefix(a.ctype, "text/") || a.ctype == assetTypes[".svg"] {
		var buf bytes.Buffer
		zw := gzip.NewWriter(&buf)
		_, _ = zw.Write(b)
		_ = zw.Close()
		a.gz = buf.Bytes()
	}
	return a
}

// versionOf names this set of files.
func versionOf(files map[string]*asset) string {
	sum := sha256.New()
	for _, p := range slices.Sorted(maps.Keys(files)) {
		_, _ = io.WriteString(sum, p+files[p].etag)
	}
	return hex.EncodeToString(sum.Sum(nil)[:6])
}

var (
	pageLinks = regexp.MustCompile(`(href|src)="(/(?:adf/)?(?:css|js)/)`)
	jsImports = regexp.MustCompile(`(?m)^(?:import|export)[^'"\n]*['"](\.[^'"]+)['"]`)
)

// versioned is the page with the version in its links, and a link for every
// module that app.js needs: without those the browser finds them one import
// after the other, a round trip each.
func versioned(files map[string]*asset, version string) []byte {
	page := pageLinks.ReplaceAll(files["/index.html"].plain, []byte(`$1="/v/`+version+`$2`))
	seen, queue := map[string]bool{"/js/app.js": true}, []string{"/js/app.js"}
	var links strings.Builder
	for len(queue) > 0 {
		p := queue[0]
		queue = queue[1:]
		fmt.Fprintf(&links, "<link rel=\"modulepreload\" href=\"/v/%s%s\">\n", version, p)
		for _, m := range jsImports.FindAllSubmatch(files[p].plain, -1) {
			if next := path.Join(path.Dir(p), string(m[1])); files[next] != nil && !seen[next] {
				seen[next] = true
				queue = append(queue, next)
			}
		}
	}
	return bytes.Replace(page, []byte("</head>"), []byte(links.String()+"</head>"), 1)
}

// assets serves the frontend from memory: the request path is only a lookup
// key. A path without an extension is a page of the app, so it gets the shell;
// so does a channel's, whose name may hold a dot.
//
// adf is what draws Jira's documents, served under /adf/. Its stylesheets hold
// general names (.md, .pill), so they are nested in .adf-doc, the box
// js/lib/adf.js draws in, to leave the rest of the page alone.
//
// The page asks for its scripts and styles under /v/<version>/, which changes
// with any of them: the browser keeps them and never has to ask again. They
// name each other by relative paths, so the rest follows by itself.
func assets(root, adf fs.FS) http.Handler {
	files := loadAssets(root, nil)
	for p, a := range loadAssets(adf, func(p string, b []byte) []byte {
		if path.Ext(p) == ".css" {
			return slices.Concat([]byte(".adf-doc {\n"), b, []byte("}\n"))
		}
		return b
	}) {
		files["/adf"+p] = a
	}
	version := versionOf(files)
	files["/"] = newAsset("/index.html", versioned(files, version))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name, caching := r.URL.Path, "no-cache"
		if v, rest, ok := strings.Cut(strings.TrimPrefix(name, "/v/"), "/"); ok && strings.HasPrefix(name, "/v/") {
			name = "/" + rest
			if v == version { // else a page from before an update, which gets the file of now
				caching = "public, max-age=31536000, immutable"
			}
		}
		a := files[name]
		if a == nil && (path.Ext(r.URL.Path) == "" || strings.HasPrefix(r.URL.Path, "/c/") || strings.HasPrefix(r.URL.Path, "/l/")) {
			a = files["/"]
		}
		if a == nil || r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.NotFound(w, r)
			return
		}
		h := w.Header()
		h.Set("Cache-Control", caching)
		h.Set("Content-Security-Policy", csp)
		if a.ctype != "" {
			h.Set("Content-Type", a.ctype)
		}
		content, etag := a.plain, a.etag
		if a.gz != nil {
			h.Set("Vary", "Accept-Encoding")
			if strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
				content, etag = a.gz, strings.TrimSuffix(etag, `"`)+`-gz"`
				h.Set("Content-Encoding", "gzip")
			}
		}
		h.Set("Etag", etag)
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(content))
	})
}

// Listen are the network settings of Serve.
type Listen struct {
	Addr string
	// Remote allows an address other machines can reach; it needs TLS, since
	// the API acts as the signed-in user.
	Remote            bool
	CertFile, KeyFile string
}

// Serve listens and serves until ctx ends. ready is told the address.
func Serve(ctx context.Context, l Listen, h http.Handler, ready func(net.Addr)) error {
	host, _, err := net.SplitHostPort(l.Addr)
	if err != nil {
		return err
	}
	if !isLoopbackHost(strings.ToLower(host)) {
		if !l.Remote {
			return fmt.Errorf("%s is not a loopback address: the web client acts as you on Mattermost; pass --remote to allow it", l.Addr)
		}
		if l.CertFile == "" || l.KeyFile == "" {
			return fmt.Errorf("%s is not a loopback address: --remote needs --cert and --key, or an SSH tunnel to a loopback address", l.Addr)
		}
	}
	srv := &http.Server{Handler: h, ReadHeaderTimeout: 5 * time.Second}
	ln, err := net.Listen("tcp", l.Addr)
	if err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, func() { _ = srv.Close() })
	defer stop()
	if ready != nil {
		ready(ln.Addr())
	}
	serve := func() error { return srv.Serve(ln) }
	if l.CertFile != "" {
		srv.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12}
		serve = func() error { return srv.ServeTLS(ln, l.CertFile, l.KeyFile) }
	}
	if err := serve(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

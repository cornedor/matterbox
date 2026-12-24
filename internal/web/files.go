package web

import (
	"bytes"
	"container/list"
	"context"
	"image/color"
	"image/png"
	"io"
	"mime"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mattermost/mattermost/server/public/model"
	"golang.org/x/sync/singleflight"

	"matterbox/internal/emoji"
	"matterbox/internal/safeterm"
	"matterbox/internal/stl"
)

const (
	fileCacheBytes = 256 << 20
	maxCached      = fileCacheBytes / 4
	maxWhole       = 8 << 20 // a larger file is passed on as it comes in
	fileTimeout    = 2 * time.Minute
	maxUpload      = 100 << 20
	modelPixels    = 1000
	fileCaching    = "private, max-age=31536000, immutable" // a file id never changes content
	svgType        = "image/svg+xml"
	// A file is somebody else's: even opened on its own it must not run anything,
	// and an SVG can have scripts. Shown as a picture in the page it never does.
	fileCSP = "sandbox; default-src 'none'; style-src 'unsafe-inline'; img-src 'self' data:; media-src 'self'"
	// Nor may an SVG ask this server for anything.
	svgCSP = "sandbox; default-src 'none'; style-src 'unsafe-inline'; img-src data:"
)

func (s *Server) fileRoutes() {
	s.mux.HandleFunc("GET /api/files/{id}", s.serveFile)
	s.mux.HandleFunc("GET /api/files/{id}/preview", s.servePreview)
	s.mux.HandleFunc("GET /api/files/{id}/model", s.serveModel)
	s.mux.HandleFunc("POST /api/channels/{id}/files", s.uploadFile)
	s.mux.HandleFunc("GET /api/emoji/{name}", s.serveEmoji)
	s.api("GET /emoji", s.listEmoji)
}

type fileView struct {
	ID      string `json:"id"`
	PostID  string `json:"post_id,omitempty"`
	Name    string `json:"name"`
	Size    int64  `json:"size"`
	Kind    string `json:"kind"` // image, video, audio, pdf, model, text or file
	Mime    string `json:"mime,omitempty"`
	Width   int    `json:"width,omitempty"`
	Height  int    `json:"height,omitempty"`
	Preview bool   `json:"preview,omitempty"` // the server made a smaller image
	At      int64  `json:"at,omitempty"`
}

func toFileView(f *model.FileInfo) fileView {
	return fileView{
		ID: f.Id, PostID: f.PostId, Name: safeterm.Line(f.Name), Size: f.Size, Kind: fileKind(f), Mime: f.MimeType,
		Width: f.Width, Height: f.Height, Preview: f.HasPreviewImage, At: f.CreateAt,
	}
}

var (
	inlineTypes = []string{
		"image/png", "image/jpeg", "image/gif", "image/webp", "image/avif", "image/bmp", "image/jxl", svgType, "application/pdf",
		"video/mp4", "video/webm", "video/ogg", "video/quicktime", "audio/mpeg", "audio/mp4", "audio/ogg", "audio/wav", "audio/webm", "audio/flac", "audio/aac",
	}
	textExtensions = strings.Fields(`txt md markdown csv tsv log json jsonl yaml yml toml xml html css scss js mjs ts tsx jsx go py rb php phtml java kt c h
		cpp hpp cs rs sh bash zsh fish sql graphql ini conf env diff patch lua vim tf dockerfile makefile gitignore vue svelte swift pl r`)
)

func fileExt(name string) string {
	if ext := path.Ext(name); ext != "" {
		return strings.ToLower(ext[1:])
	}
	return strings.ToLower(name)
}

// contentType is a file's type without parameters: Mattermost's own, or the
// one its extension stands for.
func contentType(f *model.FileInfo) string {
	switch fileExt(f.Name) { // not known by every Mattermost and every system
	case "jxl":
		return "image/jxl"
	case "svg":
		return svgType
	}
	ct, _, err := mime.ParseMediaType(f.MimeType)
	if err != nil || ct == "" || ct == "application/octet-stream" {
		ct, _, _ = mime.ParseMediaType(mime.TypeByExtension("." + fileExt(f.Name)))
	}
	return ct
}

func fileKind(f *model.FileInfo) string {
	ct, ext := contentType(f), fileExt(f.Name)
	switch {
	case ext == "stl":
		return "model"
	case slices.Contains(inlineTypes, ct):
		if ct == "application/pdf" {
			return "pdf"
		}
		kind, _, _ := strings.Cut(ct, "/")
		return kind
	case slices.Contains(textExtensions, ext) || strings.HasPrefix(ct, "text/"):
		return "text"
	}
	return "file"
}

// serveFile returns an attachment. Types a browser shows safely open inline,
// text as plain text, anything else as a download.
func (s *Server) serveFile(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	info, err := s.client.FileInfo(r.Context(), id)
	if err != nil {
		s.refuse(w, r, err)
		return
	}
	ct, disposition := "application/octet-stream", "attachment"
	q := r.URL.Query()
	kind := fileKind(info)
	if contentType(info) == svgType && q.Get("source") != "" {
		kind = "text"
	}
	if q.Get("download") == "" {
		switch kind {
		case "image", "video", "audio", "pdf":
			ct, disposition = contentType(info), "inline"
		case "text":
			ct, disposition = "text/plain; charset=utf-8", "inline"
		}
	}
	if ct == svgType {
		// Drawn in the page it could freeze it: a heavy one is only a download.
		err := errSVGHeavy
		if info.Size <= maxSVGSize {
			var data []byte
			if data, err = s.fileBytes(r, id); err != nil {
				s.refuse(w, r, err)
				return
			}
			err = checkSVG(data)
		}
		if err != nil {
			s.refuse(w, r, httpError{http.StatusUnprocessableEntity, err.Error()})
			return
		}
	}
	h := w.Header()
	h.Set("Content-Type", ct)
	h.Set("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": info.Name}))
	h.Set("Cache-Control", fileCaching)
	h.Set("Content-Security-Policy", fileCSP)
	if ct == svgType {
		h.Set("Content-Security-Policy", svgCSP)
	}
	if ct == "application/pdf" {
		// A sandboxed document can't load the browser's PDF viewer.
		h.Set("Content-Security-Policy", "default-src 'none'; object-src 'self'; plugin-types application/pdf; style-src 'unsafe-inline'")
	}
	if info.Size > maxWhole {
		s.passFile(w, r, id)
		return
	}
	data, err := s.fileBytes(r, id)
	if err != nil {
		s.refuse(w, r, err)
		return
	}
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(data))
}

// passFile passes a file on from Mattermost as it comes in, for one too large
// to keep in memory. A video asks for the part it plays, and gets only that.
func (s *Server) passFile(w http.ResponseWriter, r *http.Request, id string) {
	resp, err := s.client.OpenFile(r.Context(), id, r.Header.Get("Range"))
	if err != nil {
		s.refuse(w, r, err)
		return
	}
	defer resp.Body.Close()
	h := w.Header()
	for _, name := range []string{"Accept-Ranges", "Content-Range", "Content-Length"} {
		if v := resp.Header.Get(name); v != "" {
			h.Set(name, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	if _, err := io.Copy(w, resp.Body); err != nil && r.Context().Err() == nil {
		s.log.Warn("pass a file on", "file", id, "error", err)
	}
}

func (s *Server) fileBytes(r *http.Request, id string) ([]byte, error) {
	return s.files.get(r.Context(), "file:"+id, func(ctx context.Context) ([]byte, error) { return s.client.DownloadFile(ctx, id) })
}

func (s *Server) servePreview(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	b, err := s.files.get(r.Context(), "preview:"+id, func(ctx context.Context) ([]byte, error) { return s.client.DownloadFilePreview(ctx, id) })
	if err != nil {
		s.refuse(w, r, err)
		return
	}
	s.serveImage(w, r, b)
}

// serveModel draws an STL file as a picture from the asked angle, in the theme's
// accent colour (?yaw=&pitch=&zoom=&color=rrggbb).
func (s *Server) serveModel(w http.ResponseWriter, r *http.Request) {
	data, err := s.fileBytes(r, r.PathValue("id"))
	if err != nil {
		s.refuse(w, r, err)
		return
	}
	mesh, err := stl.Decode(data)
	if err != nil {
		s.refuse(w, r, httpError{http.StatusUnprocessableEntity, err.Error()})
		return
	}
	q := r.URL.Query()
	num := func(key string, fallback float32) float32 {
		if v, err := strconv.ParseFloat(q.Get(key), 32); err == nil {
			return float32(v)
		}
		return fallback
	}
	cam := stl.DefaultCamera()
	cam.Yaw, cam.Pitch, cam.Zoom = num("yaw", cam.Yaw), num("pitch", cam.Pitch), num("zoom", cam.Zoom)
	base := color.RGBA{R: 0x8a, G: 0xa0, B: 0xc8, A: 0xff}
	if rgb, err := strconv.ParseUint(q.Get("color"), 16, 24); err == nil {
		base = color.RGBA{R: uint8(rgb >> 16), G: uint8(rgb >> 8), B: uint8(rgb), A: 0xff}
	}
	img := new(stl.Renderer).Render(mesh, cam.Clamp(), stl.Style{Base: base, SSAA: 2}, modelPixels, modelPixels*3/4)
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		s.refuse(w, r, err)
		return
	}
	s.serveImage(w, r, buf.Bytes())
}

// uploadFile takes the raw file as its body (?name=) and returns its view; the
// id goes into the message that is sent next.
func (s *Server) uploadFile(w http.ResponseWriter, r *http.Request) {
	name := path.Base(strings.ReplaceAll(r.URL.Query().Get("name"), `\`, "/"))
	if name == "." || name == "/" {
		s.refuse(w, r, badRequest("the file needs a name"))
		return
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxUpload))
	if err != nil {
		s.refuse(w, r, httpError{http.StatusRequestEntityTooLarge, "the file is larger than 100 MB"})
		return
	}
	info, err := s.client.UploadFile(r.Context(), r.PathValue("id"), name, data)
	if err != nil {
		s.refuse(w, r, err)
		return
	}
	writeJSON(w, r, toFileView(info))
}

func (s *Server) serveEmoji(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	b, err := s.files.get(r.Context(), "emoji:"+name, func(ctx context.Context) ([]byte, error) {
		found, err := s.client.CustomEmojisByNames(ctx, []string{name})
		if err != nil {
			return nil, err
		}
		if len(found) == 0 {
			return nil, notFound("no emoji :" + name + ":")
		}
		return s.client.CustomEmojiImage(ctx, found[0].Id)
	})
	if err != nil {
		s.refuse(w, r, err)
		return
	}
	s.serveImage(w, r, b)
}

type emojiView struct {
	Name  string `json:"name"`
	Glyph string `json:"glyph,omitempty"` // "" for the server's own images
}

func (s *Server) listEmoji(*http.Request) (any, error) {
	custom := s.render.customEmoji()
	out := []emojiView{}
	for name := range custom {
		out = append(out, emojiView{Name: name})
	}
	for _, name := range emoji.Names() {
		out = append(out, emojiView{Name: name, Glyph: emoji.Glyph(name)})
	}
	slices.SortFunc(out, func(a, b emojiView) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

// fileCache keeps recently used files in memory, so scrubbing a video or
// switching between channels doesn't fetch them again.
type fileCache struct {
	mu    sync.Mutex
	size  int
	order *list.List // of *cachedFile, most recent first
	byKey map[string]*list.Element
	// loading makes one download of what several ask for at once.
	loading singleflight.Group
}

type cachedFile struct {
	key  string
	data []byte
}

func newFileCache() *fileCache {
	return &fileCache{order: list.New(), byKey: map[string]*list.Element{}}
}

func (c *fileCache) get(ctx context.Context, key string, load func(context.Context) ([]byte, error)) ([]byte, error) {
	c.mu.Lock()
	if el := c.byKey[key]; el != nil {
		c.order.MoveToFront(el)
		c.mu.Unlock()
		return el.Value.(*cachedFile).data, nil
	}
	c.mu.Unlock()
	got, err, _ := c.loading.Do(key, func() (any, error) {
		// Others may be waiting for it, so it goes on when this browser leaves.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), fileTimeout)
		defer cancel()
		return load(ctx)
	})
	data, _ := got.([]byte)
	if err != nil || len(data) > maxCached {
		return data, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.byKey[key] == nil {
		c.byKey[key] = c.order.PushFront(&cachedFile{key, data})
		c.size += len(data)
	}
	for c.size > fileCacheBytes {
		last := c.order.Back()
		old := c.order.Remove(last).(*cachedFile)
		delete(c.byKey, old.key)
		c.size -= len(old.data)
	}
	return data, nil
}

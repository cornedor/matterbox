package web

import (
	"bytes"
	"context"
	"fmt"
	"html"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/alecthomas/chroma/v2"
	chromahtml "github.com/alecthomas/chroma/v2/formatters/html"
	"github.com/alecthomas/chroma/v2/lexers"
	"github.com/alecthomas/chroma/v2/styles"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	gmrender "github.com/yuin/goldmark/renderer"
	gmhtml "github.com/yuin/goldmark/renderer/html"
	"github.com/yuin/goldmark/util"

	"matterbox/internal/effects"
	"matterbox/internal/emoji"
	"matterbox/internal/hidden"
	"matterbox/internal/jira"
	"matterbox/internal/safeterm"
	"matterbox/internal/ui"
)

const (
	renderCacheSize  = 4000
	maxHighlight     = 100 << 10
	customEmojiWait  = 3 * time.Second
	customEmojiRetry = time.Minute
)

// renderer turns message markdown into HTML that is safe to insert: raw HTML
// in a message stays text, dangerous URLs are dropped by goldmark, and
// everything added here is escaped. Text effects become .fx spans.
type renderer struct {
	s  *Server
	md goldmark.Markdown

	mu       sync.Mutex
	cache    map[string]string
	custom   map[string]bool
	customAt time.Time
	loading  chan struct{}
}

func newRenderer(s *Server) *renderer {
	// The default parsers without the two that read raw HTML.
	blocks := []util.PrioritizedValue{
		util.Prioritized(parser.NewSetextHeadingParser(), 100),
		util.Prioritized(parser.NewThematicBreakParser(), 200),
		util.Prioritized(parser.NewListParser(), 300),
		util.Prioritized(parser.NewListItemParser(), 400),
		util.Prioritized(parser.NewCodeBlockParser(), 500),
		util.Prioritized(parser.NewATXHeadingParser(), 600),
		util.Prioritized(parser.NewFencedCodeBlockParser(), 700),
		util.Prioritized(formulaBlocks{}, 750),
		util.Prioritized(parser.NewBlockquoteParser(), 800),
		util.Prioritized(parser.NewParagraphParser(), 1000),
	}
	inlines := []util.PrioritizedValue{
		util.Prioritized(parser.NewCodeSpanParser(), 100),
		util.Prioritized(formulaInlines{}, 150),
		util.Prioritized(parser.NewLinkParser(), 200),
		util.Prioritized(parser.NewAutoLinkParser(), 300),
		util.Prioritized(parser.NewEmphasisParser(), 500),
	}
	p := parser.NewParser(parser.WithBlockParsers(blocks...), parser.WithInlineParsers(inlines...), parser.WithParagraphTransformers(parser.DefaultParagraphTransformers()...))
	return &renderer{
		s: s, cache: map[string]string{},
		md: goldmark.New(
			goldmark.WithParser(p),
			goldmark.WithExtensions(extension.Table, extension.Strikethrough, extension.Linkify, extension.TaskList),
			goldmark.WithRendererOptions(gmhtml.WithHardWraps(), gmrender.WithNodeRenderers(util.Prioritized(codeRenderer{}, 100), util.Prioritized(formulaRenderer{}, 100))),
		),
	}
}

// codeRenderer highlights code blocks with chroma's class names, which
// css/content.css colours from the theme.
type codeRenderer struct{}

func (codeRenderer) RegisterFuncs(reg gmrender.NodeRendererFuncRegisterer) {
	reg.Register(ast.KindFencedCodeBlock, renderCode)
	reg.Register(ast.KindCodeBlock, renderCode)
}

func renderCode(w util.BufWriter, src []byte, n ast.Node, entering bool) (ast.WalkStatus, error) {
	if !entering {
		return ast.WalkContinue, nil
	}
	var code strings.Builder
	for i := range n.Lines().Len() {
		line := n.Lines().At(i)
		code.Write(line.Value(src))
	}
	lang := ""
	if f, ok := n.(*ast.FencedCodeBlock); ok {
		lang = string(f.Language(src))
	}
	if lang == "latex" || lang == "tex" {
		if out, err := formula(code.String(), true); err == nil {
			_, _ = w.WriteString(out)
			return ast.WalkSkipChildren, nil
		}
	}
	_, _ = w.WriteString(codeBlock(code.String(), lang))
	return ast.WalkSkipChildren, nil
}

// forget drops what was rendered, for when a message may look different now.
func (r *renderer) forget() {
	r.mu.Lock()
	defer r.mu.Unlock()
	clear(r.cache)
}

func codeBlock(code, lang string) string {
	return fmt.Sprintf(`<div class="code" data-lang="%s"><pre class="chroma"><code>%s</code></pre></div>`, html.EscapeString(lang), highlight(code, lang))
}

var codeFormatter = chromahtml.New(chromahtml.WithClasses(true), chromahtml.PreventSurroundingPre(true), chromahtml.ClassPrefix(codeClass))

// codeClass starts the class of every coloured piece: chroma's own are so short
// that they are also names of the page (.cp is the list of completions).
const codeClass = "hl-"

// highlight returns code as HTML: coloured when lang is known.
func highlight(code, lang string) string {
	lexer := lexers.Get(lang)
	if lang == "" || lexer == nil || len(code) > maxHighlight {
		return html.EscapeString(code)
	}
	code = strings.ReplaceAll(code, "\r\n", "\n") // as the lexer reads it
	it, err := lexer.Tokenise(nil, code)
	if err != nil {
		return html.EscapeString(code)
	}
	// A message is drawn while the live events wait, and some lexers take seconds
	// on a page of prose: what is not coloured in time stays plain. chroma.Coalesce
	// would read on without a stop, so pieces of a kind are joined here.
	var tokens []chroma.Token
	at, until := 0, time.Now().Add(messageColourTime)
	for t := it(); t != chroma.EOF; t = it() {
		at += len(t.Value)
		if n := len(tokens) - 1; n >= 0 && tokens[n].Type == t.Type {
			tokens[n].Value += t.Value
		} else {
			tokens = append(tokens, t)
		}
		if time.Now().After(until) {
			if at < len(code) {
				tokens = append(tokens, chroma.Token{Type: chroma.Text, Value: code[at:]})
			}
			break
		}
	}
	var buf bytes.Buffer
	if err := codeFormatter.Format(&buf, styles.Fallback, chroma.Literator(tokens...)); err != nil {
		return html.EscapeString(code)
	}
	return buf.String()
}

// span is one coloured piece of a code block: from and to in UTF-16 units, as
// a browser counts, and chroma's class for it.
type span [3]any

const (
	highlightTime     = time.Second
	messageColourTime = 100 * time.Millisecond
)

// highlightSpans colours a code block of a Jira document, which the page draws
// itself (js/lib/adf.js).
func highlightSpans(r *http.Request) (any, error) {
	in, err := body[struct{ Lang, Code string }](r)
	if err != nil {
		return nil, err
	}
	out := []span{}
	lexer := lexers.Get(in.Lang)
	if in.Lang == "" || lexer == nil || len(in.Code) > maxHighlight {
		return out, nil
	}
	it, err := lexer.Tokenise(&chroma.TokeniseOptions{State: "root"}, in.Code)
	if err != nil {
		return out, nil // then it stays plain
	}
	// A lexer can take minutes on text made for it: what is not coloured in time stays plain. chroma.Coalesce would
	// read on without a stop, so pieces of a kind are joined here.
	at, until := 0, time.Now().Add(highlightTime)
	for t := it(); t != chroma.EOF && time.Now().Before(until) && r.Context().Err() == nil; t = it() {
		to := at
		for _, c := range t.Value {
			to += utf16.RuneLen(c)
		}
		if class := chroma.StandardTypes[t.Type]; class != "" && to > at {
			if n := len(out) - 1; n >= 0 && out[n][1] == at && out[n][2] == codeClass+class {
				out[n][1] = to
			} else {
				out = append(out, span{at, to, codeClass + class})
			}
		}
		at = to
	}
	return out, nil
}

// message renders a post body.
func (r *renderer) message(raw string) string {
	r.mu.Lock()
	out, hit := r.cache[raw]
	r.mu.Unlock()
	if hit {
		return out
	}
	out = r.build(raw)
	r.mu.Lock()
	if len(r.cache) >= renderCacheSize {
		clear(r.cache)
	}
	r.cache[raw] = out
	r.mu.Unlock()
	return out
}

// answer renders what a model wrote, with its images as links. A message the
// model read can tell it to put other messages in an image's address, which the
// browser would fetch without a click.
func (r *renderer) answer(raw string) string {
	return imageRe.ReplaceAllString(r.build(raw), linkOpen+`href="$1">image: $2</a>`)
}

func (r *renderer) build(raw string) string {
	plain := r.markdown(hidden.Strip(raw))
	body := plain
	if marked := ui.MarkEffects(raw); marked != raw {
		// An effect whose edge lands inside a markdown token would break the
		// token; then the words win and the effects go.
		if m := r.markdown(marked); ui.StripEffectMarks(m) == plain {
			body = m
		}
	}
	return r.decorate(body, r.jiraKeys(raw))
}

func (r *renderer) markdown(src string) string {
	var buf bytes.Buffer
	if err := r.md.Convert([]byte(safeterm.Text(src)), &buf); err != nil {
		return "<p>" + html.EscapeString(src) + "</p>"
	}
	return buf.String()
}

// inline renders one line of markdown (a channel header) without its paragraph.
func (r *renderer) inline(src string) string {
	if strings.TrimSpace(src) == "" {
		return ""
	}
	out := strings.TrimSpace(r.message(src))
	if inner, ok := strings.CutPrefix(out, "<p>"); ok && strings.Count(out, "<p>") == 1 {
		return strings.TrimSuffix(inner, "</p>")
	}
	return out
}

func (r *renderer) jiraKeys(text string) map[string]bool {
	j := r.s.now().Jira
	if j == nil || !j.Enabled() {
		return nil
	}
	keys := map[string]bool{}
	for _, ref := range jira.Refs(text, j.BaseURL(), r.s.now().cfg.Jira.Projects) {
		keys[ref.Key] = true
	}
	return keys
}

var (
	tagRe = regexp.MustCompile(`<(/?)([a-zA-Z][a-zA-Z0-9]*)[^>]*>`)
	// An image from markdown; an emoji's starts with its class.
	imageRe = regexp.MustCompile(`<img src="([^"]*)" alt="([^"]*)"[^>]*>`)
	// What gets its own element inside plain text. The text is escaped HTML, so
	// a "#" that belongs to an entity (&#39;) follows an "&" and never matches.
	tokenRe = regexp.MustCompile(`:[a-zA-Z0-9_+-]+:` +
		`|@[a-zA-Z0-9][a-zA-Z0-9._-]*` +
		`|~[a-z0-9][a-z0-9_-]+` +
		`|#\pL[\pL\pN_-]+` +
		`|[A-Z][A-Z0-9_]+-[0-9]+` +
		`|[\x{1F000}-\x{1FAFF}\x{2600}-\x{27BF}\x{2B50}\x{2B55}][\x{1F000}-\x{1FAFF}\x{2600}-\x{27BF}\x{FE0F}\x{200D}\x{20E3}]*`)
)

const linkOpen = `<a target="_blank" rel="noopener noreferrer" `

// decorate walks rendered HTML and works on its text only: effect marks become
// spans; mentions, channel links, hashtags, emoji and Jira keys get elements of
// their own. Code is left alone and a link's text gets only emoji and effects.
func (r *renderer) decorate(src string, keys map[string]bool) string {
	var b strings.Builder
	b.Grow(len(src) + len(src)/4)
	d := decorator{r: r, b: &b, keys: keys}
	for len(src) > 0 {
		loc := tagRe.FindStringSubmatchIndex(src)
		if loc == nil {
			d.text(src)
			break
		}
		d.text(src[:loc[0]])
		tag, name, closing := src[loc[0]:loc[1]], src[loc[4]:loc[5]], loc[3] > loc[2]
		d.enter(name, closing)
		if name == "a" && !closing {
			tag = linkOpen + strings.TrimPrefix(tag, "<a ")
		}
		b.WriteString(tag)
		src = src[loc[1]:]
	}
	return b.String()
}

type openSpan struct {
	id    byte
	index int
}

type decorator struct {
	r           *renderer
	b           *strings.Builder
	keys        map[string]bool
	links, code int
	spans       []openSpan
	count       int
}

func (d *decorator) enter(name string, closing bool) {
	step := 1
	if closing {
		step = -1
	}
	switch name {
	case "a":
		d.links += step
	case "code", "pre", "math":
		d.code += step
	}
}

// Markdown takes the arm of a shrug for an escape; run puts it back.
const (
	shrug      = `¯\_(ツ)_/¯`
	shrugNoArm = `¯_(ツ)_/¯`
)

// text writes one run of text between two tags. A span that crosses a tag is
// closed and opened again around it, its pieces sharing data-fx.
func (d *decorator) text(s string) {
	start := 0
	for i, c := range s {
		// The same block spells emoji flags, so a rune is a mark only when it
		// names an effect or closes one that is open.
		isEnd := c == ui.EffectMarkEnd && len(d.spans) > 0
		if !isEnd && (c <= ui.EffectMarkBase || c >= ui.EffectMarkEnd || effects.Name(byte(c-ui.EffectMarkBase)) == "") {
			continue
		}
		d.run(s[start:i])
		start = i + utf8.RuneLen(c)
		if isEnd {
			d.spans = d.spans[:len(d.spans)-1]
			continue
		}
		d.count++
		d.spans = append(d.spans, openSpan{id: byte(c - ui.EffectMarkBase), index: d.count})
	}
	d.run(s[start:])
}

func (d *decorator) run(s string) {
	s = strings.ReplaceAll(s, shrugNoArm, shrug)
	if s == "" {
		return
	}
	if strings.TrimSpace(s) != "" {
		for _, sp := range d.spans {
			fmt.Fprintf(d.b, `<span class="fx fx-%s" data-fx="%d">`, effects.Name(sp.id), sp.index)
		}
		defer func() {
			for range d.spans {
				d.b.WriteString("</span>")
			}
		}()
	}
	if d.code > 0 {
		d.b.WriteString(s)
		return
	}
	last := 0
	for _, loc := range tokenRe.FindAllStringIndex(s, -1) {
		el := d.token(s, loc[0], loc[1])
		if el == "" {
			continue
		}
		d.b.WriteString(s[last:loc[0]])
		d.b.WriteString(el)
		last = loc[1]
		// A mention at the end of a sentence keeps its full stop as text.
		if tok := s[loc[0]:loc[1]]; tok[0] == '@' {
			last -= len(tok) - len(strings.TrimRight(tok, "._-"))
		}
	}
	d.b.WriteString(s[last:])
}

// token is the element for s[from:to], or "" to leave it as text.
func (d *decorator) token(s string, from, to int) string {
	tok := s[from:to]
	if tok[0] == ':' {
		return d.r.emoji(tok[1 : len(tok)-1])
	}
	if tok[0] >= utf8.RuneSelf {
		return `<span class="emoji">` + tok + `</span>`
	}
	before, _ := utf8.DecodeLastRuneInString(s[:from])
	if d.links > 0 || from > 0 && (isWord(before) || strings.ContainsRune("/&@#~.-", before)) {
		return ""
	}
	name := tok[1:]
	switch tok[0] {
	case '@':
		name = strings.TrimRight(name, "._-")
		cls := "mention"
		if d.r.isMe(name) {
			cls += " me"
		}
		return `<a class="` + cls + `" data-user="` + name + `">@` + name + `</a>`
	case '~':
		return `<a class="chanlink" data-channel="` + name + `">~` + name + `</a>`
	case '#':
		return `<a class="hashtag" data-tag="` + name + `">#` + name + `</a>`
	}
	if !d.keys[tok] {
		return ""
	}
	return `<a class="ref" data-jira="` + tok + `">` + tok + `</a>`
}

func isWord(r rune) bool {
	return r == '_' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= utf8.RuneSelf && r != utf8.RuneError
}

func (r *renderer) isMe(name string) bool {
	switch strings.ToLower(name) {
	case "here", "channel", "all":
		return true
	}
	return strings.EqualFold(name, r.s.hub.self().Username)
}

// emoji is the element for a shortcode: its glyph, or the server's own image.
func (r *renderer) emoji(name string) string {
	title := html.EscapeString(":" + name + ":")
	if g := emoji.Glyph(name); g != "" {
		return `<span class="emoji" title="` + title + `">` + g + `</span>`
	}
	if r.isCustomEmoji(name) {
		return `<img class="emoji" src="/api/emoji/` + name + `" alt="` + title + `" title="` + title + `" loading="lazy">`
	}
	return ""
}

func glyphOf(name string) string { return emoji.Glyph(name) }

func (r *renderer) isCustomEmoji(name string) bool { return r.customEmoji()[name] }

// customEmoji returns the server's emoji names, read once in the background.
// The first callers wait a moment for them so messages don't flash.
func (r *renderer) customEmoji() map[string]bool {
	r.mu.Lock()
	if r.custom != nil || time.Since(r.customAt) < customEmojiRetry && r.loading == nil {
		defer r.mu.Unlock()
		return r.custom
	}
	if r.loading == nil {
		r.loading, r.customAt = make(chan struct{}), time.Now()
		go r.loadEmoji(r.loading)
	}
	done := r.loading
	r.mu.Unlock()
	select {
	case <-done:
	case <-time.After(customEmojiWait):
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.custom
}

func (r *renderer) loadEmoji(done chan struct{}) {
	ctx, cancel := context.WithTimeout(context.Background(), apiTimeout)
	defer cancel()
	names, err := r.s.client.AllCustomEmoji(ctx)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.loading = nil
	close(done)
	if err != nil {
		r.s.log.Warn("load custom emoji", "error", err)
		return
	}
	r.custom = make(map[string]bool, len(names))
	for _, n := range names {
		r.custom[n] = true
	}
	clear(r.cache) // rendered while the names were unknown
}

func (r *renderer) forgetEmoji() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.custom, r.customAt = nil, time.Time{}
	clear(r.cache)
}

// effectHTML renders a name that carries text effects, "" when it has none.
func effectHTML(name string) string {
	marked := ui.MarkEffects(name)
	if marked == name {
		return ""
	}
	var b strings.Builder
	d := decorator{b: &b, code: 1}
	d.text(html.EscapeString(safeterm.Line(marked)))
	return b.String()
}

package ui

import (
	"context"

	"github.com/mattermost/mattermost/server/public/model"

	"matterbox/internal/config"
)

// The parts of the TUI that are not about a terminal, exported for the web
// front-end (internal/web) so both clients read a query, expand a GIF link and
// keep templates by the same rules.

// Kaomoji is one entry of the kaomoji picker.
type Kaomoji struct {
	Name string `json:"name"`
	Text string `json:"text"`
}

// Kaomojis returns the built-in kaomoji followed by the configured extras.
func Kaomojis(extra []string) []Kaomoji {
	out := make([]Kaomoji, 0, len(defaultKaomoji)+len(extra))
	for _, k := range defaultKaomoji {
		out = append(out, Kaomoji{Name: k.name, Text: k.text})
	}
	for _, text := range extra {
		if text != "" {
			out = append(out, Kaomoji{Name: text, Text: text})
		}
	}
	return out
}

// SearchQuery is a search input split into its text, its team:/in: scope and
// the backend its punctuation asks for.
type SearchQuery struct {
	Text     string
	Team     string
	In       string
	Semantic bool // a leading "~"
	AI       bool // a trailing "?"
}

// ParseSearch reads a raw search input.
func ParseSearch(raw string) SearchQuery {
	body, semantic := semanticQuery(raw)
	p := parseSearchQuery(body)
	_, ai := aiSearchQuery(raw)
	return SearchQuery{Text: p.text, Team: p.team, In: p.in, Semantic: semantic, AI: ai}
}

// QuoteModifier quotes a team:/in: value that contains whitespace, so
// ParseSearch reads it back as one value.
func QuoteModifier(v string) string { return quoteModifier(v) }

// CompileEffects turns \shimmer{…} directives into the visible text plus its
// hidden payload, ready to send.
func CompileEffects(text string) string { return compileEffects(text) }

// DecompileEffects is the inverse, for editing: the directives as typed.
func DecompileEffects(body string) string { return decompileEffects(body) }

// WholeMessageEffect applies one effect to all of text (/shimmer <text>).
func WholeMessageEffect(id byte, text string) string { return wholeMessageEffect(id, text) }

// KaomojiMessage puts face after the optional message text.
func KaomojiMessage(message, face string) string { return kaomojiMessage(message, face) }

// ParseSlash splits "/name args"; ok is false for text that is no command.
func ParseSlash(text string) (name, args string, ok bool) { return parseSlash(text) }

// SplitFirstArg separates a command's first word from the rest.
func SplitFirstArg(args string) (first, rest string) { return splitFirstArg(args) }

// Templates returns the saved composer templates by name.
func Templates() map[string]string { return loadTemplates() }

// SetTemplate saves body as name; an empty body removes the template.
func SetTemplate(name, body string) (map[string]string, error) {
	ts := loadTemplates()
	if name = normalizeTemplateName(name); name != "" {
		if body == "" {
			delete(ts, name)
		} else {
			ts[name] = body
		}
	}
	return ts, writeTemplates(ts)
}

// ExpandGiphy turns a pasted Giphy link into image markdown. With an API key
// the GIF's real title becomes the alt text; without one, or when Giphy does
// not answer, the title comes from the link. ok is false for any other link.
func ExpandGiphy(ctx context.Context, cfg config.GiphyConfig, raw string) (markdown string, ok bool) {
	md, id, ok := giphyExpand(raw, cfg.Rendition)
	if !ok || cfg.APIKey == "" {
		return md, ok
	}
	if r, isGIF := giphyLookup(ctx, cfg.APIKey, id, cfg.Rendition, md)().(giphyResolvedMsg); isGIF && r.err == nil && r.markdown != "" {
		return r.markdown, true
	}
	return md, true
}

// PasteTables rewrites box-drawing tables in pasted text as markdown tables.
func PasteTables(s string) (string, bool) { return convertPastedBoxTables(s) }

// ChannelOpens returns how often each channel was opened in the TUI, for
// ranking a channel switcher.
func ChannelOpens() map[string]int {
	stats, _, _ := loadChannelStats()
	out := make(map[string]int, len(stats))
	for id, s := range stats {
		out[id] = s.OpenCount
	}
	return out
}

// Bounds of the invisible runes MarkEffects brackets a span with: a span of
// effect id opens with EffectMarkBase+id and closes with EffectMarkEnd.
const (
	EffectMarkBase = effSentinelBase
	EffectMarkEnd  = effSentinelEnd
)

// MarkEffects returns the visible text of a message with its effect spans
// bracketed by the marks, or raw itself when it carries no effects.
func MarkEffects(raw string) string { return effectsPreprocess(raw) }

// StripEffectMarks takes the marks out again.
func StripEffectMarks(s string) string { return stripEffectSentinels(s) }

// SummaryLine formats a post for a summary transcript, "" for one that has no
// place in it (system, deleted, empty). names maps user ids to usernames.
func SummaryLine(p *model.Post, names map[string]string) string { return summaryLineWith(p, names) }

// StreamSummary asks the configured model to summarize transcript for
// @username and calls onChunk with every piece of the answer and of the model's
// thinking as they arrive.
func StreamSummary(ctx context.Context, cfg config.SummaryConfig, username, transcript string, onChunk func(content, thinking string)) error {
	m := Model{summaryEndpoint: cfg.Endpoint, summaryAPIKey: cfg.APIKey, summaryModel: cfg.Model, summaryPrompt: cfg.Prompt}
	m.summary.username = username
	system, user := m.buildSummaryMessages(transcript)
	msg := m.openSummaryStreamCmd(ctx, 0, system, user)()
	if failed, ok := msg.(summaryChunkMsg); ok {
		return failed.err
	}
	opened := msg.(summaryStreamOpenedMsg)
	defer opened.cancel()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case c, open := <-opened.ch:
			if !open || c.done {
				return c.err
			}
			onChunk(c.content, c.thinking)
		}
	}
}

// SummaryAnswer drops the thinking a model wrote between <think> tags.
func SummaryAnswer(raw string) string {
	answer, _, _ := splitThinking(raw)
	return answer
}

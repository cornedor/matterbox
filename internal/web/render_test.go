package web

import (
	"strings"
	"testing"

	"matterbox/internal/ui"
)

func TestMessageHTML(t *testing.T) {
	r := newClient(t).srv.render
	for name, tc := range map[string]struct{ in, want, not string }{
		"raw html stays text":     {in: `<img src=x onerror=alert(1)>`, want: "&lt;img", not: "<img"},
		"html block stays text":   {in: "<script>\nalert(1)\n</script>", want: "&lt;script&gt;", not: "<script"},
		"script link is dropped":  {in: "[x](javascript:alert(1))", not: "javascript:"},
		"quote in a link title":   {in: `[x](https://a.example "a\" onclick=\"b")`, not: `" onclick="`},
		"links open outside":      {in: "https://a.example/x", want: `<a target="_blank" rel="noopener noreferrer" href="https://a.example/x">`},
		"line break":              {in: "a\nb", want: "a<br>"},
		"mention keeps full stop": {in: "Ask @mira.", want: `<a class="mention" data-user="mira">@mira</a>.`},
		"own mention":             {in: "@robin @channel", want: `<a class="mention me" data-user="channel">`},
		"mail is no mention":      {in: "mail a@b.example", not: `class="mention"`},
		"channel link":            {in: "see ~incidents", want: `data-channel="incidents"`},
		"hashtag":                 {in: "now #release-2", want: `data-tag="release-2"`},
		"heading is no hashtag":   {in: "it's #1 & it&#39;s", not: "hashtag"},
		"emoji":                   {in: ":tada:", want: `class="emoji"`},
		"custom emoji":            {in: ":harbor:", want: `src="/api/emoji/harbor"`},
		"unknown emoji":           {in: "at 10:30:15 :nope:", want: ":nope:"},
		"code stays as it is":     {in: "`@mira :tada: #x`", want: "<code>@mira :tada: #x</code>"},
		"highlighted code":        {in: "```go\nfunc a() {}\n```", want: `<span class="hl-kd">func</span>`},
		"code of no language":     {in: "```\n<b>\n```", want: "&lt;b&gt;"},
		"table":                   {in: "| a | b |\n|--|--:|\n| 1 | 2 |", want: "<table>"},
		"shrug keeps its arms":    {in: `oh ¯\_(ツ)_/¯ *well*`, want: `oh ¯\_(ツ)_/¯ <em>well</em>`},
		"strikethrough":           {in: "~~no~~", want: "<del>no</del>"},
		"jira key":                {in: "see HARB-128", want: `data-jira="HARB-128"`},
		"other key":               {in: "see UTF-8", not: "data-jira"},
		"formula in a line":       {in: "so $$x^2$$ it is", want: `so <span class="tex" data-tex="x^2"><math display="inline">`},
		"formula of its own":      {in: "see\n$$\n\\frac{a}{b}\n$$\nthere", want: `<span class="tex tex-block" data-tex="\frac{a}{b}">`},
		"latex block":             {in: "```latex\n\\sqrt{x}\n```", want: "<msqrt>"},
		"money is no formula":     {in: "from $5 to $10", want: "from $5 to $10"},
		"text after a formula":    {in: "$$x$$\n\nafter it", want: "</math></span><p>after it</p>"},
		"text right under one":    {in: "$$x$$\nafter it", want: "</math></span><p>after it</p>"},
		"loose dollars are text":  {in: "$$ and $$ or $$\n\nnext", want: "$$ and $$ or $$"},
		"formula in code":         {in: "`$$x$$`", want: "<code>$$x$$</code>"},
		"html in a formula":       {in: `$$\text{<img src=x onerror=alert(1)>}$$`, not: "<img"},
		"tag in a formula":        {in: `$$\text{<style>a</style>}$$`, not: "<style"},
		"attribute in a formula":  {in: `$$\class{a" onclick="b}{y}$$`, not: ` onclick="b"`},
		"formula with macros":     {in: `$$\def\a{b}\a$$`, want: `<code>`, not: "<math"},
		"broken formula":          {in: `$$\frac{a}{$$`, not: "<math"},
		"mention in a formula":    {in: `$$\text{@mira}$$`, not: `class="mention"`},
		"matrix":                  {in: "$$\\begin{matrix}a&b\\\\c&d\\end{matrix}$$", want: "<mtable "},
		"ampersand in a formula":  {in: `$$\text{a & b}$$`, want: "<math"},
		"brace over a formula":    {in: `$$\overbrace{x}$$`, want: "\u23de"},
		"escaped tag in one":      {in: `$$\text{&lt;img src=x&gt;}$$`, not: "<img"},
		"flag emoji":              {in: "\U0001F3F4\U000E0067\U000E0062\U000E0065\U000E006E\U000E0067\U000E007F", want: "\U000E0067"},
	} {
		got := r.message(tc.in)
		if tc.want != "" && !strings.Contains(got, tc.want) {
			t.Errorf("%s: %q lacks %q", name, got, tc.want)
		}
		if tc.not != "" && strings.Contains(got, tc.not) {
			t.Errorf("%s: %q contains %q", name, got, tc.not)
		}
	}
}

func TestAnswersLoadNoImages(t *testing.T) {
	r := newClient(t).srv.render
	for _, in := range []string{
		"![x](https://evil.example/c?d=secret)", "![](https://evil.example/c)", "[![x](https://evil.example/c)](https://a.example)",
		"![x][i]\n\n[i]: https://evil.example/c \"title\"", "![@mira :harbor: \">](https://evil.example/c 'a > b')",
	} {
		if got := r.answer(in); strings.Contains(strings.ReplaceAll(got, `<img class="emoji" src="/api/emoji/`, ""), "<img") {
			t.Errorf("%s: %s still has an image", in, got)
		}
	}
	if got := r.answer("![x](https://a.example/c) :harbor:"); !strings.Contains(got, `href="https://a.example/c">image: x</a>`) || !strings.Contains(got, `src="/api/emoji/harbor"`) {
		t.Errorf("%s: want a link to the image and the emoji", got)
	}
}

func TestEffectsWrapFormattedText(t *testing.T) {
	r := newClient(t).srv.render
	got := r.message(ui.CompileEffects(`\rainbow{big **news**} for @mira`))
	want := `<p><span class="fx fx-rainbow" data-fx="1">big </span><strong><span class="fx fx-rainbow" data-fx="1">news</span></strong> for <a class="mention" data-user="mira">@mira</a></p>`
	if strings.TrimSpace(got) != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

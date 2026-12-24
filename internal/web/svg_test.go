package web

import (
	"encoding/base64"
	"fmt"
	"net/url"
	"strings"
	"testing"
)

func TestCheckSVG(t *testing.T) {
	doc := func(body string) string {
		return `<?xml version="1.0" encoding="ISO-8859-1"?><svg xmlns="http://www.w3.org/2000/svg" xmlns:xlink="http://www.w3.org/1999/xlink">` + body + `</svg>`
	}
	// Ten of ten of ten…: a small file with a billion shapes.
	var bomb strings.Builder
	bomb.WriteString(`<g id="a0"><rect/></g>`)
	for i := 1; i < 10; i++ {
		fmt.Fprintf(&bomb, `<g id="a%d">%s</g>`, i, strings.Repeat(fmt.Sprintf(`<use xlink:href="#a%d"/>`, i-1), 10))
	}
	blur := `<filter id="f"><feGaussianBlur stdDeviation="4"/></filter>`
	for name, c := range map[string]struct {
		svg string
		ok  bool
	}{
		"a drawing":              {doc(strings.Repeat(`<path d="m684.2 3163s1.516-21.22-8-21c-8.609 0.2-189.6 529-415 504" style="fill:#ccc"/>`, 2000)), true},
		"icons used twice":       {doc(`<defs><g id="i"><path d="M0 0h1"/></g></defs><use href="#i"/><use href="#i"/>`), true},
		"a shadow":               {doc(blur + strings.Repeat(`<rect filter="url(#f)"/>`, 20)), true},
		"a spinner":              {doc(`<circle><animateTransform attributeName="transform"/></circle>`), true},
		"names of Illustrator":   {`<!DOCTYPE svg PUBLIC "x" "y" [ <!ENTITY ns_svg "http://www.w3.org/2000/svg"> ]><svg xmlns="&ns_svg;"><rect/></svg>`, true},
		"it repeats itself":      {doc(`<g id="a"><use href="#a"/></g>`), false},
		"classes with a clip":    {doc(`<style>.a{clip-path:url(#c);fill:red}</style>` + strings.Repeat(`<rect class="a"/>`, 5000)), true},
		"too many shapes":        {doc(strings.Repeat(`<rect/>`, maxSVGCost+1)), false},
		"a billion by reference": {doc(bomb.String()), false},
		"a shadow on everything": {doc(blur + strings.Repeat(`<rect filter="url(#f)"/>`, 500)), false},
		"the same by a class":    {doc(blur + `<style>.a{filter:url(#f)}</style>` + strings.Repeat(`<rect class="a"/>`, 500)), false},
		"the same by its name":   {doc(blur + `<style>rect{fill:red;filter/**/:url(#f)}</style>` + strings.Repeat(`<rect/>`, 500)), false},
		"a blur of its own":      {doc(strings.Repeat(`<rect filter="blur(4px)"/>`, 500)), false},
		"a class for one shape":  {doc(blur + `<style>.a{filter:url(#f)}</style><rect class="a"/>` + strings.Repeat(`<rect class="b"/>`, 5000)), true},
		"gradients everywhere":   {doc(`<linearGradient id="l"><stop/><stop/><stop/></linearGradient>` + strings.Repeat(`<rect fill="url(#l)"/>`, 9000)), true},
		"Latin-1":                {doc("<title>caf\xe9</title>"), true},
		"noise, many times":      {doc(`<filter id="f">` + strings.Repeat(`<feTurbulence/>`, 20) + `</filter><rect filter="url(#f)"/>`), false},
		"everything moves":       {doc(strings.Repeat(`<rect><animate/></rect>`, 1000)), false},
		// What a review found.
		"a drawing inside":       {doc(`<image href="data:image/svg+xml;base64,` + base64.StdEncoding.EncodeToString([]byte(doc(`<rect/>`))) + `"/>`), true},
		"a heavy one inside":     {doc(`<image href="data:image/svg+xml,` + url.PathEscape(doc(strings.Repeat(`<rect/>`, maxSVGCost))) + `"/>`), false},
		"one name, many times":   {`<!DOCTYPE svg [ <!ENTITY b "` + strings.Repeat("x", 1000) + `"> ]><svg><style>` + strings.Repeat("&b;", 10000) + `</style></svg>`, false},
		"a class, repeated":      {doc(blur + `<style>.a{filter:url(#f)}</style><rect id="r" class="a"/>` + strings.Repeat(`<use href="#r"/>`, 500)), false},
		"a name in code":         {doc(`<g id="b">` + strings.Repeat(`<rect/>`, 1000) + `</g>` + strings.Repeat(`<use href="#%62"/>`, 100)), false},
		"a name of another":      {doc(`<g xmlns:q="q" q:id="b"/><g id="b">` + strings.Repeat(`<rect/>`, 1000) + `</g>` + strings.Repeat(`<use href="#b"/>`, 100)), false},
		"marks on every point":   {doc(`<marker id="m"><path/></marker><g marker-mid="url(#m)"><path d="M0 0` + strings.Repeat(`h1`, 40000) + `"/></g>`), false},
		"arrows":                 {doc(`<style>path{marker-end:url(#m)}</style><marker id="m"><path d="M0 0h9"/></marker>` + strings.Repeat(`<path d="M0 0h9"/>`, 1000)), true},
		"text, repeated":         {doc(`<text id="t">` + strings.Repeat("text ", 9000) + `</text>` + strings.Repeat(`<use href="#t"/>`, 100)), false},
		"tiny dashes in a style": {doc(`<g style="STROKE-DASHARRAY:.001">` + strings.Repeat(`<path d="M0 0H999"/>`, 20) + `</g>`), false},
		"dashes":                 {doc(`<g stroke-dasharray="4 2">` + strings.Repeat(`<path d="M0 0C10 10 200 200 500 90"/>`, 900) + `</g>`), true},
		"capitals":               {doc(strings.Repeat(`<rect style="Filter:blur(20px)"/>`, 500)), false},
		"a pattern on a group":   {doc(`<pattern id="p">` + strings.Repeat(`<rect/>`, 100) + `</pattern><g fill="url(#p)">` + strings.Repeat(`<rect/>`, 1000) + `</g>`), false},
		"a rule in a rule":       {doc(blur + `<style>.a{.b{fill:red}filter:url(#f)}</style>` + strings.Repeat(`<rect class="a"/>`, 500)), false},
		"a rule for others":      {doc(blur + `<style>:not(b){filter:url(#f)}</style>` + strings.Repeat(`<rect/>`, 500)), false},
		"labels of a diagram":    {doc(strings.Repeat(`<switch><foreignObject><div xmlns="http://www.w3.org/1999/xhtml"><div>Label</div></div></foreignObject><text>Label</text></switch>`, 1000)), true},
		"steps of an animation":  {doc(`<style>@keyframes k{` + strings.Repeat(`5%{animation-timing-function:ease;opacity:1}`, 21) + `}.a{animation:k 1s}</style><rect class="a"/>` + strings.Repeat(`<rect/>`, 1000)), true},
		"a large one that moves": {doc(`<g><animateTransform/>` + strings.Repeat(`<rect/>`, 20000) + `</g>`), false},
		"an icon font":           {doc(`<style>.i:before{content:"\f000"}</style><rect/>`), true},
		"a name with an escape":  {doc(blur + `<style>.a{fi\6cter:url(#f)}</style>`), false},
		"filters used once":      {doc(strings.Repeat(blur, 200) + `<rect filter="url(#f)"/>`), true},
		"entities in entities":   {`<!DOCTYPE svg [ <!ENTITY a "aaaa"> <!ENTITY b "&a;&a;"> ]><svg>&b;</svg>`, false},
		"very deep":              {doc(strings.Repeat(`<g>`, 1000) + strings.Repeat(`</g>`, 1000)), false},
		"tiny dashes":            {doc(strings.Repeat(`<path stroke-dasharray="0.001 0.001" d="M0 0h999"/>`, 20)), false},
		"not a drawing":          {`<svg><rect></svg>`, false},
	} {
		if err := checkSVG([]byte(c.svg)); (err == nil) != c.ok {
			t.Errorf("%s: %v", name, err)
		}
	}
}

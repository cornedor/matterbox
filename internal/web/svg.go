package web

import (
	"bytes"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"io"
	"math"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/net/html/charset"
)

// What an SVG may cost to draw. A browser draws one in the page itself, so a
// drawing with a million shapes, or a few that are repeated a million times,
// would freeze the conversation it was sent in. One unit is about a plain shape.
// It is an estimate: what it can't look into is refused, and then the file is
// only a download.
const (
	maxSVGCost   = 30_000
	maxSVGMoving = 1_500 // a drawing that moves is drawn again for every frame
	maxSVGSize   = 4 << 20
	maxSVGDepth  = 256
	maxSVGInner  = 2 // drawings within drawings

	svgPathBytes  = 100    // of path data that cost as much as a shape
	svgTextBytes  = 20     // of text
	svgImageBytes = 10_000 // of a picture inside
	svgDashes     = 10     // of a dashed line
	svgImageCost  = 10
	svgMoveCost   = 10
	svgLayerCost  = 10   // a mask, or colours that mix with what is below
	svgBlurCost   = 200  // one step of a filter, over a whole area
	svgNoiseCost  = 2000 // a step that computes every pixel itself
)

var (
	errSVGHeavy  = errors.New("the drawing is too heavy")
	svgRefRe     = regexp.MustCompile(`(?i)url\(\s*['"]?[^'")]*#([^'")]+)`)
	svgEntityRe  = regexp.MustCompile(`<!ENTITY\s+(%?)\s*([\w:.-]+)\s+(?:"([^"]*)"|'([^']*)')`)
	svgQuotedRe  = regexp.MustCompile(`(?s)/\*.*?(?:\*/|\z)|"(?:[^"\\\n]|\\.)*"|'(?:[^'\\\n]|\\.)*'`)
	svgSimpleRe  = regexp.MustCompile(`^([.#]?[\w-]+)(?:[.#:][\w-]+|::[\w-]+)*$`)
	svgPathRe    = regexp.MustCompile(`[A-Za-z]|[-+]?(?:\d+\.?\d*|\.\d+)(?:[eE][-+]?\d+)?`)
	svgPainted   = []string{"fill", "stroke", "filter", "mask", "clip-path", "marker-start", "marker-mid", "marker-end", "stroke-dasharray"}
	svgShapes    = []string{"path", "line", "polyline", "polygon", "rect", "circle", "ellipse", "text"}
	svgDefined   = []string{"defs", "symbol", "mask", "clipPath", "marker", "pattern", "filter", "linearGradient", "radialGradient"}
	svgRepeating = []string{"use", "feImage", "pattern", "linearGradient", "radialGradient"}
)

// svgNode is an element, or a rule of a stylesheet.
type svgNode struct {
	name   string
	cost   int
	kids   []*svgNode
	styles []*svgNode // the rules that are about it
	refs   []string   // what it draws again by naming it
	// What the shapes in it have too: a dash, what is on their points, and
	// what they are filled with.
	dash    float64
	markers []string
	paints  []string
	// Of a shape: its path or points, and its length if that is known.
	points string
	length float64
	// charge is what the shape costs by what it has from the elements around it.
	charge int
	// total is the cost with everything in it, once it is known in this round.
	total, round int
	isBusy       bool
}

type svgDrawing struct {
	root    *svgNode
	nodes   []*svgNode
	byID    map[string]*svgNode
	rules   map[string]*svgNode // by .class, #id, element or *
	frames  *svgNode            // what the steps of its animations do
	moves   bool
	isHeavy bool // something in it is refused
	round   int
}

// checkSVG tells whether a browser can draw an SVG without trouble.
func checkSVG(data []byte) error {
	_, _, err := svgCost(data, 0)
	return err
}

func svgCost(data []byte, depth int) (cost int, moves bool, err error) {
	if len(data) > maxSVGSize || depth > maxSVGInner {
		return 0, false, errSVGHeavy
	}
	d := &svgDrawing{root: &svgNode{}, byID: map[string]*svgNode{}, rules: map[string]*svgNode{}, frames: &svgNode{}}
	css, err := d.read(data, depth)
	if err != nil {
		return 0, false, err
	}
	d.stylesheet(css)
	if d.isHeavy {
		return 0, false, errSVGHeavy
	}
	for _, n := range d.nodes {
		if r := d.rules[n.name]; r != nil {
			n.styles = append(n.styles, r)
		}
		if r := d.rules["*"]; r != nil {
			n.styles = append(n.styles, r)
		}
	}
	// The second time knows what a pattern in a pattern costs.
	for range 2 {
		d.charge()
	}
	d.round++
	cost = d.add(d.root)
	limit := maxSVGCost
	if d.moves {
		limit = maxSVGMoving
	}
	if d.isHeavy || cost > limit {
		return 0, false, errSVGHeavy
	}
	return cost, d.moves, nil
}

// read makes the tree of elements, and returns the text of the stylesheets.
func (d *svgDrawing) read(data []byte, depth int) (string, error) {
	x := xml.NewDecoder(bytes.NewReader(data))
	x.CharsetReader = charset.NewReaderLabel
	open, css := []*svgNode{d.root}, strings.Builder{}
	inStyle, inText, classes := 0, 0, map[*svgNode][]string{}
	for {
		tok, err := x.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", err
		}
		switch t := tok.(type) {
		case xml.ProcInst:
			if t.Target == "xml-stylesheet" && bytes.Contains(t.Inst, []byte("data:")) {
				return "", errSVGHeavy
			}
		case xml.Directive:
			if x.Entity, err = svgEntities(t, data); err != nil {
				return "", err
			}
		case xml.StartElement:
			if len(d.nodes) >= maxSVGCost || len(open) > maxSVGDepth {
				return "", errSVGHeavy
			}
			n := d.element(t, depth)
			if d.isHeavy {
				return "", errSVGHeavy
			}
			for _, a := range t.Attr {
				if a.Name.Space == "" && a.Name.Local == "class" {
					classes[n] = strings.Fields(a.Value)
				}
				if a.Name.Space == "" && a.Name.Local == "id" && d.byID[a.Value] == nil {
					d.byID[a.Value] = n
				}
			}
			if n.name == "style" || inStyle > 0 {
				inStyle++
			}
			if n.name == "text" || n.name == "foreignObject" || inText > 0 {
				inText++
			}
			parent := open[len(open)-1]
			parent.kids = append(parent.kids, n)
			open = append(open, n)
		case xml.EndElement:
			open = open[:len(open)-1]
			inStyle, inText = max(inStyle-1, 0), max(inText-1, 0)
		case xml.CharData:
			if inStyle > 0 {
				css.Write(t)
			} else if inText > 0 {
				open[len(open)-1].cost += len(bytes.TrimSpace(t)) / svgTextBytes
			}
		}
	}
	for n, names := range classes {
		for _, c := range names {
			n.styles = append(n.styles, d.rule("."+c))
		}
	}
	for id, n := range d.byID {
		n.styles = append(n.styles, d.rule("#"+id))
	}
	return css.String(), nil
}

// rule is all that the stylesheets say about a class, an id or an element.
func (d *svgDrawing) rule(key string) *svgNode {
	if d.rules[key] == nil {
		d.rules[key] = &svgNode{}
	}
	return d.rules[key]
}

func (d *svgDrawing) element(t xml.StartElement, depth int) *svgNode {
	n := &svgNode{name: t.Name.Local, cost: 1}
	d.nodes = append(d.nodes, n)
	switch {
	case slices.Contains(svgDefined, n.name):
		n.cost = 0
	case n.name == "feTurbulence" || n.name == "feMorphology" || strings.HasSuffix(n.name, "Lighting"):
		n.cost = svgNoiseCost
	case strings.HasPrefix(n.name, "fe") && n.name != "feMergeNode" && !strings.HasPrefix(n.name, "feFunc"):
		n.cost = svgBlurCost
	case strings.HasPrefix(n.name, "animate") || n.name == "set":
		n.cost, d.moves = svgMoveCost, true
	case n.name == "image" || n.name == "img":
		n.cost = svgImageCost
	}
	isDash := slices.ContainsFunc(t.Attr, func(a xml.Attr) bool { return a.Name.Local == "attributeName" && a.Value == "stroke-dasharray" })
	size, exact := 0.0, 0.0
	for _, a := range t.Attr {
		switch name := a.Name.Local; name {
		case "d", "points":
			n.cost += len(a.Value) / svgPathBytes
			n.points = a.Value
		case "width", "height", "r", "rx", "ry", "x1", "x2", "y1", "y2":
			v, _ := strconv.ParseFloat(strings.TrimRight(a.Value, "%abcdefghijklmnopqrstuvwxyz"), 64)
			size += math.Abs(v)
		case "pathLength":
			exact, _ = strconv.ParseFloat(a.Value, 64)
		case "href", "src":
			d.link(n, strings.TrimSpace(a.Value), depth)
		case "srcset":
			d.isHeavy = d.isHeavy || strings.Contains(a.Value, "data:")
		case "style":
			d.declare(n, d.plainCSS(a.Value))
		case "values", "from", "to", "by":
			if isDash {
				for _, v := range strings.Split(a.Value, ";") {
					d.declare(n, "stroke-dasharray:"+v)
				}
			}
		default:
			if slices.Contains(svgPainted, name) {
				d.declare(n, name+":"+a.Value)
			}
		}
	}
	n.length = size * 7 // around a circle, at most
	if exact > 0 {
		n.length, n.points = exact, ""
	}
	return n
}

// link is an address in the drawing: a piece of itself, or a picture in it.
func (d *svgDrawing) link(n *svgNode, to string, depth int) {
	lower := strings.ToLower(to[:min(len(to), 40)])
	if !strings.HasPrefix(lower, "data:") {
		if _, id, ok := strings.Cut(to, "#"); ok && slices.Contains(svgRepeating, n.name) {
			n.refs = append(n.refs, svgID(id))
		}
		return
	}
	if !strings.HasPrefix(lower, "data:image/svg") {
		n.cost += len(to) / svgImageBytes
		d.isHeavy = d.isHeavy || !strings.HasPrefix(lower, "data:image/") && n.name != "a"
		return
	}
	head, body, _ := strings.Cut(to, ",")
	inner, err := url.PathUnescape(body)
	if err != nil {
		inner = body
	}
	if strings.HasSuffix(strings.ToLower(strings.TrimSpace(head)), "base64") {
		b, err := base64.StdEncoding.DecodeString(strings.Join(strings.Fields(inner), ""))
		if err != nil {
			return // no browser shows it either
		}
		inner = string(b)
	}
	cost, moves, err := svgCost([]byte(inner), depth+1)
	d.isHeavy = d.isHeavy || errors.Is(err, errSVGHeavy)
	d.moves = d.moves || moves
	n.cost += cost
}

func svgID(s string) string {
	s = strings.TrimSpace(s)
	if id, err := url.PathUnescape(s); err == nil {
		return id
	}
	return s
}

// plainCSS is CSS without remarks and without the texts in it that could be
// read as something else.
func (d *svgDrawing) plainCSS(css string) string {
	if strings.ContainsAny(css, `"'/`) {
		css = svgQuotedRe.ReplaceAllStringFunc(css, func(s string) string {
			if s[0] == '/' {
				return " "
			}
			if strings.ContainsAny(s, `{};\`) {
				d.isHeavy = d.isHeavy || strings.Contains(s, "#")
				return `""`
			}
			return s
		})
	}
	// Names written another way, which aren't looked into.
	d.isHeavy = d.isHeavy || strings.Contains(css, `\`)
	return css
}

// stylesheet reads rules, which can have rules in them.
func (d *svgDrawing) stylesheet(css string) {
	css = d.plainCSS(css)
	type block struct {
		about    []*svgNode
		isFrames bool
	}
	open := []block{{}}
	for css != "" && !d.isHeavy {
		i := strings.IndexAny(css, "{};")
		if i < 0 {
			i = len(css) - 1
		}
		text, end := strings.TrimSpace(css[:i]), css[i]
		css = css[i+1:]
		top := open[len(open)-1]
		if end != '{' {
			if strings.HasPrefix(text, "@") {
				d.isHeavy = d.isHeavy || strings.Contains(text, "data:")
			} else if text != "" {
				for _, n := range top.about {
					d.declare(n, text)
				}
			}
			if end == '}' && len(open) > 1 {
				open = open[:len(open)-1]
			}
			continue
		}
		if len(open) > maxSVGDepth {
			d.isHeavy = true
			return
		}
		switch lower := strings.ToLower(text); {
		case top.isFrames || strings.HasPrefix(lower, "@") && strings.Contains(lower, "keyframes"):
			open = append(open, block{[]*svgNode{d.frames}, true})
		case strings.HasPrefix(lower, "@font-face"):
			open = append(open, block{})
		case strings.HasPrefix(lower, "@"):
			open = append(open, top)
		default:
			open = append(open, block{about: d.about(text)})
		}
	}
}

// about returns the rules a selector stands for: of what its last part names,
// or of everything.
func (d *svgDrawing) about(selector string) []*svgNode {
	if strings.ContainsAny(selector, "(&") {
		return []*svgNode{d.rule("*")}
	}
	var out []*svgNode
	for _, s := range strings.Split(selector, ",") {
		key, parts := "*", strings.FieldsFunc(s, func(r rune) bool { return strings.ContainsRune(" \t\r\n>+~", r) })
		if len(parts) > 0 {
			if m := svgSimpleRe.FindStringSubmatch(parts[len(parts)-1]); m != nil {
				key = m[1]
			}
		}
		if n := d.rule(key); !slices.Contains(out, n) {
			out = append(out, n)
		}
		if len(out) > 100 {
			return []*svgNode{d.rule("*")}
		}
	}
	return out
}

// declare adds what the declarations of a style ask for.
func (d *svgDrawing) declare(n *svgNode, css string) {
	for _, one := range strings.Split(css, ";") {
		name, value, ok := strings.Cut(one, ":")
		if !ok {
			continue
		}
		name, lower := strings.ToLower(strings.TrimSpace(name)), strings.ToLower(value)
		if strings.Contains(lower, "data:image/svg") || strings.Contains(lower, "data:text") || strings.Contains(value, `\`) || strings.HasPrefix(name, "--") && strings.Contains(lower, "url(") {
			d.isHeavy = true
			return
		}
		var ids []string
		if strings.Contains(lower, "url(") {
			for _, m := range svgRefRe.FindAllStringSubmatch(value, -1) {
				ids = append(ids, svgID(m[1]))
			}
		}
		if strings.Contains(lower, "path(") {
			n.cost += len(value) / svgPathBytes
		}
		switch strings.TrimPrefix(name, "-webkit-") {
		case "filter", "backdrop-filter":
			n.cost += (strings.Count(lower, "(") - strings.Count(lower, "url(")) * svgBlurCost
			n.refs = append(n.refs, ids...)
		case "mask", "mask-image":
			n.cost += len(ids) * svgLayerCost
			n.refs = append(n.refs, ids...)
		case "mix-blend-mode":
			n.cost += svgLayerCost
		case "animation", "animation-name":
			if strings.TrimSpace(lower) != "none" {
				n.cost += svgMoveCost
				d.moves = true
				if n != d.frames && !slices.Contains(n.styles, d.frames) {
					n.styles = append(n.styles, d.frames)
				}
			}
		case "stroke-dasharray":
			if v := dashLength(lower); v > 0 && (n.dash == 0 || v < n.dash) {
				n.dash = v
			}
		case "fill", "stroke":
			n.paints = d.also(n.paints, ids)
		case "marker", "marker-start", "marker-mid", "marker-end":
			n.markers = d.also(n.markers, ids)
		default:
			n.refs = append(n.refs, ids...)
		}
	}
}

// also adds names that aren't there yet. They are looked up for every shape.
func (d *svgDrawing) also(to, ids []string) []string {
	for _, id := range ids {
		if !slices.Contains(to, id) {
			to = append(to, id)
		}
	}
	d.isHeavy = d.isHeavy || len(to) > 100
	return to
}

// dashLength is the length of a pattern of dashes, 0 for a line without.
func dashLength(value string) float64 {
	if strings.Contains(value, "(") {
		return .001 // something that is only known when it is drawn
	}
	sum := 0.0
	for _, f := range strings.FieldsFunc(value, func(r rune) bool { return strings.ContainsRune(", \t\r\n", r) }) {
		v, err := strconv.ParseFloat(strings.TrimRight(f, "%abcdefghijklmnopqrstuvwxyz"), 64)
		if err != nil || v < 0 {
			return 0
		}
		sum += v
	}
	return sum
}

// svgInherited is what a shape has from the elements around it.
type svgInherited struct {
	dash          float64
	marker, paint int
}

// charge adds to every shape what it has from the elements around it.
func (d *svgDrawing) charge() {
	d.round++
	var used svgInherited // what a <use> hands to a shape that is elsewhere
	var walk func(n *svgNode, in svgInherited)
	walk = func(n *svgNode, in svgInherited) {
		own := svgInherited{}
		for _, s := range append([]*svgNode{n}, n.styles...) {
			if s.dash > 0 && (own.dash == 0 || s.dash < own.dash) {
				own.dash = s.dash
			}
			own.marker = max(own.marker, d.heaviest(s.markers))
			own.paint = max(own.paint, d.heaviest(s.paints))
		}
		if own.dash > 0 {
			in.dash = own.dash
		}
		in.marker, in.paint = max(in.marker, own.marker), max(in.paint, own.paint)
		if n.name == "use" {
			if in.dash > 0 && (used.dash == 0 || in.dash < used.dash) {
				used.dash = in.dash
			}
			used.marker, used.paint = max(used.marker, in.marker), max(used.paint, in.paint)
		}
		n.charge = n.shapeCost(in)
		for _, k := range n.kids {
			walk(k, in)
		}
	}
	walk(d.root, svgInherited{})
	if used != (svgInherited{}) {
		for _, n := range d.nodes {
			n.charge = min(n.charge+n.shapeCost(used), maxSVGCost+1)
		}
	}
}

func (d *svgDrawing) heaviest(ids []string) int {
	most := 0
	for _, id := range ids {
		if n := d.byID[id]; n != nil {
			most = max(most, d.add(n))
		}
	}
	return most
}

func (n *svgNode) shapeCost(in svgInherited) int {
	if in == (svgInherited{}) || !slices.Contains(svgShapes, n.name) {
		return 0
	}
	cost := float64(in.paint)
	if in.dash > 0 || in.marker > 0 {
		length, points := svgPathLength(n.points)
		cost += float64(in.marker) * float64(max(points, 2))
		if in.dash > 0 {
			cost += (n.length + length) / in.dash / svgDashes
		}
	}
	return int(min(cost, maxSVGCost+1))
}

// svgPathLength is about how long a path is, and how many points it has.
func svgPathLength(path string) (length float64, points int) {
	if path == "" {
		return 0, 0
	}
	var last [2]float64
	command, i, isOwn := byte('L'), 0, false
	for _, t := range svgPathRe.FindAllString(path, -1) {
		if c := t[0] | 0x20; c >= 'a' && c <= 'z' {
			command, i, isOwn = c, 0, t[0] == c
			points++
			continue
		}
		v, _ := strconv.ParseFloat(t, 64)
		axis := i % 2
		switch command {
		case 'h':
			axis = 0
		case 'v':
			axis = 1
		case 'a': // rx ry angle large sweep x y
			if at := i % 7; at < 5 {
				if at < 2 {
					length += 3 * math.Abs(v)
				}
				i++
				continue
			} else {
				axis = at - 5
			}
		}
		if isOwn {
			length += math.Abs(v)
		} else {
			length += math.Abs(v - last[axis])
			last[axis] = v
		}
		if i++; axis == 1 {
			points++
		}
	}
	return length, points
}

// add is what drawing the element costs with all that is in it and all that it
// repeats. It stops counting above the limit.
func (d *svgDrawing) add(n *svgNode) int {
	if n.isBusy {
		d.isHeavy = true // it repeats itself: a browser leaves that out, but where?
		return 0
	}
	if n.round == d.round {
		return n.total
	}
	n.isBusy = true
	sum := n.cost + n.charge
	plus := func(more int) { sum = min(sum+more, maxSVGCost+1) }
	switch n.name {
	case "linearGradient", "radialGradient": // made once for each shape, and cheap
		plus(len(n.kids) / 16)
	case "switch": // draws one of them
		most := 0
		for _, k := range n.kids {
			most = max(most, d.add(k))
		}
		plus(most)
	default:
		for _, k := range n.kids {
			if !slices.Contains(svgDefined, k.name) { // that costs where it is used
				plus(d.add(k))
			}
		}
	}
	for _, s := range n.styles {
		plus(d.add(s))
	}
	for _, id := range n.refs {
		if to := d.byID[id]; to != nil {
			plus(d.add(to))
		}
	}
	n.isBusy, n.total, n.round = false, sum, d.round
	return sum
}

// svgEntities reads the names a document gives to pieces of text, as older
// versions of Illustrator do. A name can be used a million times.
func svgEntities(doctype xml.Directive, data []byte) (map[string]string, error) {
	out, size := map[string]string{}, 0
	for _, m := range svgEntityRe.FindAllSubmatch(append(append([]byte("<!"), doctype...), '>'), 100) {
		name, value := string(m[2]), string(m[3])+string(m[4])
		if len(m[1]) > 0 || strings.ContainsAny(value, "&<%") {
			return nil, errSVGHeavy
		}
		if size += len(value) * bytes.Count(data, []byte("&"+name+";")); size > maxSVGSize {
			return nil, errSVGHeavy
		}
		out[name] = value
	}
	return out, nil
}

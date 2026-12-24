package web

import (
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/net/html/charset"
)

// What an SVG may cost to draw. A browser draws one in the page itself, so a
// drawing with a million shapes, or a few that are repeated a million times,
// would freeze the conversation it was sent in. One unit is about a plain shape.
const (
	maxSVGCost  = 30_000
	maxSVGSize  = 4 << 20
	maxSVGDepth = 256

	svgPathBytes = 100  // of path data that cost as much as a shape
	svgImageCost = 100  // a picture inside
	svgMoveCost  = 50   // an animation
	svgBlurCost  = 200  // one step of a filter, over a whole area
	svgNoiseCost = 2000 // a step that computes every pixel itself
)

var (
	errSVGHeavy = errors.New("the drawing is too heavy")
	svgRefRe    = regexp.MustCompile(`url\(\s*['"]?#([^'")\s]+)`)
	svgEntityRe = regexp.MustCompile(`<!ENTITY\s+(%?)\s*([\w:.-]+)\s+(?:"([^"]*)"|'([^']*)')`)
	svgFilterRe = regexp.MustCompile(`(?:^|[;{\s])(?:backdrop-)?filter\s*:\s*[^;}]*\(`)
	svgRuleRe   = regexp.MustCompile(`([^{}]*)\{([^{}]*)\}`)
	svgRemarkRe = regexp.MustCompile(`(?s)/\*.*?\*/`)
	svgLastRe   = regexp.MustCompile(`([.#]?)([\w-]+)[^\s>+~]*$`)
	svgMoveRe   = regexp.MustCompile(`(?:^|[;{\s])(?:animation|transition)[\w-]*\s*:`)
)

// svgNode is an element: what it costs by itself, what is in it, and what it
// draws again by naming it.
type svgNode struct {
	cost int
	kids []*svgNode
	refs []string
	// isGradient: however many shapes use one, it is made once for each and cheap.
	isGradient bool
	// total is the cost with all of that, once it is known.
	total   int
	isAdded bool
}

// checkSVG tells whether a browser can draw an SVG without trouble.
func checkSVG(data []byte) error {
	if len(data) > maxSVGSize {
		return errSVGHeavy
	}
	d := xml.NewDecoder(bytes.NewReader(data))
	d.CharsetReader = charset.NewReaderLabel
	root, byID := &svgNode{}, map[string]*svgNode{}
	open, elements, classes := []*svgNode{root}, 0, map[string]int{}
	inStyle, style := 0, strings.Builder{}
	for {
		tok, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		switch t := tok.(type) {
		case xml.Directive:
			if d.Entity, err = svgEntities(t); err != nil {
				return err
			}
		case xml.StartElement:
			if elements++; elements > maxSVGCost || len(open) > maxSVGDepth {
				return errSVGHeavy
			}
			n := newSVGNode(t)
			for _, a := range t.Attr {
				switch a.Name.Local {
				case "id":
					if byID[a.Value] == nil {
						byID[a.Value] = n
					}
				case "class":
					for _, c := range strings.Fields(a.Value) {
						classes[c]++
					}
				}
			}
			if t.Name.Local == "style" || inStyle > 0 {
				inStyle++
			}
			parent := open[len(open)-1]
			parent.kids = append(parent.kids, n)
			open = append(open, n)
		case xml.EndElement:
			open = open[:len(open)-1]
			inStyle = max(inStyle-1, 0)
		case xml.CharData:
			if inStyle > 0 {
				style.Write(t)
			}
		}
	}
	cost := root.add(byID)
	// A rule of a stylesheet costs what it does, for every element it is about.
	css := svgRemarkRe.ReplaceAllString(style.String(), " ")
	if strings.Contains(css, `\`) {
		return errSVGHeavy // names written another way, which aren't looked into
	}
	for _, m := range svgRuleRe.FindAllStringSubmatch(css, -1) {
		n := &svgNode{cost: styleCost(m[2])}
		n.refer(m[2])
		each := n.add(byID)
		if each == 0 {
			continue
		}
		for _, selector := range strings.Split(m[1], ",") {
			times := elements
			if last := svgLastRe.FindStringSubmatch(strings.TrimSpace(selector)); last != nil && last[1] == "." {
				times = classes[last[2]]
			} else if last != nil && last[1] == "#" {
				times = 1
			}
			if cost += each * times; cost > maxSVGCost {
				return errSVGHeavy
			}
		}
	}
	if cost > maxSVGCost {
		return errSVGHeavy
	}
	return nil
}

// styleCost is what the declarations of a style cost.
func styleCost(css string) int {
	return len(svgFilterRe.FindAllStringIndex(css, -1))*svgBlurCost + len(svgMoveRe.FindAllStringIndex(css, -1))*svgMoveCost
}

func newSVGNode(t xml.StartElement) *svgNode {
	n := &svgNode{cost: 1}
	switch name := t.Name.Local; {
	case name == "linearGradient" || name == "radialGradient":
		n.isGradient = true
	case name == "feTurbulence" || name == "feMorphology" || strings.HasSuffix(name, "Lighting"):
		n.cost = svgNoiseCost
	case strings.HasPrefix(name, "fe") && name != "feMergeNode" && !strings.HasPrefix(name, "feFunc"):
		n.cost = svgBlurCost
	case strings.HasPrefix(name, "animate") || name == "set":
		n.cost = svgMoveCost
	case name == "image" || name == "foreignObject":
		n.cost = svgImageCost
	}
	for _, a := range t.Attr {
		switch a.Name.Local {
		case "d", "points":
			n.cost += len(a.Value) / svgPathBytes
		case "href":
			v := strings.TrimSpace(a.Value)
			if id, ok := strings.CutPrefix(v, "#"); ok {
				n.refs = append(n.refs, id)
			} else if len(v) > 14 && strings.EqualFold(v[:14], "data:image/svg") {
				n.cost = maxSVGCost + 1 // a drawing in a drawing, which isn't looked into
			}
		case "style":
			n.cost += styleCost(a.Value)
			n.refer(a.Value)
		case "stroke-dasharray":
			n.cost += dashCost(a.Value)
		case "filter":
			n.cost += styleCost("filter:" + a.Value)
			n.refer(a.Value)
		default:
			n.refer(a.Value)
		}
	}
	return n
}

func (n *svgNode) refer(value string) {
	if !strings.Contains(value, "url(") {
		return
	}
	for _, m := range svgRefRe.FindAllStringSubmatch(value, -1) {
		n.refs = append(n.refs, m[1])
	}
}

// dashCost: very short dashes make a line of thousands of pieces.
func dashCost(value string) int {
	sum := 0.0
	for _, f := range strings.FieldsFunc(value, func(r rune) bool { return r == ',' || r == ' ' }) {
		v, err := strconv.ParseFloat(strings.TrimRight(f, "%abcdefghijklmnopqrstuvwxyz"), 64)
		if err != nil {
			return 0 // "none"
		}
		sum += v
	}
	if sum > 0 && sum < .1 {
		return svgNoiseCost
	}
	return 0
}

// add is what drawing the element costs with all that is in it and all that it
// repeats. It stops counting above the limit.
func (n *svgNode) add(byID map[string]*svgNode) int {
	if n.isAdded { // or still busy: what repeats itself isn't drawn
		return n.total
	}
	n.isAdded = true
	if n.isGradient {
		n.total = len(n.kids) / 16
		return n.total
	}
	sum := n.cost
	for _, k := range n.kids {
		sum = min(sum+k.add(byID), maxSVGCost+1)
	}
	for _, id := range n.refs {
		if to := byID[id]; to != nil {
			sum = min(sum+to.add(byID), maxSVGCost+1)
		}
	}
	n.total = sum
	return sum
}

// svgEntities reads the names a document gives to pieces of text, as older
// versions of Illustrator do. Names within names can grow without end.
func svgEntities(doctype xml.Directive) (map[string]string, error) {
	out := map[string]string{}
	for _, m := range svgEntityRe.FindAllSubmatch(append(append([]byte("<!"), doctype...), '>'), -1) {
		value := string(m[3]) + string(m[4])
		if len(m[1]) > 0 || strings.ContainsAny(value, "&<%") || len(value) > 1000 {
			return nil, errSVGHeavy
		}
		out[string(m[2])] = value
	}
	return out, nil
}

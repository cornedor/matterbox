package web

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"html"
	"io"
	"strings"

	"github.com/wyatt915/treeblood"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/parser"
	gmrender "github.com/yuin/goldmark/renderer"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

// Formulas are LaTeX between double dollars, or in a ```latex block. A single
// dollar stays an amount of money: "from $5 to $10" is no formula.

const maxFormula = 4000

var (
	errFormula  = errors.New("not a formula matterbox can draw")
	formulaMark = []byte("$$")
	// Macros could be made to double themselves until memory runs out.
	formulaRefused = []string{`\def`, `\newcommand`, `\renewcommand`}
)

// mathTags are the MathML elements a drawn formula may hold, mathAttrs their
// attributes. treeblood copies text and class names of a formula into its
// output as they are, so whatever else is in there comes from the message.
var (
	mathTags = tagSet("math semantics mrow mi mn mo ms mtext mspace mfrac msqrt mroot mstyle mpadded mphantom " +
		"msub msup msubsup munder mover munderover mmultiscripts mprescripts mtable mtr mtd menclose")
	mathAttrs = tagSet("display mathcolor mathbackground mathvariant mathsize displaystyle scriptlevel form fence stretchy separator " +
		"largeop movablelimits accent accentunder symmetric lspace rspace minsize maxsize width height depth voffset linethickness " +
		"columnalign rowalign columnspacing rowspacing columnlines rowlines frame columnspan rowspan notation")
)

func tagSet(names string) map[string]bool {
	set := map[string]bool{}
	for _, n := range strings.Fields(names) {
		set[n] = true
	}
	return set
}

// formula returns LaTeX as MathML inside an element that keeps the source, for
// a click to copy. LaTeX it can't draw comes back as an error.
func formula(tex string, isBlock bool) (out string, err error) {
	defer func() {
		if recover() != nil { // treeblood indexes past the end of some broken formulas
			out, err = "", errFormula
		}
	}()
	tex = strings.TrimSpace(tex)
	if tex == "" || len(tex) > maxFormula {
		return "", errFormula
	}
	for _, macro := range formulaRefused {
		if strings.Contains(tex, macro) {
			return "", errFormula
		}
	}
	mathml, err := treeblood.TexToMML(tex, nil, isBlock, isBlock)
	if err != nil {
		return "", errFormula
	}
	if mathml, err = cleanMath(mathml); err != nil {
		return "", err
	}
	class := "tex"
	if isBlock {
		class = "tex tex-block"
	}
	return fmt.Sprintf(`<span class="%s" data-tex="%s">%s</span>`, class, html.EscapeString(tex), mathml), nil
}

// cleanMath writes MathML again with nothing but the elements and attributes
// above. An element that is not among them makes the formula an error.
func cleanMath(src string) (string, error) {
	d := xml.NewDecoder(strings.NewReader(src))
	d.Strict = false // treeblood leaves a loose & as it is, and uses entities XML doesn't know
	var b strings.Builder
	for {
		t, err := d.Token()
		if errors.Is(err, io.EOF) {
			return b.String(), nil
		}
		if err != nil {
			return "", errFormula
		}
		switch t := t.(type) {
		case xml.StartElement:
			name := t.Name.Local
			if name == "annotation" { // the source once more
				if err := d.Skip(); err != nil {
					return "", errFormula
				}
				continue
			}
			if !mathTags[name] {
				return "", errFormula
			}
			b.WriteString("<" + name)
			for _, a := range t.Attr {
				if a.Name.Space == "" && mathAttrs[a.Name.Local] {
					fmt.Fprintf(&b, ` %s="%s"`, a.Name.Local, html.EscapeString(a.Value))
				}
			}
			b.WriteByte('>')
		case xml.EndElement:
			b.WriteString("</" + t.Name.Local + ">")
		case xml.CharData:
			if s := string(t); strings.TrimSpace(s) != "" {
				b.WriteString(html.EscapeString(html.UnescapeString(s)))
			}
		default:
			return "", errFormula
		}
	}
}

var kindFormula = ast.NewNodeKind("Formula")

type formulaNode struct {
	ast.BaseBlock
	tex      string
	isClosed bool
}

func (*formulaNode) Kind() ast.NodeKind { return kindFormula }
func (*formulaNode) IsRaw() bool        { return true }
func (n *formulaNode) Dump(src []byte, level int) {
	ast.DumpHelper(n, src, level, map[string]string{"tex": n.tex}, nil)
}

var kindInlineFormula = ast.NewNodeKind("InlineFormula")

type inlineFormulaNode struct {
	ast.BaseInline
	tex string
}

func (*inlineFormulaNode) Kind() ast.NodeKind { return kindInlineFormula }
func (n *inlineFormulaNode) Dump(src []byte, level int) {
	ast.DumpHelper(n, src, level, map[string]string{"tex": n.tex}, nil)
}

// formulaBlocks reads a formula that starts a line and ends one.
type formulaBlocks struct{}

func (formulaBlocks) Trigger() []byte { return []byte{'$'} }

func (formulaBlocks) Open(_ ast.Node, r text.Reader, _ parser.Context) (ast.Node, parser.State) {
	line, seg := r.PeekLine()
	rest, ok := bytes.CutPrefix(bytes.TrimSpace(line), formulaMark)
	if !ok {
		return nil, parser.NoChildren
	}
	if tex, isClosed := bytes.CutSuffix(rest, formulaMark); isClosed && !bytes.Contains(tex, formulaMark) && len(bytes.TrimSpace(tex)) > 0 {
		r.AdvanceToEOL()
		return &formulaNode{tex: string(tex), isClosed: true}, parser.NoChildren
	}
	if bytes.Contains(rest, formulaMark) || !closesLater(r.Source()[seg.Stop:]) {
		return nil, parser.NoChildren
	}
	r.AdvanceToEOL()
	return &formulaNode{tex: string(rest) + "\n"}, parser.NoChildren
}

// closesLater tells if a line further on ends the formula. Without one the
// dollars are text, instead of taking the rest of the message along.
func closesLater(src []byte) bool {
	for line := range bytes.Lines(src) {
		if bytes.HasSuffix(bytes.TrimSpace(line), formulaMark) {
			return true
		}
	}
	return false
}

func (formulaBlocks) Continue(node ast.Node, r text.Reader, _ parser.Context) parser.State {
	n := node.(*formulaNode)
	if n.isClosed { // on the line it opened on, which Open has no way to say
		return parser.Close
	}
	line, _ := r.PeekLine()
	tex, isLast := bytes.CutSuffix(bytes.TrimSpace(line), formulaMark)
	n.tex += string(tex) + "\n"
	r.AdvanceToEOL()
	if isLast {
		return parser.Close
	}
	return parser.Continue | parser.NoChildren
}

func (formulaBlocks) Close(ast.Node, text.Reader, parser.Context) {}
func (formulaBlocks) CanInterruptParagraph() bool                 { return true }
func (formulaBlocks) CanAcceptIndentedLine() bool                 { return false }

// formulaInlines reads a formula between words. Its dollars stand against it,
// so that "$$ and $$" stays text.
type formulaInlines struct{}

func (formulaInlines) Trigger() []byte { return []byte{'$'} }

func (formulaInlines) Parse(_ ast.Node, r text.Reader, _ parser.Context) ast.Node {
	line, _ := r.PeekLine()
	rest, ok := bytes.CutPrefix(line, formulaMark)
	if !ok {
		return nil
	}
	tex, _, ok := bytes.Cut(rest, formulaMark)
	if !ok || len(tex) == 0 || len(bytes.TrimSpace(tex)) != len(tex) {
		return nil
	}
	r.Advance(len(tex) + 2*len(formulaMark))
	return &inlineFormulaNode{tex: string(tex)}
}

type formulaRenderer struct{}

func (formulaRenderer) RegisterFuncs(reg gmrender.NodeRendererFuncRegisterer) {
	reg.Register(kindFormula, func(w util.BufWriter, _ []byte, n ast.Node, entering bool) (ast.WalkStatus, error) {
		if entering {
			tex := n.(*formulaNode).tex
			out, err := formula(tex, true)
			if err != nil {
				out = codeBlock(strings.TrimSpace(tex), "latex")
			}
			_, _ = w.WriteString(out)
		}
		return ast.WalkSkipChildren, nil
	})
	reg.Register(kindInlineFormula, func(w util.BufWriter, _ []byte, n ast.Node, entering bool) (ast.WalkStatus, error) {
		if entering {
			tex := n.(*inlineFormulaNode).tex
			out, err := formula(tex, false)
			if err != nil {
				out = "<code>" + html.EscapeString(tex) + "</code>"
			}
			_, _ = w.WriteString(out)
		}
		return ast.WalkSkipChildren, nil
	})
}

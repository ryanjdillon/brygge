package supplierinvoice

import (
	"sort"
	"strings"

	"github.com/ledongthuc/pdf"
)

// maxFormOps caps the operators read from the forms of one page.
const maxFormOps = 200000

// formGlyphs reads the text in the Form XObjects of a page. The vendored
// reader does not follow the "Do" operator, so a page that only draws one
// form (Visma Business does this) gives it no text. This is the fallback
// for such a page: it reads each form of the page, one level deep, with a
// small interpreter for the text operators.
//
// Only the position of each text matters, as pageLines orders by it. The
// bytes of a string are read as Latin-1, which is what WinAnsiEncoding is
// for the letters an invoice uses.
func formGlyphs(p pdf.Page) []pdf.Text {
	xo := p.Resources().Key("XObject")
	names := xo.Keys()
	sort.Strings(names)
	var out []pdf.Text
	ops := 0
	for _, name := range names {
		form := xo.Key(name)
		if form.Key("Subtype").Name() != "Form" {
			continue
		}
		out = append(out, formText(form, &ops)...)
	}
	return out
}

// mat is a PDF matrix [a b c d e f].
type mat [6]float64

var identMat = mat{1, 0, 0, 1, 0, 0}

// mul returns m followed by n (row-vector convention, as in the PDF
// specification: point * m * n).
func (m mat) mul(n mat) mat {
	return mat{
		m[0]*n[0] + m[1]*n[2], m[0]*n[1] + m[1]*n[3],
		m[2]*n[0] + m[3]*n[2], m[2]*n[1] + m[3]*n[3],
		m[4]*n[0] + m[5]*n[2] + n[4], m[4]*n[1] + m[5]*n[3] + n[5],
	}
}

func matrixArgs(args []pdf.Value) (mat, bool) {
	if len(args) != 6 {
		return mat{}, false
	}
	var m mat
	for i, a := range args {
		m[i] = a.Float64()
	}
	return m, true
}

// formReader is the state of the small interpreter: the current
// transformation matrix with its stack, and the text matrices.
type formReader struct {
	ctm, tm, tlm mat
	stack        []mat
	out          []pdf.Text
}

func formText(form pdf.Value, ops *int) []pdf.Text {
	r := &formReader{ctm: identMat, tm: identMat, tlm: identMat}
	if m, ok := matrixArgs(arrayValues(form.Key("Matrix"))); ok {
		r.ctm = m
	}
	pdf.Interpret(form, func(stk *pdf.Stack, op string) {
		args := make([]pdf.Value, stk.Len())
		for i := len(args) - 1; i >= 0; i-- {
			args[i] = stk.Pop()
		}
		if *ops++; *ops > maxFormOps {
			return
		}
		r.apply(op, args)
	})
	return r.out
}

func (r *formReader) emit(s string) {
	if strings.TrimSpace(s) == "" {
		return
	}
	pos := r.tm.mul(r.ctm)
	r.out = append(r.out, pdf.Text{S: s, X: pos[4], Y: pos[5]})
}

// apply runs one operator; the ones that do not move or show text are
// ignored.
func (r *formReader) apply(op string, args []pdf.Value) {
	switch op {
	case "q":
		r.stack = append(r.stack, r.ctm)
	case "Q":
		if n := len(r.stack); n > 0 {
			r.ctm, r.stack = r.stack[n-1], r.stack[:n-1]
		}
	case "cm":
		if m, ok := matrixArgs(args); ok {
			r.ctm = m.mul(r.ctm)
		}
	case "BT":
		r.tm, r.tlm = identMat, identMat
	case "Tm":
		if m, ok := matrixArgs(args); ok {
			r.tm, r.tlm = m, m
		}
	case "Td", "TD":
		if len(args) == 2 {
			r.tlm = mat{1, 0, 0, 1, args[0].Float64(), args[1].Float64()}.mul(r.tlm)
			r.tm = r.tlm
		}
	case "Tj", "'", "\"":
		if len(args) > 0 {
			r.emit(latin1(args[len(args)-1].RawString()))
		}
	case "TJ":
		if len(args) == 1 {
			r.emit(joinStrings(arrayValues(args[0])))
		}
	}
}

// joinStrings joins the strings of a TJ array; the numbers between them
// (kerning) are dropped.
func joinStrings(vals []pdf.Value) string {
	var b strings.Builder
	for _, e := range vals {
		if e.Kind() == pdf.String {
			b.WriteString(latin1(e.RawString()))
		}
	}
	return b.String()
}

func arrayValues(v pdf.Value) []pdf.Value {
	if v.Kind() != pdf.Array {
		return nil
	}
	out := make([]pdf.Value, v.Len())
	for i := range out {
		out[i] = v.Index(i)
	}
	return out
}

func latin1(s string) string {
	r := make([]rune, 0, len(s))
	for i := 0; i < len(s); i++ {
		r = append(r, rune(s[i]))
	}
	return string(r)
}

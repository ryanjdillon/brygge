package supplierinvoice

import (
	"bytes"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/ledongthuc/pdf"
)

// maxTextPages caps the pages read from one PDF. An invoice has one to a
// few; the rest of a long file is not read.
const maxTextPages = 10

// maxTextBytes caps the text kept from one PDF.
const maxTextBytes = 256 << 10

// ErrNoText is a PDF with no text layer (a scan) or one the reader cannot
// open. The invoice is kept for manual entry.
var ErrNoText = errors.New("the PDF has no readable text")

// ExtractText returns the text layer of a PDF, one line per baseline, top
// to bottom, pages separated by a form feed. It never runs an external
// program. A PDF the reader cannot parse, or a panic in the reader on a
// malformed file, is ErrNoText.
func ExtractText(data []byte) (text string, err error) {
	defer func() {
		if r := recover(); r != nil {
			text, err = "", fmt.Errorf("%w: reader panic: %v", ErrNoText, r)
		}
	}()
	// Some generators pad the file with NUL bytes after the last %%EOF; the
	// reader wants %%EOF at the very end.
	data = bytes.TrimRight(data, "\x00")
	r, err := pdf.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrNoText, err)
	}
	var b strings.Builder
	n := r.NumPage()
	if n > maxTextPages {
		n = maxTextPages
	}
	for i := 1; i <= n; i++ {
		p := r.Page(i)
		if p.V.IsNull() {
			continue
		}
		if i > 1 {
			b.WriteString("\f\n")
		}
		glyphs := p.Content().Text
		if len(glyphs) == 0 {
			glyphs = formGlyphs(p)
		}
		for _, line := range pageLines(glyphs) {
			b.WriteString(line)
			b.WriteByte('\n')
		}
		if b.Len() > maxTextBytes {
			break
		}
	}
	if strings.TrimSpace(b.String()) == "" {
		return "", ErrNoText
	}
	return b.String(), nil
}

// run is the text one show-text operator drew. The reader gives each glyph
// of an operator the operator's start point when the font has no width
// table, so glyphs at one point are one run.
type run struct {
	x, y, endX float64
	s          string
}

// lineTolerance is how far apart (in points) two runs' baselines may be
// and still be one line.
const lineTolerance = 2.0

// pageLines rebuilds a page's lines from its glyphs: glyphs in a row at one
// point form a run, runs on one baseline form a line (left to right, two
// spaces between runs), and lines go top to bottom.
func pageLines(glyphs []pdf.Text) []string {
	var runs []run
	for _, g := range glyphs {
		if k := len(runs) - 1; k >= 0 && (runs[k].x == g.X || runs[k].endX == g.X) && runs[k].y == g.Y {
			runs[k].s += g.S
			runs[k].endX = g.X + g.W
			continue
		}
		runs = append(runs, run{x: g.X, y: g.Y, s: g.S, endX: g.X + g.W})
	}
	sort.SliceStable(runs, func(i, j int) bool { return runs[i].y > runs[j].y })
	var lines []string
	for i := 0; i < len(runs); {
		j := i + 1
		for j < len(runs) && runs[i].y-runs[j].y <= lineTolerance {
			j++
		}
		row := append([]run(nil), runs[i:j]...)
		sort.SliceStable(row, func(a, b int) bool { return row[a].x < row[b].x })
		parts := make([]string, 0, len(row))
		for _, r := range row {
			if t := strings.TrimSpace(r.s); t != "" {
				parts = append(parts, t)
			}
		}
		if len(parts) > 0 {
			lines = append(lines, strings.Join(parts, "  "))
		}
		i = j
	}
	return lines
}

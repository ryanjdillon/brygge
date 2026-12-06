// Package pdftext extracts the text of a PDF for tests, with pdftotext from
// poppler-utils (in the nix dev shell). Tests check the words a faktura PDF
// shows, not its bytes: the Typst renderer subsets fonts, so the content
// streams hold glyph ids, not text.
package pdftext

import (
	"bytes"
	"html"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// run runs pdftotext with args on pdf and returns its output. It fails the
// test when pdftotext is missing, so a test environment without it never
// passes by skipping the checks.
func run(t testing.TB, pdf []byte, args ...string) string {
	t.Helper()
	bin := os.Getenv("BRYGGE_PDFTOTEXT")
	if bin == "" {
		var err error
		if bin, err = exec.LookPath("pdftotext"); err != nil {
			t.Fatal("pdftotext not found: run the tests inside `nix develop` (poppler-utils) or set BRYGGE_PDFTOTEXT")
		}
	}
	path := filepath.Join(t.TempDir(), "doc.pdf")
	if err := os.WriteFile(path, pdf, 0o600); err != nil {
		t.Fatal(err)
	}
	var out, stderr bytes.Buffer
	cmd := exec.Command(bin, append(append([]string{"-enc", "UTF-8"}, args...), path, "-")...) // #nosec G204 -- test helper, binary from env or PATH
	cmd.Stdout, cmd.Stderr = &out, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("pdftotext: %v: %s", err, stderr.String())
	}
	return out.String()
}

// Text returns the text of pdf in reading order, one line per text line.
func Text(t testing.TB, pdf []byte) string {
	t.Helper()
	return run(t, pdf)
}

// Plain is Text with no-break spaces as plain spaces and the true minus as
// "-", so a test can look for "3 000,00 kr" or "-650,00 kr".
func Plain(t testing.TB, pdf []byte) string {
	t.Helper()
	return strings.NewReplacer("\u00a0", " ", "\u2212", "-").Replace(Text(t, pdf))
}

// Word is one word pdftotext found, with its box in points from the top
// left of the page.
type Word struct {
	Text                   string
	XMin, YMin, XMax, YMax float64
}

var wordRE = regexp.MustCompile(`<word xMin="([0-9.]+)" yMin="([0-9.]+)" xMax="([0-9.]+)" yMax="([0-9.]+)">([^<]*)</word>`)

// Words returns every word of pdf with its box (pdftotext -bbox), for tests
// that check spacing.
func Words(t testing.TB, pdf []byte) []Word {
	t.Helper()
	var words []Word
	for _, m := range wordRE.FindAllStringSubmatch(run(t, pdf, "-bbox"), -1) {
		w := Word{Text: html.UnescapeString(m[5])}
		for i, f := range []*float64{&w.XMin, &w.YMin, &w.XMax, &w.YMax} {
			v, err := strconv.ParseFloat(m[i+1], 64)
			if err != nil {
				t.Fatalf("pdftotext -bbox: %v", err)
			}
			*f = v
		}
		words = append(words, w)
	}
	return words
}

// Package pdftext extracts the text of a PDF for tests, with pdftotext from
// poppler-utils (in the nix dev shell). Tests check the words a faktura PDF
// shows, not its bytes: the Typst renderer subsets fonts, so the content
// streams hold glyph ids, not text.
package pdftext

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Text returns the text of pdf in reading order, one line per text line.
// It fails the test when pdftotext is missing, so a test environment without
// it never passes by skipping the checks.
func Text(t testing.TB, pdf []byte) string {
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
	cmd := exec.Command(bin, "-enc", "UTF-8", path, "-") // #nosec G204 -- test helper, binary from env or PATH
	cmd.Stdout, cmd.Stderr = &out, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("pdftotext: %v: %s", err, stderr.String())
	}
	return out.String()
}

// Plain is Text with no-break spaces as plain spaces and the true minus as
// "-", so a test can look for "3 000,00 kr" or "-650,00 kr".
func Plain(t testing.TB, pdf []byte) string {
	t.Helper()
	return strings.NewReplacer("\u00a0", " ", "\u2212", "-").Replace(Text(t, pdf))
}

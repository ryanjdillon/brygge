package finance

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// The faktura PDF is rendered by the Typst CLI (https://typst.app, Apache-2.0)
// as a subprocess (BRY-739, ADR in docs/adr/accounting.md). The deployed
// binary has the store paths of typst and the font directory linked in
// (nix/package.nix, -X ldflags); BRYGGE_TYPST and BRYGGE_FAKTURA_FONTS
// override them, and the nix dev shell sets both.

//go:embed faktura.typ
var fakturaTemplate []byte

// Set at link time by nix/package.nix. Empty in a plain `go build`.
var (
	typstBin     string
	fakturaFonts string
)

// maxLogoBytes caps a logo written into the compile root. Uploads are
// already capped at 2 MB; this is the renderer's own limit, since the SVG is
// untrusted input to Typst.
const maxLogoBytes = 2 << 20

// Limits of one typst run.
const (
	// attemptTimeout bounds one compile. A one-page faktura compiles in tens
	// of milliseconds; each logo attempt and the last attempt without a logo
	// get their own budget, so a logo that makes Typst hang costs one
	// attempt, not the faktura.
	attemptTimeout = 10 * time.Second
	// typstDataLimit caps the typst child's writable memory (RLIMIT_DATA,
	// Linux), so a hostile SVG ends the child, not the host. Typst renders a
	// faktura in well under 100 MB.
	typstDataLimit = 1 << 30
)

// typstPath returns the typst binary: BRYGGE_TYPST, then the linked path,
// then typst on PATH.
func typstPath() (string, error) {
	if p := os.Getenv("BRYGGE_TYPST"); p != "" {
		return p, nil
	}
	if typstBin != "" {
		return typstBin, nil
	}
	p, err := exec.LookPath("typst")
	if err != nil {
		return "", errors.New("faktura PDF: typst not found: set BRYGGE_TYPST or run inside `nix develop`")
	}
	return p, nil
}

// fontDir returns the directory with Inter and DejaVu Sans Mono:
// BRYGGE_FAKTURA_FONTS, then the linked path. There is no fallback to system
// fonts, so every host renders the same glyphs.
func fontDir() (string, error) {
	if d := os.Getenv("BRYGGE_FAKTURA_FONTS"); d != "" {
		return d, nil
	}
	if fakturaFonts != "" {
		return fakturaFonts, nil
	}
	return "", errors.New("faktura PDF: font directory not set: set BRYGGE_FAKTURA_FONTS or run inside `nix develop`")
}

// logoExt is the file extension Typst reads the logo format from.
func logoExt(mime string) string {
	switch mime {
	case "image/svg+xml":
		return ".svg"
	case "image/png":
		return ".png"
	case "image/jpeg", "image/jpg":
		return ".jpg"
	}
	return ""
}

// renderFaktura tries the club's logos in order and returns the first PDF
// that compiles. A logo Typst cannot read (a broken upload) falls through to
// the next one, then to no logo; an error with no logo is a real failure.
func renderFaktura(ctx context.Context, inv Invoice) ([]byte, error) {
	var qr []byte
	if showsQR(inv) {
		var err error
		if qr, err = qrSVG(inv.PayURL); err != nil {
			return nil, err
		}
	}
	for _, l := range inv.Logos {
		ext := logoExt(l.MIME)
		if ext == "" || len(l.Data) == 0 || len(l.Data) > maxLogoBytes {
			continue
		}
		if pdf, err := compileFaktura(ctx, inv, "logo"+ext, l.Data, qr); err == nil {
			return pdf, nil
		} else if ctx.Err() != nil {
			return nil, err
		}
	}
	return compileFaktura(ctx, inv, "", nil, qr)
}

// creationTimestamp is the PDF's creation date: the faktura's issue date, so
// the same faktura gives the same bytes and the date is a real one.
func creationTimestamp(inv Invoice) string {
	if inv.IssueDate.IsZero() || inv.IssueDate.Unix() < 0 {
		return "0"
	}
	d := inv.IssueDate
	return strconv.FormatInt(time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, time.UTC).Unix(), 10)
}

// CheckRenderer runs `typst --version` and checks that the font directory
// holds Inter, so a host without the renderer fails at start instead of at
// the first faktura. It returns the typst version line.
func CheckRenderer(ctx context.Context) (string, error) {
	typst, err := typstPath()
	if err != nil {
		return "", err
	}
	fonts, err := fontDir()
	if err != nil {
		return "", err
	}
	matches, err := filepath.Glob(filepath.Join(fonts, "Inter*"))
	if err != nil || len(matches) == 0 {
		return "", fmt.Errorf("faktura PDF: no Inter font in %s", fonts)
	}
	ctx, cancel := context.WithTimeout(ctx, attemptTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, typst, "--version").Output() // #nosec G204 -- fixed binary from config
	if err != nil {
		return "", fmt.Errorf("faktura PDF: %s --version: %w", typst, err)
	}
	return strings.TrimSpace(string(out)), nil
}

// compileFaktura writes the template, data.json, the logo and the QR code
// into a fresh temp directory and compiles it. That directory is Typst's
// --root, so the template and an uploaded SVG can read nothing else on disk.
func compileFaktura(ctx context.Context, inv Invoice, logoFile string, logo, qr []byte) ([]byte, error) {
	typst, err := typstPath()
	if err != nil {
		return nil, err
	}
	fonts, err := fontDir()
	if err != nil {
		return nil, err
	}
	root, err := os.MkdirTemp("", "brygge-faktura-*")
	if err != nil {
		return nil, fmt.Errorf("faktura PDF: temp dir: %w", err)
	}
	defer os.RemoveAll(root)

	qrFile := ""
	if qr != nil {
		qrFile = "qr.svg"
	}
	data, err := json.Marshal(buildView(inv, logoFile, qrFile))
	if err != nil {
		return nil, fmt.Errorf("faktura PDF: view: %w", err)
	}
	files := map[string][]byte{"faktura.typ": fakturaTemplate, "data.json": data}
	if logoFile != "" {
		files[logoFile] = logo
	}
	if qrFile != "" {
		files[qrFile] = qr
	}
	for name, b := range files {
		if err := os.WriteFile(filepath.Join(root, name), b, 0o600); err != nil {
			return nil, fmt.Errorf("faktura PDF: write %s: %w", name, err)
		}
	}

	// Flags (typst 0.15, `typst compile --help`):
	//   --root: files outside it are not readable from the document;
	//   --ignore-system-fonts + --font-path: only the fonts we ship;
	//   --creation-timestamp: the issue date, so the same input gives the
	//   same bytes;
	//   --pdf-standard a-2b: PDF/A-2b for archiving (bokføringsloven §13);
	//   --package-path/--package-cache-path: empty dirs, so nothing is
	//   fetched from the network (the template imports no packages).
	out := filepath.Join(root, "out.pdf")
	empty := filepath.Join(root, "packages")
	if err := os.Mkdir(empty, 0o700); err != nil {
		return nil, fmt.Errorf("faktura PDF: temp dir: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, attemptTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, typst, "compile", // #nosec G204 -- fixed binary from config, arguments are our own paths
		"--root", root,
		"--ignore-system-fonts", "--font-path", fonts,
		"--creation-timestamp", creationTimestamp(inv),
		"--pdf-standard", "a-2b",
		"--package-path", empty, "--package-cache-path", empty,
		"--diagnostic-format", "short",
		filepath.Join(root, "faktura.typ"), out)
	cmd.Dir = root
	cmd.Env = []string{"PATH=/nonexistent", "HOME=" + root}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	cmd.WaitDelay = time.Second
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("faktura PDF: typst: %w", err)
	}
	// Set right after start: typst reads the template and data before it
	// parses an SVG, so the limit is in place by then.
	if err := limitChild(cmd.Process.Pid, typstDataLimit); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, fmt.Errorf("faktura PDF: limit typst: %w", err)
	}
	if err := cmd.Wait(); err != nil {
		return nil, fmt.Errorf("faktura PDF: typst: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	// A missing font is only a warning to Typst, which then falls back to
	// another face. That would be a different-looking faktura, so it fails.
	if msg := stderr.String(); strings.Contains(msg, "unknown font family") {
		return nil, fmt.Errorf("faktura PDF: fonts missing in %s: %s", fonts, strings.TrimSpace(msg))
	}
	pdf, err := os.ReadFile(out) // #nosec G304 -- our own temp file
	if err != nil {
		return nil, fmt.Errorf("faktura PDF: read output: %w", err)
	}
	return pdf, nil
}

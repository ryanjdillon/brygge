package supplierinvoice

import (
	"bytes"
	"compress/zlib"
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

// The test binary doubles as the extraction child, as the brygge binary
// does in production.
func TestMain(m *testing.M) {
	MaybeRunTextChild()
	os.Exit(m.Run())
}

// craftPDF assembles a PDF from numbered object bodies (object i+1 is
// objs[i]) with a correct cross-reference table; object 1 is the catalog.
func craftPDF(objs ...string) []byte {
	var b bytes.Buffer
	b.WriteString("%PDF-1.4\n")
	offsets := make([]int, len(objs))
	for i, o := range objs {
		offsets[i] = b.Len()
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	xref := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, off := range offsets {
		fmt.Fprintf(&b, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, xref)
	return b.Bytes()
}

func flateStream(dict string, content []byte) string {
	var z bytes.Buffer
	w, _ := zlib.NewWriterLevel(&z, zlib.BestSpeed)
	_, _ = w.Write(content)
	_ = w.Close()
	return fmt.Sprintf("<< %s /Filter /FlateDecode /Length %d >>\nstream\n%s\nendstream", dict, z.Len(), z.String())
}

func extractor() *Extractor { return &Extractor{Timeout: 5 * time.Second} }

func TestIsolatedExtractReadsAPDF(t *testing.T) {
	text, perr := extractor().Extract(context.Background(), fixturePDF(t))
	if perr != ParseErrorNone || !strings.Contains(text, "Fakturanummer: 9900000000042") {
		t.Fatalf("extract = %q, %q", perr, text)
	}
	if _, perr := extractor().Extract(context.Background(), []byte("not a pdf")); perr != ParseErrorNoText {
		t.Fatalf("garbage: %q, want no_text", perr)
	}
}

// A Pages node whose Kids name itself makes the reader loop for ever; the
// child is killed (timeout or memory limit) and the API goes on.
func TestIsolatedExtractKillsALoop(t *testing.T) {
	pdf := craftPDF(
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Count 5 /Kids [2 0 R] >>",
	)
	e := &Extractor{Timeout: 2 * time.Second}
	start := time.Now()
	_, perr := e.Extract(context.Background(), pdf)
	// The loop allocates as it goes, so the memory limit may end it first.
	if perr != ParseErrorTimeout && perr != ParseErrorFailed {
		t.Fatalf("self-referencing Kids: %q, want timeout or failed", perr)
	}
	if d := time.Since(start); d > 6*time.Second {
		t.Fatalf("the kill took %v", d)
	}
}

// A content stream that inflates to far more than the child may hold ends
// the child (memory limit, or the timeout), not the API.
func TestIsolatedExtractSurvivesADecompressionBomb(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a large stream")
	}
	// An array of 150 million numbers: about 300 MB inflated, gigabytes
	// once the reader holds it as values.
	content := append([]byte("["), bytes.Repeat([]byte("0 "), 150_000_000)...)
	content = append(content, "] TJ"...)
	pdf := craftPDF(
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Count 1 /Kids [3 0 R] >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 595 842] /Contents 4 0 R >>",
		flateStream("", content),
	)
	if len(pdf) > maxSupplierTestPDF {
		t.Fatalf("bomb is %d bytes, want it under the upload limit", len(pdf))
	}
	e := &Extractor{Timeout: 10 * time.Second}
	_, perr := e.Extract(context.Background(), pdf)
	if perr != ParseErrorFailed && perr != ParseErrorTimeout {
		t.Fatalf("bomb: %q, want failed or timeout", perr)
	}
}

const maxSupplierTestPDF = 10 << 20

package supplierinvoice

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"time"
)

// ChildCommand is the hidden subcommand of the brygge binary that reads one
// PDF on stdin and writes its text on stdout. The API runs the PDF reader
// there, not in its own process: a hostile PDF can make the reader loop for
// ever (a Pages tree whose Kids name itself, an object stream that Extends
// itself) or decompress a stream without bound, and neither recover() nor
// the API's own memory survive that.
const ChildCommand = "pdftext"

// Limits of one extraction child.
const (
	// ChildTimeout is how long the parent waits before it kills the child.
	ChildTimeout = 15 * time.Second
	// childDataLimit caps the child's writable memory (RLIMIT_DATA, Linux;
	// RLIMIT_AS would also count the Go runtime's address reservations), so
	// a decompression bomb ends the child, not the host.
	childDataLimit = 1 << 30
	// childCPUSeconds caps the child's CPU time (RLIMIT_CPU), a second
	// stop for a loop should the parent's kill not arrive.
	childCPUSeconds = 30
	// childStdinMax is the largest PDF the child reads.
	childStdinMax = 10<<20 + 1
)

// Child exit codes.
const (
	childExitNoText = 3
	childExitUsage  = 4
)

// Parse errors stored on an invoice (supplier_invoices.parse_error) when
// its text could not be read; the invoice waits for manual entry.
const (
	ParseErrorNone    = ""
	ParseErrorNoText  = "no_text"
	ParseErrorTimeout = "timeout"
	ParseErrorFailed  = "failed"
)

// MaybeRunTextChild runs the extraction child and exits when the process
// was started as one (os.Args[1] == ChildCommand). Call it first in main
// (and in a test binary's TestMain); otherwise it returns at once.
func MaybeRunTextChild() {
	if len(os.Args) < 2 || os.Args[1] != ChildCommand {
		return
	}
	os.Exit(runTextChild(os.Stdin, os.Stdout))
}

func runTextChild(in io.Reader, out io.Writer) int {
	if err := limitChild(childDataLimit, childCPUSeconds); err != nil {
		fmt.Fprintln(os.Stderr, "pdftext: limits:", err)
		return childExitUsage
	}
	data, err := io.ReadAll(io.LimitReader(in, childStdinMax))
	if err != nil || len(data) >= childStdinMax {
		return childExitUsage
	}
	text, err := ExtractText(data)
	if err != nil {
		return childExitNoText
	}
	if _, err := io.WriteString(out, text); err != nil {
		return childExitUsage
	}
	return 0
}

// Extractor reads a PDF's text layer in a child process with a timeout and
// a memory limit.
type Extractor struct {
	// Exe is the binary to run with ChildCommand; "" means this one.
	Exe     string
	Timeout time.Duration
}

// NewExtractor runs the child from this binary with ChildTimeout.
func NewExtractor() *Extractor { return &Extractor{Timeout: ChildTimeout} }

// Extract returns the PDF's text, or "" and the parse error that leaves
// the invoice for manual entry: no_text (a scan, or a file the reader
// cannot open), timeout (the child was killed after the timeout) or failed
// (the child died, e.g. at its memory limit).
func (e *Extractor) Extract(ctx context.Context, data []byte) (string, string) {
	exe := e.Exe
	if exe == "" {
		var err error
		if exe, err = os.Executable(); err != nil {
			return "", ParseErrorFailed
		}
	}
	timeout := e.Timeout
	if timeout <= 0 {
		timeout = ChildTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, ChildCommand) // #nosec G204 -- our own binary, fixed argument
	cmd.Stdin = bytes.NewReader(data)
	var out bytes.Buffer
	cmd.Stdout = &limitedBuffer{buf: &out, max: maxTextBytes + 64<<10}
	cmd.Env = []string{}
	cmd.WaitDelay = time.Second
	err := cmd.Run()
	switch {
	case ctx.Err() != nil:
		return "", ParseErrorTimeout
	case err == nil:
		if out.Len() == 0 {
			return "", ParseErrorNoText
		}
		return out.String(), ParseErrorNone
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == childExitNoText {
		return "", ParseErrorNoText
	}
	return "", ParseErrorFailed
}

// limitedBuffer keeps at most max bytes and drops the rest.
type limitedBuffer struct {
	buf *bytes.Buffer
	max int
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	if room := l.max - l.buf.Len(); room > 0 {
		if len(p) > room {
			l.buf.Write(p[:room])
		} else {
			l.buf.Write(p)
		}
	}
	return len(p), nil
}

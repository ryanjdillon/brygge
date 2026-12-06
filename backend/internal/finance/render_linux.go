//go:build linux

package finance

import "golang.org/x/sys/unix"

// limitChild caps the typst child's writable memory (RLIMIT_DATA), as
// supplierinvoice does for its PDF reader child.
func limitChild(pid int, dataBytes uint64) error {
	return unix.Prlimit(pid, unix.RLIMIT_DATA, &unix.Rlimit{Cur: dataBytes, Max: dataBytes}, nil)
}

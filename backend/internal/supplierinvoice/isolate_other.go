//go:build !linux

package supplierinvoice

// limitChild sets no limits off Linux (the deployed host is Linux); the
// parent's timeout still ends a child that loops.
func limitChild(_, _ uint64) error { return nil }

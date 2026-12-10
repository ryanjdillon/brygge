//go:build !linux

package finance

// limitChild is a no-op off Linux; production runs on NixOS.
func limitChild(int, uint64) error { return nil }

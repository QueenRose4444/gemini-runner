//go:build !windows

package main

// newUserPathStore is nil off Windows: the macOS and Linux installer does not
// change PATH, so there is nothing to remove.
func newUserPathStore() userPathStore { return nil }

//go:build !unix

package jntool

// freeBytes is not known here: the check is skipped.
func freeBytes(string) (int64, bool) { return 0, false }

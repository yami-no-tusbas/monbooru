//go:build !windows

package fsx

import "os"

// Replace installs a complete file on the same filesystem.
func Replace(staged, path string) error { return rename(staged, path) }

func OpenReplaceable(path string) (*os.File, error) { return os.Open(path) }

func rename(oldpath, newpath string) error { return os.Rename(oldpath, newpath) }

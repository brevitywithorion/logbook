// Package project works out which project a local logbook works in.
package project

import (
	"os"
	"path/filepath"
)

// DefaultProject returns the base name of the repository that holds dir: the
// first folder at or above dir with a .git entry, which is a folder in a
// normal clone and a file in a worktree or submodule. With no repository it
// returns the base name of dir.
func DefaultProject(dir string) string {
	dir = filepath.Clean(dir)
	for d := dir; ; {
		if _, err := os.Lstat(filepath.Join(d, ".git")); err == nil {
			return filepath.Base(d)
		}
		parent := filepath.Dir(d)
		if parent == d {
			return filepath.Base(dir)
		}
		d = parent
	}
}

package project_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/raven-clown/logbook/internal/project"
)

func TestDefaultProject(t *testing.T) {
	root := t.TempDir()
	mkdir := func(parts ...string) string {
		t.Helper()
		p := filepath.Join(append([]string{root}, parts...)...)
		if err := os.MkdirAll(p, 0o750); err != nil {
			t.Fatal(err)
		}
		return p
	}
	write := func(path, content string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	repo := mkdir("mothership")
	mkdir("mothership", ".git")
	nested := mkdir("mothership", "cmd", "logbook")

	worktree := mkdir("mothership-review")
	write(filepath.Join(worktree, ".git"), "gitdir: "+filepath.Join(repo, ".git", "worktrees", "review")+"\n")
	worktreeSub := mkdir("mothership-review", "docs")

	inner := mkdir("mothership", "vendor", "airlock")
	mkdir("mothership", "vendor", "airlock", ".git")

	plain := mkdir("notes", "drafts")

	tests := []struct {
		name string
		dir  string
		want string
	}{
		{"repository root", repo, "mothership"},
		{"nested folder inside a repository", nested, "mothership"},
		{"trailing separator", nested + string(filepath.Separator), "mothership"},
		{"worktree where .git is a file", worktree, "mothership-review"},
		{"folder inside a worktree", worktreeSub, "mothership-review"},
		{"nearest repository wins", inner, "airlock"},
		{"no repository", plain, "drafts"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := project.DefaultProject(tt.dir); got != tt.want {
				t.Errorf("DefaultProject(%q) = %q, want %q", tt.dir, got, tt.want)
			}
		})
	}
}

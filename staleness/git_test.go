package staleness_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/raven-clown/logbook/memory"
	"github.com/raven-clown/logbook/staleness"
)

// gitRepo builds a repository where a.txt and sub/b.txt are committed at day1,
// b.txt changes at day3 and gone.txt, committed at day1, is deleted at day3.
func gitRepo(t *testing.T) (dir string, day1, day3 time.Time) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	dir = t.TempDir()
	day1 = time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	day3 = day1.Add(48 * time.Hour)
	run := func(at time.Time, args ...string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir}, args...)...) // #nosec G204 -- test repository setup
		date := at.Format(time.RFC3339)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_AUTHOR_DATE="+date,
			"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com", "GIT_COMMITTER_DATE="+date,
			"GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	write := func(name, body string) {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	run(day1, "init", "-q")
	write("a.txt", "a")
	write("sub/b.txt", "b")
	write("gone.txt", "g")
	run(day1, "add", ".")
	run(day1, "commit", "-q", "-m", "first")
	write("sub/b.txt", "b2")
	run(day3, "rm", "-q", "gone.txt")
	run(day3, "commit", "-q", "-a", "-m", "second")
	return dir, day1, day3
}

func TestGit(t *testing.T) {
	dir, day1, day3 := gitRepo(t)
	day2 := day1.Add(24 * time.Hour)
	tests := []struct {
		name       string
		refs       []string
		created    time.Time
		confirmed  time.Time
		wantReason string
	}{
		{"unchanged since created", []string{"a.txt"}, day2, time.Time{}, ""},
		{"changed after created", []string{"sub/b.txt"}, day2, time.Time{}, "ref changed: sub/b.txt"},
		{"changed before confirmed", []string{"sub/b.txt"}, day1, day3.Add(time.Hour), ""},
		{"changed after confirmed", []string{"sub/b.txt"}, day1, day2, "ref changed: sub/b.txt"},
		{"deleted", []string{"gone.txt"}, day3.Add(time.Hour), time.Time{}, "ref deleted: gone.txt"},
		{"first stale ref wins", []string{"a.txt", "gone.txt", "sub/b.txt"}, day2, time.Time{}, "ref deleted: gone.txt"},
		{"urls ignored", []string{"https://example.com/a.txt", "a.txt"}, day2, time.Time{}, ""},
		{"absolute path ignored", []string{filepath.Join(dir, "sub", "b.txt")}, day2, time.Time{}, ""},
		{"never committed", []string{"missing.txt"}, day2, time.Time{}, ""},
		{"glob star star ignored", []string{"sub/**"}, day2, time.Time{}, ""},
		{"glob star ignored", []string{"*.txt"}, day2, time.Time{}, ""},
		{"pathspec magic ignored", []string{":/"}, day2, time.Time{}, ""},
		{"glob question mark ignored", []string{"?.txt"}, day2, time.Time{}, ""},
		{"no refs", nil, day2, time.Time{}, ""},
	}
	rule := staleness.Git(dir)
	if rule.Name() != "git" {
		t.Fatalf("Name() = %q", rule.Name())
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := &memory.Memory{Refs: tt.refs, CreatedAt: tt.created, LastConfirmedAt: tt.confirmed}
			stale, reason, err := rule.Check(context.Background(), m, day3.Add(2*time.Hour))
			if err != nil {
				t.Fatal(err)
			}
			if stale != (tt.wantReason != "") || reason != tt.wantReason {
				t.Fatalf("got (%v, %q), want %q", stale, reason, tt.wantReason)
			}
		})
	}
}

func TestGitSubdirectory(t *testing.T) {
	dir, day1, day3 := gitRepo(t)
	rule := staleness.Git(filepath.Join(dir, "sub"))
	m := &memory.Memory{Refs: []string{"b.txt"}, CreatedAt: day1.Add(time.Hour)}
	stale, reason, err := rule.Check(context.Background(), m, day3)
	if err != nil || !stale || reason != "ref changed: b.txt" {
		t.Fatalf("got (%v, %q, %v)", stale, reason, err)
	}
}

func TestGitNotARepository(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("a"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(dir))
	m := &memory.Memory{Refs: []string{"a.txt"}, CreatedAt: time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)}
	stale, reason, err := staleness.Git(dir).Check(context.Background(), m, time.Now())
	if err != nil || stale || reason != "" {
		t.Fatalf("got (%v, %q, %v), want not stale", stale, reason, err)
	}
}

func TestGitCache(t *testing.T) {
	dir, day1, day3 := gitRepo(t)
	rule := staleness.Git(dir)
	m := &memory.Memory{Refs: []string{"a.txt"}, CreatedAt: day1.Add(time.Hour)}
	now := day3
	if stale, _, _ := rule.Check(context.Background(), m, now); stale {
		t.Fatal("a.txt should not be stale yet")
	}
	// Delete a.txt behind the rule's back: the cached answer is reused for a
	// minute, then git is asked again.
	cmd := exec.CommandContext(t.Context(), "git", "-C", dir, "rm", "-q", "a.txt") // #nosec G204 -- test repository
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	cmd = exec.CommandContext(t.Context(), "git", "-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "-m", "rm a") // #nosec G204 -- test repository
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if stale, _, _ := rule.Check(context.Background(), m, now.Add(30*time.Second)); stale {
		t.Fatal("expected the cached answer within a minute")
	}
	stale, reason, _ := rule.Check(context.Background(), m, now.Add(time.Minute))
	if !stale || reason != "ref deleted: a.txt" {
		t.Fatalf("after the cache expired got (%v, %q)", stale, reason)
	}
}

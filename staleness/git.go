package staleness

import (
	"bytes"
	"context"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/raven-clown/logbook/memory"
)

// gitCacheFor is how long a path's git answer is reused, so a long list of
// memories doesn't run git hundreds of times.
const gitCacheFor = time.Minute

// Git marks a memory stale when a file in its refs changed in repoDir after
// the memory was last confirmed (or created), or was deleted at HEAD. URLs
// and absolute paths are ignored. Not being in a git repository, or git not
// being installed, means not stale.
func Git(repoDir string) memory.Rule {
	return &gitRule{dir: repoDir, cache: map[string]gitPath{}}
}

type gitRule struct {
	dir   string
	mu    sync.Mutex
	cache map[string]gitPath
}

// gitPath is what git said about one path.
type gitPath struct {
	known   bool      // the path has at least one commit
	changed time.Time // time of the last commit that touched it
	deleted bool      // the path is not in HEAD
	at      time.Time // when this was looked up
}

func (*gitRule) Name() string { return "git" }

func (g *gitRule) Check(ctx context.Context, m *memory.Memory, now time.Time) (bool, string, error) {
	since := m.LastConfirmedAt
	if since.IsZero() {
		since = m.CreatedAt
	}
	for _, ref := range m.Refs {
		if !isRepoPath(ref) {
			continue
		}
		p := g.lookup(ctx, ref, now)
		switch {
		case !p.known:
		case p.deleted:
			return true, "ref deleted: " + ref, nil
		case p.changed.After(since):
			return true, "ref changed: " + ref, nil
		}
	}
	return false, "", nil
}

// isRepoPath reports whether ref looks like a path relative to the repository.
func isRepoPath(ref string) bool {
	if ref == "" || strings.Contains(ref, "://") || strings.HasPrefix(ref, "mailto:") {
		return false
	}
	return !filepath.IsAbs(ref) && !strings.HasPrefix(ref, "/")
}

func (g *gitRule) lookup(ctx context.Context, path string, now time.Time) gitPath {
	g.mu.Lock()
	p, ok := g.cache[path]
	g.mu.Unlock()
	if ok && now.Sub(p.at) < gitCacheFor && !now.Before(p.at) {
		return p
	}
	p = gitPath{at: now}
	out, err := g.git(ctx, "log", "-1", "--format=%cI", "--", path)
	if err == nil && len(out) > 0 {
		if t, perr := time.Parse(time.RFC3339, string(out)); perr == nil {
			p.known, p.changed = true, t
			// HEAD:./path is resolved from repoDir, which may be a subfolder.
			_, err = g.git(ctx, "cat-file", "-e", "HEAD:./"+filepath.ToSlash(path))
			p.deleted = err != nil
		}
	}
	if ctx.Err() != nil {
		return p // don't cache an answer cut short by the caller
	}
	g.mu.Lock()
	g.cache[path] = p
	g.mu.Unlock()
	return p
}

func (g *gitRule) git(ctx context.Context, args ...string) ([]byte, error) {
	// #nosec G204 -- fixed git subcommands; a ref is passed after "--" or as HEAD:./<ref>, never as an option
	// --literal-pathspecs keeps a ref from matching other files as a glob or pathspec magic.
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", g.dir, "--literal-pathspecs"}, args...)...)
	out, err := cmd.Output()
	return bytes.TrimSpace(out), err
}

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunImportMarkdown(t *testing.T) {
	c := newCLI(t)
	path := filepath.Join(t.TempDir(), "NOTES.md")
	if err := os.WriteFile(path, []byte("# Build Setup\n- use pnpm, not npm\n  - pnpm 9\n-\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out := c.ok("import", "markdown", path); !strings.Contains(out, "imported 1, skipped 1") || !strings.Contains(out, "line 4: empty list item") {
		t.Fatalf("import printed %q", out)
	}
	if out := c.ok("list", "--json"); !strings.Contains(out, `"subject": "build.setup"`) || !strings.Contains(out, `"content": "use pnpm, not npm pnpm 9"`) || !strings.Contains(out, `"source": "imported"`) {
		t.Fatalf("list after import = %s", out)
	}
}

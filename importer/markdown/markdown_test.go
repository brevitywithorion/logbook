package markdown_test

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/raven-clown/logbook/importer"
	"github.com/raven-clown/logbook/importer/markdown"
	"github.com/raven-clown/logbook/memory"
)

type got struct {
	Line    int
	Subject string
	Content string
}

func run(t *testing.T, src string) ([]got, []int) {
	t.Helper()
	var out []got
	var skipped []int
	err := markdown.Importer{}.Import(context.Background(), strings.NewReader(src),
		func(line int, rec memory.Record) error {
			if rec.Memory.Source != memory.SourceImported {
				t.Errorf("line %d: source %q", line, rec.Memory.Source)
			}
			out = append(out, got{line, rec.Memory.Subject, rec.Memory.Content})
			return nil
		},
		func(line int, _ error) { skipped = append(skipped, line) })
	if err != nil {
		t.Fatal(err)
	}
	return out, skipped
}

func TestImport(t *testing.T) {
	tests := []struct {
		name    string
		src     string
		want    []got
		skipped []int
	}{
		{
			name: "headings at several levels",
			src:  "# Build Setup\n- use pnpm\n* run make check\n\n## CI  Runners ##\n1. linux only\n2) no macos\n\n### Deep\n+ third level\n",
			want: []got{{2, "build.setup", "use pnpm"}, {3, "build.setup", "run make check"}, {6, "ci.runners", "linux only"}, {7, "ci.runners", "no macos"}, {10, "deep", "third level"}},
		},
		{
			name: "nested lists join their parent",
			src:  "# Deploys\n- deploys go through Argo CD\n  - not Jenkins\n    - since March\n- second item\n\t- tab nested\n",
			want: []got{{2, "deploys", "deploys go through Argo CD not Jenkins since March"}, {5, "deploys", "second item tab nested"}},
		},
		{
			name: "nested items after a blank line",
			src:  "- parent\n\n  - child\n",
			want: []got{{1, "", "parent child"}},
		},
		{
			name: "wrapped item text",
			src:  "- a long item\n  that wraps\n\nA paragraph, not a memory.\n",
			want: []got{{1, "", "a long item that wraps"}},
		},
		{
			name: "code blocks are skipped",
			src:  "# Notes\n```sh\n- not an item\n# not a heading\n```\n- real item\n  ~~~\n  - inside a tilde fence\n  ~~~\n- after\n````\n```\n- still code\n````\n- last\n",
			want: []got{{6, "notes", "real item"}, {10, "notes", "after"}, {15, "notes", "last"}},
		},
		{
			name: "no headings",
			src:  "intro text\n- one\n- two\n",
			want: []got{{2, "", "one"}, {3, "", "two"}},
		},
		{
			name:    "empty items",
			src:     "- \n-\n- kept\n*\n",
			want:    []got{{3, "", "kept"}},
			skipped: []int{1, 2, 4},
		},
		{
			name: "not list items or headings",
			src:  "#hashtag\n-dash\n- real\n",
			want: []got{{3, "", "real"}},
		},
		{name: "empty file", src: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out, skipped := run(t, tt.src)
			if !reflect.DeepEqual(out, tt.want) {
				t.Errorf("records = %+v, want %+v", out, tt.want)
			}
			if !reflect.DeepEqual(skipped, tt.skipped) {
				t.Errorf("skipped lines = %v, want %v", skipped, tt.skipped)
			}
		})
	}
}

func TestImportStopsOnEmitError(t *testing.T) {
	stop := errors.New("stop")
	calls := 0
	err := markdown.Importer{}.Import(context.Background(), strings.NewReader("- a\n- b\n"),
		func(int, memory.Record) error { calls++; return stop }, func(int, error) {})
	if !errors.Is(err, stop) || calls != 1 {
		t.Fatalf("err = %v after %d calls", err, calls)
	}
}

func TestImportCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := markdown.Importer{}.Import(ctx, strings.NewReader("- a\n"), func(int, memory.Record) error { return nil }, func(int, error) {})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
}

func TestRegistered(t *testing.T) {
	if _, err := importer.Get("markdown"); err != nil {
		t.Fatal(err)
	}
}

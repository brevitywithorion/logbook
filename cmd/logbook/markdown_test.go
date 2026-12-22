package main

import (
	"strings"
	"testing"
)

func TestRunExportMarkdown(t *testing.T) {
	c := newCLI(t)
	base := c.env
	at := func(ts string) { c.env = append(base, "LOGBOOK_NOW="+ts) }
	// remember prints the id first, then any conflicts.
	id := func(out string) string { return strings.Fields(out)[0] }
	at("2030-01-01T00:00:03Z")
	// Storing a second memory on ci.tests marks the one stored before it
	// disputed. Memories are listed by created_at, not by when they were stored.
	second := id(c.ok("remember", "run go test -race", "--subject", "ci.tests", "--scope", "project", "--project", "demo"))
	at("2030-01-01T00:00:01Z")
	first := id(c.ok("remember", "CI runs on Linux", "--subject", "ci.tests", "--scope", "project", "--project", "demo"))
	at("2030-01-01T00:00:02Z")
	loose := id(c.ok("remember", "no subject here", "--scope", "project", "--project", "demo"))
	alpha := id(c.ok("remember", "an earlier subject", "--subject", "build.go", "--scope", "project", "--project", "demo"))
	user := id(c.ok("remember", "prefers tabs", "--kind", "preference", "--scope", "user"))
	gone := id(c.ok("remember", "an old note", "--scope", "user"))
	c.ok("forget", gone, "--reason", "wrong")

	want := "# project:demo\n" +
		"\n## build.go\n\n- an earlier subject _(fact, unverified, `" + alpha + "`)_\n" +
		"\n## ci.tests\n\n" +
		"- CI runs on Linux _(fact, unverified, `" + first + "`)_\n" +
		"- run go test -race _(fact, disputed, `" + second + "`)_\n" +
		"\n## Other\n\n- no subject here _(fact, unverified, `" + loose + "`)_\n" +
		"\n# user:local\n" +
		"\n## Other\n\n- prefers tabs _(preference, unverified, `" + user + "`)_\n"
	if got := c.ok("export", "--format", "markdown", "--project", "demo"); got != want {
		t.Fatalf("export --format markdown =\n%s\nwant\n%s", got, want)
	}

	all := c.ok("export", "--format", "markdown", "--all", "--project", "demo")
	if !strings.Contains(all, "- an old note _(fact, forgotten, `"+gone+"`)_\n") {
		t.Fatalf("--all left out the forgotten memory:\n%s", all)
	}
	if out := c.ok("export", "--format", "markdown", "--project", "demo", "--scope", "user"); strings.Contains(out, "project:demo") || !strings.Contains(out, "prefers tabs") {
		t.Fatalf("--scope user printed\n%s", out)
	}
	if code, _, errOut := c.run("export", "--format", "xml"); code != 2 || !strings.Contains(errOut, "jsonl or markdown") {
		t.Fatalf("--format xml exited %d: %s", code, errOut)
	}
}

func TestRunExportMarkdownEmpty(t *testing.T) {
	if out := newCLI(t).ok("export", "--format", "markdown"); out != "" {
		t.Fatalf("empty database printed %q", out)
	}
}

func TestMdEscape(t *testing.T) {
	tests := []struct{ in, want string }{
		{"plain text, v1.2 - ok", "plain text, v1.2 - ok"},
		{"# heading", "\\# heading"},
		{"*bold* and _em_", "\\*bold\\* and \\_em\\_"},
		{"[link](x) <b> a|b `code` ~x~ \\", "\\[link\\](x) \\<b\\> a\\|b \\`code\\` \\~x\\~ \\\\"},
		{"line one\nline two", "line one\\\n  line two"},
		{"a\n# not a heading\n- not a list\n+ nor this\n  = nor this", "a\\\n  \\# not a heading\\\n  \\- not a list\\\n  \\+ nor this\\\n    \\= nor this"},
		{"x\n12. not ordered\n3) nor this", "x\\\n  12\\. not ordered\\\n  3\\) nor this"},
		{"windows\r\nline", "windows\\\n  line"},
	}
	for _, tt := range tests {
		if got := mdEscape(tt.in); got != tt.want {
			t.Errorf("mdEscape(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestRunExportMarkdownControlCharacters(t *testing.T) {
	c := newCLI(t)
	c.ok("remember", "red \x1b[31mtext\u202e", "--scope", "user")
	out := c.ok("export", "--format", "markdown", "--project", "demo")
	if strings.ContainsAny(out, "\x1b\u202e") || !strings.Contains(out, `red \x1b\[31mtext\u202e`) {
		t.Fatalf("control characters reached the output: %q", out)
	}
}

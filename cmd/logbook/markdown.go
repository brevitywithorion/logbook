package main

import (
	"bufio"
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/raven-clown/logbook/memory"
)

// otherSubject heads the memories that have no subject.
const otherSubject = "Other"

// writeMarkdown turns a JSONL export into Markdown: a section per scope, a
// heading per subject and a list item per memory. Forgotten and superseded
// memories are left out unless all is set.
func writeMarkdown(w io.Writer, jsonl io.Reader, all bool) error {
	scopes := map[string]map[string][]memory.Memory{}
	sc := bufio.NewScanner(jsonl)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	for sc.Scan() {
		var rec memory.Record
		if err := json.Unmarshal(sc.Bytes(), &rec); err != nil {
			return fmt.Errorf("reading the export: %w", err)
		}
		m := rec.Memory
		if !all && (m.Status == memory.StatusForgotten || m.Status == memory.StatusSuperseded) {
			continue
		}
		if scopes[m.Scope] == nil {
			scopes[m.Scope] = map[string][]memory.Memory{}
		}
		scopes[m.Scope][m.Subject] = append(scopes[m.Scope][m.Subject], m)
	}
	if err := sc.Err(); err != nil {
		return fmt.Errorf("reading the export: %w", err)
	}
	var b strings.Builder
	for _, scope := range sortedKeys(scopes) {
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		fmt.Fprintf(&b, "# %s\n", mdEscape(scope))
		subjects := scopes[scope]
		names := sortedKeys(subjects)
		// Memories without a subject go last, under Other.
		if len(names) > 0 && names[0] == "" {
			names = append(names[1:], "")
		}
		for _, subject := range names {
			heading := subject
			if heading == "" {
				heading = otherSubject
			}
			fmt.Fprintf(&b, "\n## %s\n\n", mdEscape(heading))
			ms := subjects[subject]
			slices.SortFunc(ms, func(x, y memory.Memory) int {
				return cmp.Or(x.CreatedAt.Compare(y.CreatedAt), cmp.Compare(x.ID, y.ID))
			})
			for _, m := range ms {
				fmt.Fprintf(&b, "- %s _(%s, %s, %s)_\n", mdEscape(m.Content), mdEscape(string(m.Kind)), mdEscape(string(m.Status)), codeSpan(m.ID))
			}
		}
	}
	_, err := io.WriteString(w, safe(b.String()))
	return err
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// mdEscape backslash-escapes the characters that start Markdown structure,
// and keeps a multiline memory inside its list item with hard line breaks.
// -, +, = and an ordered-list "1." or "1)" only matter at the start of a line.
func mdEscape(s string) string {
	var b strings.Builder
	blank, digits := true, false // the line so far is only spaces, or only digits
	for _, r := range s {
		switch {
		case strings.ContainsRune("\\`*_[]#<>|~", r),
			blank && strings.ContainsRune("-+=", r),
			digits && (r == '.' || r == ')'):
			b.WriteByte('\\')
			b.WriteRune(r)
		case r == '\r':
			continue
		case r == '\n':
			b.WriteString("\\\n  ")
			blank, digits = true, false
			continue
		default:
			b.WriteRune(r)
		}
		isDigit := r >= '0' && r <= '9'
		digits = isDigit && (digits || blank)
		blank = blank && (r == ' ' || r == '\t')
	}
	return b.String()
}

// codeSpan wraps an id in backticks, or escapes it when it has one itself.
func codeSpan(s string) string {
	if s == "" || strings.ContainsAny(s, "`\n\r") {
		return mdEscape(s)
	}
	return "`" + s + "`"
}

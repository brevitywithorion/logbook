// Package markdown imports notes kept in a Markdown file: each list item
// becomes a memory, with the nearest heading above it as the subject.
package markdown

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"

	"github.com/raven-clown/logbook/importer"
	"github.com/raven-clown/logbook/memory"
)

func init() {
	importer.Register("markdown", Importer{})
}

// Importer reads Markdown notes.
type Importer struct{}

var (
	heading  = regexp.MustCompile(`^ {0,3}(#{1,6})(?:[ \t]+(.*?))?(?:[ \t]+#+)?[ \t]*$`)
	listItem = regexp.MustCompile(`^([ \t]*)(?:[-*+]|\d{1,9}[.)])(?:[ \t]+(.*))?$`)
	fence    = regexp.MustCompile("^ {0,3}(```+|~~~+)")
)

// Import emits one record per top-level list item. Nested items are joined
// to their parent with a space, fenced code blocks are skipped, and empty
// items are skipped with a reason.
func (Importer) Import(ctx context.Context, r io.Reader, emit func(int, memory.Record) error, skip func(int, error)) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	var (
		subject   string
		item      []string // the open item's parts
		itemLine  int      // line the open item started on, 0 when none
		itemDepth int      // indent of the open item's marker
		inFence   string   // the fence that opened the current code block
		// afterBlank is set after a blank line, which ends wrapped text but
		// not an item whose nested items follow.
		afterBlank bool
	)
	flush := func() error {
		if itemLine == 0 {
			return nil
		}
		line, content := itemLine, strings.Join(item, " ")
		item, itemLine = nil, 0
		if content == "" {
			skip(line, errors.New("empty list item"))
			return nil
		}
		return emit(line, memory.Record{Memory: memory.Memory{Content: content, Subject: subject, Source: memory.SourceImported}})
	}
	line := 0
	for sc.Scan() {
		line++
		if err := ctx.Err(); err != nil {
			return err
		}
		text := strings.TrimRight(sc.Text(), " \t\r")
		if inFence != "" {
			// A closing fence is the same character, at least as long, alone on its line.
			if t := strings.TrimSpace(text); strings.Trim(t, inFence[:1]) == "" && len(t) >= len(inFence) {
				inFence = ""
			}
			continue
		}
		if f := fence.FindStringSubmatch(strings.TrimLeft(text, " \t")); f != nil {
			inFence = f[1]
			continue
		}
		blank := afterBlank
		afterBlank = false
		if h := heading.FindStringSubmatch(text); h != nil {
			if err := flush(); err != nil {
				return err
			}
			subject = strings.Join(strings.Fields(strings.ToLower(h[2])), ".")
			continue
		}
		if m := listItem.FindStringSubmatch(text); m != nil {
			depth := len(strings.ReplaceAll(m[1], "\t", "    "))
			part := strings.TrimSpace(m[2])
			if itemLine != 0 && depth > itemDepth {
				if part != "" {
					item = append(item, part)
				}
				continue
			}
			if err := flush(); err != nil {
				return err
			}
			itemLine, itemDepth = line, depth
			if part != "" {
				item = append(item, part)
			}
			continue
		}
		if text == "" {
			afterBlank = true
			continue
		}
		if itemLine != 0 && !blank {
			// A wrapped line of the open item.
			item = append(item, strings.TrimSpace(text))
			continue
		}
		// A paragraph outside any item.
		if err := flush(); err != nil {
			return err
		}
	}
	if err := sc.Err(); err != nil {
		return fmt.Errorf("reading line %d: %w", line+1, err)
	}
	return flush()
}

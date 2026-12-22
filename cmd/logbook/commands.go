package main

import (
	"bytes"
	"context"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"strings"

	"github.com/mark3labs/mcp-go/server"
	"github.com/raven-clown/logbook"
	"github.com/raven-clown/logbook/importer"
	"github.com/raven-clown/logbook/internal/mcpserver"
	"github.com/raven-clown/logbook/internal/project"
	"github.com/raven-clown/logbook/internal/wire"
	"github.com/raven-clown/logbook/memory"
)

func (a *app) mcp(args []string) error {
	fs, c := a.flags("mcp")
	if _, err := parse(fs, args, 0, "mcp [--config file] [--project name]"); err != nil {
		return err
	}
	// Editors start logbook mcp in the project, so refs to files there can be
	// checked against git.
	if dir, err := os.Getwd(); err == nil {
		c.repoDir = dir
	}
	s, err := a.open(c)
	if err != nil {
		return err
	}
	defer func() { _ = s.store.Close() }()
	if s.project == "" {
		s.project = repoProject()
	}
	ctx, stop := signal.NotifyContext(a.ctx, os.Interrupt)
	defer stop()
	wctx, stopWorkers := context.WithCancel(ctx)
	waitWorkers := startWorkers(wctx, s)
	defer func() { stopWorkers(); waitWorkers() }()
	srv := mcpserver.New(s.svc, func(ctx context.Context) memory.Principal {
		p := s.principal(memory.ChannelMCP)
		p.Client = mcpserver.SessionClient(ctx)
		return p
	}, logbook.Version)
	stdio := server.NewStdioServer(srv)
	stdio.SetErrorLogger(log.New(a.stderr, "", 0))
	return stdio.Listen(ctx, a.stdin, a.stdout)
}

// repoProject names the project after the repository logbook mcp was started
// in, since editors start it there. A folder name that is not a valid project
// id leaves the project unset.
func repoProject() string {
	dir, err := os.Getwd()
	if err != nil {
		return ""
	}
	name := project.DefaultProject(dir)
	if _, err := memory.ParseScope("project:" + name); err != nil {
		return ""
	}
	return name
}

func (a *app) remember(args []string) error {
	fs, c := a.flags("remember")
	rf := a.addRemoteFlags(fs)
	kind := fs.String("kind", "", "fact, preference, decision, procedure or observation")
	subject := fs.String("subject", "", "topic key, such as ci.go-version")
	scope := fs.String("scope", "", "user, project, team or a full scope")
	team := fs.String("team", "", "team name for a team scope")
	corrects := fs.String("corrects", "", "id of the memory this one corrects")
	evidence := fs.String("evidence", "", "how you know")
	var tags, refs, related stringList
	fs.Var(&tags, "tag", "label, repeatable")
	fs.Var(&refs, "ref", "file path or URL, repeatable")
	fs.Var(&related, "related", "id of a related memory, repeatable")
	pos, err := parse(fs, args, 1, "remember <content> [flags]")
	if err != nil {
		return err
	}
	b, err := a.backend(c, rf)
	if err != nil {
		return err
	}
	defer func() { _ = b.close() }()
	res, err := b.remember(a.ctx, wire.Remember{
		Content: pos[0], Kind: *kind, Subject: *subject, Scope: *scope, Team: *team,
		Corrects: *corrects, Evidence: *evidence, Tags: tags, Refs: refs, RelatedTo: related,
	})
	if err != nil {
		return err
	}
	if c.json {
		return a.printJSON(res)
	}
	for _, m := range res.Memories {
		line := m.ID
		if m.Duplicate {
			line += "  already stored"
		}
		a.println(line)
		for _, id := range m.Conflicts {
			a.println("  conflicts with " + id)
		}
	}
	return nil
}

func (a *app) recall(args []string) error {
	fs, c := a.flags("recall")
	rf := a.addRemoteFlags(fs)
	limit := fs.Int("limit", 0, "how many results, default 8")
	verified := fs.Bool("verified-only", false, "only verified memories")
	noStale := fs.Bool("exclude-stale", false, "leave out stale memories")
	var scopes stringList
	fs.Var(&scopes, "scope", "user, project, team or a full scope, repeatable")
	pos, err := parse(fs, args, -1, "recall <query> [flags]")
	if err != nil {
		return err
	}
	if len(pos) == 0 {
		return usageError{msg: "usage: logbook recall <query> [flags]"}
	}
	b, err := a.backend(c, rf)
	if err != nil {
		return err
	}
	defer func() { _ = b.close() }()
	req := wire.Recall{Query: strings.Join(pos, " "), Scopes: scopes, Limit: *limit}
	if *noStale {
		f := false
		req.IncludeStale = &f
	}
	if *verified {
		req.MinStatus = string(memory.StatusVerified)
	}
	res, err := b.recall(a.ctx, req)
	if err != nil {
		return err
	}
	if c.json {
		return a.printJSON(res)
	}
	for _, r := range res.Results {
		a.printMemory(&r.Memory, r.Stale)
		if r.CorrectedFrom != nil {
			a.println("    corrected from: " + oneLine(r.CorrectedFrom.Content))
		}
	}
	return nil
}

func (a *app) list(args []string) error {
	fs, c := a.flags("list")
	rf := a.addRemoteFlags(fs)
	stale := fs.Bool("stale", false, "only memories past their review date")
	order := fs.String("order", "", "newest or review")
	limit := fs.Int("limit", 0, "page size, default 50")
	cursor := fs.String("cursor", "", "cursor from the previous page")
	kind := fs.String("kind", "", "only this kind")
	tag := fs.String("tag", "", "only this tag")
	var statuses, scopes stringList
	fs.Var(&statuses, "status", "only this status, repeatable")
	fs.Var(&scopes, "scope", "user, project, team or a full scope, repeatable")
	if _, err := parse(fs, args, 0, "list [flags]"); err != nil {
		return err
	}
	b, err := a.backend(c, rf)
	if err != nil {
		return err
	}
	defer func() { _ = b.close() }()
	res, err := b.list(a.ctx, wire.List{
		Scopes: scopes, Status: statuses, Kind: *kind, Tag: *tag, Stale: *stale,
		Order: *order, Limit: *limit, Cursor: *cursor,
	})
	if err != nil {
		return err
	}
	if c.json {
		return a.printJSON(res)
	}
	now := b.now()
	for _, m := range res.Items {
		a.printMemory(m, !m.ReviewAfter.IsZero() && !now.Before(m.ReviewAfter))
	}
	if res.NextCursor != "" {
		a.println("next: --cursor " + res.NextCursor)
	}
	return nil
}

func (a *app) verify(args []string) error {
	fs, c := a.flags("verify")
	rf := a.addRemoteFlags(fs)
	note := fs.String("note", "", "how you checked")
	pos, err := parse(fs, args, 2, "verify <id> confirm|dispute [--note text]")
	if err != nil {
		return err
	}
	b, err := a.backend(c, rf)
	if err != nil {
		return err
	}
	defer func() { _ = b.close() }()
	res, err := b.verify(a.ctx, wire.Verify{ID: pos[0], Verdict: pos[1], Note: *note})
	if err != nil {
		return err
	}
	if c.json {
		return a.printJSON(res)
	}
	counted := "counted"
	if !res.Counted {
		counted = "not counted: you wrote it through this same channel"
	}
	a.println(fmt.Sprintf("%s  %s  %s", res.ID, res.Status, counted))
	return nil
}

func (a *app) forget(args []string) error {
	fs, c := a.flags("forget")
	rf := a.addRemoteFlags(fs)
	reason := fs.String("reason", "", "why")
	purge := fs.Bool("purge", false, "erase the content now")
	pos, err := parse(fs, args, 1, "forget <id> [--reason text] [--purge]")
	if err != nil {
		return err
	}
	b, err := a.backend(c, rf)
	if err != nil {
		return err
	}
	defer func() { _ = b.close() }()
	m, err := b.forget(a.ctx, wire.Forget{ID: pos[0], Reason: *reason, Purge: *purge})
	if err != nil {
		return err
	}
	if c.json {
		return a.printJSON(m)
	}
	state := "forgotten"
	if m.Purged {
		state = "purged"
	}
	a.println(m.ID + "  " + state)
	return nil
}

func (a *app) importCmd(args []string) error {
	fs, c := a.flags("import")
	rf := a.addRemoteFlags(fs)
	scope := fs.String("scope", "", "scope for records that have none")
	dryRun := fs.Bool("dry-run", false, "report what would be imported and write no memories")
	pos, err := parse(fs, args, 2, "import <format> <path> [--scope scope] [--dry-run]")
	if err != nil {
		return err
	}
	// Import has no server API, and a preview checks the local database, so neither
	// takes --server: a server's memories would not be seen, and the count would be wrong.
	if rf.server != "" {
		return fmt.Errorf("import does not support --server")
	}
	imp, err := importer.Get(pos[0])
	if err != nil {
		return err
	}
	f, err := os.Open(filepath.Clean(pos[1])) // #nosec G703 -- the path is the operator's own argument
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	s, err := a.open(c)
	if err != nil {
		return err
	}
	defer func() { _ = s.store.Close() }()
	report, err := importer.Run(a.ctx, s.svc, s.principal(memory.ChannelCLI), *scope, imp, f, *dryRun)
	if err != nil {
		return err
	}
	return a.printImportReport(report, c.json, *dryRun)
}

func (a *app) printImportReport(report *importer.Report, asJSON, dryRun bool) error {
	if asJSON {
		if dryRun {
			return a.printJSON(struct {
				Read        int                  `json:"read"`
				WouldImport int                  `json:"would_import"`
				Skipped     []importer.LineError `json:"skipped,omitempty"`
			}{report.Imported + len(report.Skipped), report.Imported, report.Skipped})
		}
		return a.printJSON(report)
	}
	summary := fmt.Sprintf("imported %d, skipped %d", report.Imported, len(report.Skipped))
	if dryRun {
		summary = fmt.Sprintf("read %d, would import %d, skipped %d", report.Imported+len(report.Skipped), report.Imported, len(report.Skipped))
	}
	a.println(summary)
	for _, sk := range report.Skipped {
		a.println(fmt.Sprintf("  line %d: %s", sk.Line, sk.Err))
	}
	return nil
}

func (a *app) export(args []string) error {
	fs, c := a.flags("export")
	rf := a.addRemoteFlags(fs)
	var scopes stringList
	fs.Var(&scopes, "scope", "user, project, team or a full scope, repeatable")
	format := fs.String("format", "jsonl", "jsonl or markdown")
	all := fs.Bool("all", false, "with --format markdown, include forgotten and superseded memories")
	if _, err := parse(fs, args, 0, "export [--scope scope] [--format jsonl|markdown] [--all]"); err != nil {
		return err
	}
	if *format != "jsonl" && *format != "markdown" {
		return usageError{msg: fmt.Sprintf("--format must be jsonl or markdown, not %q", *format)}
	}
	b, err := a.backend(c, rf)
	if err != nil {
		return err
	}
	defer func() { _ = b.close() }()
	if *format == "jsonl" {
		return b.export(a.ctx, scopes, a.stdout)
	}
	var buf bytes.Buffer
	if err := b.export(a.ctx, scopes, &buf); err != nil {
		return err
	}
	return writeMarkdown(a.stdout, &buf, *all)
}

func (a *app) migrate(args []string) error {
	fs, c := a.flags("migrate")
	if _, err := parse(fs, args, 0, "migrate [--config file]"); err != nil {
		return err
	}
	s, err := a.open(c)
	if err != nil {
		return err
	}
	a.println("schema up to date")
	return s.store.Close()
}

func (a *app) version(args []string) error {
	fs, _ := a.flags("version")
	if _, err := parse(fs, args, 0, "version"); err != nil {
		return err
	}
	a.println(logbook.Version)
	return nil
}

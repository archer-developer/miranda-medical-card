// Command migrate-fetal-movements is a one-off, standalone migration tool:
// it moves fetal-movement notes that were logged through medical.log_event
// (and so live in self_reported_events + timeline_events + event_fts +
// embeddings) into the journal_fetal_movements journal, then deletes the
// originals — docs/adr/011-journals.md §8. Not part of production wiring
// and not shipped by scripts/deploy.sh, the same as cmd/renormalize-labs.
//
// What it does to each candidate event (any self_reported_events row whose
// text contains "шевел", plus any --include-id):
//
//   - Text that is more than "movements at T" (a symptom, a feeling, a
//     stray number) is left alone and listed for review — a note mixing
//     movements with a symptom stays a symptom.
//   - Every time stated in the text ("12.25", "06:19, 09:15, 09:50")
//     becomes its own journal row: occurred_at in the old data usually
//     defaulted to the moment the note was sent, while the text says when
//     it actually happened, and a note listing three times is three
//     episodes, not one.
//   - An occurred_at in the future relative to its own logged_at, or before
//     --not-before, is provably wrong and replaced with logged_at, with the
//     original date kept in the row's note.
//   - Rows that land on the same minute are collapsed into one (the old
//     data has repeated sends of the same note).
//
// All writes happen in one transaction, after a VACUUM INTO backup that is
// integrity-checked before anything is touched. The run then re-reads the
// journal and prints a per-day before/after table so the result can be
// checked against the old data — and against what the fetal_movements
// Knowledge Provider reports for the same days.
//
// No LLM calls, no Pipeline: the rows are deleted with the same SQL
// internal/pipeline.DeleteEvent's repositories run (timeline_events,
// event_fts, embeddings, self_reported_events), but inside one transaction
// so a failure halfway can't leave a movement both migrated and still in
// the timeline. Events that produced a MedicationIntake or PlannedAction
// are never migrated, so those tables need no cleanup.
//
// Usage:
//
//	migrate-fetal-movements --user anna                                  # dry run, report only
//	migrate-fetal-movements --user anna --not-before 2026-06-01 \
//	    --include-id selfevt_... --report /tmp/fetal.tsv                 # dry run with options
//	migrate-fetal-movements --user anna --not-before 2026-06-01 --apply  # backup, then write
//
// The user's timezone must be configured (users[].timezone) — the times in
// these notes are local, and placing them in UTC would shift every one of
// them by hours.
package main

import (
	"context"
	"database/sql"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	_ "modernc.org/sqlite"

	"github.com/archer-developer/miranda-medical-card/internal/config"
	"github.com/archer-developer/miranda-medical-card/internal/normalization"
	"github.com/archer-developer/miranda-medical-card/internal/storage"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

// stringList is a repeatable string flag.
type stringList []string

func (s *stringList) String() string     { return strings.Join(*s, ",") }
func (s *stringList) Set(v string) error { *s = append(*s, v); return nil }

func run(args []string) error {
	fs := flag.NewFlagSet("migrate-fetal-movements", flag.ExitOnError)
	dbPath := fs.String("db", "data/medical-card.db", "path to the SQLite database")
	configDir := fs.String("config", "config", "config directory (for users[].timezone)")
	userID := fs.String("user", "", "user whose movements to migrate (required)")
	notBefore := fs.String("not-before", "", "YYYY-MM-DD: an occurred_at earlier than this is a wrong date and falls back to logged_at")
	backupDir := fs.String("backup-dir", "data/backups", "where --apply writes its pre-migration database snapshot")
	reportPath := fs.String("report", "", "optional TSV file with one line per candidate event")
	apply := fs.Bool("apply", false, "back up, then write changes (default: dry-run report only)")
	var includeIDs stringList
	fs.Var(&includeIDs, "include-id", "self_reported_events id to migrate even without \"шевел\" in its text (repeatable)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *userID == "" {
		return fmt.Errorf("--user is required")
	}

	cfg, err := loadConfig(*configDir)
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}
	loc, ok := config.UserLocations(cfg.Users)[*userID]
	if !ok {
		return fmt.Errorf("user %q has no timezone configured (users[].timezone) — the times in these notes are local, set it first", *userID)
	}
	opts := planOptions{Loc: loc, IncludeIDs: map[string]bool{}}
	for _, id := range includeIDs {
		opts.IncludeIDs[id] = true
	}
	if *notBefore != "" {
		t, err := time.ParseInLocation("2006-01-02", *notBefore, loc)
		if err != nil {
			return fmt.Errorf("--not-before: %w", err)
		}
		opts.NotBefore = t
	}

	ctx := context.Background()
	db, err := sql.Open("sqlite", *dbPath)
	if err != nil {
		return fmt.Errorf("open %s: %w", *dbPath, err)
	}
	defer func() { _ = db.Close() }()

	events, err := loadEvents(ctx, db, *userID)
	if err != nil {
		return err
	}
	opts.ExistingMinutes, err = loadExistingMinutes(ctx, db, *userID)
	if err != nil {
		return err
	}

	p := buildPlan(events, opts)
	printPlan(p, loc)
	if *reportPath != "" {
		if err := writeReport(*reportPath, p, loc); err != nil {
			return fmt.Errorf("write report: %w", err)
		}
		fmt.Printf("\nreport: %s\n", *reportPath)
	}
	if !*apply {
		fmt.Println("\ndry run — nothing written. Re-run with --apply to back up and migrate.")
		return nil
	}

	backupPath, err := backup(ctx, db, *dbPath, *backupDir)
	if err != nil {
		return fmt.Errorf("backup: %w", err)
	}
	fmt.Printf("\nbackup: %s (integrity_check ok)\n", backupPath)

	// storage.Open applies the schema, creating journal_fetal_movements on a
	// database that predates it; closed right away — the writes themselves
	// go through db in one transaction.
	store, err := storage.Open(*dbPath)
	if err != nil {
		return fmt.Errorf("apply schema: %w", err)
	}
	_ = store.Close()

	if err := applyPlan(ctx, db, *userID, p); err != nil {
		return err
	}
	fmt.Println("applied.")
	return verify(ctx, db, *userID, events, p, loc)
}

func loadConfig(dir string) (config.Config, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return config.Config{}, err
	}
	var paths []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".yaml") {
			paths = append(paths, filepath.Join(dir, e.Name()))
		}
	}
	return config.Load(paths...)
}

func loadEvents(ctx context.Context, db *sql.DB, userID string) ([]sourceEvent, error) {
	rows, err := db.QueryContext(ctx, `
		SELECT e.id, e.occurred_at, e.logged_at, e.raw_text, e.medication_intake_id,
		       EXISTS (SELECT 1 FROM planned_actions pa WHERE pa.source_type = ? AND pa.source_id = e.id)
		FROM self_reported_events e WHERE e.user_id = ?`,
		normalization.PlannedActionSourceSelfReported, userID)
	if err != nil {
		return nil, fmt.Errorf("load events: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var events []sourceEvent
	for rows.Next() {
		var e sourceEvent
		var occurred, logged int64
		if err := rows.Scan(&e.ID, &occurred, &logged, &e.RawText, &e.MedicationIntakeID, &e.HasPlannedAction); err != nil {
			return nil, fmt.Errorf("scan event: %w", err)
		}
		e.OccurredAt, e.LoggedAt = time.Unix(occurred, 0).UTC(), time.Unix(logged, 0).UTC()
		events = append(events, e)
	}
	return events, rows.Err()
}

// loadExistingMinutes tolerates a database that has no journal table yet —
// a dry run never creates it.
func loadExistingMinutes(ctx context.Context, db *sql.DB, userID string) (map[int64]bool, error) {
	minutes := map[int64]bool{}
	var exists int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'journal_fetal_movements'`).Scan(&exists); err != nil {
		return nil, fmt.Errorf("check journal table: %w", err)
	}
	if exists == 0 {
		return minutes, nil
	}
	rows, err := db.QueryContext(ctx, `SELECT occurred_at FROM journal_fetal_movements WHERE user_id = ?`, userID)
	if err != nil {
		return nil, fmt.Errorf("load existing journal rows: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var at int64
		if err := rows.Scan(&at); err != nil {
			return nil, err
		}
		minutes[at-at%60] = true
	}
	return minutes, rows.Err()
}

// backup snapshots the live database with VACUUM INTO — safe against an
// open connection, unlike a raw file copy of a WAL database (see
// internal/backup.Run) — and refuses to continue unless the snapshot
// passes integrity_check.
func backup(ctx context.Context, db *sql.DB, dbPath, dir string) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	name := strings.TrimSuffix(filepath.Base(dbPath), filepath.Ext(dbPath)) +
		"-before-migrate-fetal-movements-" + time.Now().Format("20060102-150405") + ".db"
	path := filepath.Join(dir, name)
	if _, err := db.ExecContext(ctx, `VACUUM INTO ?`, path); err != nil {
		return "", fmt.Errorf("vacuum into %s: %w", path, err)
	}
	check, err := sql.Open("sqlite", path)
	if err != nil {
		return "", err
	}
	defer func() { _ = check.Close() }()
	var result string
	if err := check.QueryRowContext(ctx, `PRAGMA integrity_check`).Scan(&result); err != nil {
		return "", fmt.Errorf("integrity_check %s: %w", path, err)
	}
	if result != "ok" {
		return "", fmt.Errorf("integrity_check %s: %s", path, result)
	}
	return path, nil
}

func applyPlan(ctx context.Context, db *sql.DB, userID string, p migrationPlan) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	for _, m := range p.Movements {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO journal_fetal_movements (id, user_id, logged_by, occurred_at, count, window_minutes, note, logged_at)
			VALUES (?, ?, ?, ?, NULL, NULL, ?, ?)`,
			"fmov_"+uuid.New().String(), userID, userID, m.OccurredAt.Unix(), m.Note, m.LoggedAt.Unix()); err != nil {
			return fmt.Errorf("insert movement: %w", err)
		}
	}
	for _, o := range p.Outcomes {
		if !o.Migrated {
			continue
		}
		id := o.Event.ID
		for _, stmt := range []struct {
			sql  string
			args []any
		}{
			{`DELETE FROM timeline_events WHERE source_entity_type = 'self_reported_event' AND source_entity_id = ?`, []any{id}},
			{`DELETE FROM event_fts WHERE event_id = ?`, []any{id}},
			{`DELETE FROM embeddings WHERE source_type = 'self_reported_event' AND source_id = ?`, []any{id}},
			{`DELETE FROM self_reported_events WHERE id = ? AND user_id = ?`, []any{id, userID}},
		} {
			if _, err := tx.ExecContext(ctx, stmt.sql, stmt.args...); err != nil {
				return fmt.Errorf("delete event %s: %w", id, err)
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	return nil
}

func printPlan(p migrationPlan, loc *time.Location) {
	migrated, skipped, split, fixed := 0, 0, 0, 0
	for _, o := range p.Outcomes {
		if !o.Migrated {
			skipped++
			continue
		}
		migrated++
		if len(o.Times) > 1 {
			split++
		}
		for _, f := range o.Flags {
			if strings.HasPrefix(f, "дата") {
				fixed++
			}
		}
	}
	fmt.Printf("timezone: %s\n", loc)
	fmt.Printf("candidate events:        %d\n", len(p.Outcomes))
	fmt.Printf("  migrated:              %d\n", migrated)
	fmt.Printf("  left for review:       %d\n", skipped)
	fmt.Printf("  split into several:    %d\n", split)
	fmt.Printf("  date fixed:            %d\n", fixed)
	fmt.Printf("duplicates collapsed:    %d\n", p.Duplicates)
	fmt.Printf("journal rows to create:  %d\n", len(p.Movements))

	if skipped > 0 {
		fmt.Println("\nleft in self_reported_events (review):")
		for _, o := range p.Outcomes {
			if !o.Migrated {
				fmt.Printf("  %s  %s  %q — %s\n", o.Event.ID, o.Event.OccurredAt.In(loc).Format("2006-01-02 15:04"), o.Event.RawText, o.SkipReason)
			}
		}
	}
	fmt.Println("\ndate fixes:")
	for _, o := range p.Outcomes {
		for _, f := range o.Flags {
			if strings.HasPrefix(f, "дата") {
				fmt.Printf("  %s  %s → %s  %q (logged %s) — %s\n", o.Event.ID,
					o.Event.OccurredAt.In(loc).Format("2006-01-02 15:04"), o.Times[0].In(loc).Format("2006-01-02 15:04"),
					o.Event.RawText, o.Event.LoggedAt.In(loc).Format("2006-01-02 15:04"), f)
			}
		}
	}
	fmt.Println("\nlogged more than 2 days after occurred_at (kept as is — check):")
	for _, o := range p.Outcomes {
		if o.Migrated && o.Event.LoggedAt.Sub(o.Event.OccurredAt) > 48*time.Hour && len(o.Flags) == 0 {
			fmt.Printf("  %s  %s  %q (logged %s)\n", o.Event.ID, o.Event.OccurredAt.In(loc).Format("2006-01-02 15:04"),
				o.Event.RawText, o.Event.LoggedAt.In(loc).Format("2006-01-02 15:04"))
		}
	}
}

func writeReport(path string, p migrationPlan, loc *time.Location) error {
	var b strings.Builder
	b.WriteString("event_id\tmigrated\told_occurred_local\tlogged_local\tnew_times_local\tflags\tskip_reason\traw_text\n")
	for _, o := range p.Outcomes {
		times := make([]string, len(o.Times))
		for i, t := range o.Times {
			times[i] = t.In(loc).Format("2006-01-02 15:04")
		}
		fmt.Fprintf(&b, "%s\t%t\t%s\t%s\t%s\t%s\t%s\t%s\n", o.Event.ID, o.Migrated,
			o.Event.OccurredAt.In(loc).Format("2006-01-02 15:04"), o.Event.LoggedAt.In(loc).Format("2006-01-02 15:04"),
			strings.Join(times, ", "), strings.Join(o.Flags, "; "), o.SkipReason, strings.ReplaceAll(o.Event.RawText, "\t", " "))
	}
	return os.WriteFile(path, []byte(b.String()), 0o600)
}

// verify re-reads both tables after commit and prints, per local day, how
// many movement events the timeline had before versus how many journal
// rows exist now — the before/after the ADR asks the operator to review —
// and fails loudly if the journal doesn't hold exactly the planned rows or
// a migrated event survived.
func verify(ctx context.Context, db *sql.DB, userID string, before []sourceEvent, p migrationPlan, loc *time.Location) error {
	migratedIDs := map[string]bool{}
	for _, o := range p.Outcomes {
		if o.Migrated {
			migratedIDs[o.Event.ID] = true
		}
	}
	for id := range migratedIDs {
		var n int
		if err := db.QueryRowContext(ctx, `
			SELECT (SELECT COUNT(*) FROM self_reported_events WHERE id = ?)
			     + (SELECT COUNT(*) FROM timeline_events WHERE source_entity_id = ?)
			     + (SELECT COUNT(*) FROM embeddings WHERE source_id = ?)
			     + (SELECT COUNT(*) FROM event_fts WHERE event_id = ?)`, id, id, id, id).Scan(&n); err != nil {
			return fmt.Errorf("verify %s: %w", id, err)
		}
		if n != 0 {
			return fmt.Errorf("verify: migrated event %s still has %d row(s) left", id, n)
		}
	}

	rows, err := db.QueryContext(ctx, `SELECT occurred_at FROM journal_fetal_movements WHERE user_id = ?`, userID)
	if err != nil {
		return fmt.Errorf("verify: read journal: %w", err)
	}
	defer func() { _ = rows.Close() }()
	after := map[string]int{}
	total := 0
	for rows.Next() {
		var at int64
		if err := rows.Scan(&at); err != nil {
			return err
		}
		after[time.Unix(at, 0).In(loc).Format("2006-01-02")]++
		total++
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if total < len(p.Movements) {
		return fmt.Errorf("verify: journal has %d rows, planned %d", total, len(p.Movements))
	}

	beforeByDay := map[string]int{}
	for _, e := range before {
		if migratedIDs[e.ID] {
			beforeByDay[e.OccurredAt.In(loc).Format("2006-01-02")]++
		}
	}
	days := map[string]bool{}
	for d := range beforeByDay {
		days[d] = true
	}
	for d := range after {
		days[d] = true
	}
	sorted := make([]string, 0, len(days))
	for d := range days {
		sorted = append(sorted, d)
	}
	sort.Strings(sorted)
	fmt.Printf("\nper local day (%s): timeline events before → journal rows after\n", loc)
	for _, d := range sorted {
		marker := ""
		if beforeByDay[d] != after[d] {
			marker = "  *"
		}
		fmt.Printf("  %s  %3d → %3d%s\n", d, beforeByDay[d], after[d], marker)
	}
	fmt.Printf("total: %d events → %d journal rows (all migrated events fully removed)\n", len(migratedIDs), total)
	return nil
}

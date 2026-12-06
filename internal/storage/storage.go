// Package storage is the SQLite-backed persistence layer covering
// docs/architecture/06-storage.md §4's File/Document/Extraction/Domain
// layers: File and MedicalDocument (see file.go, document.go —
// docs/domain/03-files-and-documents.md §2-3), the raw, versioned
// Extraction record (extraction_record.go — same doc §4, not to be
// confused with internal/extraction's LLM-calling code), and the Domain
// Entities internal/normalization produces (Diagnosis, Medication,
// LabResult, InstrumentalFinding, Procedure, Allergy, VitalSign).
//
// Follows the same conventions as miranda-diary's internal/diary/store.go:
// modernc.org/sqlite (pure Go, no cgo), a single shared *sql.DB capped to
// one connection (SQLite has one writer regardless; queuing in
// database/sql avoids SQLITE_BUSY instead of surfacing it), WAL journal
// mode, and an append-only schema + migrations list that's safe to replay
// against an existing database.
//
// Each entity gets its own narrow repository interface (see e.g.
// diagnosis.go) rather than one large Store with every method, per this
// family's "narrow interfaces over mocking frameworks" convention (see
// miranda-service-skeleton/CLAUDE.md) — every repository is a thin
// interface a test can fake by hand, and Store is only the shared
// connection + schema bootstrap.
package storage

import (
	"database/sql"
	"fmt"
	"strings"

	_ "modernc.org/sqlite" // registers the "sqlite" driver
)

// schema creates every Domain Layer table if it doesn't already exist.
// Column names are snake_case; Go-side field names are documented on each
// entity's repository file, not repeated here.
//
// Nullable date columns (e.g. diagnosed_at) are stored as INTEGER unix
// seconds with no NOT NULL constraint — nil in Go maps to SQL NULL, exactly
// mirroring normalization.Diagnosis.DiagnosedAt's own *time.Time
// optionality rather than inventing a sentinel value.
const schema = `
CREATE TABLE IF NOT EXISTS files (
    id           TEXT PRIMARY KEY,
    user_id      TEXT NOT NULL,
    filename     TEXT NOT NULL,
    content_type TEXT NOT NULL,
    size         INTEGER NOT NULL,
    sha256       TEXT NOT NULL,
    storage_path TEXT NOT NULL,
    uploaded_at  INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_files_user_id        ON files(user_id);
CREATE INDEX IF NOT EXISTS idx_files_user_id_sha256 ON files(user_id, sha256);

CREATE TABLE IF NOT EXISTS medical_documents (
    id              TEXT PRIMARY KEY,
    user_id         TEXT NOT NULL,
    file_id         TEXT NOT NULL,
    status          TEXT NOT NULL,
    document_type   TEXT NOT NULL DEFAULT '',
    document_date   INTEGER,
    title           TEXT NOT NULL DEFAULT '',
    organization    TEXT NOT NULL DEFAULT '',
    doctor          TEXT NOT NULL DEFAULT '',
    recognized_text TEXT NOT NULL DEFAULT '',
    summary         TEXT NOT NULL DEFAULT '',
    uploaded_at     INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_medical_documents_user_id ON medical_documents(user_id);
CREATE INDEX IF NOT EXISTS idx_medical_documents_file_id ON medical_documents(file_id);

CREATE TABLE IF NOT EXISTS canonical_units (
    user_id        TEXT NOT NULL,
    indicator_name TEXT NOT NULL,
    unit           TEXT NOT NULL,
    PRIMARY KEY (user_id, indicator_name)
);

-- indicator_aliases is the runtime-editable dictionary behind
-- normalization.IndicatorAliasResolver (see
-- internal/normalization/indicator_aliases.go) — global, not per-user,
-- since "Лимфоциты (LYMPH)" means the same indicator for every user. alias
-- is stored lower+trim (see storage.normalizeAliasKey) so lookups are
-- case-insensitive without a COLLATE NOCASE index; canonical_name is the
-- display spelling Normalize rewrites every match to.
CREATE TABLE IF NOT EXISTS indicator_aliases (
    alias          TEXT PRIMARY KEY,
    canonical_name TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS extraction_records (
    id             TEXT PRIMARY KEY,
    document_id    TEXT NOT NULL,
    version        INTEGER NOT NULL,
    active         INTEGER NOT NULL DEFAULT 0,
    prompt_version TEXT NOT NULL DEFAULT '',
    model_used     TEXT NOT NULL DEFAULT '',
    raw            TEXT NOT NULL,
    created_at     INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_extraction_records_document_id        ON extraction_records(document_id);
CREATE INDEX IF NOT EXISTS idx_extraction_records_document_id_active ON extraction_records(document_id, active);

CREATE TABLE IF NOT EXISTS diagnoses (
    id                       TEXT PRIMARY KEY,
    user_id                  TEXT NOT NULL,
    document_id              TEXT NOT NULL,
    name                     TEXT NOT NULL,
    code                     TEXT NOT NULL DEFAULT '',
    code_system              TEXT NOT NULL DEFAULT '',
    diagnosed_at             INTEGER,
    status                   TEXT NOT NULL DEFAULT '',
    notes                    TEXT NOT NULL DEFAULT '',
    expected_resolution_from INTEGER,
    expected_resolution_to   INTEGER,
    status_reasoning         TEXT NOT NULL DEFAULT '',
    actual_resolution_at     INTEGER
);
CREATE INDEX IF NOT EXISTS idx_diagnoses_user_id     ON diagnoses(user_id);
CREATE INDEX IF NOT EXISTS idx_diagnoses_document_id ON diagnoses(document_id);

CREATE TABLE IF NOT EXISTS medications (
    id            TEXT PRIMARY KEY,
    user_id       TEXT NOT NULL,
    document_id   TEXT NOT NULL,
    drug_name     TEXT NOT NULL,
    dose_amount   REAL NOT NULL DEFAULT 0,
    dose_unit     TEXT NOT NULL DEFAULT '',
    frequency     TEXT NOT NULL DEFAULT '',
    route         TEXT NOT NULL DEFAULT '',
    started_at    INTEGER,
    ended_at      INTEGER,
    status        TEXT NOT NULL DEFAULT '',
    reason        TEXT NOT NULL DEFAULT '',
    prescribed_by TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_medications_user_id     ON medications(user_id);
CREATE INDEX IF NOT EXISTS idx_medications_document_id ON medications(document_id);

CREATE TABLE IF NOT EXISTS lab_results (
    id                TEXT PRIMARY KEY,
    user_id           TEXT NOT NULL,
    document_id       TEXT NOT NULL,
    indicator_name    TEXT NOT NULL,
    specimen          TEXT NOT NULL DEFAULT '',
    code              TEXT NOT NULL DEFAULT '',
    code_system       TEXT NOT NULL DEFAULT '',
    value             REAL NOT NULL DEFAULT 0,
    qualitative_value TEXT NOT NULL DEFAULT '',
    unit              TEXT NOT NULL DEFAULT '',
    normalized_value  REAL NOT NULL DEFAULT 0,
    normalized_unit   TEXT NOT NULL DEFAULT '',
    reference_low     REAL NOT NULL DEFAULT 0,
    reference_high    REAL NOT NULL DEFAULT 0,
    taken_at          INTEGER
);
CREATE INDEX IF NOT EXISTS idx_lab_results_user_id            ON lab_results(user_id);
CREATE INDEX IF NOT EXISTS idx_lab_results_document_id        ON lab_results(document_id);
CREATE INDEX IF NOT EXISTS idx_lab_results_user_id_indicator   ON lab_results(user_id, indicator_name);

CREATE TABLE IF NOT EXISTS instrumental_findings (
    id                TEXT PRIMARY KEY,
    user_id           TEXT NOT NULL,
    document_id       TEXT NOT NULL,
    procedure_id      TEXT NOT NULL DEFAULT '',
    structure         TEXT NOT NULL,
    parameter         TEXT NOT NULL,
    value             REAL NOT NULL DEFAULT 0,
    unit              TEXT NOT NULL DEFAULT '',
    normalized_value  REAL NOT NULL DEFAULT 0,
    normalized_unit   TEXT NOT NULL DEFAULT '',
    qualitative_value TEXT NOT NULL DEFAULT '',
    reference_low     REAL NOT NULL DEFAULT 0,
    reference_high    REAL NOT NULL DEFAULT 0,
    measured_at       INTEGER
);
CREATE INDEX IF NOT EXISTS idx_instrumental_findings_document_id ON instrumental_findings(document_id);
CREATE INDEX IF NOT EXISTS idx_instrumental_findings_user_structure_parameter
    ON instrumental_findings(user_id, structure, parameter);

CREATE TABLE IF NOT EXISTS procedures (
    id           TEXT PRIMARY KEY,
    user_id      TEXT NOT NULL,
    document_id  TEXT NOT NULL,
    type         TEXT NOT NULL DEFAULT '',
    name         TEXT NOT NULL,
    performed_at INTEGER,
    performed_by TEXT NOT NULL DEFAULT '',
    notes        TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_procedures_user_id     ON procedures(user_id);
CREATE INDEX IF NOT EXISTS idx_procedures_document_id ON procedures(document_id);

CREATE TABLE IF NOT EXISTS allergies (
    id          TEXT PRIMARY KEY,
    user_id     TEXT NOT NULL,
    document_id TEXT NOT NULL,
    substance   TEXT NOT NULL,
    reaction    TEXT NOT NULL DEFAULT '',
    severity    TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_allergies_user_id     ON allergies(user_id);
CREATE INDEX IF NOT EXISTS idx_allergies_document_id ON allergies(document_id);

-- user_key_checks backs internal/mcrypto.VerifyOrInitKeyCheck for every
-- repository that supports per-user encryption (see
-- docs/architecture/06-storage.md §14) — shared across repositories rather
-- than one table per repository, since the sentinel validates a user's key
-- generally, not any one repository's data specifically. Not yet written
-- to by any repository — see internal/mcrypto's package doc comment for
-- the integration work still needed before this table is actually used.
CREATE TABLE IF NOT EXISTS user_key_checks (
    user_id      TEXT PRIMARY KEY,
    check_nonce  BLOB NOT NULL,
    check_cipher BLOB NOT NULL
);

CREATE TABLE IF NOT EXISTS embeddings (
    id            TEXT PRIMARY KEY,
    user_id       TEXT NOT NULL,
    source_type   TEXT NOT NULL,
    source_id     TEXT NOT NULL,
    provider      TEXT NOT NULL,
    model_version TEXT NOT NULL,
    vector        BLOB NOT NULL,
    created_at    INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_embeddings_user_id_model ON embeddings(user_id, model_version);
CREATE INDEX IF NOT EXISTS idx_embeddings_source         ON embeddings(source_type, source_id);

-- tokenize='trigram': the default unicode61 tokenizer only matches whole
-- tokens after tokenization, with no stemming — "бессонница" would never
-- match text containing "бессонницу"/"бессонницей" (Russian case endings),
-- which makes it close to useless for this service's primary language.
-- SQLite has no Russian-aware stemmer (unlike 'porter', English-only), so
-- trigram (substring matching via 3-grams) is used instead — see
-- internal/storage's fts.go doc comment for the query-side implication
-- (quoted terms, 3+ characters).
CREATE VIRTUAL TABLE IF NOT EXISTS document_fts USING fts5(
    document_id UNINDEXED,
    user_id UNINDEXED,
    title,
    content,
    tokenize='trigram'
);

CREATE VIRTUAL TABLE IF NOT EXISTS event_fts USING fts5(
    event_id UNINDEXED,
    user_id UNINDEXED,
    content,
    tokenize='trigram'
);

CREATE TABLE IF NOT EXISTS self_reported_events (
    id                    TEXT PRIMARY KEY,
    user_id               TEXT NOT NULL,
    raw_text              TEXT NOT NULL,
    occurred_at           INTEGER NOT NULL,
    logged_at             INTEGER NOT NULL,
    status                TEXT NOT NULL,
    category              TEXT NOT NULL DEFAULT '',
    description           TEXT NOT NULL DEFAULT '',
    medication_intake_id  TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_self_reported_events_user_id ON self_reported_events(user_id);

CREATE TABLE IF NOT EXISTS medication_intakes (
    id          TEXT PRIMARY KEY,
    user_id     TEXT NOT NULL,
    source_type TEXT NOT NULL,
    source_id   TEXT NOT NULL,
    drug_name   TEXT NOT NULL,
    dose_amount REAL NOT NULL DEFAULT 0,
    dose_unit   TEXT NOT NULL DEFAULT '',
    taken_at    INTEGER NOT NULL,
    reason      TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_medication_intakes_user_id ON medication_intakes(user_id);
CREATE INDEX IF NOT EXISTS idx_medication_intakes_source  ON medication_intakes(source_type, source_id);

-- planned_actions backs normalization.PlannedAction (docs/domain/14-planned-action.md,
-- docs/adr/004-planned-actions.md) — source_type/source_id mirrors
-- medication_intakes' own document-or-self-reported split above.
CREATE TABLE IF NOT EXISTS planned_actions (
    id                    TEXT PRIMARY KEY,
    user_id               TEXT NOT NULL,
    source_type           TEXT NOT NULL,
    source_id             TEXT NOT NULL,
    type                  TEXT NOT NULL,
    description           TEXT NOT NULL,
    reference_text        TEXT NOT NULL DEFAULT '',
    match_indicator_name  TEXT NOT NULL DEFAULT '',
    match_procedure_name  TEXT NOT NULL DEFAULT '',
    due_date_from         INTEGER,
    due_date_to           INTEGER,
    status                TEXT NOT NULL DEFAULT 'pending',
    matched_document_id   TEXT NOT NULL DEFAULT '',
    matched_entity_id     TEXT NOT NULL DEFAULT '',
    matched_at            INTEGER
);
CREATE INDEX IF NOT EXISTS idx_planned_actions_user_id     ON planned_actions(user_id);
CREATE INDEX IF NOT EXISTS idx_planned_actions_source      ON planned_actions(source_type, source_id);
CREATE INDEX IF NOT EXISTS idx_planned_actions_user_status ON planned_actions(user_id, status);

CREATE TABLE IF NOT EXISTS medical_profiles (
    user_id     TEXT PRIMARY KEY,
    data        TEXT NOT NULL,
    rebuilt_at  INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS timeline_events (
    id                 TEXT PRIMARY KEY,
    user_id            TEXT NOT NULL,
    date               INTEGER NOT NULL,
    type               TEXT NOT NULL,
    title              TEXT NOT NULL,
    summary            TEXT NOT NULL DEFAULT '',
    document_id        TEXT NOT NULL DEFAULT '',
    source_entity_type TEXT NOT NULL DEFAULT '',
    source_entity_id   TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_timeline_events_user_id_date ON timeline_events(user_id, date);
CREATE INDEX IF NOT EXISTS idx_timeline_events_document_id  ON timeline_events(document_id);
CREATE INDEX IF NOT EXISTS idx_timeline_events_source_entity ON timeline_events(source_entity_type, source_entity_id);

CREATE TABLE IF NOT EXISTS vital_signs (
    id          TEXT PRIMARY KEY,
    user_id     TEXT NOT NULL,
    document_id TEXT NOT NULL,
    type        TEXT NOT NULL,
    systolic    REAL NOT NULL DEFAULT 0,
    diastolic   REAL NOT NULL DEFAULT 0,
    value       REAL NOT NULL DEFAULT 0,
    unit        TEXT NOT NULL DEFAULT '',
    measured_at INTEGER,
    -- source_type: 'document' (document_id set) or 'self_reported'
    -- (document_id empty, logged_by set) — docs/adr/012-self-reported-vital-signs.md.
    source_type TEXT NOT NULL DEFAULT 'document',
    logged_by   TEXT NOT NULL DEFAULT '',
    note        TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_vital_signs_user_id     ON vital_signs(user_id);
CREATE INDEX IF NOT EXISTS idx_vital_signs_document_id ON vital_signs(document_id);
CREATE INDEX IF NOT EXISTS idx_vital_signs_user_id_type ON vital_signs(user_id, type);

-- ask_sessions/ask_messages back internal/ask.SessionStore's persistent
-- medical.ask agent-loop conversation history (docs/adr/001, "Сессии и
-- follow-up вопросы"). id is the sessionId Miranda supplies verbatim, not a
-- generated key — a caller that never sends sessionId never creates a row
-- here at all (see SessionStore's no-op-on-empty-sessionID contract).
-- user_id/subject_id are informational snapshots of the most recent call's
-- AskInput.UserID/SubjectID, mirroring that MCP tool's own field names and
-- semantics — NOT used to scope history lookup, which is keyed by id alone
-- (a follow-up whose subject shifts mid-conversation, e.g. a parent then
-- asking about a child, still sees prior turns as context).
CREATE TABLE IF NOT EXISTS ask_sessions (
    id             TEXT PRIMARY KEY,
    user_id        TEXT NOT NULL,
    subject_id     TEXT,
    created_at     INTEGER NOT NULL,
    last_active_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_ask_sessions_last_active ON ask_sessions(last_active_at);

CREATE TABLE IF NOT EXISTS ask_messages (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    session_id      TEXT NOT NULL REFERENCES ask_sessions(id) ON DELETE CASCADE,
    role            TEXT NOT NULL,
    content         TEXT NOT NULL DEFAULT '',
    tool_call_id    TEXT NOT NULL DEFAULT '',
    tool_calls_json TEXT NOT NULL DEFAULT '',
    created_at      INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_ask_messages_session_id ON ask_messages(session_id, id);

-- ephemeral_links backs internal/linkstore (docs/adr/007-short-lived-file-
-- links-for-profile-export.md) — short-lived, random-ID links for
-- ephemeral, derived data (e.g. a medical.profile snapshot staged for
-- code-execution-sandbox's upload_file), resolved by the unauthenticated
-- GET /links/{linkId} route rather than /files/{fileId}. Exactly one of
-- file_id/content is populated (an application-level invariant, not a CHECK
-- constraint, per that ADR's §1) — file_id is a forward-looking column for
-- short-lived links onto an existing storage.File, not yet resolved by
-- anything (see EphemeralLinkRepository.Get's doc comment); content is the
-- only path actually used today, for derived data that has no permanent
-- storage.File of its own.
CREATE TABLE IF NOT EXISTS ephemeral_links (
    id           TEXT PRIMARY KEY,
    file_id      TEXT,
    content      BLOB,
    content_type TEXT NOT NULL,
    filename     TEXT NOT NULL,
    created_at   INTEGER NOT NULL,
    expires_at   INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_ephemeral_links_expires_at ON ephemeral_links(expires_at);

-- journal_* tables back high-frequency, homogeneous journals
-- (docs/adr/011-journals.md) — deliberately outside timeline_events/FTS/
-- embeddings, and sharing one prefix so they're easy to find together.
-- journal_fetal_movements belongs to the pregnant user's own card (a fetus
-- has no User of its own); count/window_minutes are NULL when not stated —
-- a bare "шевеления ребенка" is one noticed episode, not one kick.
CREATE TABLE IF NOT EXISTS journal_fetal_movements (
    id             TEXT PRIMARY KEY,
    user_id        TEXT NOT NULL,
    logged_by      TEXT NOT NULL,
    occurred_at    INTEGER NOT NULL,
    count          INTEGER,
    window_minutes INTEGER,
    note           TEXT NOT NULL DEFAULT '',
    logged_at      INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_journal_fetal_movements_user_occurred ON journal_fetal_movements(user_id, occurred_at);

-- journal_feeding is one feeding session of a baby (docs/adr/011-journals.md
-- §5). The unit of every amount is fixed by its column name, never stored
-- alongside it: minutes for the breast, ml for bottles (ready formula, not
-- powder), grams for solids — so totals never need unit conversion.
-- Nullable amounts mean "not stated", never 0.
CREATE TABLE IF NOT EXISTS journal_feeding (
    id            TEXT PRIMARY KEY,
    user_id       TEXT NOT NULL,
    logged_by     TEXT NOT NULL,
    type          TEXT NOT NULL,
    started_at    INTEGER NOT NULL,
    ended_at      INTEGER,
    breast_side   TEXT NOT NULL DEFAULT '',
    left_minutes  INTEGER,
    right_minutes INTEGER,
    eaten_ml      INTEGER,
    offered_ml    INTEGER,
    formula_name  TEXT NOT NULL DEFAULT '',
    note          TEXT NOT NULL DEFAULT '',
    logged_at     INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_journal_feeding_user_started ON journal_feeding(user_id, started_at);

-- journal_feeding_foods holds a solids feeding's foods — a separate table so
-- one meal of several foods stays one feeding when counting feedings, while
-- grams still add up per food.
CREATE TABLE IF NOT EXISTS journal_feeding_foods (
    feeding_id TEXT NOT NULL REFERENCES journal_feeding(id) ON DELETE CASCADE,
    position   INTEGER NOT NULL,
    food       TEXT NOT NULL,
    eaten_g    INTEGER,
    first_time INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (feeding_id, position)
);

-- journal_diaper is one diaper change of a baby (docs/adr/013-diaper-and-sleep-journals.md
-- §3). stool_color/stool_consistency are only ever set for dirty/mixed and
-- are empty when not stated — never a default colour.
CREATE TABLE IF NOT EXISTS journal_diaper (
    id                TEXT PRIMARY KEY,
    user_id           TEXT NOT NULL,
    logged_by         TEXT NOT NULL,
    type              TEXT NOT NULL,
    changed_at        INTEGER NOT NULL,
    stool_color       TEXT NOT NULL DEFAULT '',
    stool_consistency TEXT NOT NULL DEFAULT '',
    note              TEXT NOT NULL DEFAULT '',
    logged_at         INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_journal_diaper_user_changed ON journal_diaper(user_id, changed_at);

-- journal_sleep is one sleep of a baby (docs/adr/013-diaper-and-sleep-journals.md
-- §4). ended_at NULL is an open sleep — the baby fell asleep and hasn't
-- been logged as awake yet; medical.finish_sleep closes it. wakeups NULL
-- means not stated, which is not the same as 0.
CREATE TABLE IF NOT EXISTS journal_sleep (
    id         TEXT PRIMARY KEY,
    user_id    TEXT NOT NULL,
    logged_by  TEXT NOT NULL,
    type       TEXT NOT NULL,
    started_at INTEGER NOT NULL,
    ended_at   INTEGER,
    place      TEXT NOT NULL DEFAULT '',
    wakeups    INTEGER,
    note       TEXT NOT NULL DEFAULT '',
    logged_at  INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_journal_sleep_user_started ON journal_sleep(user_id, started_at);
`

// schemaMigrations holds changes applied after schema's initial CREATE
// TABLE statements (see miranda-diary/internal/diary/store.go for the
// precedent this mirrors) — an already-existing table (as opposed to a
// brand-new database, where the column is already present via schema
// above) needs an explicit ALTER TABLE to pick up a new column; Open
// tolerates "duplicate column name" so the same migration is safe to
// replay against a database that already has it (including a fresh one).
var schemaMigrations = []string{
	`ALTER TABLE lab_results ADD COLUMN qualitative_value TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE lab_results ADD COLUMN specimen TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE diagnoses ADD COLUMN expected_resolution_from INTEGER`,
	`ALTER TABLE diagnoses ADD COLUMN expected_resolution_to INTEGER`,
	`ALTER TABLE diagnoses ADD COLUMN status_reasoning TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE diagnoses ADD COLUMN actual_resolution_at INTEGER`,
	`ALTER TABLE vital_signs ADD COLUMN source_type TEXT NOT NULL DEFAULT 'document'`,
	`ALTER TABLE vital_signs ADD COLUMN logged_by TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE vital_signs ADD COLUMN note TEXT NOT NULL DEFAULT ''`,
}

// Store is the shared SQLite connection every entity's repository is built
// on (see e.g. diagnosis.go's sqliteDiagnosisRepository). Open once per
// process and share across repositories — SQLite has exactly one writer
// regardless of how many *sql.DB handles point at the same file, so
// sharing one avoids needless lock contention between them.
type Store struct {
	db *sql.DB
}

// Open opens (or creates) the SQLite database at path, applies schema and
// any pending migrations, and returns a ready Store. The caller must call
// Close when done.
func Open(path string) (*Store, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("storage: open %s: %w", path, err)
	}

	// Single writer: cap the pool to one connection so concurrent writes
	// queue inside database/sql rather than hitting SQLite's
	// busy_timeout=0 default and returning SQLITE_BUSY immediately.
	db.SetMaxOpenConns(1)

	if _, err := db.Exec("PRAGMA journal_mode=WAL"); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("storage: enable WAL: %w", err)
	}
	if _, err := db.Exec("PRAGMA foreign_keys=ON"); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("storage: enable foreign keys: %w", err)
	}

	if _, err := db.Exec(schema); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("storage: apply schema: %w", err)
	}

	for _, m := range schemaMigrations {
		if _, err := db.Exec(m); err != nil && !strings.Contains(err.Error(), "duplicate column name") {
			_ = db.Close()
			return nil, fmt.Errorf("storage: apply migration: %w", err)
		}
	}

	return &Store{db: db}, nil
}

// Close closes the underlying database connection.
func (s *Store) Close() error {
	return s.db.Close()
}

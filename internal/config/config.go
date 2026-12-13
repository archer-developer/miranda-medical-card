// Package config loads miranda-medical-card's YAML configuration and merges
// it over built-in defaults, so the service runs with sane behavior even
// with no config files at all. Mirrors miranda-diary's internal/config
// exactly in structure (Default/Load/validate) — see that package's doc
// comment for the general pattern this follows.
package config

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/archer-developer/miranda-llm/claudecode"

	"gopkg.in/yaml.v3"
)

// UserConfig describes one household member — the only source of User
// entities (docs/domain/02-user.md §3: "User не хранится в SQLite").
type UserConfig struct {
	ID          string `yaml:"id"`
	DisplayName string `yaml:"display_name"`
	// BirthDate, if set, is an ISO 8601 date (YYYY-MM-DD).
	BirthDate string `yaml:"birth_date"`
	// Sex is "male" or "female", if known — used for sex-specific reference
	// ranges (see docs/domain/02-user.md §2). Empty is valid (unknown).
	Sex string `yaml:"sex"`
	// Language, if set, names the language (an ISO 639-1 code like "ru"/
	// "en", or a plain name like "Russian" — passed through to the LLM
	// as-is, either works) Nutrition Advisor
	// (docs/adr/006-nutrition-guidance.md) is instructed to write its
	// restrictions/recommendations in for this user — see
	// internal/nutrition's promptTemplate. Empty means no explicit
	// instruction: the model infers a language from the diagnoses/
	// symptoms/etc. given in the prompt, same as before this field
	// existed.
	Language string `yaml:"language"`
	// Timezone, if set, is an IANA timezone name (e.g. "Europe/Moscow",
	// "America/New_York", "UTC") used to format timestamps in self-reported
	// event chunks shown to the medical.ask agent — so times appear in the
	// user's local time rather than UTC. Empty defaults to UTC, which is
	// unambiguous but may confuse the model when the user references local
	// times in their event descriptions.
	Timezone string `yaml:"timezone"`
	// SharedWith is a read-only allowlist: other users' ids allowed to read
	// this user's data via subjectId (see docs/domain/02-user.md §4). Empty
	// by default — visible only to the owner.
	SharedWith []string `yaml:"shared_with"`
	// WritableWith is the write counterpart of SharedWith: other users' ids
	// allowed to add (and delete) entries in this user's card via subjectId
	// — journals and self-reported events (docs/adr/011-journals.md §3),
	// e.g. a parent logging a baby's feedings, a partner logging fetal
	// movements. Every id here must also be in SharedWith (validate()
	// enforces it): write access never silently grants read access, so
	// SharedWith alone always answers "who can see this card".
	WritableWith []string `yaml:"writable_with"`
	// Encryption enables AES-256-GCM encryption of this user's sensitive
	// text fields (see docs/architecture/06-storage.md §14). Mutually
	// exclusive with a non-empty SharedWith — see validate().
	Encryption bool `yaml:"encryption"`
}

// Config is the root of the service's configuration tree.
type Config struct {
	HTTPAddr string `yaml:"http_addr"`
	// AuthTokenEnv names the environment variable holding the original,
	// single shared bearer token (Miranda's). Kept for backward
	// compatibility: AuthTokens() turns it into the unrestricted caller
	// LegacyAuthTokenName. May be set to "" once Auth.Tokens lists every
	// caller.
	AuthTokenEnv string `yaml:"auth_token_env"`
	// Auth lists further callers, each with its own token and optional
	// tool allowlist (docs/mcp/01-overview.md §5).
	Auth AuthConfig `yaml:"auth"`
	// PublicBaseURL is the externally reachable http(s) origin (scheme +
	// host + port, no trailing slash) Miranda uses to reach this service —
	// e.g. through an SSH tunnel or the local network, whatever the actual
	// deployment topology is. medical.get_document uses it to build the
	// absolute fileUri it returns for a document's original file
	// (docs/mcp/02-files.md §5), which Miranda then fetches with a plain
	// HTTP GET against GET /files/{fileId}, bearer-auth-gated the same way
	// as /mcp. Defaults to the loopback address matching HTTPAddr/TLS.Hosts'
	// own defaults — real deployments reachable over anything but localhost
	// (the common case) need to override this to whatever address/tunnel
	// Miranda actually uses to reach /mcp already.
	PublicBaseURL string          `yaml:"public_base_url"`
	TLS           TLSConfig       `yaml:"tls"`
	Database      DatabaseConfig  `yaml:"database"`
	Files         FilesConfig     `yaml:"files"`
	LLM           LLMConfig       `yaml:"llm"`
	Agent         AgentConfig     `yaml:"agent"`
	Embedding     EmbeddingConfig `yaml:"embedding"`
	Search        SearchConfig    `yaml:"search"`
	Users         []UserConfig    `yaml:"users"`
	Logging       LoggingConfig   `yaml:"logging"`
	Backup        BackupConfig    `yaml:"backup"`
}

// LegacyAuthTokenName is the caller name AuthTokens() gives AuthTokenEnv's
// token; an auth.tokens entry can't take it while auth_token_env is set.
const LegacyAuthTokenName = "default"

// AuthConfig lists the bearer tokens the service accepts besides the
// legacy auth_token_env.
type AuthConfig struct {
	Tokens []AuthTokenConfig `yaml:"tokens"`
}

// AuthTokenConfig is one caller of /mcp: a name, the environment variable
// holding its token (secrets never go in YAML), and the MCP tools it may
// use. The baby terminal is the motivating case — its token may only call
// the deterministic journal and card-reading tools, so a compromised
// terminal can't reach medical.ask, documents or files.
type AuthTokenConfig struct {
	// Name identifies the caller in logs and binds each MCP session to
	// the token that opened it.
	Name     string `yaml:"name"`
	TokenEnv string `yaml:"token_env"`
	// AllowedTools restricts the token to these tool names: tools/list
	// shows only them and tools/call of any other tool fails with
	// FORBIDDEN_TOOL. Empty means every tool, as with auth_token_env. A
	// restricted token can't use GET /files/{fileId} either. Names are
	// checked against the registered tools at startup
	// (mcpserver.RestrictTools) — validate() can't, since the tool list
	// lives in internal/mcpserver, which imports this package.
	AllowedTools []string `yaml:"allowed_tools"`
	// Events lets the caller subscribe to GET /events, the journal-change
	// SSE stream (docs/adr/015-journal-event-sse.md). Explicit opt-in: the
	// stream carries change metadata for every user, so only a trusted
	// service (the baby terminal's BFF) should hold it.
	Events bool `yaml:"events"`
}

// AuthTokens returns every caller the service accepts: AuthTokenEnv first,
// as the unrestricted LegacyAuthTokenName (when set), then Auth.Tokens in
// order.
func (c Config) AuthTokens() []AuthTokenConfig {
	var tokens []AuthTokenConfig
	if c.AuthTokenEnv != "" {
		tokens = append(tokens, AuthTokenConfig{Name: LegacyAuthTokenName, TokenEnv: c.AuthTokenEnv})
	}
	return append(tokens, c.Auth.Tokens...)
}

// TLSConfig controls whether the HTTP server listens with TLS — same
// rationale as miranda-diary's TLSConfig (self-signed, loopback-only link
// that still carries per-user encryption keys).
type TLSConfig struct {
	Enabled  bool     `yaml:"enabled"`
	CertFile string   `yaml:"cert_file"`
	KeyFile  string   `yaml:"key_file"`
	Hosts    []string `yaml:"hosts"`
}

// DatabaseConfig controls the SQLite database file location.
type DatabaseConfig struct {
	Path string `yaml:"path"`
}

// FilesConfig controls where uploaded binary content is stored (see
// internal/filestore) and how large a file medical.upload_document will
// fetch from a caller-supplied fileUri (see internal/mcpserver/documents.go,
// docs/mcp/03-documents.md §4) — the service never accepts file bytes
// directly as an MCP argument, so this is the only per-file size bound.
type FilesConfig struct {
	Dir string `yaml:"dir"`
	// MaxSizeBytes bounds a single medical.upload_document fetch. 50MB is
	// generous for any realistic medical document/scan/photo while still
	// bounded.
	MaxSizeBytes int64 `yaml:"max_size_bytes"`
}

// ProviderConfig describes one configured LLM backend — deliberately
// mirrors miranda's own internal/config.LLMProvider field-for-field (see
// that repo's config/llm.yaml for the format this is meant to interoperate
// with at the config-authoring level). Document Pipeline stages (OCR,
// Structured Extraction — internal/extraction) still make one-shot
// Structured/Chat calls with no open dialogue, but the medical.ask agent
// loop (internal/ask) now makes genuine multi-turn Chat calls through a
// router.Router — see Escalation's doc comment for what that means for
// ToolName/Description.
type ProviderConfig struct {
	Name string `yaml:"name"`
	// Type selects the miranda-llm package: "gemini", "anthropic",
	// "openai_compat", or "claude_code" (miranda-llm/claudecode — a fresh
	// headless Claude Code CLI process per call, spending the CLI's
	// subscription login instead of an API key; see
	// docs/adr/010-claude-code-engine.md). A claude_code provider can't call
	// tools, so it serves the Document Pipeline (ocr_provider,
	// extraction_provider, escalation targets) but not agent_provider — the
	// medical.ask equivalent is agent.engine: claude_code.
	Type string `yaml:"type"`
	// BaseURL is only meaningful for Type == "openai_compat".
	BaseURL string `yaml:"base_url,omitempty"`
	Model   string `yaml:"model"`
	// APIKeyEnvs names environment variables holding API keys, never the
	// keys themselves. Not used (and not required) for Type "claude_code",
	// which authenticates with the CLI's own login. Every provider type rotates across however many
	// entries resolve to a set env var (Rotation tunes how) — "gemini",
	// "anthropic", and "openai_compat" all hold one client per resolved
	// key and cycle on a retryable error (quota/per-key auth, never a 5xx
	// — see each package's own isRetryable doc comment for why).
	APIKeyEnvs []string `yaml:"api_key_envs"`
	// Rotation tunes key-rotation behavior for every provider type alike.
	// The yaml tag is a historical holdover from when only "gemini"
	// rotated multiple keys — kept as-is so existing config/*.yaml files
	// don't need editing now that anthropic/openai_compat rotate too.
	Rotation RotationConfig `yaml:"gemini_rotation,omitempty"`
	// Escalation names a fallback provider (by Name, elsewhere in
	// Providers) this provider can hand off to. Two independent mechanisms
	// read it, depending on which stage this provider is configured for:
	//   - LLMConfig.OCRProvider/ExtractionProvider: content-based — retried
	//     once when this provider's own OCR or Structured result comes back
	//     unusable (see internal/extraction.Extract's ocrEscalate parameter
	//     for OCR, extraction.StructuredWithRetry's escalate parameter for
	//     Structured Extraction — a suspiciously empty result, specifically).
	//     Only TargetProvider is read here; ToolName/Description are unused
	//     — a one-shot OCR/Structured call has no open dialogue for a model
	//     to reason about handing off mid-generation.
	//   - LLMConfig.AgentProvider: router.Router's own tool-based escalation
	//     (docs/architecture/05-llm.md §9.1) — when Enabled and ToolName is
	//     set, the agent model may call ToolName mid-conversation to hand a
	//     hard question to TargetProvider, and a hard provider failure
	//     mid-turn falls back to it too. This is a genuinely open multi-turn
	//     Chat loop, unlike OCRProvider/ExtractionProvider's one-shot calls,
	//     so ToolName/Description are functionally read here.
	Escalation EscalationConfig `yaml:"escalation,omitempty"`
	// ClaudeCode holds the process-level settings for Type "claude_code";
	// ignored for every other type. Model is still the ProviderConfig's own
	// Model ("sonnet", "opus", "haiku" or a full model id).
	ClaudeCode ClaudeCodeProcessConfig `yaml:"claude_code,omitempty"`
}

// ClaudeCodeProcessConfig configures how a headless Claude Code CLI process
// is launched — shared by a "claude_code" LLM provider (one process per
// pipeline call) and agent.claude_code (one process per medical.ask call).
type ClaudeCodeProcessConfig struct {
	// Binary is the CLI executable ("claude" on PATH when empty) — an
	// absolute path in production, since a systemd --user unit's PATH
	// usually lacks ~/.local/bin. It must be
	// logged in (`claude auth login`) as the OS user the service runs as.
	Binary string `yaml:"binary"`
	// Effort is passed as --effort (low|medium|high|xhigh|max); "" keeps
	// the CLI default.
	Effort string `yaml:"effort,omitempty"`
	// TimeoutSeconds is the hard ceiling for one call, process start
	// included; the process is killed when it passes. <= 0 uses the
	// built-in default (5 minutes).
	TimeoutSeconds int `yaml:"timeout_seconds,omitempty"`
	// AllowAPIKeyEnv keeps ANTHROPIC_API_KEY/ANTHROPIC_AUTH_TOKEN in the
	// process environment. Off by default: with either set the CLI silently
	// bills the API key instead of the subscription — and an "anthropic"
	// provider configured alongside guarantees ANTHROPIC_API_KEY is set.
	AllowAPIKeyEnv bool `yaml:"allow_api_key_env,omitempty"`
	// ExtraArgs are appended verbatim to the CLI command line.
	ExtraArgs []string `yaml:"extra_args,omitempty"`
}

// ClaudeCodeConfig maps a "claude_code" provider onto miranda-llm/claudecode's
// own Config — the one mapping both cmd/miranda-medical-card and
// cmd/medical-dev use, so the diagnostic CLI can never run with different
// settings than the service.
func (c ProviderConfig) ClaudeCodeConfig() claudecode.Config {
	return claudecode.Config{
		Binary:         c.ClaudeCode.Binary,
		Model:          c.Model,
		Effort:         c.ClaudeCode.Effort,
		Timeout:        time.Duration(c.ClaudeCode.TimeoutSeconds) * time.Second,
		AllowAPIKeyEnv: c.ClaudeCode.AllowAPIKeyEnv,
		ExtraArgs:      c.ClaudeCode.ExtraArgs,
	}
}

// AgentEngineMiranda and AgentEngineClaudeCode are AgentConfig.Engine's two
// values.
const (
	AgentEngineMiranda    = "miranda"
	AgentEngineClaudeCode = "claude_code"
)

// AgentConfig selects which engine runs medical.ask's agent loop (see
// internal/ask's engine interface and docs/adr/010-claude-code-engine.md).
type AgentConfig struct {
	// Engine is "miranda" (default — this service's own loop over
	// llm.agent_provider's router.Router) or "claude_code" (a fresh headless
	// Claude Code process per question, calling the Knowledge Providers back
	// over a loopback MCP endpoint).
	Engine string `yaml:"engine"`
	// ClaudeCode configures the claude_code engine; ignored otherwise.
	ClaudeCode AgentClaudeCodeConfig `yaml:"claude_code"`
}

// AgentClaudeCodeConfig configures agent.engine: claude_code.
type AgentClaudeCodeConfig struct {
	ClaudeCodeProcessConfig `yaml:",inline"`
	// Model is passed as --model ("sonnet", "opus", a full model id).
	Model string `yaml:"model"`
	// MaxTurns bounds one question's model calls inside the CLI
	// (--max-turns) — the counterpart of the miranda engine's tool-call
	// iteration cap.
	MaxTurns int `yaml:"max_turns"`
}

// RotationConfig tunes miranda-llm's per-package RotationConfig (gemini,
// anthropic, and openaicompat each define their own identically-shaped
// type) — mirrors miranda's own GeminiRotationConfig field-for-field.
type RotationConfig struct {
	CooldownSeconds int `yaml:"cooldown_seconds"`
	MaxRetryCycles  int `yaml:"max_retry_cycles"`
	// OverloadTimeoutSeconds is how long a call may take end-to-end (and how
	// long to wait for the first streamed event) before the key is treated as
	// overloaded and banned for future calls — even if that call succeeded.
	// <= 0 uses miranda-llm's built-in default (10s). Raise it for providers
	// that run heavy OCR/extraction: a slow-but-successful 28s Claude OCR call
	// banned the only Claude key for 30 minutes and failed the whole upload
	// (found in production 2026-10-13).
	OverloadTimeoutSeconds int `yaml:"overload_timeout_seconds,omitempty"`
	// MaxCallSeconds is the hard per-attempt ceiling after which an in-flight
	// call is cancelled and the next key tried. <= 0 uses miranda-llm's
	// built-in default (30s), which is too short for large scanned documents.
	MaxCallSeconds int `yaml:"max_call_seconds,omitempty"`
}

// EscalationConfig mirrors miranda's own EscalationConfig field-for-field
// (see ProviderConfig.Escalation for what's actually consulted here, and by
// which mechanism, depending on the owning provider's role).
type EscalationConfig struct {
	Enabled        bool   `yaml:"enabled"`
	ToolName       string `yaml:"tool_name,omitempty"`
	Description    string `yaml:"description,omitempty"`
	TargetProvider string `yaml:"target_provider"`
}

// LLMConfig lists every configured LLM backend and names which one each
// stage uses, by Provider name — mirrors miranda's own
// providers/default_provider shape (see ProviderConfig's doc comment) at
// the schema level, adapted to Medical Service having two fixed,
// always-active stages (document/agent) instead of one ordered fallback
// chain.
type LLMConfig struct {
	Providers []ProviderConfig `yaml:"providers"`
	// OCRProvider runs only Stage 1 (OCR/Vision) of the Document Pipeline —
	// see internal/extraction.Extract's ocrProvider parameter. Independent
	// of ExtractionProvider (may name the same or a different configured
	// provider) so a Structured Extraction schema/prompt change, or a
	// per-model daily quota running out on one of the two stages, doesn't
	// force the other stage to move too — see internal/pipeline.Pipeline.New's
	// own doc comment for the full reasoning.
	OCRProvider string `yaml:"ocr_provider"`
	// ExtractionProvider runs every Structured-shaped call the Document
	// Pipeline makes: Structured Extraction (Stage 2a/2b, see
	// internal/extraction.Extract's structuredProvider parameter),
	// Self-Reported Event extraction (internal/events), decline matching
	// (internal/decline), and title backfill (BackfillStudyTitle).
	ExtractionProvider string `yaml:"extraction_provider"`
	// AgentProvider is the default/primary provider for the medical.ask
	// agent loop (see internal/ask), wired into a router.Router alongside
	// every other configured provider so any provider's own
	// escalation.target_provider can resolve regardless of role — replaces
	// the old, separate PlannerProvider/AnswerProvider fields (removed: the
	// agent loop is one model doing both jobs across an open conversation,
	// not two isolated one-shot calls).
	AgentProvider string `yaml:"agent_provider"`
}

// EmbeddingConfig configures the Gemini embedding model used for semantic
// search (see docs/architecture/04-search.md §14).
type EmbeddingConfig struct {
	APIKeyEnv string `yaml:"api_key_env"`
	Model     string `yaml:"model"`
}

// SearchConfig controls Knowledge Provider search limits.
type SearchConfig struct {
	DefaultLimit int `yaml:"default_limit"`
	MaxLimit     int `yaml:"max_limit"`
}

// LoggingConfig controls slog output level and, for the debug-only
// logs/miranda-medical-card.log and logs/llm.log files (see
// cmd/miranda-medical-card's buildLogger/buildLLMTraceWriter), size/age-based
// rotation — mirrors miranda's own LoggingConfig/rotatingLogFile so both
// services manage their log directories the same way.
type LoggingConfig struct {
	Level string `yaml:"level"`
	// MaxSizeMB is the size in megabytes a log file reaches before it's
	// rotated (gzip-compressed) and a fresh one started.
	MaxSizeMB int `yaml:"max_size_mb"`
	// MaxBackups is how many rotated backups to keep before the oldest is
	// deleted. 0 means keep all of them (bounded only by MaxAgeDays, if set).
	MaxBackups int `yaml:"max_backups"`
	// MaxAgeDays is how long to keep a rotated backup regardless of
	// MaxBackups. 0 means no age-based cleanup.
	MaxAgeDays int `yaml:"max_age_days"`
}

// BackupConfig controls periodic snapshotting of Database.Path —
// everything under data/ that actually holds irreplaceable state and needs
// VACUUM INTO's transactional-copy treatment (docs on-disk
// TLS.CertFile/KeyFile are excluded: EnsureSelfSigned regenerates them from
// scratch on any startup that finds them missing, see
// cmd/miranda-medical-card/main.go's run()) — plus config.yaml's *.yaml
// files and the .env holding API keys. Everything is staged on local disk,
// verified, and packed into a single timestamped tar.gz archive that's
// copied into Dir atomically (internal/backup), with the oldest archives
// pruned once more than RetentionCount accumulate. Mirrors miranda's own
// config.BackupConfig field-for-field.
//
// Opt-in (Enabled defaults false), same posture as miranda's: Dir is
// deployment-specific (often an absolute path onto a separately mounted
// disk, so backups actually survive losing the machine this service runs
// on), so there's no safe default to silently start writing to.
//
// Dir is routinely a network mount (CIFS/SMB to a NAS, as in production).
// SQLite's VACUUM INTO cannot take the lock it needs on a destination file
// that lives on such a filesystem — see internal/backup's package doc for
// the "database is locked (5) (SQLITE_BUSY)" failure this staging design
// exists to avoid. Nothing SQLite-shaped is ever written directly into
// Dir; only a finished, already-verified archive file ever lands there.
type BackupConfig struct {
	Enabled bool `yaml:"enabled"`
	// Dir is where finished backup archives are written. May be a relative
	// path (under the working directory) or an absolute path onto a
	// separately mounted disk, including a network mount. Created
	// automatically if missing.
	Dir string `yaml:"dir"`
	// TempDir is where each run's staging work happens — VACUUM INTO,
	// PRAGMA integrity_check, and building the tar.gz archive all happen
	// here, on local disk, before the single finished archive is ever
	// copied toward Dir. Empty (the default) means os.TempDir(). This must
	// resolve to ordinary local disk, not a network mount — see
	// BackupConfig's own doc comment for why.
	TempDir string `yaml:"temp_dir"`
	// IncludeFiles controls whether Files.Dir (the filestore's uploaded
	// document binaries, internal/filestore) is packed into the archive
	// too. Defaults to false: in production Files.Dir is itself a CIFS
	// mount back onto the same NAS that Dir lives on, so copying it into
	// every backup would mean copying it NAS → NAS over the network for no
	// benefit — the files already live there independently of any backup.
	// Turn this on for a deployment where Files.Dir is genuinely local and
	// would otherwise not be backed up at all.
	IncludeFiles bool `yaml:"include_files"`
	// IntervalMinutes is how often a full backup runs — the actual backup
	// cadence itself, every tick performs a real backup.
	IntervalMinutes int `yaml:"interval_minutes"`
	// RetentionCount is how many of the most recent backup archives to
	// keep; older ones are deleted after each successful run. 0 means keep
	// all of them (same convention as LoggingConfig.MaxBackups).
	RetentionCount int `yaml:"retention_count"`
}

// Default returns the built-in configuration. Every field has a safe,
// runnable value so a missing or empty config.yaml still produces a working
// service — except Users, which has no default (see validate()).
func Default() Config {
	return Config{
		HTTPAddr:      ":8791",
		AuthTokenEnv:  "MEDICAL_CARD_MCP_TOKEN",
		PublicBaseURL: "https://127.0.0.1:8791",
		TLS: TLSConfig{
			Enabled:  true,
			CertFile: "data/tls/cert.pem",
			KeyFile:  "data/tls/key.pem",
			Hosts:    []string{"127.0.0.1", "localhost"},
		},
		Database: DatabaseConfig{
			Path: "data/medical-card.db",
		},
		Files: FilesConfig{
			Dir:          "data/files",
			MaxSizeBytes: 50 * 1024 * 1024,
		},
		LLM: LLMConfig{
			Providers: []ProviderConfig{
				{
					Name: "gemini-document", Type: "gemini", Model: "gemini-3.6-flash",
					APIKeyEnvs: []string{"GEMINI_API_KEY_1"},
					Rotation:   RotationConfig{CooldownSeconds: 30, MaxRetryCycles: 1},
				},
				{
					Name: "gemini-agent", Type: "gemini", Model: "gemini-3.6-flash",
					APIKeyEnvs: []string{"GEMINI_API_KEY_1"},
					Rotation:   RotationConfig{CooldownSeconds: 30, MaxRetryCycles: 1},
				},
			},
			OCRProvider:        "gemini-document",
			ExtractionProvider: "gemini-document",
			AgentProvider:      "gemini-agent",
		},
		Agent: AgentConfig{
			Engine: AgentEngineMiranda,
			ClaudeCode: AgentClaudeCodeConfig{
				ClaudeCodeProcessConfig: ClaudeCodeProcessConfig{Binary: "claude", TimeoutSeconds: 300},
				Model:                   "sonnet",
				// Matches the miranda engine's askMaxToolIterations
				// (cmd/miranda-medical-card/main.go).
				MaxTurns: 16,
			},
		},
		Embedding: EmbeddingConfig{
			APIKeyEnv: "GEMINI_API_KEY_1",
			Model:     "gemini-embedding-2",
		},
		Search: SearchConfig{
			DefaultLimit: 10,
			MaxLimit:     50,
		},
		Users: nil,
		Logging: LoggingConfig{
			Level:      "info",
			MaxSizeMB:  10,
			MaxBackups: 5,
			MaxAgeDays: 30,
		},
		// Disabled by default — see BackupConfig's doc comment for why Dir
		// has no safe auto-detected default. Interval/RetentionCount are
		// still filled in with sane values so enabling it only requires
		// flipping Enabled, unless a deployment wants an external-disk Dir
		// instead.
		Backup: BackupConfig{
			Enabled:         false,
			Dir:             "./data/backups",
			TempDir:         "",
			IncludeFiles:    false,
			IntervalMinutes: 24 * 60,
			RetentionCount:  7,
		},
	}
}

// Load reads each YAML file in paths, in order, and merges it over
// Default(). A missing file is not an error. See miranda-diary's
// internal/config.Load for the full merge-semantics explanation this
// mirrors exactly.
func Load(paths ...string) (Config, error) {
	cfg := Default()

	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return cfg, fmt.Errorf("config: read %s: %w", path, err)
		}

		if err := yaml.Unmarshal(data, &cfg); err != nil {
			return cfg, fmt.Errorf("config: parse %s: %w", path, err)
		}
	}

	for i := range cfg.Users {
		cfg.Users[i].ID = strings.TrimSpace(cfg.Users[i].ID)
	}
	cfg.AuthTokenEnv = strings.TrimSpace(cfg.AuthTokenEnv)
	for i := range cfg.Auth.Tokens {
		t := &cfg.Auth.Tokens[i]
		t.Name, t.TokenEnv = strings.TrimSpace(t.Name), strings.TrimSpace(t.TokenEnv)
		for j := range t.AllowedTools {
			t.AllowedTools[j] = strings.TrimSpace(t.AllowedTools[j])
		}
	}

	if err := cfg.validate(); err != nil {
		return cfg, err
	}

	return cfg, nil
}

func (c Config) validate() error {
	if c.HTTPAddr == "" {
		return fmt.Errorf("config: http_addr must not be empty")
	}
	if err := c.validateAuthTokens(); err != nil {
		return err
	}
	if !strings.HasPrefix(c.PublicBaseURL, "http://") && !strings.HasPrefix(c.PublicBaseURL, "https://") {
		return fmt.Errorf("config: public_base_url must be a non-empty http(s) URL, got %q", c.PublicBaseURL)
	}
	if c.TLS.Enabled {
		if c.TLS.CertFile == "" {
			return fmt.Errorf("config: tls.cert_file must not be empty when tls.enabled is true")
		}
		if c.TLS.KeyFile == "" {
			return fmt.Errorf("config: tls.key_file must not be empty when tls.enabled is true")
		}
		if len(c.TLS.Hosts) == 0 {
			return fmt.Errorf("config: tls.hosts must not be empty when tls.enabled is true")
		}
	}
	if c.Database.Path == "" {
		return fmt.Errorf("config: database.path must not be empty")
	}
	if c.Files.Dir == "" {
		return fmt.Errorf("config: files.dir must not be empty")
	}
	if c.Files.MaxSizeBytes < 1 {
		return fmt.Errorf("config: files.max_size_bytes must be at least 1")
	}
	if len(c.LLM.Providers) == 0 {
		return fmt.Errorf("config: llm.providers must not be empty")
	}
	providerNames := make(map[string]bool, len(c.LLM.Providers))
	providerTypes := make(map[string]string, len(c.LLM.Providers))
	for i, p := range c.LLM.Providers {
		if p.Name == "" {
			return fmt.Errorf("config: llm.providers[%d].name must not be empty", i)
		}
		if providerNames[p.Name] {
			return fmt.Errorf("config: llm.providers[%d].name %q is a duplicate", i, p.Name)
		}
		providerNames[p.Name] = true
		providerTypes[p.Name] = p.Type
		switch p.Type {
		case "gemini", "anthropic", "openai_compat", "claude_code":
		default:
			return fmt.Errorf("config: llm.providers[%d] (%s): type must be \"gemini\", \"anthropic\", \"openai_compat\", or \"claude_code\", got %q", i, p.Name, p.Type)
		}
		if p.Model == "" {
			return fmt.Errorf("config: llm.providers[%d] (%s): model must not be empty", i, p.Name)
		}
		if p.Type == "claude_code" {
			continue // authenticates with the CLI's own login, no api_key_envs
		}
		if len(p.APIKeyEnvs) == 0 {
			return fmt.Errorf("config: llm.providers[%d] (%s): api_key_envs must not be empty", i, p.Name)
		}
	}
	for i, p := range c.LLM.Providers {
		if !p.Escalation.Enabled {
			continue
		}
		if p.Escalation.TargetProvider == "" {
			return fmt.Errorf("config: llm.providers[%d] (%s): escalation.target_provider must be set when escalation.enabled is true", i, p.Name)
		}
		if !providerNames[p.Escalation.TargetProvider] {
			return fmt.Errorf("config: llm.providers[%d] (%s): escalation.target_provider %q references an unknown provider", i, p.Name, p.Escalation.TargetProvider)
		}
		// Tool-based escalation (tool_name set) hands an open agent-loop
		// conversation, tools and all, to the target inside router.Router —
		// a claude_code provider can't call tools and isn't in that router,
		// so the first escalation would fail the whole medical.ask call.
		// Content-based escalation (no tool_name) to claude_code is fine.
		if p.Escalation.ToolName != "" && providerTypes[p.Escalation.TargetProvider] == "claude_code" {
			return fmt.Errorf("config: llm.providers[%d] (%s): escalation.tool_name is set but target_provider %q is a claude_code provider, which can't take over a tool-calling conversation", i, p.Name, p.Escalation.TargetProvider)
		}
	}
	if c.LLM.OCRProvider == "" || c.LLM.ExtractionProvider == "" || c.LLM.AgentProvider == "" {
		return fmt.Errorf("config: llm.ocr_provider, extraction_provider, and agent_provider must all be set")
	}
	if !providerNames[c.LLM.OCRProvider] {
		return fmt.Errorf("config: llm.ocr_provider %q references an unknown provider", c.LLM.OCRProvider)
	}
	if !providerNames[c.LLM.ExtractionProvider] {
		return fmt.Errorf("config: llm.extraction_provider %q references an unknown provider", c.LLM.ExtractionProvider)
	}
	if !providerNames[c.LLM.AgentProvider] {
		return fmt.Errorf("config: llm.agent_provider %q references an unknown provider", c.LLM.AgentProvider)
	}
	// The miranda engine's loop needs tool calling, which a one-shot
	// claude_code process can't provide (miranda-llm/claudecode's
	// ErrToolsUnsupported) — refused even when agent.engine is claude_code,
	// so switching the engine back can never start a broken agent loop.
	if providerTypes[c.LLM.AgentProvider] == "claude_code" {
		return fmt.Errorf("config: llm.agent_provider %q is a claude_code provider, which can't call tools — set agent.engine: claude_code instead and point agent_provider at a gemini/anthropic/openai_compat provider", c.LLM.AgentProvider)
	}
	switch c.Agent.Engine {
	case AgentEngineMiranda:
	case AgentEngineClaudeCode:
		if c.Agent.ClaudeCode.Binary == "" {
			return fmt.Errorf("config: agent.claude_code.binary must be set when agent.engine is claude_code")
		}
		if c.Agent.ClaudeCode.MaxTurns < 1 {
			return fmt.Errorf("config: agent.claude_code.max_turns must be at least 1")
		}
	default:
		return fmt.Errorf("config: agent.engine must be %q or %q, got %q", AgentEngineMiranda, AgentEngineClaudeCode, c.Agent.Engine)
	}
	if c.Embedding.APIKeyEnv == "" {
		return fmt.Errorf("config: embedding.api_key_env must not be empty")
	}
	if c.Embedding.Model == "" {
		return fmt.Errorf("config: embedding.model must not be empty")
	}
	if c.Search.DefaultLimit < 1 {
		return fmt.Errorf("config: search.default_limit must be at least 1")
	}
	if c.Search.MaxLimit < c.Search.DefaultLimit {
		return fmt.Errorf("config: search.max_limit must be >= default_limit")
	}
	switch c.Logging.Level {
	case "debug", "info", "warn", "error":
	default:
		return fmt.Errorf("config: logging.level must be one of debug|info|warn|error, got %q", c.Logging.Level)
	}
	if len(c.Users) == 0 {
		return fmt.Errorf("config: users must not be empty — list every household member explicitly in config.yaml")
	}
	seen := make(map[string]bool, len(c.Users))
	for i, u := range c.Users {
		if u.ID == "" {
			return fmt.Errorf("config: users[%d].id must not be empty", i)
		}
		if seen[u.ID] {
			return fmt.Errorf("config: users[%d].id %q is a duplicate — entries must be unique", i, u.ID)
		}
		seen[u.ID] = true
		if u.BirthDate != "" {
			if _, err := time.Parse("2006-01-02", u.BirthDate); err != nil {
				return fmt.Errorf("config: users[%d].birth_date %q must be YYYY-MM-DD", i, u.BirthDate)
			}
		}
		if u.Sex != "" && u.Sex != "male" && u.Sex != "female" {
			return fmt.Errorf("config: users[%d].sex must be \"male\" or \"female\" if set, got %q", i, u.Sex)
		}
		if u.Timezone != "" {
			if _, err := time.LoadLocation(u.Timezone); err != nil {
				return fmt.Errorf("config: users[%d].timezone %q is not a valid IANA timezone name", i, u.Timezone)
			}
		}
		// encryption and shared_with are mutually exclusive — a shared user
		// can't hold a key another reader would also need, see
		// docs/domain/02-user.md §5 and docs/architecture/06-storage.md §14.
		if u.Encryption && len(u.SharedWith) > 0 {
			return fmt.Errorf("config: users[%d] (%s): encryption and shared_with are mutually exclusive", i, u.ID)
		}
	}
	// shared_with entries must reference real, configured users — an unknown
	// id there is silently useless (never grants access to anyone) and
	// almost certainly a typo worth failing loudly on at startup rather than
	// discovering later as "why can't alex read anna's data."
	for i, u := range c.Users {
		for _, sharedID := range u.SharedWith {
			if !seen[sharedID] {
				return fmt.Errorf("config: users[%d] (%s): shared_with references unknown user %q", i, u.ID, sharedID)
			}
		}
	}
	// writable_with must be a subset of the same user's shared_with — see
	// UserConfig.WritableWith. That also makes it unknown-id-safe (checked
	// just above) and encryption-safe (shared_with already excludes
	// encryption) without repeating either check here.
	for i, u := range c.Users {
		for _, writerID := range u.WritableWith {
			if !contains(u.SharedWith, writerID) {
				return fmt.Errorf("config: users[%d] (%s): writable_with lists %q, which must also be in shared_with — write access never implies read access", i, u.ID, writerID)
			}
		}
	}
	if c.Backup.Enabled {
		if c.Backup.Dir == "" {
			return fmt.Errorf("config: backup.dir must not be empty when backup.enabled is true")
		}
		if c.Backup.IntervalMinutes < 1 {
			return fmt.Errorf("config: backup.interval_minutes must be at least 1 when backup.enabled is true")
		}
		if c.Backup.RetentionCount < 0 {
			return fmt.Errorf("config: backup.retention_count must not be negative")
		}
	}
	return nil
}

// validateAuthTokens checks auth_token_env and auth.tokens together: at
// least one token, unique names (auth_token_env's is LegacyAuthTokenName)
// and unique token_env values — two callers sharing a token couldn't be
// told apart, so their allowlists couldn't be either.
func (c Config) validateAuthTokens() error {
	if len(c.AuthTokens()) == 0 {
		return fmt.Errorf("config: no bearer token configured — set auth_token_env or auth.tokens")
	}
	names := map[string]bool{}
	envs := map[string]bool{}
	if c.AuthTokenEnv != "" {
		names[LegacyAuthTokenName], envs[c.AuthTokenEnv] = true, true
	}
	for i, t := range c.Auth.Tokens {
		switch {
		case t.Name == "":
			return fmt.Errorf("config: auth.tokens[%d].name must not be empty", i)
		case names[t.Name]:
			return fmt.Errorf("config: auth.tokens[%d].name %q is a duplicate (%q is auth_token_env's while that is set)", i, t.Name, LegacyAuthTokenName)
		case t.TokenEnv == "":
			return fmt.Errorf("config: auth.tokens[%d].token_env must not be empty", i)
		case envs[t.TokenEnv]:
			return fmt.Errorf("config: auth.tokens[%d].token_env %q is already used by another token", i, t.TokenEnv)
		}
		names[t.Name], envs[t.TokenEnv] = true, true
		tools := map[string]bool{}
		for j, tool := range t.AllowedTools {
			if tool == "" {
				return fmt.Errorf("config: auth.tokens[%d].allowed_tools[%d] must not be empty", i, j)
			}
			if tools[tool] {
				return fmt.Errorf("config: auth.tokens[%d].allowed_tools[%d] %q is a duplicate", i, j, tool)
			}
			tools[tool] = true
		}
	}
	return nil
}

// UserLocations builds a map of user ID → *time.Location from the configured
// timezone strings. Users with no Timezone (or an unrecognised one, which
// validate() would have already rejected) are absent from the map; callers
// fall back to time.UTC for absent entries.
func UserLocations(users []UserConfig) map[string]*time.Location {
	locs := make(map[string]*time.Location, len(users))
	for _, u := range users {
		if u.Timezone == "" {
			continue
		}
		loc, err := time.LoadLocation(u.Timezone)
		if err != nil {
			continue // validate() already rejects bad names at startup; skip defensively here
		}
		locs[u.ID] = loc
	}
	return locs
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

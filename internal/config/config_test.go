package config_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/archer-developer/miranda-medical-card/internal/config"
)

func writeYAML(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
	return path
}

func TestLoad_NoFilesFailsBecauseUsersHasNoDefault(t *testing.T) {
	_, err := config.Load()
	require.Error(t, err)
	require.Contains(t, err.Error(), "users")
}

func TestLoad_MinimalValidConfig(t *testing.T) {
	path := writeYAML(t, `
users:
  - id: alex
`)
	cfg, err := config.Load(path)
	require.NoError(t, err)
	require.Equal(t, "alex", cfg.Users[0].ID)
	require.Equal(t, ":8791", cfg.HTTPAddr, "unset fields keep Default()'s value")
}

func TestLoad_DuplicateUserIDRejected(t *testing.T) {
	path := writeYAML(t, `
users:
  - id: alex
  - id: alex
`)
	_, err := config.Load(path)
	require.Error(t, err)
	require.Contains(t, err.Error(), "duplicate")
}

func TestLoad_EncryptionAndSharedWithMutuallyExclusive(t *testing.T) {
	path := writeYAML(t, `
users:
  - id: alex
  - id: kid
    shared_with: [alex]
    encryption: true
`)
	_, err := config.Load(path)
	require.Error(t, err)
	require.Contains(t, err.Error(), "mutually exclusive")
}

func TestLoad_SharedWithUnknownUserRejected(t *testing.T) {
	path := writeYAML(t, `
users:
  - id: alex
    shared_with: [nobody]
`)
	_, err := config.Load(path)
	require.Error(t, err)
	require.Contains(t, err.Error(), "unknown user")
}

func TestLoad_SharedWithValidUserAccepted(t *testing.T) {
	path := writeYAML(t, `
users:
  - id: alex
  - id: kid
    shared_with: [alex]
`)
	cfg, err := config.Load(path)
	require.NoError(t, err)
	require.Equal(t, []string{"alex"}, cfg.Users[1].SharedWith)
}

func TestLoad_InvalidBirthDateRejected(t *testing.T) {
	path := writeYAML(t, `
users:
  - id: alex
    birth_date: "not-a-date"
`)
	_, err := config.Load(path)
	require.Error(t, err)
	require.Contains(t, err.Error(), "birth_date")
}

func TestLoad_InvalidSexRejected(t *testing.T) {
	path := writeYAML(t, `
users:
  - id: alex
    sex: robot
`)
	_, err := config.Load(path)
	require.Error(t, err)
	require.Contains(t, err.Error(), "sex")
}

func TestLoad_TrimsWhitespaceFromUserID(t *testing.T) {
	path := writeYAML(t, `
users:
  - id: "  alex  "
`)
	cfg, err := config.Load(path)
	require.NoError(t, err)
	require.Equal(t, "alex", cfg.Users[0].ID)
}

func TestLoad_LaterFileOverridesEarlierFieldByField(t *testing.T) {
	first := writeYAML(t, `
http_addr: ":9999"
users:
  - id: alex
`)
	second := writeYAML(t, `
logging:
  level: debug
`)
	cfg, err := config.Load(first, second)
	require.NoError(t, err)
	require.Equal(t, ":9999", cfg.HTTPAddr, "second file doesn't mention http_addr, so first file's value should survive")
	require.Equal(t, "debug", cfg.Logging.Level)
}

func TestLoad_MissingFileIsNotAnError(t *testing.T) {
	_, err := config.Load(filepath.Join(t.TempDir(), "does-not-exist.yaml"))
	require.Error(t, err, "still fails, but because users is empty, not because the file is missing")
	require.Contains(t, err.Error(), "users")
}

func TestLoad_UnknownProviderTypeRejected(t *testing.T) {
	path := writeYAML(t, `
users:
  - id: alex
llm:
  providers:
    - name: bad
      type: not_a_real_type
      model: x
      api_key_envs: ["X"]
  ocr_provider: bad
  extraction_provider: bad
  agent_provider: bad
`)
	_, err := config.Load(path)
	require.Error(t, err)
	require.Contains(t, err.Error(), "type must be")
}

func TestLoad_StageReferencingUnknownProviderRejected(t *testing.T) {
	path := writeYAML(t, `
users:
  - id: alex
llm:
  providers:
    - name: gemini-document
      type: gemini
      model: x
      api_key_envs: ["X"]
  ocr_provider: gemini-document
  extraction_provider: gemini-document
  agent_provider: does-not-exist
`)
	_, err := config.Load(path)
	require.Error(t, err)
	require.Contains(t, err.Error(), "agent_provider")
}

func TestLoad_EscalationTargetProviderMustExist(t *testing.T) {
	path := writeYAML(t, `
users:
  - id: alex
llm:
  providers:
    - name: gemini-document
      type: gemini
      model: x
      api_key_envs: ["X"]
      escalation:
        enabled: true
        target_provider: does-not-exist
  ocr_provider: gemini-document
  extraction_provider: gemini-document
  agent_provider: gemini-document
`)
	_, err := config.Load(path)
	require.Error(t, err)
	require.Contains(t, err.Error(), "escalation.target_provider")
}

func TestLoad_DuplicateProviderNameRejected(t *testing.T) {
	path := writeYAML(t, `
users:
  - id: alex
llm:
  providers:
    - name: dup
      type: gemini
      model: x
      api_key_envs: ["X"]
    - name: dup
      type: gemini
      model: y
      api_key_envs: ["Y"]
  ocr_provider: dup
  extraction_provider: dup
  agent_provider: dup
`)
	_, err := config.Load(path)
	require.Error(t, err)
	require.Contains(t, err.Error(), "duplicate")
}

func TestLoad_ValidEscalationConfigAccepted(t *testing.T) {
	path := writeYAML(t, `
users:
  - id: alex
llm:
  providers:
    - name: gemini-document
      type: gemini
      model: x
      api_key_envs: ["X"]
      escalation:
        enabled: true
        target_provider: claude
    - name: claude
      type: anthropic
      model: claude-sonnet-5
      api_key_envs: ["ANTHROPIC_API_KEY"]
  ocr_provider: gemini-document
  extraction_provider: gemini-document
  agent_provider: gemini-document
`)
	cfg, err := config.Load(path)
	require.NoError(t, err)
	require.True(t, cfg.LLM.Providers[0].Escalation.Enabled)
	require.Equal(t, "claude", cfg.LLM.Providers[0].Escalation.TargetProvider)
}

// TestLoad_EscalationToolNameAndDescriptionRoundTrip guards against a
// regression now that these two fields are functionally read (by
// buildAskRouter's router.EscalationConfig, for agent_provider) rather than
// accepted only for schema fidelity with miranda's format (as they still
// are for ocr_provider/extraction_provider) — see ProviderConfig.Escalation's
// doc comment.
func TestLoad_EscalationToolNameAndDescriptionRoundTrip(t *testing.T) {
	path := writeYAML(t, `
users:
  - id: alex
llm:
  providers:
    - name: gemini-agent
      type: gemini
      model: x
      api_key_envs: ["X"]
      escalation:
        enabled: true
        tool_name: escalate_to_claude
        description: "Hand off hard questions."
        target_provider: claude
    - name: claude
      type: anthropic
      model: claude-sonnet-5
      api_key_envs: ["ANTHROPIC_API_KEY"]
  ocr_provider: gemini-agent
  extraction_provider: gemini-agent
  agent_provider: gemini-agent
`)
	cfg, err := config.Load(path)
	require.NoError(t, err)
	require.Equal(t, "escalate_to_claude", cfg.LLM.Providers[0].Escalation.ToolName)
	require.Equal(t, "Hand off hard questions.", cfg.LLM.Providers[0].Escalation.Description)
}

func TestLoad_BackupDisabledByDefault(t *testing.T) {
	path := writeYAML(t, `
users:
  - id: alex
`)
	cfg, err := config.Load(path)
	require.NoError(t, err)
	require.False(t, cfg.Backup.Enabled)
	require.Equal(t, 7, cfg.Backup.RetentionCount, "sane defaults are pre-filled even though disabled")
}

func TestLoad_BackupEnabledWithoutDirRejected(t *testing.T) {
	path := writeYAML(t, `
users:
  - id: alex
backup:
  enabled: true
  dir: ""
`)
	_, err := config.Load(path)
	require.Error(t, err)
	require.Contains(t, err.Error(), "backup.dir")
}

func TestLoad_BackupEnabledWithValidDirAccepted(t *testing.T) {
	path := writeYAML(t, `
users:
  - id: alex
backup:
  enabled: true
  dir: /mnt/backup/medical-card
  interval_minutes: 60
  retention_count: 3
`)
	cfg, err := config.Load(path)
	require.NoError(t, err)
	require.Equal(t, "/mnt/backup/medical-card", cfg.Backup.Dir)
	require.Equal(t, 60, cfg.Backup.IntervalMinutes)
	require.Equal(t, 3, cfg.Backup.RetentionCount)
}

func TestLoad_RotationTimeouts(t *testing.T) {
	path := writeYAML(t, `
users:
  - id: alex
llm:
  providers:
    - name: gemini-strong
      type: gemini
      model: m
      api_key_envs: ["K"]
      gemini_rotation:
        cooldown_seconds: 30
        max_retry_cycles: 1
        overload_timeout_seconds: 90
        max_call_seconds: 90
  ocr_provider: gemini-strong
  extraction_provider: gemini-strong
  agent_provider: gemini-strong
`)
	cfg, err := config.Load(path)
	require.NoError(t, err)
	r := cfg.LLM.Providers[0].Rotation
	require.Equal(t, 90, r.OverloadTimeoutSeconds)
	require.Equal(t, 90, r.MaxCallSeconds)
}

func TestLoad_ClaudeCodeProviderNeedsNoAPIKeys(t *testing.T) {
	path := writeYAML(t, `
users:
  - id: alex
llm:
  providers:
    - name: gemini-agent
      type: gemini
      model: gemini-3.6-flash
      api_key_envs: [GEMINI_API_KEY_1]
    - name: claude-code
      type: claude_code
      model: sonnet
      claude_code:
        binary: /home/x/.local/bin/claude
        timeout_seconds: 600
  ocr_provider: claude-code
  extraction_provider: claude-code
  agent_provider: gemini-agent
agent:
  engine: claude_code
  claude_code:
    binary: /home/x/.local/bin/claude
    model: opus
`)
	cfg, err := config.Load(path)
	require.NoError(t, err)
	require.Equal(t, "/home/x/.local/bin/claude", cfg.LLM.Providers[1].ClaudeCode.Binary)
	require.Equal(t, 600, cfg.LLM.Providers[1].ClaudeCode.TimeoutSeconds)
	require.Equal(t, config.AgentEngineClaudeCode, cfg.Agent.Engine)
	require.Equal(t, "opus", cfg.Agent.ClaudeCode.Model)
	require.Equal(t, "/home/x/.local/bin/claude", cfg.Agent.ClaudeCode.Binary, "inline process fields decode at agent.claude_code's top level")
	require.Equal(t, 16, cfg.Agent.ClaudeCode.MaxTurns, "unset fields keep Default()'s value")
}

func TestLoad_AgentEngineDefaultsToMiranda(t *testing.T) {
	cfg, err := config.Load(writeYAML(t, "users:\n  - id: alex\n"))
	require.NoError(t, err)
	require.Equal(t, config.AgentEngineMiranda, cfg.Agent.Engine)
}

func TestLoad_UnknownAgentEngineRejected(t *testing.T) {
	_, err := config.Load(writeYAML(t, "users:\n  - id: alex\nagent:\n  engine: gpt\n"))
	require.ErrorContains(t, err, "agent.engine")
}

func TestLoad_ClaudeCodeProviderCannotBeAgentProvider(t *testing.T) {
	path := writeYAML(t, `
users:
  - id: alex
llm:
  providers:
    - name: claude-code
      type: claude_code
      model: sonnet
  ocr_provider: claude-code
  extraction_provider: claude-code
  agent_provider: claude-code
`)
	_, err := config.Load(path)
	require.ErrorContains(t, err, "can't call tools")
}

func TestLoad_ToolEscalationToClaudeCodeRejected(t *testing.T) {
	path := writeYAML(t, `
users:
  - id: alex
llm:
  providers:
    - name: gemini-agent
      type: gemini
      model: gemini-3.6-flash
      api_key_envs: [GEMINI_API_KEY_1]
      escalation:
        enabled: true
        tool_name: escalate_to_claude
        target_provider: claude-code
    - name: claude-code
      type: claude_code
      model: sonnet
  ocr_provider: gemini-agent
  extraction_provider: gemini-agent
  agent_provider: gemini-agent
`)
	_, err := config.Load(path)
	require.ErrorContains(t, err, "can't take over a tool-calling conversation")
}

func TestLoad_ContentEscalationToClaudeCodeAccepted(t *testing.T) {
	path := writeYAML(t, `
users:
  - id: alex
llm:
  providers:
    - name: gemini-agent
      type: gemini
      model: gemini-3.6-flash
      api_key_envs: [GEMINI_API_KEY_1]
      escalation:
        enabled: true
        target_provider: claude-code
    - name: claude-code
      type: claude_code
      model: sonnet
  ocr_provider: gemini-agent
  extraction_provider: gemini-agent
  agent_provider: gemini-agent
`)
	_, err := config.Load(path)
	require.NoError(t, err)
}

func TestLoad_WritableWithParsedWhenAlsoShared(t *testing.T) {
	path := writeYAML(t, `
users:
  - id: alex
  - id: kid
    shared_with: [alex]
    writable_with: [alex]
`)
	cfg, err := config.Load(path)
	require.NoError(t, err)
	require.Equal(t, []string{"alex"}, cfg.Users[1].WritableWith)
}

// TestLoad_WritableWithRequiresSharedWith: write access must never grant
// read access implicitly — shared_with alone has to answer "who can see
// this card" (docs/adr/011-journals.md §3).
func TestLoad_WritableWithRequiresSharedWith(t *testing.T) {
	path := writeYAML(t, `
users:
  - id: alex
  - id: kid
    writable_with: [alex]
`)
	_, err := config.Load(path)
	require.Error(t, err)
	require.Contains(t, err.Error(), "writable_with")
	require.Contains(t, err.Error(), "shared_with")
}

// TestLoad_LegacyAuthTokenIsAnUnrestrictedDefaultCaller: a config written
// before auth.tokens existed keeps working unchanged — auth_token_env is
// the caller "default" with every tool (docs/mcp/01-overview.md §5).
func TestLoad_LegacyAuthTokenIsAnUnrestrictedDefaultCaller(t *testing.T) {
	cfg, err := config.Load(writeYAML(t, `
users:
  - id: alex
`))
	require.NoError(t, err)
	require.Equal(t, []config.AuthTokenConfig{{Name: "default", TokenEnv: "MEDICAL_CARD_MCP_TOKEN"}}, cfg.AuthTokens())
}

func TestLoad_AuthTokensFollowTheLegacyOne(t *testing.T) {
	cfg, err := config.Load(writeYAML(t, `
auth:
  tokens:
    - name: " baby-terminal "
      token_env: MEDICAL_CARD_MCP_TOKEN_BABY_TERMINAL
      allowed_tools: [medical.log_feeding, " medical.finish_feeding "]
    - name: tablet
      token_env: MEDICAL_CARD_MCP_TOKEN_TABLET
users:
  - id: alex
`))
	require.NoError(t, err)
	require.Equal(t, []config.AuthTokenConfig{
		{Name: "default", TokenEnv: "MEDICAL_CARD_MCP_TOKEN"},
		{Name: "baby-terminal", TokenEnv: "MEDICAL_CARD_MCP_TOKEN_BABY_TERMINAL", AllowedTools: []string{"medical.log_feeding", "medical.finish_feeding"}},
		{Name: "tablet", TokenEnv: "MEDICAL_CARD_MCP_TOKEN_TABLET"},
	}, cfg.AuthTokens(), "names and tools are trimmed; no allowed_tools means every tool")
}

func TestLoad_AuthTokensWithoutTheLegacyToken(t *testing.T) {
	cfg, err := config.Load(writeYAML(t, `
auth_token_env: ""
auth:
  tokens:
    - name: miranda
      token_env: MEDICAL_CARD_MCP_TOKEN
users:
  - id: alex
`))
	require.NoError(t, err)
	require.Equal(t, []config.AuthTokenConfig{{Name: "miranda", TokenEnv: "MEDICAL_CARD_MCP_TOKEN"}}, cfg.AuthTokens(),
		"an empty auth_token_env adds no default caller")
}

func TestLoad_AuthTokenRules(t *testing.T) {
	for name, tc := range map[string]struct {
		yaml string
		want string
	}{
		"no token at all": {`
auth_token_env: ""
`, "no bearer token configured"},
		"empty name": {`
auth:
  tokens: [{name: " ", token_env: T1}]
`, "auth.tokens[0].name must not be empty"},
		"duplicate name": {`
auth:
  tokens: [{name: a, token_env: T1}, {name: a, token_env: T2}]
`, `auth.tokens[1].name "a" is a duplicate`},
		"name taken by auth_token_env": {`
auth:
  tokens: [{name: default, token_env: T1}]
`, `auth.tokens[0].name "default" is a duplicate`},
		"empty token_env": {`
auth:
  tokens: [{name: a}]
`, "auth.tokens[0].token_env must not be empty"},
		"duplicate token_env": {`
auth:
  tokens: [{name: a, token_env: T1}, {name: b, token_env: T1}]
`, `auth.tokens[1].token_env "T1" is already used`},
		"token_env shared with auth_token_env": {`
auth:
  tokens: [{name: a, token_env: MEDICAL_CARD_MCP_TOKEN}]
`, `auth.tokens[0].token_env "MEDICAL_CARD_MCP_TOKEN" is already used`},
		"empty tool name": {`
auth:
  tokens: [{name: a, token_env: T1, allowed_tools: [medical.list_feedings, " "]}]
`, "auth.tokens[0].allowed_tools[1] must not be empty"},
		"duplicate tool name": {`
auth:
  tokens: [{name: a, token_env: T1, allowed_tools: [medical.list_feedings, medical.list_feedings]}]
`, `auth.tokens[0].allowed_tools[1] "medical.list_feedings" is a duplicate`},
	} {
		_, err := config.Load(writeYAML(t, tc.yaml+`
users:
  - id: alex
`))
		require.Error(t, err, name)
		require.Contains(t, err.Error(), tc.want, name)
	}
}

package main

import (
	"os"
	"path/filepath"
	"testing"
)

// The shared config.json carries a legacy top-level "poll_interval": 300 (in
// seconds). Decoded onto Config, it became 300 MINUTES and silently replaced
// the orchestrator's INVASION_POLL_INTERVAL_MINUTES=5: the bot checked every
// five hours. The interval must come from the orchestrator, and the invasion
// keys must still be read.
func TestSharedConfigDoesNotOverrideThePollInterval(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	shared := `{
  "poll_interval": 300,
  "general_invasion_role": "999",
  "invasion_roles": {"fieldron_role": "111", "catalyst_role": "222"},
  "invasion_webhooks": {"catalyst_role": "https://example.invalid/hook"},
  "fissures_config": {"poll_interval": 60}
}`
	if err := os.WriteFile(path, []byte(shared), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Setenv("WF_CONFIG_PATH", path)
	t.Setenv("INVASION_WEBHOOK_URL", "https://example.invalid/default")
	t.Setenv("INVASION_POLL_INTERVAL_MINUTES", "5")

	config, err := loadConfiguration()
	if err != nil {
		t.Fatal(err)
	}

	if config.PollInterval != 5 {
		t.Errorf("poll interval = %d min, want the orchestrator's 5 (config.json's poll_interval must not leak in)", config.PollInterval)
	}
	if len(config.InvasionRoles) != 2 || config.InvasionRoles["catalyst_role"] != "222" {
		t.Errorf("invasion_roles not loaded: %v", config.InvasionRoles)
	}
	if config.InvasionWebhooks["catalyst_role"] != "https://example.invalid/hook" {
		t.Errorf("invasion_webhooks not loaded: %v", config.InvasionWebhooks)
	}
	if config.GeneralRole != "999" {
		t.Errorf("general_invasion_role not loaded: %q", config.GeneralRole)
	}
	if config.WebhookURL != "https://example.invalid/default" {
		t.Errorf("default webhook = %q, want the environment's", config.WebhookURL)
	}
}

// Without the orchestrator, the documented default applies.
func TestPollIntervalDefault(t *testing.T) {
	t.Setenv("WF_CONFIG_PATH", filepath.Join(t.TempDir(), "absent.json"))
	t.Setenv("INVASION_WEBHOOK_URL", "https://example.invalid/default")
	t.Setenv("INVASION_POLL_INTERVAL_MINUTES", "")

	config, err := loadConfiguration()
	if err != nil {
		t.Fatal(err)
	}
	if config.PollInterval != 10 {
		t.Errorf("default poll interval = %d min, want 10", config.PollInterval)
	}
}

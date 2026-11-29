package main

import (
	"encoding/json"
	"os"
	"testing"
	"time"
)

// TestPreviewEmbed renders the real embed for a synthetic fissure so the layout
// can be reviewed without waiting for the API to expose a matching one.
// Run: go test -run TestPreviewEmbed -v
func TestPreviewEmbed(t *testing.T) {
	bot := &FissuresBot{}

	fissure := &Fissure{
		ID:          "preview",
		Node:        "Hydron (Sedna)",
		MissionType: "Defense",
		Tier:        "Lith",
		Expiry:      time.Now().Add(47 * time.Minute).UTC().Format(time.RFC3339),
		IsHard:      true,
	}

	webhook := DiscordWebhook{
		Username:  "Fissures Bot",
		AvatarURL: voidKeyIcon,
		Embeds:    []DiscordEmbed{bot.createFissureEmbed(fissure)},
	}

	payload, err := json.MarshalIndent(webhook, "", "  ")
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	if out := os.Getenv("PREVIEW_OUT"); out != "" {
		if err := os.WriteFile(out, payload, 0o600); err != nil {
			t.Fatalf("write: %v", err)
		}
	}
	t.Logf("\n%s", payload)
}

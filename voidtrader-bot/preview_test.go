package main

import (
	"encoding/json"
	"os"
	"testing"
	"time"
)

// TestPreviewArrival renders the real arrival embed with a representative
// stock, because the live API publishes an empty inventory until Baro lands.
// Run: PREVIEW_OUT=out.json go test -run TestPreviewArrival
func TestPreviewArrival(t *testing.T) {
	out := os.Getenv("PREVIEW_OUT")
	if out == "" {
		t.Skip("PREVIEW_OUT not set")
	}

	bot := newTestBot()
	trader := newTestTrader()
	trader.Inventory = []VoidTraderItem{
		{Item: "Primed Flow", Ducats: 400, Credits: 250000},
		{Item: "Primed Continuity", Ducats: 350, Credits: 200000},
		{Item: "Sands of Inaros (Blueprint)", Ducats: 100, Credits: 25000},
		{Item: "Prisma Grakata", Ducats: 550, Credits: 300000},
		{Item: "Ki'Teer Atmos Diadem", Ducats: 375, Credits: 200000},
	}

	n := bot.decideNotification(trader, time.Date(2026, 8, 22, 0, 0, 0, 0, time.UTC))
	if n == nil {
		t.Fatal("expected an arrival notification")
	}

	webhook := DiscordWebhook{
		Username:  "Void Trader Bot",
		AvatarURL: baroIcon,
		Embeds:    []DiscordEmbed{bot.createEmbed(n)},
	}

	payload, err := json.MarshalIndent(webhook, "", "  ")
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if err := os.WriteFile(out, payload, 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
}

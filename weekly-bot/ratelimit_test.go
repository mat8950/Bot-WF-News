package main

import (
	"testing"
	"time"
)

func TestParseRetryAfter(t *testing.T) {
	cases := []struct {
		header string
		want   time.Duration
	}{
		{"1", time.Second},
		{"0.5", 500 * time.Millisecond}, // Discord sends fractional seconds
		{" 2 ", 2 * time.Second},
		{"", webhookRetryFallback},        // header absent
		{"garbage", webhookRetryFallback}, // unparseable
		{"-5", webhookRetryFallback},      // negative
		{"0", webhookRetryFallback},       // zero would busy-loop
		{"99999", webhookRetryMax},        // clamped, must not stall the bot
	}
	for _, c := range cases {
		if got := parseRetryAfter(c.header); got != c.want {
			t.Errorf("parseRetryAfter(%q) = %s, want %s", c.header, got, c.want)
		}
	}
}

// Whatever the header says, the wait must stay bounded and positive.
func TestParseRetryAfterAlwaysUsable(t *testing.T) {
	for _, header := range []string{"", "x", "-1", "0", "0.001", "10", "1e9", "NaN", "Inf"} {
		delay := parseRetryAfter(header)
		if delay <= 0 || delay > webhookRetryMax {
			t.Errorf("parseRetryAfter(%q) = %s, outside (0, %s]", header, delay, webhookRetryMax)
		}
	}
}

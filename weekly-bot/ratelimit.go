package main

import (
	"math"
	"strconv"
	"strings"
	"time"
)

// Discord rate-limits webhooks per channel. A 429 must be waited out, not
// treated as a delivery failure, otherwise a burst is silently dropped.
const (
	webhookMaxAttempts   = 3
	webhookRetryFallback = 2 * time.Second
	webhookRetryMax      = 30 * time.Second
)

// parseRetryAfter reads Discord's Retry-After header, expressed in seconds and
// possibly fractional.
//
// The header is remote input, so every degenerate form has to be rejected
// rather than trusted: "NaN" and "Inf" parse successfully as floats but convert
// to a hugely negative Duration, which time.Sleep returns from instantly — the
// wait would become a hot retry loop against a server already asking us to slow
// down. The bound is therefore checked in seconds, before any conversion.
func parseRetryAfter(header string) time.Duration {
	seconds, err := strconv.ParseFloat(strings.TrimSpace(header), 64)
	if err != nil || math.IsNaN(seconds) || math.IsInf(seconds, 0) || seconds <= 0 {
		return webhookRetryFallback
	}

	if seconds >= webhookRetryMax.Seconds() {
		return webhookRetryMax
	}

	delay := time.Duration(seconds * float64(time.Second))
	if delay <= 0 {
		return webhookRetryFallback
	}
	return delay
}

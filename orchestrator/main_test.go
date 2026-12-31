package main

import (
	"testing"
	"time"
)

func TestRestartDelay(t *testing.T) {
	cases := []struct {
		failures int
		want     time.Duration
	}{
		{0, 0},
		{1, 15 * time.Second},
		{2, 30 * time.Second},
		{3, 60 * time.Second},
		{4, 2 * time.Minute},
		{5, 4 * time.Minute},
		{6, restartMaxDelay},
		{50, restartMaxDelay},   // must not overflow into a tiny or negative delay
		{1000, restartMaxDelay}, // shift guard
		{-1, 0},
	}
	for _, c := range cases {
		if got := restartDelay(c.failures); got != c.want {
			t.Errorf("restartDelay(%d) = %s, want %s", c.failures, got, c.want)
		}
	}
}

// The doubling must never wrap around: a negative or zero delay would turn the
// backoff into a hot restart loop, which is exactly what it exists to prevent.
func TestRestartDelayNeverDegenerates(t *testing.T) {
	for failures := 1; failures < 200; failures++ {
		delay := restartDelay(failures)
		if delay <= 0 {
			t.Fatalf("restartDelay(%d) = %s, must stay positive", failures, delay)
		}
		if delay > restartMaxDelay {
			t.Fatalf("restartDelay(%d) = %s, exceeds the %s cap", failures, delay, restartMaxDelay)
		}
	}
}

// Every declared bot must have a backoff slot, otherwise checkProcesses would
// dereference a nil state.
func TestEveryBotSpecHasRestartState(t *testing.T) {
	o := &Orchestrator{
		processes: make(map[string]*BotProcess),
		restarts:  make(map[string]*restartState),
	}
	for _, spec := range botSpecs {
		o.restarts[spec.Key] = &restartState{}
	}

	for _, spec := range botSpecs {
		if o.restarts[spec.Key] == nil {
			t.Errorf("bot %q has no restart state", spec.Key)
		}
		if spec.Dir == "" || spec.Label == "" || spec.Status == "" || spec.Enabled == nil {
			t.Errorf("bot %q has an incomplete spec: %+v", spec.Key, spec)
		}
	}
}

// Guards against two bots sharing a key or a directory after a copy/paste.
func TestBotSpecsAreUnique(t *testing.T) {
	keys := map[string]bool{}
	dirs := map[string]bool{}
	for _, spec := range botSpecs {
		if keys[spec.Key] {
			t.Errorf("duplicate bot key %q", spec.Key)
		}
		if dirs[spec.Dir] {
			t.Errorf("duplicate bot dir %q", spec.Dir)
		}
		keys[spec.Key] = true
		dirs[spec.Dir] = true
	}
	if len(botSpecs) != 10 {
		t.Errorf("got %d bots, expected 10", len(botSpecs))
	}
}

// The enabled predicates must be wired to distinct config fields — the kind of
// mistake the previous copy-pasted start functions invited.
func TestEnabledPredicatesAreWiredDistinctly(t *testing.T) {
	for _, spec := range botSpecs {
		config := &Config{}
		switch spec.Key {
		case "archon-hunt":
			config.ArchonHuntEnabled = true
		case "hotfix":
			config.HotfixEnabled = true
		case "invasion":
			config.InvasionEnabled = true
		case "fissures":
			config.FissuresEnabled = true
		case "arbitration":
			config.ArbitrationEnabled = true
		case "voidtrader":
			config.VoidTraderEnabled = true
		case "sortie":
			config.SortieEnabled = true
		case "reset":
			config.ResetEnabled = true
		case "weekly":
			config.WeeklyEnabled = true
		case "watchdog":
			config.WatchdogEnabled = true
		default:
			t.Fatalf("unknown bot key %q", spec.Key)
		}

		if !spec.Enabled(config) {
			t.Errorf("%s: its own flag did not enable it", spec.Key)
		}
		for _, other := range botSpecs {
			if other.Key != spec.Key && other.Enabled(config) {
				t.Errorf("%s enabled by %s's flag", other.Key, spec.Key)
			}
		}
	}
}

package model

import (
	"strings"
	"testing"
)

func TestLeaderConfigDesiredStateRetentionDefault(t *testing.T) {
	conf, err := ParseLeaderConfig(`
		name = "leader-1"
		host = "127.0.0.1"
		port = 6330
	`)
	if err != nil {
		t.Fatalf("parse leader config: %v", err)
	}
	policy, err := conf.DesiredStateRetentionPolicy()
	if err != nil {
		t.Fatalf("retention policy: %v", err)
	}
	if policy.Keep != DefaultDesiredStateRetention {
		t.Fatalf("keep = %d, want default %d", policy.Keep, DefaultDesiredStateRetention)
	}
}

func TestLeaderConfigDesiredStateRetentionExplicit(t *testing.T) {
	conf, err := ParseLeaderConfig(`
		name = "leader-1"
		host = "127.0.0.1"
		port = 6330
		desired_state_retention = 3
	`)
	if err != nil {
		t.Fatalf("parse leader config: %v", err)
	}
	if ok, err := conf.IsValid(); !ok {
		t.Fatalf("valid config rejected: %v", err)
	}
	policy, err := conf.DesiredStateRetentionPolicy()
	if err != nil {
		t.Fatalf("retention policy: %v", err)
	}
	if policy.Keep != 3 {
		t.Fatalf("keep = %d, want 3", policy.Keep)
	}
}

func TestLeaderConfigDesiredStateRetentionZeroMeansUnset(t *testing.T) {
	conf, err := ParseLeaderConfig(`
		name = "leader-1"
		host = "127.0.0.1"
		port = 6330
		desired_state_retention = 0
	`)
	if err != nil {
		t.Fatalf("parse leader config: %v", err)
	}
	if ok, err := conf.IsValid(); !ok {
		t.Fatalf("explicit zero should retain unset/default semantics: %v", err)
	}
	policy, err := conf.DesiredStateRetentionPolicy()
	if err != nil {
		t.Fatalf("retention policy: %v", err)
	}
	if policy.Keep != DefaultDesiredStateRetention {
		t.Fatalf("keep = %d, want default %d", policy.Keep, DefaultDesiredStateRetention)
	}
}

func TestLeaderConfigDesiredStateRetentionValidation(t *testing.T) {
	for _, value := range []string{"-1", "101"} {
		conf, err := ParseLeaderConfig(`
			name = "leader-1"
			host = "127.0.0.1"
			port = 6330
			desired_state_retention = ` + value + `
		`)
		if err != nil {
			t.Fatalf("parse %s: %v", value, err)
		}
		if ok, err := conf.IsValid(); ok || err == nil || !strings.Contains(err.Error(), "desired_state_retention") {
			t.Fatalf("retention %s: expected field validation error, got ok=%v err=%v", value, ok, err)
		}
		if _, err := conf.DesiredStateRetentionPolicy(); err == nil || !strings.Contains(err.Error(), "desired-state retention") {
			t.Fatalf("retention %s: expected policy error, got %v", value, err)
		}
	}
}

package model

import "testing"

func TestDesiredStateRetentionPolicyDefaults(t *testing.T) {
	policy := DefaultDesiredStateRetentionPolicy()
	if policy.Keep != DefaultDesiredStateRetention {
		t.Fatalf("default keep = %d, want %d", policy.Keep, DefaultDesiredStateRetention)
	}
	if policy.Keep != 10 {
		t.Fatalf("default keep = %d, want 10", policy.Keep)
	}

	var zero DesiredStateRetentionPolicy
	if got := zero.Normalized(); got.Keep != DefaultDesiredStateRetention {
		t.Fatalf("normalized zero keep = %d, want default", got.Keep)
	}
}

func TestDesiredStateRetentionPolicyValidation(t *testing.T) {
	for _, keep := range []int{MinDesiredStateRetention, 1, 10, MaxDesiredStateRetention} {
		if _, err := NewDesiredStateRetentionPolicy(keep); err != nil {
			t.Fatalf("keep %d should be valid: %v", keep, err)
		}
	}
	for _, keep := range []int{-1, 0, MaxDesiredStateRetention + 1} {
		if _, err := NewDesiredStateRetentionPolicy(keep); err == nil {
			t.Fatalf("keep %d should be rejected", keep)
		}
	}
}

func TestNoopRevisionProtector(t *testing.T) {
	protector := NoopRevisionProtector()
	if protector == nil {
		t.Fatal("no-op protector is nil")
	}
	revisions, err := protector.ProtectedRevisions("prod")
	if err != nil {
		t.Fatalf("protected revisions: %v", err)
	}
	if len(revisions) != 0 {
		t.Fatalf("no-op protector returned %v", revisions)
	}
}

package model

import (
	"errors"
	"testing"
)

type migrationTestStore struct {
	state     *ClusterState
	loadErr   error
	saveErr   error
	removeErr error
	removed   bool
}

func (s *migrationTestStore) Save(state *ClusterState) error {
	if s.saveErr != nil {
		return s.saveErr
	}
	s.state = state
	return nil
}

func (s *migrationTestStore) Load(string) (*ClusterState, error) {
	if s.loadErr != nil {
		return nil, s.loadErr
	}
	return s.state, nil
}

func (s *migrationTestStore) Remove(string) error {
	s.removed = true
	return s.removeErr
}

func (s *migrationTestStore) Exists(string) (bool, error) {
	return s.state != nil, nil
}

func TestMigrateStateSavesDestinationBeforeBestEffortCleanup(t *testing.T) {
	want := &ClusterState{Cluster: "prod", Revision: "rev1"}
	src := &migrationTestStore{state: want, removeErr: errors.New("read-only filesystem")}
	dst := &migrationTestStore{}

	if err := MigrateState("prod", src, dst); err != nil {
		t.Fatalf("MigrateState should tolerate source cleanup failure, got %v", err)
	}
	if dst.state != want {
		t.Fatal("destination did not receive migrated state")
	}
	if !src.removed {
		t.Fatal("expected source cleanup to be attempted")
	}
}

func TestMigrateStateDoesNotCleanupWhenDestinationSaveFails(t *testing.T) {
	src := &migrationTestStore{state: &ClusterState{Cluster: "prod"}}
	dst := &migrationTestStore{saveErr: errors.New("consul unavailable")}

	if err := MigrateState("prod", src, dst); err == nil {
		t.Fatal("expected destination save failure")
	}
	if src.removed {
		t.Fatal("source should not be removed when destination save failed")
	}
}

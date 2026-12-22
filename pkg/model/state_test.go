package model

import (
	"context"
	"errors"
	"testing"
)

type recordingStateStore struct {
	state       *ClusterState
	loadErr     error
	saveCalls   int
	removeCalls int
}

func (s *recordingStateStore) Save(*ClusterState) error {
	s.saveCalls++
	return nil
}

func (s *recordingStateStore) Load(string) (*ClusterState, error) {
	if s.loadErr != nil {
		return nil, s.loadErr
	}
	return s.state, nil
}

func (s *recordingStateStore) Remove(string) error {
	s.removeCalls++
	return nil
}

func (s *recordingStateStore) Exists(string) (bool, error) {
	return s.state != nil, nil
}

type recordingContextStateStore struct {
	recordingStateStore
	saveContextCalls   int
	removeContextCalls int
	onSaveContext      func()
}

func (s *recordingContextStateStore) SaveContext(context.Context, *ClusterState) error {
	s.saveContextCalls++
	if s.onSaveContext != nil {
		s.onSaveContext()
	}
	return nil
}

func (s *recordingContextStateStore) RemoveContext(context.Context, string) error {
	s.removeContextCalls++
	return nil
}

func TestMigrateStateContextStopsBeforeWritesWhenCancelled(t *testing.T) {
	src := &recordingStateStore{state: &ClusterState{Cluster: "prod"}}
	dst := &recordingContextStateStore{}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err := MigrateStateContext(ctx, "prod", src, dst)

	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
	if dst.saveCalls != 0 || dst.saveContextCalls != 0 {
		t.Fatalf("destination writes = %d/%d, want none", dst.saveCalls, dst.saveContextCalls)
	}
	if src.removeCalls != 0 {
		t.Fatalf("source removals = %d, want none", src.removeCalls)
	}
}

func TestMigrateStateContextDoesNotRemoveSourceAfterCancelledWrite(t *testing.T) {
	src := &recordingStateStore{state: &ClusterState{Cluster: "prod"}}
	dst := &recordingContextStateStore{}
	ctx, cancel := context.WithCancel(context.Background())
	dst.onSaveContext = cancel

	err := MigrateStateContext(ctx, "prod", src, dst)

	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
	if dst.saveContextCalls != 1 {
		t.Fatalf("context saves = %d, want 1", dst.saveContextCalls)
	}
	if dst.saveCalls != 0 {
		t.Fatalf("non-context saves = %d, want 0", dst.saveCalls)
	}
	if src.removeCalls != 0 {
		t.Fatalf("source removals = %d, want 0", src.removeCalls)
	}
}

func TestMigrateStateContextRemovesSourceAfterSuccessfulWrite(t *testing.T) {
	src := &recordingContextStateStore{
		recordingStateStore: recordingStateStore{state: &ClusterState{Cluster: "prod"}},
	}
	dst := &recordingContextStateStore{}

	if err := MigrateStateContext(context.Background(), "prod", src, dst); err != nil {
		t.Fatalf("MigrateStateContext: %v", err)
	}
	if dst.saveContextCalls != 1 {
		t.Fatalf("context saves = %d, want 1", dst.saveContextCalls)
	}
	if src.removeContextCalls != 1 {
		t.Fatalf("context removals = %d, want 1", src.removeContextCalls)
	}
}

func TestMigrateStateUsesDestinationContextStore(t *testing.T) {
	src := &recordingStateStore{state: &ClusterState{Cluster: "prod"}}
	dst := &recordingContextStateStore{}

	if err := MigrateState("prod", src, dst); err != nil {
		t.Fatalf("MigrateState: %v", err)
	}
	if dst.saveContextCalls != 1 || dst.saveCalls != 0 {
		t.Fatalf("saves = context %d / plain %d, want 1/0", dst.saveContextCalls, dst.saveCalls)
	}
}

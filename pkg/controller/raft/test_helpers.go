package raft

import (
	"fmt"
	"io"
	"time"

	"github.com/hashicorp/raft"
)

// NewLeaderRaftServiceForTest creates a single-node in-memory Raft service
// that has elected itself leader. The returned cleanup function shuts it down.
func NewLeaderRaftServiceForTest() (*RaftService, func(), error) {
	config := raft.DefaultConfig()
	config.LocalID = "test-node"
	config.HeartbeatTimeout = 50 * time.Millisecond
	config.ElectionTimeout = 50 * time.Millisecond
	config.LeaderLeaseTimeout = 50 * time.Millisecond
	config.CommitTimeout = 5 * time.Millisecond
	config.LogOutput = io.Discard

	addr, transport := raft.NewInmemTransport("")
	logStore := raft.NewInmemStore()
	stableStore := raft.NewInmemStore()
	snapshots := raft.NewInmemSnapshotStore()
	fsm := NewOperationFSM()

	raftNode, err := raft.NewRaft(config, fsm, logStore, stableStore, snapshots, transport)
	if err != nil {
		return nil, nil, fmt.Errorf("creating in-memory raft: %w", err)
	}

	server := raft.Server{
		Suffrage: raft.Voter,
		ID:       config.LocalID,
		Address:  addr,
	}
	if err := raftNode.BootstrapCluster(raft.Configuration{
		Servers: []raft.Server{server},
	}).Error(); err != nil {
		_ = raftNode.Shutdown().Error()
		return nil, nil, fmt.Errorf("bootstrapping in-memory raft: %w", err)
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if raftNode.State() == raft.Leader {
			svc := &RaftService{
				conf: server,
				raft: raftNode,
				fsm:  fsm,
			}
			return svc, func() { _ = raftNode.Shutdown().Error() }, nil
		}
		time.Sleep(5 * time.Millisecond)
	}

	_ = raftNode.Shutdown().Error()
	return nil, nil, fmt.Errorf("timed out waiting for in-memory raft leadership")
}

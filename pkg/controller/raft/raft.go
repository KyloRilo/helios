package raft

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/hashicorp/raft"
	boltdb "github.com/hashicorp/raft-boltdb"
)

type RaftService struct {
	mtx   sync.Mutex
	conf  raft.Server
	raft  *raft.Raft
	fsm   *OperationFSM
}

func (m *RaftService) IsLeader() bool {
	return m.raft.State() == raft.Leader
}

func (m *RaftService) LeaderAddress() (raft.ServerAddress, error) {
	addr, _ := m.raft.LeaderWithID()
	if addr == "" {
		return "", fmt.Errorf("no leader elected")
	}
	return addr, nil
}

func (m *RaftService) AddVoter(id string, address string) error {
	future := m.raft.AddVoter(raft.ServerID(id), raft.ServerAddress(address), 0, 0)
	return future.Error()
}

func (m *RaftService) RemoveServer(id string) error {
	future := m.raft.RemoveServer(raft.ServerID(id), 0, 0)
	return future.Error()
}

func (m *RaftService) BootstrapCluster(servers []raft.Server) error {
	future := m.raft.BootstrapCluster(raft.Configuration{
		Servers: servers,
	})
	return future.Error()
}

func (m *RaftService) GetRaft() *raft.Raft {
	return m.raft
}

// NewRaftServiceForTest creates a RaftService with only the FSM initialized,
// for testing code that queries operations without a real Raft cluster.
func NewRaftServiceForTest() *RaftService {
	return &RaftService{fsm: NewOperationFSM()}
}

// FSM returns the operation FSM for read queries.
func (m *RaftService) FSM() *OperationFSM {
	return m.fsm
}

// LastIndex returns the last committed Raft log index, usable as a
// monotonically increasing value for fencing token generation.
func (m *RaftService) LastIndex() uint64 {
	return m.raft.AppliedIndex()
}

// ApplyCommand proposes a command to the Raft log. Only succeeds on the leader.
// The timeout controls how long to wait for consensus.
func (m *RaftService) ApplyCommand(cmd Command, timeout time.Duration) error {
	data, err := json.Marshal(cmd)
	if err != nil {
		return fmt.Errorf("marshal command: %w", err)
	}
	future := m.raft.Apply(data, timeout)
	if err := future.Error(); err != nil {
		return fmt.Errorf("raft apply: %w", err)
	}
	if resp := future.Response(); resp != nil {
		if err, ok := resp.(error); ok {
			return err
		}
	}
	return nil
}

// MakeCommand is a helper to build a Command with a typed payload.
func MakeCommand(cmdType CmdType, payload interface{}) (Command, error) {
	data, err := json.Marshal(payload)
	if err != nil {
		return Command{}, fmt.Errorf("marshal payload: %w", err)
	}
	return Command{Type: cmdType, Payload: data}, nil
}

type RaftConfig struct {
	NodeID  string
	RaftDir string
	Bind    string
}

func InitRaftService(cfg RaftConfig) (*RaftService, error) {
	config := raft.DefaultConfig()
	config.LocalID = raft.ServerID(cfg.NodeID)

	if err := os.MkdirAll(cfg.RaftDir, 0700); err != nil {
		return nil, fmt.Errorf("raft: mkdir %s: %w", cfg.RaftDir, err)
	}

	logDb, err := boltdb.NewBoltStore(filepath.Join(cfg.RaftDir, "logs.dat"))
	if err != nil {
		return nil, fmt.Errorf("raft: log store: %w", err)
	}

	stableDb, err := boltdb.NewBoltStore(filepath.Join(cfg.RaftDir, "stable.dat"))
	if err != nil {
		return nil, fmt.Errorf("raft: stable store: %w", err)
	}

	fileSnap, err := raft.NewFileSnapshotStore(cfg.RaftDir, 3, os.Stderr)
	if err != nil {
		return nil, fmt.Errorf("raft: snapshot store: %w", err)
	}

	transport, err := raft.NewTCPTransport(cfg.Bind, nil, 3, 10*time.Second, os.Stderr)
	if err != nil {
		return nil, fmt.Errorf("raft: tcp transport on %s: %w", cfg.Bind, err)
	}

	fsm := NewOperationFSM()

	svc := &RaftService{
		fsm: fsm,
		conf: raft.Server{
			Suffrage: raft.Voter,
			ID:       config.LocalID,
			Address:  raft.ServerAddress(cfg.Bind),
		},
	}

	raftRef, err := raft.NewRaft(config, fsm, logDb, stableDb, fileSnap, transport)
	if err != nil {
		return nil, fmt.Errorf("raft: init: %w", err)
	}

	svc.raft = raftRef
	return svc, nil
}

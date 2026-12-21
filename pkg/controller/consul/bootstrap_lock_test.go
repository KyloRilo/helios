package consul

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/consul/api"
)

type fakeBootstrapKV struct {
	mu   sync.Mutex
	pair *api.KVPair
	err  error
}

func (f *fakeBootstrapKV) Get(string, *api.QueryOptions) (*api.KVPair, *api.QueryMeta, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, nil, f.err
	}
	if f.pair == nil {
		return nil, &api.QueryMeta{}, nil
	}
	clone := *f.pair
	clone.Value = append([]byte(nil), f.pair.Value...)
	return &clone, &api.QueryMeta{}, nil
}

func (f *fakeBootstrapKV) set(pair *api.KVPair) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pair = pair
}

type fakeBootstrapLock struct {
	lost  chan struct{}
	err   error
	block bool

	mu       sync.Mutex
	unlocked int
}

func (l *fakeBootstrapLock) Lock(stop <-chan struct{}) (<-chan struct{}, error) {
	if l.block {
		<-stop
		return nil, nil
	}
	return l.lost, l.err
}

func (l *fakeBootstrapLock) Unlock() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.unlocked++
	return nil
}

type fakeBootstrapSession struct {
	id       string
	stopOnce sync.Once
	stopped  bool
}

func (s *fakeBootstrapSession) ID() string {
	return s.id
}

func (s *fakeBootstrapSession) Stop() {
	s.stopOnce.Do(func() {
		s.stopped = true
	})
}

func newBootstrapTestManager(kv bootstrapLockKV, factory func(*api.LockOptions) (bootstrapLock, error)) *bootstrapLockManager {
	return &bootstrapLockManager{
		kv: kv,
		newSession: func(string) (bootstrapSession, error) {
			return &fakeBootstrapSession{id: "session-a"}, nil
		},
		newLock:        factory,
		acquireTimeout: 20 * time.Millisecond,
	}
}

func TestInspectBootstrapLockStates(t *testing.T) {
	kv := &fakeBootstrapKV{}
	manager := newBootstrapTestManager(kv, nil)

	state, err := manager.inspect("prod")
	if err != nil || state.Status != BootstrapLockFree {
		t.Fatalf("free = %#v, %v", state, err)
	}

	kv.set(&api.KVPair{Key: bootstrapLockKey("prod"), Value: []byte("owner-a"), Session: "session-a", Flags: api.LockFlagValue})
	state, err = manager.inspect("prod")
	if err != nil {
		t.Fatal(err)
	}
	if state.Status != BootstrapLockHeld || state.Owner != "owner-a" || state.Session != "session-a" {
		t.Fatalf("held = %#v", state)
	}

	kv.set(&api.KVPair{Key: bootstrapLockKey("prod"), Value: []byte("owner-a"), Flags: api.LockFlagValue})
	state, err = manager.inspect("prod")
	if err != nil {
		t.Fatal(err)
	}
	if state.Status != BootstrapLockExpired {
		t.Fatalf("expired = %#v", state)
	}

	kv.set(&api.KVPair{Key: bootstrapLockKey("prod"), Value: []byte("locked")})
	state, err = manager.inspect("prod")
	if err != nil {
		t.Fatal(err)
	}
	if state.Status != BootstrapLockMalformed {
		t.Fatalf("malformed = %#v", state)
	}
}

func TestInspectBootstrapLockQueryFailure(t *testing.T) {
	manager := newBootstrapTestManager(&fakeBootstrapKV{err: errors.New("consul unavailable")}, nil)
	if _, err := manager.inspect("prod"); err == nil {
		t.Fatal("expected Consul query error")
	}
}

func TestAcquireBootstrapLockUsesSessionTTL(t *testing.T) {
	lost := make(chan struct{})
	lock := &fakeBootstrapLock{lost: lost}
	var opts *api.LockOptions
	manager := newBootstrapTestManager(&fakeBootstrapKV{}, func(got *api.LockOptions) (bootstrapLock, error) {
		opts = got
		return lock, nil
	})

	lease, err := manager.acquire(context.Background(), "prod", "owner-a")
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	if opts == nil {
		t.Fatal("expected lock options")
	}
	if opts.Key != bootstrapLockKey("prod") {
		t.Fatalf("key = %q", opts.Key)
	}
	if opts.Value == nil || string(opts.Value) != "owner-a" {
		t.Fatalf("value = %q", opts.Value)
	}
	if opts.Session != "session-a" {
		t.Fatalf("lock session = %q, want session-a", opts.Session)
	}
	if lease.Lost() != lost {
		t.Fatal("lease did not retain lock ownership channel")
	}
	if lease.SessionID() != "session-a" {
		t.Fatalf("lease session = %q, want session-a", lease.SessionID())
	}
}

func TestBootstrapSessionEntry(t *testing.T) {
	entry := bootstrapSessionEntry("prod")
	if entry.TTL != BootstrapLockSessionTTL.String() {
		t.Fatalf("session TTL = %q", entry.TTL)
	}
	if entry.Name != "helios-bootstrap-prod" {
		t.Fatalf("session name = %q", entry.Name)
	}
	if entry.Behavior != api.SessionBehaviorRelease {
		t.Fatalf("session behavior = %q", entry.Behavior)
	}
	if entry.LockDelay != BootstrapLockSessionLockDelay {
		t.Fatalf("lock delay = %s", entry.LockDelay)
	}
}

func TestAcquireBootstrapLockStopsSessionOnFailure(t *testing.T) {
	lock := &fakeBootstrapLock{err: errors.New("lock unavailable")}
	session := &fakeBootstrapSession{id: "session-a"}
	manager := newBootstrapTestManager(&fakeBootstrapKV{}, func(*api.LockOptions) (bootstrapLock, error) {
		return lock, nil
	})
	manager.newSession = func(string) (bootstrapSession, error) {
		return session, nil
	}

	if _, err := manager.acquire(context.Background(), "prod", "owner-a"); err == nil {
		t.Fatal("expected acquisition error")
	}
	if !session.stopped {
		t.Fatal("session was not stopped after failed acquisition")
	}
}

func TestAcquireBootstrapLockBoundedWhenUnavailable(t *testing.T) {
	manager := newBootstrapTestManager(&fakeBootstrapKV{}, func(*api.LockOptions) (bootstrapLock, error) {
		return &fakeBootstrapLock{block: true}, nil
	})

	start := time.Now()
	if _, err := manager.acquire(context.Background(), "prod", "owner-a"); err == nil {
		t.Fatal("expected bounded acquisition failure")
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("acquisition did not honor bound: %s", elapsed)
	}
}

func TestAcquireBootstrapLockReturnsFactoryError(t *testing.T) {
	manager := newBootstrapTestManager(&fakeBootstrapKV{}, func(*api.LockOptions) (bootstrapLock, error) {
		return nil, errors.New("consul unavailable")
	})
	if _, err := manager.acquire(context.Background(), "prod", "owner-a"); err == nil {
		t.Fatal("expected acquisition error")
	}
}

func TestReleaseBootstrapLockOnlyByOwner(t *testing.T) {
	lock := &fakeBootstrapLock{}
	lease := &BootstrapLockLease{lock: lock, lost: make(chan struct{})}
	if err := lease.Release(); err != nil {
		t.Fatalf("release: %v", err)
	}
	if err := lease.Release(); err != nil {
		t.Fatalf("repeated release: %v", err)
	}
	if lock.unlocked != 1 {
		t.Fatalf("unlock calls = %d, want 1", lock.unlocked)
	}

	var unowned *BootstrapLockLease
	if err := unowned.Release(); err == nil {
		t.Fatal("expected unowned lease release to fail")
	}
}

func TestControllerReleaseBootstrapLockRequiresOwnership(t *testing.T) {
	controller := &ConsulController{}
	if err := controller.ReleaseBootstrapLock("prod"); err == nil {
		t.Fatal("expected release without ownership to fail")
	}
}

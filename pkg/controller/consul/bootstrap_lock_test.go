package consul

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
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
	lost     chan struct{}
	stopOnce sync.Once
	stopped  bool
}

func (s *fakeBootstrapSession) ID() string {
	return s.id
}

func (s *fakeBootstrapSession) Lost() <-chan struct{} {
	return s.lost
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

func TestAcquireBootstrapLockRetriesTransientSessionCreation(t *testing.T) {
	transient := api.StatusError{Code: 500, Body: "temporary"}
	manager := newBootstrapTestManager(&fakeBootstrapKV{}, func(*api.LockOptions) (bootstrapLock, error) {
		return &fakeBootstrapLock{lost: make(chan struct{})}, nil
	})

	var sessions int
	manager.newSession = func(string) (bootstrapSession, error) {
		sessions++
		if sessions < 3 {
			return nil, transient
		}
		return &fakeBootstrapSession{id: "session-a", lost: make(chan struct{})}, nil
	}
	var delays []time.Duration
	manager.sleep = func(_ context.Context, delay time.Duration) error {
		delays = append(delays, delay)
		return nil
	}

	lease, err := manager.acquire(context.Background(), "prod", "owner-a")
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	if lease == nil || lease.SessionID() != "session-a" {
		t.Fatalf("lease = %#v", lease)
	}
	if sessions != 3 {
		t.Fatalf("session attempts = %d, want 3", sessions)
	}
	if len(delays) != 2 || delays[0] != 250*time.Millisecond || delays[1] != 500*time.Millisecond {
		t.Fatalf("retry delays = %v, want [250ms 500ms]", delays)
	}
}

func TestAcquireBootstrapLockRetriesTransientLockFailure(t *testing.T) {
	transient := api.StatusError{Code: 503, Body: "no leader"}
	var lockAttempts int
	manager := newBootstrapTestManager(&fakeBootstrapKV{}, func(*api.LockOptions) (bootstrapLock, error) {
		lockAttempts++
		if lockAttempts < 2 {
			return &fakeBootstrapLock{err: transient}, nil
		}
		return &fakeBootstrapLock{lost: make(chan struct{})}, nil
	})

	var sessions []*fakeBootstrapSession
	manager.newSession = func(string) (bootstrapSession, error) {
		session := &fakeBootstrapSession{id: "session-a", lost: make(chan struct{})}
		sessions = append(sessions, session)
		return session, nil
	}
	manager.sleep = func(context.Context, time.Duration) error { return nil }

	lease, err := manager.acquire(context.Background(), "prod", "owner-a")
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	if lease == nil || lockAttempts != 2 {
		t.Fatalf("lease=%#v lock attempts=%d", lease, lockAttempts)
	}
	if len(sessions) != 2 || !sessions[0].stopped {
		t.Fatalf("failed session was not stopped: %#v", sessions)
	}
	if sessions[1].stopped {
		t.Fatal("successful session was stopped")
	}
}

func TestAcquireBootstrapLockDoesNotRetryPermanentError(t *testing.T) {
	manager := newBootstrapTestManager(&fakeBootstrapKV{}, nil)
	attempts := 0
	manager.newSession = func(string) (bootstrapSession, error) {
		attempts++
		return nil, errors.New("permission denied")
	}
	sleeps := 0
	manager.sleep = func(context.Context, time.Duration) error {
		sleeps++
		return nil
	}

	if _, err := manager.acquire(context.Background(), "prod", "owner-a"); err == nil {
		t.Fatal("expected permanent error")
	}
	if attempts != 1 || sleeps != 0 {
		t.Fatalf("attempts=%d sleeps=%d, want 1/0", attempts, sleeps)
	}
}

func TestAcquireBootstrapLockStopsRetryingAfterLimit(t *testing.T) {
	transient := api.StatusError{Code: 500, Body: "temporary"}
	manager := newBootstrapTestManager(&fakeBootstrapKV{}, nil)
	attempts := 0
	manager.newSession = func(string) (bootstrapSession, error) {
		attempts++
		return nil, transient
	}
	sleeps := 0
	manager.sleep = func(context.Context, time.Duration) error {
		sleeps++
		return nil
	}

	if _, err := manager.acquire(context.Background(), "prod", "owner-a"); err == nil {
		t.Fatal("expected retry exhaustion")
	}
	if attempts != bootstrapLockRetryAttempts || sleeps != bootstrapLockRetryAttempts-1 {
		t.Fatalf("attempts=%d sleeps=%d", attempts, sleeps)
	}
}

func TestBootstrapSessionLossOnRenewalTermination(t *testing.T) {
	session := &managedBootstrapSession{
		id:   "session-a",
		done: make(chan struct{}),
		lost: make(chan struct{}),
	}
	session.markLost()

	select {
	case <-session.Lost():
	default:
		t.Fatal("renewal termination did not close the loss channel")
	}
}

func TestBootstrapSessionExplicitStopIsNotLeaseLoss(t *testing.T) {
	session := &managedBootstrapSession{
		id:   "session-a",
		done: make(chan struct{}),
		lost: make(chan struct{}),
	}
	session.Stop()
	session.markLost()

	select {
	case <-session.Lost():
		t.Fatal("explicit release must not report lease loss")
	default:
	}
}

func TestBootstrapLeaseLostFromSessionRenewal(t *testing.T) {
	sessionLost := make(chan struct{})
	session := &fakeBootstrapSession{id: "session-a", lost: sessionLost}
	manager := newBootstrapTestManager(&fakeBootstrapKV{}, func(*api.LockOptions) (bootstrapLock, error) {
		return &fakeBootstrapLock{lost: make(chan struct{})}, nil
	})
	manager.newSession = func(string) (bootstrapSession, error) {
		return session, nil
	}

	lease, err := manager.acquire(context.Background(), "prod", "owner-a")
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	close(sessionLost)
	select {
	case <-lease.Lost():
	case <-time.After(time.Second):
		t.Fatal("session renewal loss did not propagate to lease")
	}
}

func TestMaintainSessionRenewsBeforeTTLAndRecovers(t *testing.T) {
	done := make(chan struct{})
	var calls atomic.Int32
	start := time.Now()
	err := maintainSession(40*time.Millisecond, done, func(context.Context) error {
		if calls.Add(1) == 3 {
			close(done)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("maintainSession: %v", err)
	}
	if calls.Load() < 2 {
		t.Fatalf("renew calls = %d, want >=2", calls.Load())
	}
	if elapsed := time.Since(start); elapsed >= time.Second {
		t.Fatalf("maintainSession did not stop promptly: %s", elapsed)
	}
}

func TestMaintainSessionMarksLossAfterTTLWithoutSuccessfulRenewal(t *testing.T) {
	done := make(chan struct{})
	defer close(done)
	start := time.Now()
	err := maintainSession(40*time.Millisecond, done, func(context.Context) error {
		return errors.New("consul unavailable")
	})
	if err == nil || !strings.Contains(err.Error(), "consul unavailable") {
		t.Fatalf("error = %v", err)
	}
	if elapsed := time.Since(start); elapsed < 40*time.Millisecond || elapsed >= 3*time.Second {
		t.Fatalf("loss detection elapsed = %s", elapsed)
	}
}

func TestTransientConsulError(t *testing.T) {
	cases := []struct {
		err  error
		want bool
	}{
		{api.StatusError{Code: 503, Body: "no leader"}, true},
		{api.StatusError{Code: 403, Body: "denied"}, false},
		{errors.New("Unexpected response code: 503"), true},
		{errors.New("Unexpected response code: 500"), true},
		{errors.New("Unexpected response code: 502"), true},
		{errors.New("Unexpected response code: 403"), false},
		{errors.New("permission denied"), false},
		{context.Canceled, false},
	}
	for _, tc := range cases {
		if got := transientConsulError(tc.err); got != tc.want {
			t.Fatalf("transientConsulError(%v) = %v, want %v", tc.err, got, tc.want)
		}
	}
}

func TestAcquireBootstrapLockUsesSessionContext(t *testing.T) {
	manager := newBootstrapTestManager(&fakeBootstrapKV{}, nil)
	manager.newSession = func(string) (bootstrapSession, error) {
		t.Fatal("legacy newSession should not be used")
		return nil, nil
	}
	manager.newSessionCtx = func(ctx context.Context, _ string) (bootstrapSession, error) {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, context.Canceled
	}
	manager.sleep = func(context.Context, time.Duration) error { return nil }
	_, err := manager.acquire(context.Background(), "prod", "owner-a")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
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

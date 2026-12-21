package consul

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/hashicorp/consul/api"
)

var ErrBootstrapLockLost = errors.New("bootstrap lock ownership lost")

const (
	// BootstrapLockSessionTTL is the Consul session TTL backing the bootstrap
	// lock. The session is renewed while the owner is healthy; if the owner
	// crashes, Consul invalidates it after this TTL and releases the lock.
	BootstrapLockSessionTTL = 15 * time.Second

	// BootstrapLockSessionLockDelay is the lock-delay applied when the session
	// is invalidated. It gives the previous owner time to observe the lost
	// lease before another bootstrap process can acquire the lock.
	BootstrapLockSessionLockDelay = time.Second

	bootstrapLockAcquireTimeout = 30 * time.Second
	bootstrapLockWaitTime       = time.Second
)

// BootstrapLockStatus describes the state of the bootstrap lock.
type BootstrapLockStatus int

const (
	BootstrapLockFree BootstrapLockStatus = iota
	BootstrapLockHeld
	BootstrapLockExpired
	BootstrapLockMalformed
)

func (s BootstrapLockStatus) String() string {
	switch s {
	case BootstrapLockFree:
		return "free"
	case BootstrapLockHeld:
		return "held"
	case BootstrapLockExpired:
		return "expired"
	case BootstrapLockMalformed:
		return "malformed"
	default:
		return "unknown"
	}
}

// BootstrapLockState is a point-in-time view of the bootstrap lock key.
type BootstrapLockState struct {
	Status  BootstrapLockStatus
	Owner   string
	Session string
}

type bootstrapLock interface {
	Lock(stopCh <-chan struct{}) (<-chan struct{}, error)
	Unlock() error
}

type bootstrapLockKV interface {
	Get(key string, q *api.QueryOptions) (*api.KVPair, *api.QueryMeta, error)
}

type bootstrapSession interface {
	ID() string
	Stop()
}

type managedBootstrapSession struct {
	id       string
	done     chan struct{}
	stopOnce sync.Once
}

func (s *managedBootstrapSession) ID() string {
	return s.id
}

func (s *managedBootstrapSession) Stop() {
	if s == nil {
		return
	}
	s.stopOnce.Do(func() {
		close(s.done)
	})
}

type bootstrapLockManager struct {
	kv             bootstrapLockKV
	newLock        func(*api.LockOptions) (bootstrapLock, error)
	newSession     func(cluster string) (bootstrapSession, error)
	acquireTimeout time.Duration
}

func bootstrapSessionEntry(cluster string) *api.SessionEntry {
	return &api.SessionEntry{
		Name:      "helios-bootstrap-" + cluster,
		TTL:       BootstrapLockSessionTTL.String(),
		Behavior:  api.SessionBehaviorRelease,
		LockDelay: BootstrapLockSessionLockDelay,
	}
}

func newBootstrapLockManager(client *api.Client) *bootstrapLockManager {
	return &bootstrapLockManager{
		kv: client.KV(),
		newLock: func(opts *api.LockOptions) (bootstrapLock, error) {
			return client.LockOpts(opts)
		},
		newSession: func(cluster string) (bootstrapSession, error) {
			entry := bootstrapSessionEntry(cluster)
			id, _, err := client.Session().Create(entry, nil)
			if err != nil {
				return nil, err
			}
			done := make(chan struct{})
			go client.Session().RenewPeriodic(entry.TTL, id, &api.WriteOptions{}, done)
			return &managedBootstrapSession{id: id, done: done}, nil
		},
		acquireTimeout: bootstrapLockAcquireTimeout,
	}
}

func (m *bootstrapLockManager) inspect(cluster string) (BootstrapLockState, error) {
	pair, _, err := m.kv.Get(bootstrapLockKey(cluster), &api.QueryOptions{RequireConsistent: true})
	if err != nil {
		return BootstrapLockState{}, fmt.Errorf("checking bootstrap lock: %w", err)
	}
	if pair == nil {
		return BootstrapLockState{Status: BootstrapLockFree}, nil
	}

	state := BootstrapLockState{
		Owner:   string(pair.Value),
		Session: pair.Session,
	}
	switch {
	case pair.Session != "" && pair.Flags == api.LockFlagValue:
		state.Status = BootstrapLockHeld
	case pair.Session == "" && pair.Flags == api.LockFlagValue:
		state.Status = BootstrapLockExpired
	default:
		// A legacy unconditional "locked" key has no ownership metadata and
		// must never be treated as a valid held lock.
		state.Status = BootstrapLockMalformed
	}
	return state, nil
}

func (m *bootstrapLockManager) acquire(ctx context.Context, cluster, owner string) (*BootstrapLockLease, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if owner == "" {
		owner = "bootstrap"
	}
	timeout := m.acquireTimeout
	if timeout <= 0 {
		timeout = bootstrapLockAcquireTimeout
	}

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	session, err := m.newSession(cluster)
	if err != nil {
		return nil, fmt.Errorf("creating bootstrap lock session: %w", err)
	}

	key := bootstrapLockKey(cluster)
	lock, err := m.newLock(&api.LockOptions{
		Key:              key,
		Value:            []byte(owner),
		Session:          session.ID(),
		MonitorRetries:   3,
		MonitorRetryTime: 2 * time.Second,
		LockWaitTime:     bootstrapLockWaitTime,
	})
	if err != nil {
		session.Stop()
		return nil, fmt.Errorf("creating bootstrap lock: %w", err)
	}

	// The Consul lock API blocks until it acquires the lock or stop closes.
	// Bound that wait by the caller's context and our acquisition timeout.
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			close(stop)
		case <-done:
		}
	}()

	lost, err := lock.Lock(stop)
	close(done)
	if err != nil {
		session.Stop()
		return nil, fmt.Errorf("acquiring bootstrap lock: %w", err)
	}
	if lost == nil {
		session.Stop()
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, fmt.Errorf("acquiring bootstrap lock: %w", ctxErr)
		}
		return nil, fmt.Errorf("acquiring bootstrap lock: lock is held by another owner")
	}

	return &BootstrapLockLease{
		lock:    lock,
		lost:    lost,
		owner:   owner,
		session: session,
	}, nil
}

// BootstrapLockLease is an owned, session-backed bootstrap lock. Only the
// process that acquired the lease can release it.
type BootstrapLockLease struct {
	lock    bootstrapLock
	lost    <-chan struct{}
	owner   string
	session bootstrapSession

	releaseOnce sync.Once
	releaseErr  error
}

// Owner returns the diagnostic owner stored in the lock value.
func (l *BootstrapLockLease) Owner() string {
	if l == nil {
		return ""
	}
	return l.owner
}

// Lost is closed if Consul reports that this process no longer owns the lock.
func (l *BootstrapLockLease) Lost() <-chan struct{} {
	if l == nil {
		return nil
	}
	return l.lost
}

// SessionID identifies the Consul session that owns this lease. State writes
// fence themselves against this session so stale owners fail atomically.
func (l *BootstrapLockLease) SessionID() string {
	if l == nil || l.session == nil {
		return ""
	}
	return l.session.ID()
}

// Release relinquishes the lock using its owned session. A lease not acquired
// by this process cannot be released. Repeated releases are safe.
func (l *BootstrapLockLease) Release() error {
	if l == nil || l.lock == nil {
		return fmt.Errorf("bootstrap lock is not owned by this process")
	}
	l.releaseOnce.Do(func() {
		if err := l.lock.Unlock(); err != nil && !errors.Is(err, api.ErrLockNotHeld) {
			l.releaseErr = fmt.Errorf("releasing bootstrap lock: %w", err)
		}
		if l.session != nil {
			l.session.Stop()
		}
	})
	return l.releaseErr
}

func (c *ConsulController) bootstrapLockManager() *bootstrapLockManager {
	return newBootstrapLockManager(c.client)
}

// AcquireBootstrapLock acquires an atomic, session-backed bootstrap lock. The
// supplied owner is stored in the lock value for diagnostics.
func (c *ConsulController) AcquireBootstrapLock(ctx context.Context, cluster, owner string) (*BootstrapLockLease, error) {
	if c == nil || c.client == nil {
		return nil, fmt.Errorf("consul client is not initialized")
	}
	return c.bootstrapLockManager().acquire(ctx, cluster, owner)
}

// InspectBootstrapLock distinguishes a live lock, an expired session lock,
// malformed legacy ownership, and Consul query failures.
func (c *ConsulController) InspectBootstrapLock(cluster string) (BootstrapLockState, error) {
	if c == nil || c.client == nil {
		return BootstrapLockState{}, fmt.Errorf("consul client is not initialized")
	}
	return c.bootstrapLockManager().inspect(cluster)
}

// SetBootstrapLock is a compatibility wrapper that acquires and retains an
// owned lock for ReleaseBootstrapLock.
func (c *ConsulController) SetBootstrapLock(cluster string) error {
	c.locksMu.Lock()
	alreadyOwned := c.bootstrapLocks[cluster] != nil
	c.locksMu.Unlock()
	if alreadyOwned {
		return fmt.Errorf("bootstrap lock for %q is already owned by this controller", cluster)
	}

	lease, err := c.AcquireBootstrapLock(context.Background(), cluster, "bootstrap")
	if err != nil {
		return err
	}

	c.locksMu.Lock()
	defer c.locksMu.Unlock()
	if c.bootstrapLocks == nil {
		c.bootstrapLocks = make(map[string]*BootstrapLockLease)
	}
	if c.bootstrapLocks[cluster] != nil {
		_ = lease.Release()
		return fmt.Errorf("bootstrap lock for %q is already owned by this controller", cluster)
	}
	c.bootstrapLocks[cluster] = lease
	return nil
}

// ReleaseBootstrapLock releases a lock previously acquired by this controller.
// It never deletes a lock owned by another process.
func (c *ConsulController) ReleaseBootstrapLock(cluster string) error {
	c.locksMu.Lock()
	lease := c.bootstrapLocks[cluster]
	delete(c.bootstrapLocks, cluster)
	c.locksMu.Unlock()

	if lease == nil {
		return fmt.Errorf("bootstrap lock for %q is not owned by this controller", cluster)
	}
	return lease.Release()
}

// IsBootstrapLocked reports whether the lock currently has a live session.
// Expired or released locks return false. Malformed legacy keys return an
// error rather than being silently treated as unlocked.
func (c *ConsulController) IsBootstrapLocked(cluster string) (bool, error) {
	state, err := c.InspectBootstrapLock(cluster)
	if err != nil {
		return false, err
	}
	switch state.Status {
	case BootstrapLockFree, BootstrapLockExpired:
		return false, nil
	case BootstrapLockHeld:
		return true, nil
	case BootstrapLockMalformed:
		return false, fmt.Errorf("bootstrap lock has malformed ownership (owner=%q, session=%q)", state.Owner, state.Session)
	default:
		return false, fmt.Errorf("unknown bootstrap lock state %d", state.Status)
	}
}

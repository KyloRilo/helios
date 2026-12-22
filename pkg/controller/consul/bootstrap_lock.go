package consul

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"strings"
	"sync"
	"sync/atomic"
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
	bootstrapLockRetryAttempts  = 3
	bootstrapLockRetryBaseDelay = 250 * time.Millisecond
	bootstrapLockRetryMaxDelay  = 2 * time.Second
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
	Lost() <-chan struct{}
}

type managedBootstrapSession struct {
	id       string
	done     chan struct{}
	lost     chan struct{}
	stopped  atomic.Bool
	stopOnce sync.Once
	lostOnce sync.Once
}

func (s *managedBootstrapSession) ID() string {
	return s.id
}

func (s *managedBootstrapSession) Lost() <-chan struct{} {
	if s == nil {
		return nil
	}
	return s.lost
}

func (s *managedBootstrapSession) Stop() {
	if s == nil {
		return
	}
	s.stopped.Store(true)
	s.stopOnce.Do(func() {
		close(s.done)
	})
}

func (s *managedBootstrapSession) markLost() {
	if s.stopped.Load() {
		return
	}
	s.lostOnce.Do(func() {
		close(s.lost)
	})
}

type bootstrapLockManager struct {
	kv             bootstrapLockKV
	newLock        func(*api.LockOptions) (bootstrapLock, error)
	newSession     func(cluster string) (bootstrapSession, error)
	newSessionCtx  func(context.Context, string) (bootstrapSession, error)
	acquireTimeout time.Duration
	retryAttempts  int
	retryBaseDelay time.Duration
	retryMaxDelay  time.Duration
	sleep          func(context.Context, time.Duration) error
	logf           func(string, ...interface{})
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
		newSessionCtx: func(ctx context.Context, cluster string) (bootstrapSession, error) {
			entry := bootstrapSessionEntry(cluster)
			id, _, err := client.Session().Create(entry, (&api.WriteOptions{}).WithContext(ctx))
			if err != nil {
				return nil, err
			}
			session := &managedBootstrapSession{
				id:   id,
				done: make(chan struct{}),
				lost: make(chan struct{}),
			}
			ttl, err := time.ParseDuration(entry.TTL)
			if err != nil {
				session.Stop()
				return nil, fmt.Errorf("parsing session TTL: %w", err)
			}
			go func() {
				err := maintainSession(ttl, session.done, func(renewCtx context.Context) error {
					entry, _, err := client.Session().Renew(id, (&api.WriteOptions{}).WithContext(renewCtx))
					if err != nil {
						return err
					}
					if entry == nil {
						return api.ErrSessionExpired
					}
					return nil
				})
				session.markLost()
				ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				_, _ = client.Session().Destroy(id, (&api.WriteOptions{}).WithContext(ctx))
				cancel()
				if err != nil && !errors.Is(err, context.Canceled) {
					log.Printf("bootstrap: consul session %s renewal stopped: %v", id, err)
				}
			}()
			return session, nil
		},
		acquireTimeout: bootstrapLockAcquireTimeout,
		retryAttempts:  bootstrapLockRetryAttempts,
		retryBaseDelay: bootstrapLockRetryBaseDelay,
		retryMaxDelay:  bootstrapLockRetryMaxDelay,
		sleep:          sleepContext,
		logf:           log.Printf,
	}
}

func sleepContext(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// maintainSession renews before the TTL expires, bounds each renew request so
// it cannot consume the whole TTL, and retries transient failures every second.
func maintainSession(ttl time.Duration, done <-chan struct{}, renew func(context.Context) error) error {
	interval := ttl / 2
	if interval <= 0 {
		interval = time.Millisecond
	}
	lastRenew := time.Now()
	var lastErr error
	for {
		if time.Since(lastRenew) > ttl {
			return lastErr
		}
		timer := time.NewTimer(interval)
		select {
		case <-timer.C:
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			err := renew(ctx)
			cancel()
			if err != nil {
				lastErr = err
				interval = time.Second
				continue
			}
			lastRenew = time.Now()
			interval = ttl / 2
			if interval <= 0 {
				interval = time.Millisecond
			}
		case <-done:
			if !timer.Stop() {
				<-timer.C
			}
			return nil
		}
	}
}

func (m *bootstrapLockManager) logger() func(string, ...interface{}) {
	if m.logf != nil {
		return m.logf
	}
	return log.Printf
}

func (m *bootstrapLockManager) wait(ctx context.Context, attempt int) error {
	if m.sleep != nil {
		return m.sleep(ctx, m.retryDelay(attempt))
	}
	return sleepContext(ctx, m.retryDelay(attempt))
}

func (m *bootstrapLockManager) retryDelay(attempt int) time.Duration {
	base := m.retryBaseDelay
	if base <= 0 {
		base = bootstrapLockRetryBaseDelay
	}
	maxDelay := m.retryMaxDelay
	if maxDelay <= 0 {
		maxDelay = bootstrapLockRetryMaxDelay
	}
	delay := base
	for i := 0; i < attempt; i++ {
		delay *= 2
		if delay >= maxDelay {
			return maxDelay
		}
	}
	return delay
}

func transientConsulError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	if api.IsRetryableError(err) {
		return true
	}
	var statusErr api.StatusError
	if errors.As(err, &statusErr) {
		return statusErr.Code == 429 || statusErr.Code >= 500
	}
	for _, code := range []int{500, 502, 503, 504} {
		if strings.Contains(err.Error(), fmt.Sprintf("Unexpected response code: %d", code)) {
			return true
		}
	}
	var netErr net.Error
	return errors.As(err, &netErr) && (netErr.Timeout() || netErr.Temporary())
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

	attempts := m.retryAttempts
	if attempts <= 0 {
		attempts = bootstrapLockRetryAttempts
	}

	var lastErr error
	for attempt := 0; attempt < attempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("acquiring bootstrap lock: %w", err)
		}

		session, err := m.createSession(ctx, cluster)
		if err != nil {
			lastErr = fmt.Errorf("creating bootstrap lock session: %w", err)
			if !transientConsulError(err) || attempt == attempts-1 {
				return nil, lastErr
			}
			m.logger()("bootstrap: retrying session creation after transient error (attempt %d/%d): %v", attempt+1, attempts, err)
			if waitErr := m.wait(ctx, attempt); waitErr != nil {
				return nil, fmt.Errorf("acquiring bootstrap lock: %w", waitErr)
			}
			continue
		}

		lease, err := m.acquireWithSession(ctx, cluster, owner, session)
		if err == nil {
			return lease, nil
		}
		lastErr = err
		session.Stop()
		if !transientConsulError(err) || attempt == attempts-1 {
			return nil, err
		}
		m.logger()("bootstrap: retrying lock acquisition after transient error (attempt %d/%d): %v", attempt+1, attempts, err)
		if waitErr := m.wait(ctx, attempt); waitErr != nil {
			return nil, fmt.Errorf("acquiring bootstrap lock: %w", waitErr)
		}
	}
	return nil, lastErr
}

func (m *bootstrapLockManager) createSession(ctx context.Context, cluster string) (bootstrapSession, error) {
	if m.newSessionCtx != nil {
		return m.newSessionCtx(ctx, cluster)
	}
	if m.newSession != nil {
		return m.newSession(cluster)
	}
	return nil, fmt.Errorf("bootstrap session factory is not configured")
}

func (m *bootstrapLockManager) acquireWithSession(ctx context.Context, cluster, owner string, session bootstrapSession) (*BootstrapLockLease, error) {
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
		return nil, fmt.Errorf("acquiring bootstrap lock: %w", err)
	}
	if lost == nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, fmt.Errorf("acquiring bootstrap lock: %w", ctxErr)
		}
		return nil, fmt.Errorf("acquiring bootstrap lock: lock is held by another owner")
	}

	return &BootstrapLockLease{
		lock:    lock,
		lost:    combineLostChannels(lost, session.Lost()),
		owner:   owner,
		session: session,
	}, nil
}

func combineLostChannels(primary, secondary <-chan struct{}) <-chan struct{} {
	if secondary == nil {
		return primary
	}
	combined := make(chan struct{})
	go func() {
		select {
		case <-primary:
			close(combined)
		case <-secondary:
			close(combined)
		}
	}()
	return combined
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

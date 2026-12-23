package core

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/KyloRilo/helios/pkg/infra"
	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/model/compute"
	"github.com/KyloRilo/helios/pkg/secret"
)

type LeaderCheck interface {
	IsLeader() bool
}

type StatePersister interface {
	PersistNodeState(nodeName, nodeID string, status compute.Status) error
}

const maxRestarts = 5

type restartRecord struct {
	count    int
	lastTime time.Time
	backoff  time.Duration
}

type HealthMonitor struct {
	core      *CoreService
	interval  time.Duration
	cancel    context.CancelFunc
	leader    LeaderCheck
	persister StatePersister
	mu        sync.Mutex
	graphMu   sync.Locker
	restarts  map[string]*restartRecord
}

func NewHealthMonitor(cs *CoreService, interval time.Duration, opts ...HealthMonitorOption) *HealthMonitor {
	hm := &HealthMonitor{
		core:     cs,
		interval: interval,
		restarts: make(map[string]*restartRecord),
	}
	for _, opt := range opts {
		opt(hm)
	}
	return hm
}

type HealthMonitorOption func(*HealthMonitor)

func WithLeaderCheck(lc LeaderCheck) HealthMonitorOption {
	return func(hm *HealthMonitor) { hm.leader = lc }
}

func WithStatePersister(sp StatePersister) HealthMonitorOption {
	return func(hm *HealthMonitor) { hm.persister = sp }
}

func WithGraphMutex(mu sync.Locker) HealthMonitorOption {
	return func(hm *HealthMonitor) { hm.graphMu = mu }
}

func (hm *HealthMonitor) Start(ctx context.Context) {
	ctx, hm.cancel = context.WithCancel(ctx)
	go hm.loop(ctx)
}

func (hm *HealthMonitor) Stop() {
	if hm.cancel != nil {
		hm.cancel()
	}
}

func (hm *HealthMonitor) loop(ctx context.Context) {
	ticker := time.NewTicker(hm.interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := hm.check(ctx); err != nil {
				log.Printf("health-monitor: check failed: %v", err)
			}
		}
	}
}

func (hm *HealthMonitor) check(ctx context.Context) error {
	if hm.leader != nil && !hm.leader.IsLeader() {
		return nil
	}
	// Normal leaders run the monitor even while degraded, but health must not
	// mutate state until hydration has completed. Legacy/stub cores with an
	// explicit config keep their non-hydrated health-monitor path.
	if hm.core.HydrationRequired() && !hm.core.Hydrated() {
		return nil
	}

	state := hm.core.ResourceState()
	if state == nil {
		return nil
	}

	var errs []error
	for i := range state.Resources {
		rs := &state.Resources[i]
		if rs.Status != model.ResStatusActive || rs.ProviderID == "" {
			continue
		}
		svc := hm.findService(rs.ID.Key())
		if svc == nil {
			continue
		}
		if !compute.RestartPolicy(svc.Restart).IsRestartable() {
			continue
		}
		if hm.isBackedOff(rs.ID.Key()) {
			continue
		}
		if !hm.isNodeHealthy(ctx, rs) {
			log.Printf("health-monitor: node %s unhealthy, restarting (policy: %s)", rs.ID.Key(), svc.Restart)
			if err := hm.restartNode(ctx, rs); err != nil {
				errs = append(errs, err)
			}
		}
	}
	if len(errs) > 0 {
		return errors.Join(errs...)
	}
	return nil
}

func (hm *HealthMonitor) isNodeHealthy(ctx context.Context, rs *model.ResourceState) bool {
	if hm.core.healthQuerier != nil {
		entries, err := hm.core.healthQuerier.ServiceHealth(rs.ID.Key())
		if err != nil {
			log.Printf("health-monitor: consul query for %s failed: %v", rs.ID.Key(), err)
			return true
		}
		for _, e := range entries {
			if e.ServiceID == rs.ProviderID && !e.Status.IsHealthy() {
				return false
			}
		}
		return true
	}

	// Fall back to provider inspection
	node := &compute.Node{
		Name: rs.ID.Name,
		Id:   rs.ProviderID,
	}
	obs, err := hm.core.controller.Inspect(ctx, node)
	if err != nil {
		return false
	}
	return obs.Health == model.HealthHealthy
}

func (hm *HealthMonitor) isBackedOff(name string) bool {
	hm.mu.Lock()
	defer hm.mu.Unlock()

	rec, ok := hm.restarts[name]
	if !ok {
		return false
	}
	if rec.count >= maxRestarts {
		return true
	}
	return time.Since(rec.lastTime) < rec.backoff
}

func (hm *HealthMonitor) recordRestart(name string) bool {
	hm.mu.Lock()
	defer hm.mu.Unlock()

	rec, ok := hm.restarts[name]
	if !ok {
		rec = &restartRecord{backoff: hm.interval}
		hm.restarts[name] = rec
	}

	rec.count++
	rec.lastTime = time.Now()

	if rec.count >= maxRestarts {
		log.Printf("health-monitor: node %s hit max restarts (%d), circuit breaker open", name, maxRestarts)
		return false
	}

	rec.backoff = rec.backoff * 2
	if rec.backoff > 5*time.Minute {
		rec.backoff = 5 * time.Minute
	}

	return true
}

// ResetRestarts clears the restart record for a node (e.g. after manual intervention).
func (hm *HealthMonitor) ResetRestarts(name string) {
	hm.mu.Lock()
	defer hm.mu.Unlock()
	delete(hm.restarts, name)
}

func (hm *HealthMonitor) restartNode(ctx context.Context, rs *model.ResourceState) error {
	if !hm.recordRestart(rs.ID.Key()) {
		return nil
	}

	if hm.graphMu != nil {
		hm.graphMu.Lock()
		defer hm.graphMu.Unlock()
	}

	// Deregister old instance
	if hm.core.registrar != nil && rs.ProviderID != "" {
		_ = hm.core.registrar.DeregisterService(rs.ProviderID)
	}

	oldNode := &compute.Node{
		Name:   rs.ID.Name,
		Id:     rs.ProviderID,
		Status: compute.Up,
	}

	if err := hm.core.controller.Stop(ctx, oldNode); err != nil {
		log.Printf("health-monitor: stop %s failed: %v", rs.ID.Name, err)
	}

	oldNode.Status = compute.Down
	oldRemoveErr := hm.core.controller.Remove(ctx, oldNode)
	if oldRemoveErr != nil {
		log.Printf("health-monitor: remove %s failed: %v", rs.ID.Name, oldRemoveErr)
	}

	svc := hm.findService(rs.ID.Key())
	if svc == nil {
		log.Printf("health-monitor: no service config found for %s", rs.ID.Key())
		return fmt.Errorf("no service config found for %s", rs.ID.Key())
	}

	const maxRetries = 3
	networkName := fmt.Sprintf("helios-%s", hm.core.conf.Name)

	var lastErr error
	for attempt := 1; attempt <= maxRetries; attempt++ {
		replacement := NodeFromService(*svc)
		replacement.Networks = append(replacement.Networks, networkName)

		redactor := secret.NewRedactor()
		if err := infra.ResolveNodeSecrets(ctx, hm.core.SecretResolver(), replacement, redactor); err != nil {
			return secret.NewSafeError(fmt.Errorf("resolving restart secrets for %s: %w", rs.ID.Key(), err), redactor)
		}

		id, err := hm.core.controller.Create(ctx, replacement)
		if err != nil {
			lastErr = fmt.Errorf("create (attempt %d): %w", attempt, err)
			log.Printf("health-monitor: %s %v", rs.ID.Key(), lastErr)
			continue
		}
		replacement.Id = id

		if err := hm.core.controller.Start(ctx, replacement); err != nil {
			lastErr = fmt.Errorf("start (attempt %d): %w", attempt, err)
			log.Printf("health-monitor: %s %v", rs.ID.Key(), lastErr)
			_ = hm.core.controller.Remove(ctx, replacement)
			continue
		}

		hm.core.registerNode(replacement)

		// Update resource state
		rs.SetProviderID(replacement.Id)
		rs.Transition(model.ResStatusActive)

		var persistErr error
		if hm.core.resourceStore != nil {
			persistErr = hm.core.persistResourceState()
		}
		if hm.persister != nil {
			if err := hm.persister.PersistNodeState(rs.ID.Key(), rs.ProviderID, compute.Up); err != nil {
				persistErr = errors.Join(persistErr, err)
			}
		}
		if persistErr != nil {
			log.Printf("health-monitor: persist state for %s: %v", rs.ID.Key(), persistErr)
			return persistErr
		}

		log.Printf("health-monitor: node %s restarted successfully (container %s)", rs.ID.Key(), replacement.Id)
		return nil
	}

	log.Printf("health-monitor: node %s failed all %d restart attempts: %v", rs.ID.Key(), maxRetries, lastErr)
	if oldRemoveErr != nil {
		lastErr = errors.Join(lastErr, fmt.Errorf("removing old container: %w", oldRemoveErr))
	} else {
		rs.SetProviderID("")
	}
	transitionResource(rs, model.ResStatusFailed)
	if err := hm.core.persistResourceState(); err != nil {
		return errors.Join(lastErr, err)
	}
	return lastErr
}

func (hm *HealthMonitor) findService(name string) *model.HService {
	return hm.core.findService(name)
}

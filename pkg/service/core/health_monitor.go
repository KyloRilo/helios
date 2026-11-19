package core

import (
	"context"
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/model/compute"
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
			hm.check(ctx)
		}
	}
}

func (hm *HealthMonitor) check(ctx context.Context) {
	if hm.leader != nil && !hm.leader.IsLeader() {
		return
	}

	g := hm.core.GetGraph()
	if g == nil {
		return
	}

	for _, node := range g.Nodes() {
		if node.Status != compute.Up {
			continue
		}
		if !node.Restart.IsRestartable() {
			continue
		}
		if hm.isBackedOff(node.Name) {
			continue
		}
		if !hm.isNodeHealthy(ctx, node) {
			log.Printf("health-monitor: node %s unhealthy, restarting (policy: %s)", node.Name, node.Restart)
			hm.restartNode(ctx, node)
		}
	}
}

func (hm *HealthMonitor) isNodeHealthy(ctx context.Context, node *compute.Node) bool {
	if hm.core.healthQuerier != nil {
		entries, err := hm.core.healthQuerier.ServiceHealth(node.Name)
		if err != nil {
			log.Printf("health-monitor: consul query for %s failed: %v", node.Name, err)
			return true
		}
		for _, e := range entries {
			if e.ServiceID == node.Id && !e.Status.IsHealthy() {
				return false
			}
		}
		return true
	}

	status, err := hm.core.compCtrl.NodeStatus(ctx, node)
	if err != nil {
		return false
	}
	return status == compute.Up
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

func (hm *HealthMonitor) restartNode(ctx context.Context, node *compute.Node) {
	if !hm.recordRestart(node.Name) {
		return
	}

	if hm.graphMu != nil {
		hm.graphMu.Lock()
		defer hm.graphMu.Unlock()
	}

	hm.core.deregisterNode(node)

	if err := hm.core.compCtrl.StopNode(ctx, node); err != nil {
		log.Printf("health-monitor: stop %s failed: %v", node.Name, err)
	}

	if err := hm.core.compCtrl.RemoveNode(ctx, node); err != nil {
		log.Printf("health-monitor: remove %s failed: %v", node.Name, err)
	}

	svc := hm.findService(node.Name)
	if svc == nil {
		log.Printf("health-monitor: no service config found for %s", node.Name)
		return
	}

	const maxRetries = 3
	networkName := fmt.Sprintf("helios-%s", hm.core.conf.Name)

	var lastErr error
	for attempt := 1; attempt <= maxRetries; attempt++ {
		replacement := NodeFromService(*svc)
		replacement.Networks = append(replacement.Networks, networkName)

		id, err := hm.core.compCtrl.CreateNode(ctx, replacement)
		if err != nil {
			lastErr = fmt.Errorf("create (attempt %d): %w", attempt, err)
			log.Printf("health-monitor: %s %v", node.Name, lastErr)
			continue
		}
		replacement.Id = id

		if err := hm.core.compCtrl.StartNode(ctx, replacement); err != nil {
			lastErr = fmt.Errorf("start (attempt %d): %w", attempt, err)
			log.Printf("health-monitor: %s %v", node.Name, lastErr)
			_ = hm.core.compCtrl.RemoveNode(ctx, replacement)
			continue
		}

		hm.core.registerNode(replacement)

		node.Id = replacement.Id
		node.Status = replacement.Status

		if hm.persister != nil {
			if err := hm.persister.PersistNodeState(node.Name, node.Id, node.Status); err != nil {
				log.Printf("health-monitor: persist state for %s: %v", node.Name, err)
			}
		}

		log.Printf("health-monitor: node %s restarted successfully (container %s)", node.Name, replacement.Id)
		return
	}

	log.Printf("health-monitor: node %s failed all %d restart attempts: %v", node.Name, maxRetries, lastErr)
	node.Status = compute.Error
}

func (hm *HealthMonitor) findService(name string) *model.HService {
	if hm.core.conf == nil {
		return nil
	}
	for i := range hm.core.conf.Services {
		if hm.core.conf.Services[i].Name == name {
			return &hm.core.conf.Services[i]
		}
	}
	return nil
}

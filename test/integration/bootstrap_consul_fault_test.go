package integration

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/KyloRilo/helios/internal/testutil/consul"
	consulCtrl "github.com/KyloRilo/helios/pkg/controller/consul"
	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/model/compute"
	"github.com/KyloRilo/helios/pkg/service/leader"
	"github.com/hashicorp/consul/api"
)

const consulFaultGate = "HELIOS_CONSUL_FAULT_TESTS"

func TestMain(m *testing.M) {
	if os.Getenv(consul.HelperGate) == "1" {
		os.Exit(consul.RunHelperProcess())
	}
	os.Exit(m.Run())
}

func TestHelperProcessBootstrapLock(t *testing.T) {
	if os.Getenv(consul.HelperGate) != "1" {
		return
	}
	os.Exit(consul.RunHelperProcess())
}

func faultConsulTest(t *testing.T, nodes int) (*consul.TestCluster, string, map[string]*api.Client, func()) {
	t.Helper()
	if testing.Short() {
		t.Skip("short mode")
	}
	if os.Getenv(consulFaultGate) != "1" {
		t.Skipf("set %s=1 to run real-Consul fault tests", consulFaultGate)
	}
	consul.ClearAmbientConsulEnv()
	runID := fmt.Sprintf("%d-%d", os.Getpid(), time.Now().UnixNano())
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if err := consul.DockerAvailable(ctx); err != nil {
		t.Fatalf("ENV_SETUP_FAILURE: %v", err)
	}
	cluster, err := consul.StartCluster(ctx, runID, nodes)
	if err != nil {
		t.Fatalf("ENV_SETUP_FAILURE: %v", err)
	}
	clients := make(map[string]*api.Client)
	for node, addr := range cluster.Addrs {
		client, err := consul.APIClient(addr)
		if err != nil {
			_ = cluster.Cleanup(context.Background())
			t.Fatalf("ENV_SETUP_FAILURE: %v", err)
		}
		clients[node] = client
	}
	cleanup := func() {
		if err := consul.CleanupLabelled(context.Background(), runID); err != nil {
			t.Errorf("ENV_CLEANUP_FAILURE: %v", err)
		}
		t.Logf("TIMING run=%s image=%s nodes=%d", runID, cluster.ImageIdentity(), nodes)
	}
	return cluster, runID, clients, cleanup
}

func uniqueCluster(runID, name string) string {
	return "test-" + name + "-" + runID
}

func writeBaseline(t *testing.T, store *consulCtrl.ConsulStateStore, cluster, prefix string, withSingle bool) {
	t.Helper()
	state := &model.ClusterState{
		Cluster: cluster,
		Network: "baseline-" + prefix,
		Nodes:   []model.NodeState{{Name: "node-" + prefix, Id: "id-" + prefix, Status: compute.Up}},
	}
	if err := store.Save(state); err != nil {
		t.Fatalf("baseline cluster/node: %v", err)
	}
	desired := model.NewDesiredState(model.HCluster{Name: cluster, Services: []model.HService{{Name: "svc-" + prefix, Image: "nginx"}}})
	if err := store.SaveDesiredState(desired); err != nil {
		t.Fatalf("baseline desired: %v", err)
	}
	resource := model.NewResourceState(model.ResourceID{Cluster: cluster, Name: "res-" + prefix}, "docker", "container", "rev")
	resource.ProviderID = "provider-" + prefix
	resourceState := &model.ClusterResourceState{ClusterID: model.ClusterID(cluster), ClusterName: cluster, Resources: []model.ResourceState{*resource}}
	if err := store.SaveResourceState(resourceState); err != nil {
		t.Fatalf("baseline resource: %v", err)
	}
	if withSingle {
		single := model.NewResourceState(model.ResourceID{Cluster: cluster, Name: "single-" + prefix}, "docker", "container", "rev")
		single.ProviderID = "provider-single-" + prefix
		if err := store.SaveSingleResourceState(cluster, single); err != nil {
			t.Fatalf("baseline single resource: %v", err)
		}
	}
}

func mutateAll(t *testing.T, store *consulCtrl.ConsulStateStore, cluster, suffix string) error {
	t.Helper()
	var errs []error
	state := &model.ClusterState{
		Cluster: cluster,
		Network: "changed-" + suffix,
		Nodes:   []model.NodeState{{Name: "node-" + suffix, Id: "changed-" + suffix, Status: compute.Down}},
	}
	if err := store.Save(state); err != nil {
		errs = append(errs, fmt.Errorf("cluster/node: %w", err))
	}
	desired := model.NewDesiredState(model.HCluster{Name: cluster, Services: []model.HService{{Name: "svc-" + suffix, Image: "nginx"}}})
	if err := store.SaveDesiredState(desired); err != nil {
		errs = append(errs, fmt.Errorf("desired: %w", err))
	}
	resource := model.NewResourceState(model.ResourceID{Cluster: cluster, Name: "res-" + suffix}, "docker", "container", "rev")
	resource.ProviderID = "changed-" + suffix
	resourceState := &model.ClusterResourceState{ClusterID: model.ClusterID(cluster), ClusterName: cluster, Resources: []model.ResourceState{*resource}}
	if err := store.SaveResourceState(resourceState); err != nil {
		errs = append(errs, fmt.Errorf("resource: %w", err))
	}
	single := model.NewResourceState(model.ResourceID{Cluster: cluster, Name: "single-" + suffix}, "docker", "container", "rev")
	if err := store.SaveSingleResourceState(cluster, single); err != nil {
		errs = append(errs, fmt.Errorf("single resource: %w", err))
	}
	return errors.Join(errs...)
}

type rawState struct {
	clusterIndex  uint64
	clusterValue  string
	nodeIndex     uint64
	nodeValue     string
	desiredIndex  uint64
	desiredValue  string
	resourceIndex uint64
	resourceValue string
	singleIndex   uint64
	singleValue   string
}

func readRaw(client *api.Client, cluster, nodeName, singleName string) (rawState, error) {
	raw := rawState{}
	var err error
	if raw.clusterIndex, raw.clusterValue, err = rawKV(client, "helios/clusters/"+cluster+"/state"); err != nil {
		return raw, err
	}
	if raw.nodeIndex, raw.nodeValue, err = rawKV(client, "helios/clusters/"+cluster+"/nodes/"+nodeName); err != nil {
		return raw, err
	}
	if raw.desiredIndex, raw.desiredValue, err = rawKV(client, "helios/clusters/"+cluster+"/desired/current"); err != nil {
		return raw, err
	}
	if raw.resourceIndex, raw.resourceValue, err = rawKV(client, "helios/clusters/"+cluster+"/resources/state"); err != nil {
		return raw, err
	}
	if raw.singleIndex, raw.singleValue, err = rawKV(client, "helios/clusters/"+cluster+"/resources/items/"+singleName); err != nil {
		return raw, err
	}
	return raw, nil
}

func rawKV(client *api.Client, key string) (uint64, string, error) {
	idx, value, err := consul.KVModifyIndex(context.Background(), client, key)
	return idx, string(value), err
}

func requireRawUnchanged(t *testing.T, before, after rawState) {
	t.Helper()
	if before != after {
		t.Fatalf("PRODUCT_FAILURE: raw state changed after lease loss\nbefore=%+v\nafter=%+v", before, after)
	}
}

func waitRawBaseline(t *testing.T, client *api.Client, cluster, nodeName, singleName string, timeout time.Duration) rawState {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		raw, err := readRaw(client, cluster, nodeName, singleName)
		if err == nil && raw.clusterIndex != 0 && raw.nodeIndex != 0 && raw.desiredIndex != 0 && raw.resourceIndex != 0 && raw.singleIndex != 0 {
			return raw
		}
		if time.Now().After(deadline) {
			t.Fatalf("ENV_SETUP_FAILURE: baseline did not replicate: %+v (err=%v)", raw, err)
		}
		time.Sleep(250 * time.Millisecond)
	}
}

func requireLost(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		t.Fatal("PRODUCT_FAILURE: expected ErrBootstrapLockLost, got nil")
	}
	if !errors.Is(err, consulCtrl.ErrBootstrapLockLost) {
		t.Fatalf("PRODUCT_FAILURE: expected ErrBootstrapLockLost, got %v", err)
	}
}

func waitLost(t *testing.T, ch <-chan struct{}, limit time.Duration) time.Duration {
	t.Helper()
	start := time.Now()
	select {
	case <-ch:
		return time.Since(start)
	case <-time.After(limit):
		t.Fatalf("PRODUCT_FAILURE: lease not lost within %s", limit)
	}
	return 0
}

func waitSessionGone(t *testing.T, client *api.Client, id string, limit time.Duration) time.Duration {
	t.Helper()
	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	if err := consul.WaitSessionGone(ctx, client, id); err != nil {
		t.Fatalf("ENV_SETUP_FAILURE: session %s did not disappear within %s: %v", id, limit, err)
	}
	return time.Since(start)
}

func waitReplacement(t *testing.T, ctrl *consulCtrl.ConsulController, cluster string, limit time.Duration) (*consulCtrl.BootstrapLockLease, time.Duration) {
	t.Helper()
	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	lease, err := ctrl.AcquireBootstrapLock(ctx, cluster, "replacement")
	if err != nil {
		t.Fatalf("PRODUCT_FAILURE: replacement could not acquire: %v", err)
	}
	return lease, time.Since(start)
}

func TestBootstrapConsulLatencyAndRenewal(t *testing.T) {
	cluster, runID, clients, cleanup := faultConsulTest(t, 3)
	defer cleanup()
	_ = clients
	lockCluster := uniqueCluster(runID, "latency")
	direct := cluster.Addrs[cluster.Nodes[0]]
	proxy, err := consul.NewFaultProxy(direct)
	if err != nil {
		t.Fatalf("ENV_SETUP_FAILURE: %v", err)
	}
	defer proxy.Close()
	ctrl, _ := consul.Controller(proxy.URL())
	proxy.SetLatency(250 * time.Millisecond)

	lease, err := ctrl.AcquireBootstrapLock(context.Background(), lockCluster, "healthy")
	if err != nil {
		t.Fatalf("PRODUCT_FAILURE: healthy acquire: %v", err)
	}
	healthyStore, _ := consul.FencedStore(ctrl, lockCluster, lease)
	start := time.Now()
	time.Sleep(9 * time.Second)
	select {
	case <-lease.Lost():
		t.Fatal("PRODUCT_FAILURE: healthy lease lost during 9s renewal hold")
	default:
	}
	writeBaseline(t, healthyStore, lockCluster, "healthy", false)
	if err := lease.Release(); err != nil {
		t.Fatalf("healthy release: %v", err)
	}
	t.Logf("TIMING healthy latency=250ms hold=%s renewal=ok", time.Since(start))

	slowProxy, err := consul.NewFaultProxy(direct)
	if err != nil {
		t.Fatalf("ENV_SETUP_FAILURE: %v", err)
	}
	defer slowProxy.Close()
	slowCluster := uniqueCluster(runID, "slow")
	slowCtrl, _ := consul.Controller(slowProxy.URL())
	slowLease, err := slowCtrl.AcquireBootstrapLock(context.Background(), slowCluster, "slow")
	if err != nil {
		t.Fatalf("PRODUCT_FAILURE: slow acquire: %v", err)
	}
	slowStore, _ := consul.FencedStore(slowCtrl, slowCluster, slowLease)
	writeBaseline(t, slowStore, slowCluster, "slow", true)
	slowProxy.SetLatency(8 * time.Second)
	lost := waitLost(t, slowLease.Lost(), 35*time.Second)
	slowProxy.SetLatency(0)
	oldSession := slowLease.SessionID()
	client := clients[cluster.Nodes[0]]
	waitSessionGone(t, client, oldSession, 15*time.Second)
	before, _ := readRaw(client, slowCluster, "node-slow", "single-slow")
	if err := mutateAll(t, slowStore, slowCluster, "slow"); err == nil {
		t.Fatal("PRODUCT_FAILURE: stale slow owner wrote after lease loss")
	} else {
		requireLost(t, err)
	}
	after, _ := readRaw(client, slowCluster, "node-slow", "single-slow")
	requireRawUnchanged(t, before, after)
	t.Logf("TIMING slow latency=8s lost=%s writes=fenced", lost)
}

func TestBootstrapConsulSessionInvalidationFencesAllStateWrites(t *testing.T) {
	cluster, runID, clients, cleanup := faultConsulTest(t, 3)
	defer cleanup()
	lockCluster := uniqueCluster(runID, "invalidate")
	client := clients[cluster.Nodes[0]]
	ctrl, _ := consul.Controller(cluster.Addrs[cluster.Nodes[0]])
	lease, err := ctrl.AcquireBootstrapLock(context.Background(), lockCluster, "owner")
	if err != nil {
		t.Fatalf("PRODUCT_FAILURE: acquire: %v", err)
	}
	store, _ := consul.FencedStore(ctrl, lockCluster, lease)
	writeBaseline(t, store, lockCluster, "invalidated", true)
	before, err := readRaw(client, lockCluster, "node-invalidated", "single-invalidated")
	if err != nil {
		t.Fatalf("baseline raw: %v", err)
	}
	if err := cluster.DestroySession(context.Background(), cluster.Nodes[0], lease.SessionID()); err != nil {
		t.Fatalf("ENV_SETUP_FAILURE: destroy session: %v", err)
	}
	lost := waitLost(t, lease.Lost(), 15*time.Second)
	if err := mutateAll(t, store, lockCluster, "after"); err == nil {
		t.Fatal("PRODUCT_FAILURE: stale owner wrote after invalidation")
	} else {
		requireLost(t, err)
	}
	after, err := readRaw(client, lockCluster, "node-invalidated", "single-invalidated")
	if err != nil {
		t.Fatalf("raw after: %v", err)
	}
	requireRawUnchanged(t, before, after)
	t.Logf("TIMING invalidation lost=%s all-state-fenced=yes", lost)
}

func TestBootstrapConsulPartitionedStaleOwnerCannotWrite(t *testing.T) {
	cluster, runID, clients, cleanup := faultConsulTest(t, 3)
	defer cleanup()
	lockCluster := uniqueCluster(runID, "partition")
	proxy, err := consul.NewFaultProxy(cluster.Addrs[cluster.Nodes[0]])
	if err != nil {
		t.Fatalf("ENV_SETUP_FAILURE: %v", err)
	}
	defer proxy.Close()
	ownerCtrl, _ := consul.Controller(proxy.URL())
	lease, err := ownerCtrl.AcquireBootstrapLock(context.Background(), lockCluster, "owner")
	if err != nil {
		t.Fatalf("PRODUCT_FAILURE: acquire: %v", err)
	}
	store, _ := consul.FencedStore(ownerCtrl, lockCluster, lease)
	writeBaseline(t, store, lockCluster, "before", true)
	client := clients[cluster.Nodes[0]]
	before, _ := readRaw(client, lockCluster, "node-before", "single-before")
	proxy.Block()
	lost := waitLost(t, lease.Lost(), 35*time.Second)
	replacementCtrl, _ := consul.Controller(cluster.Addrs[cluster.Nodes[1]])
	replacement, acquireTime := waitReplacement(t, replacementCtrl, lockCluster, 45*time.Second)
	defer replacement.Release()
	if err := mutateAll(t, store, lockCluster, "blocked"); err == nil {
		t.Fatal("PRODUCT_FAILURE: blocked owner wrote")
	}
	proxy.Heal()
	if err := mutateAll(t, store, lockCluster, "healed"); err == nil {
		t.Fatal("PRODUCT_FAILURE: healed stale owner wrote")
	} else {
		requireLost(t, err)
	}
	after, _ := readRaw(client, lockCluster, "node-before", "single-before")
	requireRawUnchanged(t, before, after)
	replacementStore, _ := consul.FencedStore(replacementCtrl, lockCluster, replacement)
	if err := mutateAll(t, replacementStore, lockCluster, "replacement"); err != nil {
		t.Fatalf("PRODUCT_FAILURE: replacement writes: %v", err)
	}
	t.Logf("TIMING partition lost=%s replacement=%s stale=fenced", lost, acquireTime)
}

func TestBootstrapConsulCrashExpiryAndLockDelayRecovery(t *testing.T) {
	cluster, runID, clients, cleanup := faultConsulTest(t, 3)
	defer cleanup()
	lockCluster := uniqueCluster(runID, "crash")
	addr := cluster.Addrs[cluster.Nodes[0]]
	cmd, helper, err := consul.StartHelperProcess(addr, lockCluster, 15*time.Second)
	if err != nil {
		t.Fatalf("ENV_SETUP_FAILURE: %v", err)
	}
	killAt := time.Now()
	if err := cmd.Process.Kill(); err != nil {
		t.Fatalf("kill helper: %v", err)
	}
	_, _ = cmd.Process.Wait()
	client := clients[cluster.Nodes[0]]
	deadline := time.Now().Add(45 * time.Second)
	for {
		entry, _, err := client.Session().Info(helper.Session, nil)
		if err != nil {
			t.Fatalf("ENV_SETUP_FAILURE: session info: %v", err)
		}
		if entry == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("ENV_SETUP_FAILURE: session not invalidated within 45s")
		}
		time.Sleep(250 * time.Millisecond)
	}
	invalidatedAt := time.Now()
	ctrl, _ := consul.Controller(addr)
	replacement, acquired := waitReplacement(t, ctrl, lockCluster, 45*time.Second)
	defer replacement.Release()
	acquiredAt := time.Now()
	lockDelay := consulCtrl.BootstrapLockSessionLockDelay
	earliest := invalidatedAt.Add(lockDelay - 250*time.Millisecond)
	if acquiredAt.Before(earliest) {
		t.Fatalf("PRODUCT_FAILURE: replacement acquired before lock-delay (acquired=%s invalidated=%s delay=%s)", acquiredAt, invalidatedAt, lockDelay)
	}
	if acquired > 45*time.Second {
		t.Fatalf("PRODUCT_FAILURE: replacement took %s", acquired)
	}
	t.Logf("TIMING crash invalidated=%s replacement=%s lock-delay=%s", invalidatedAt.Sub(killAt), acquired, lockDelay)
}

func TestBootstrapConsulServerFailoverFencesStaleOwner(t *testing.T) {
	cluster, runID, clients, cleanup := faultConsulTest(t, 3)
	defer cleanup()
	lockCluster := uniqueCluster(runID, "failover")
	ctx := context.Background()
	leaderName, err := cluster.LeaderName(ctx)
	if err != nil {
		t.Fatalf("ENV_SETUP_FAILURE: %v", err)
	}
	leaderAddr := cluster.Addrs[leaderName]
	proxy, err := consul.NewFaultProxy(leaderAddr)
	if err != nil {
		t.Fatalf("ENV_SETUP_FAILURE: %v", err)
	}
	defer proxy.Close()
	ownerCtrl, _ := consul.Controller(proxy.URL())
	lease, err := ownerCtrl.AcquireBootstrapLock(ctx, lockCluster, "owner")
	if err != nil {
		t.Fatalf("PRODUCT_FAILURE: acquire: %v", err)
	}
	store, _ := consul.FencedStore(ownerCtrl, lockCluster, lease)
	writeBaseline(t, store, lockCluster, "before", true)
	oldSession := lease.SessionID()

	survivorName := ""
	for _, node := range cluster.Nodes {
		if node != leaderName {
			survivorName = node
			break
		}
	}
	if survivorName == "" {
		t.Fatalf("ENV_SETUP_FAILURE: no survivor")
	}
	before := waitRawBaseline(t, clients[survivorName], lockCluster, "node-before", "single-before", 15*time.Second)

	if err := cluster.StopNode(ctx, leaderName); err != nil {
		t.Fatalf("ENV_SETUP_FAILURE: stop leader: %v", err)
	}
	lost := waitLost(t, lease.Lost(), 40*time.Second)
	leaderCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	newLeader, err := cluster.WaitForLeaderChange(leaderCtx, leaderName)
	if err != nil {
		t.Fatalf("ENV_SETUP_FAILURE: %v", err)
	}
	survivorAddr := cluster.Addrs[survivorName]
	if survivorAddr == "" {
		t.Fatalf("ENV_SETUP_FAILURE: no survivor")
	}
	replacementCtrl, _ := consul.Controller(survivorAddr)
	replacement, acquired := waitReplacement(t, replacementCtrl, lockCluster, 45*time.Second)
	defer replacement.Release()
	if err := mutateAll(t, store, lockCluster, "stale"); err == nil {
		t.Fatal("PRODUCT_FAILURE: old owner wrote after failover")
	}
	oldStoreOnSurvivor, err := consul.StoreForSession(replacementCtrl, lockCluster, oldSession)
	if err != nil {
		t.Fatalf("ENV_SETUP_FAILURE: %v", err)
	}
	if err := mutateAll(t, oldStoreOnSurvivor, lockCluster, "survivor"); err == nil {
		t.Fatal("PRODUCT_FAILURE: stale session wrote to survivor")
	} else {
		requireLost(t, err)
	}
	for _, node := range cluster.Nodes {
		if node == leaderName {
			continue
		}
		after, _ := readRaw(clients[node], lockCluster, "node-before", "single-before")
		requireRawUnchanged(t, before, after)
	}
	t.Logf("TIMING failover leader=%s new=%s lost=%s replacement=%s", leaderName, newLeader, lost, acquired)
}

func TestBootstrapConsulWaiterRecoversAfterExpiry(t *testing.T) {
	cluster, runID, _, cleanup := faultConsulTest(t, 3)
	defer cleanup()
	lockCluster := uniqueCluster(runID, "waiter")
	addr := cluster.Addrs[cluster.Nodes[0]]
	cmd, _, err := consul.StartHelperProcess(addr, lockCluster, 15*time.Second)
	if err != nil {
		t.Fatalf("ENV_SETUP_FAILURE: %v", err)
	}
	start := time.Now()
	_ = cmd.Process.Kill()
	_, _ = cmd.Process.Wait()
	ctrl, err := consul.Controller(addr)
	if err != nil {
		t.Fatalf("ENV_SETUP_FAILURE: %v", err)
	}
	if err := leader.WaitForBootstrapRelease(context.Background(), ctrl, lockCluster, 45*time.Second); err != nil {
		t.Fatalf("PRODUCT_FAILURE: waiter did not recover: %v", err)
	}
	if elapsed := time.Since(start); elapsed >= 45*time.Second {
		t.Fatalf("PRODUCT_FAILURE: waiter recovered too slowly: %s", elapsed)
	} else {
		t.Logf("TIMING waiter recovered=%s", elapsed)
	}
}

func TestBootstrapConsulAcquireRetryClassification(t *testing.T) {
	cluster, runID, _, cleanup := faultConsulTest(t, 1)
	defer cleanup()
	direct := cluster.Addrs[cluster.Nodes[0]]

	t.Run("Session503ThenSuccess", func(t *testing.T) {
		proxy, err := consul.NewFaultProxy(direct)
		if err != nil {
			t.Fatalf("ENV_SETUP_FAILURE: %v", err)
		}
		defer proxy.Close()
		proxy.FailNext("PUT", "/v1/session/create", 503, 2)
		ctrl, _ := consul.Controller(proxy.URL())
		start := time.Now()
		lease, err := ctrl.AcquireBootstrapLock(context.Background(), uniqueCluster(runID, "retry-session"), "retry")
		elapsed := time.Since(start)
		if err != nil {
			t.Fatalf("PRODUCT_FAILURE: %v", err)
		}
		defer lease.Release()
		if got := proxy.RequestCount("PUT", "/v1/session/create"); got != 3 {
			t.Fatalf("PRODUCT_FAILURE: session create requests=%d want 3", got)
		}
		if elapsed < 750*time.Millisecond || elapsed >= 8*time.Second {
			t.Fatalf("TIMING: elapsed=%s", elapsed)
		}
		t.Logf("TIMING session503 elapsed=%s requests=3", elapsed)
	})

	t.Run("Session403Permanent", func(t *testing.T) {
		proxy, err := consul.NewFaultProxy(direct)
		if err != nil {
			t.Fatalf("ENV_SETUP_FAILURE: %v", err)
		}
		defer proxy.Close()
		proxy.FailNext("PUT", "/v1/session/create", 403, 1)
		ctrl, _ := consul.Controller(proxy.URL())
		start := time.Now()
		_, err = ctrl.AcquireBootstrapLock(context.Background(), uniqueCluster(runID, "retry-403"), "permanent")
		elapsed := time.Since(start)
		if err == nil {
			t.Fatal("PRODUCT_FAILURE: expected permanent error")
		}
		if got := proxy.RequestCount("PUT", "/v1/session/create"); got != 1 {
			t.Fatalf("PRODUCT_FAILURE: session create requests=%d want 1", got)
		}
		if elapsed >= 3*time.Second {
			t.Fatalf("TIMING: elapsed=%s", elapsed)
		}
		t.Logf("TIMING session403 elapsed=%s requests=1", elapsed)
	})

	t.Run("Acquire503ThenSuccess", func(t *testing.T) {
		proxy, err := consul.NewFaultProxy(direct)
		if err != nil {
			t.Fatalf("ENV_SETUP_FAILURE: %v", err)
		}
		defer proxy.Close()
		lockCluster := uniqueCluster(runID, "retry-lock")
		proxy.FailNext("PUT", "/v1/kv/helios/bootstrap/"+lockCluster+"/lock", 503, 2)
		ctrl, _ := consul.Controller(proxy.URL())
		start := time.Now()
		lease, err := ctrl.AcquireBootstrapLock(context.Background(), lockCluster, "retry")
		elapsed := time.Since(start)
		if err != nil {
			t.Fatalf("PRODUCT_FAILURE: %v", err)
		}
		defer lease.Release()
		if got := proxy.RequestCount("PUT", "/v1/kv/helios/bootstrap/"+lockCluster+"/lock"); got < 3 {
			t.Fatalf("PRODUCT_FAILURE: acquire requests=%d want >=3", got)
		}
		if elapsed < 750*time.Millisecond || elapsed >= 8*time.Second {
			t.Fatalf("TIMING: elapsed=%s", elapsed)
		}
		t.Logf("TIMING acquire503 elapsed=%s requests=%d", elapsed, proxy.RequestCount("PUT", "/v1/kv/helios/bootstrap/"+lockCluster+"/lock"))
	})

	t.Run("CancelledSessionCreate", func(t *testing.T) {
		proxy, err := consul.NewFaultProxy(direct)
		if err != nil {
			t.Fatalf("ENV_SETUP_FAILURE: %v", err)
		}
		defer proxy.Close()
		proxy.SetLatency(5 * time.Second)
		ctrl, _ := consul.Controller(proxy.URL())
		ctx, cancel := context.WithCancel(context.Background())
		time.AfterFunc(100*time.Millisecond, cancel)
		start := time.Now()
		_, err = ctrl.AcquireBootstrapLock(ctx, uniqueCluster(runID, "retry-cancel"), "cancel")
		elapsed := time.Since(start)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("PRODUCT_FAILURE: expected context.Canceled, got %v", err)
		}
		if got := proxy.RequestCount("PUT", "/v1/session/create"); got != 1 {
			t.Fatalf("PRODUCT_FAILURE: session create requests=%d want 1", got)
		}
		if elapsed >= 3*time.Second {
			t.Fatalf("TIMING: elapsed=%s", elapsed)
		}
		t.Logf("TIMING cancelled elapsed=%s requests=1", elapsed)
	})
}

func TestBootstrapConsulCleanupLeavesNoState(t *testing.T) {
	cluster, runID, clients, cleanup := faultConsulTest(t, 3)
	defer cleanup()
	lockCluster := uniqueCluster(runID, "cleanup")
	client := clients[cluster.Nodes[0]]
	ctrl, _ := consul.Controller(cluster.Addrs[cluster.Nodes[0]])
	lease, err := ctrl.AcquireBootstrapLock(context.Background(), lockCluster, "owner")
	if err != nil {
		t.Fatalf("PRODUCT_FAILURE: acquire: %v", err)
	}
	store, _ := consul.FencedStore(ctrl, lockCluster, lease)
	writeBaseline(t, store, lockCluster, "cleanup", true)
	_ = lease.Release()
	if err := consul.CleanupCluster(context.Background(), client, lockCluster); err != nil {
		t.Fatalf("ENV_CLEANUP_FAILURE: %v", err)
	}
	pairs, _, err := client.KV().List("helios/clusters/"+lockCluster+"/", nil)
	if err != nil {
		t.Fatalf("ENV_CLEANUP_FAILURE: %v", err)
	}
	if len(pairs) != 0 {
		t.Fatalf("ENV_CLEANUP_FAILURE: keys remain: %d", len(pairs))
	}
	sessions, _, err := client.Session().List(nil)
	if err != nil {
		t.Fatalf("ENV_CLEANUP_FAILURE: %v", err)
	}
	for _, session := range sessions {
		if session.Name == "helios-bootstrap-"+lockCluster {
			t.Fatalf("ENV_CLEANUP_FAILURE: session remains: %s", session.ID)
		}
	}
}

func mustJSON(t *testing.T, value interface{}) []byte {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return data
}

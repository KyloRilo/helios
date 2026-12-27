package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"

	heliosRaft "github.com/KyloRilo/helios/pkg/controller/raft"
	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/provider"
	"github.com/KyloRilo/helios/pkg/service/core"
	"github.com/KyloRilo/helios/pkg/service/leader"
)

func main() {
	configPath := flag.String("config", "/helios/config/config.hcl", "Path to leader config HCL")
	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	conf, err := model.ReadLeaderConfigFile(*configPath)
	if err != nil {
		log.Fatalf("failed to read config: %v", err)
	}

	if ok, err := conf.IsValid(); !ok {
		log.Fatalf("invalid config: %v", err)
	}

	if os.Getenv("HELIOS_BOOTSTRAP") == "true" {
		if conf.ManifestPath == "" {
			conf.ManifestPath = "/helios/manifest/cluster.hcl"
		}
		hostname, _ := os.Hostname()
		if hostname != "" {
			conf.Host = hostname
		}
	}

	// Ephemeral bootstrap mode: create all infrastructure from the manifest,
	// then exit. The real leaders will self-organize once the lock is released.
	if conf.ManifestPath != "" {
		l, err := newLeaderService(ctx, conf, nil)
		if err != nil {
			log.Fatalf("failed to create bootstrap leader: %v", err)
		}

		if err := l.Bootstrap(ctx); err != nil {
			log.Fatalf("bootstrap failed: %v", err)
		}

		log.Printf("Bootstrap complete, ephemeral leader exiting")
		return
	}

	// Normal mode: infrastructure already exists, connect to it.
	nodeID := conf.NodeID
	if nodeID == "" {
		nodeID = conf.Name
	}

	raftBind := conf.RaftBind
	if raftBind == "" {
		raftBind = conf.Host + ":6330"
	}

	raftDir := conf.RaftDir
	if raftDir == "" {
		raftDir = "/tmp/helios-raft/" + nodeID
	}

	l, err := newLeaderService(ctx, conf, &heliosRaft.RaftConfig{
		NodeID:  nodeID,
		RaftDir: raftDir,
		Bind:    raftBind,
	})
	if err != nil {
		log.Fatalf("failed to create leader: %v", err)
	}
	defer l.SpinDown()

	// Wait for the ephemeral bootstrap leader to release the lock,
	// then coordinate Raft election among all leaders.
	if err := l.WaitAndOrganize(ctx); err != nil {
		log.Fatalf("failed to self-organize: %v", err)
	}

	// Hydrate before starting the actor/health loop. A failure leaves the
	// process running in degraded mode so status can report the cause, but
	// every mutation and plan remains gated.
	if err := l.Hydrate(ctx); err != nil {
		log.Printf("Leader %s not ready: %v", conf.Name, err)
	}

	if err := l.RecoverAndSpinUp(ctx); err != nil {
		log.Fatalf("failed to recover operation ownership: %v", err)
	}

	if l.Ready() {
		log.Printf("Leader %s started (node_id=%s, raft_bind=%s)",
			conf.Name, nodeID, raftBind)
	} else {
		log.Printf("Leader %s started degraded (node_id=%s, raft_bind=%s)",
			conf.Name, nodeID, raftBind)
	}

	<-ctx.Done()
	log.Println("Shutting down leader")
}

var newProviderRegistry provider.RegistryFactory = provider.NewDefaultRegistry

func newLeaderService(ctx context.Context, conf *model.LeaderConfig, raftCfg *heliosRaft.RaftConfig) (*leader.LeaderService, error) {
	registry, err := provider.NewRegistryFromFactory(ctx, newProviderRegistry)
	if err != nil {
		return nil, err
	}
	retention, err := conf.DesiredStateRetentionPolicy()
	if err != nil {
		return nil, fmt.Errorf("leader retention config: %w", err)
	}
	return leader.NewLeader(ctx, leader.LeaderArgs{
		Conf: conf,
		CoreArgs: core.CoreArgs{
			Conf:                  nil,
			Registry:              registry,
			Expanders:             provider.NewDefaultExpanderRegistry(),
			DesiredStateRetention: retention,
		},
		RaftCfg:   raftCfg,
		Retention: retention,
		WorkerID:  os.Getenv("HELIOS_WORKER_ID"),
	})
}

package main

import (
	"context"
	"flag"
	"log"
	"os"
	"os/signal"

	"github.com/KyloRilo/helios/pkg/controller/actor"
	"github.com/KyloRilo/helios/pkg/controller/consul"
	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/service/worker"
)

func main() {
	configPath := flag.String("config", "/helios/config/config.hcl", "Path to worker config HCL")
	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	conf, err := model.ReadWorkerConfigFile(*configPath)
	if err != nil {
		log.Fatalf("failed to read config: %v", err)
	}
	interval, timeout, err := conf.WorkerTiming()
	if err != nil {
		log.Fatalf("invalid worker timing: %v", err)
	}

	w, err := worker.NewWorker(ctx, worker.WorkerArgs{
		Conf:                  conf,
		AllowedCoordinatorIDs: conf.AllowedCoordinatorIDs,
		HeartbeatInterval:     interval,
		HeartbeatTimeout:      timeout,
		EnableLossMonitor:     true,
	})
	if err != nil {
		log.Fatalf("failed to create worker: %v", err)
	}

	cc, err := consul.NewConsulController()
	if err != nil {
		log.Fatalf("worker: consul init: %v", err)
	}

	consulToken := os.Getenv("CONSUL_HTTP_TOKEN")
	if consulToken != "" {
		cc.SetToken(consulToken)
	}

	clusterName := conf.ClusterName
	if clusterName == "" {
		clusterName = "helios"
	}

	clusterCtrl, err := actor.NewActorSysController(&actor.ClusterConfig{
		Consul:   cc,
		Name:     clusterName,
		Host:     conf.Host,
		Port:     conf.Port,
		SrvcGens: worker.GenServiceMap(w),
	})
	if err != nil {
		log.Fatalf("worker: actor cluster init: %v", err)
	}
	defer clusterCtrl.Shutdown()

	w.SetInstanceID(clusterCtrl.InstanceID())
	clusterCtrl.Start()
	w.StartLossMonitor(interval)
	log.Printf("Worker %s started (cluster=%s)", conf.Name, clusterName)

	<-ctx.Done()
	log.Println("Shutting down worker")
}

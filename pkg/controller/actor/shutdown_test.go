package actor

import (
	"net"
	"testing"

	consulCtrl "github.com/KyloRilo/helios/pkg/controller/consul"
)

func TestClientShutdownSkipsUnstartedGossip(t *testing.T) {
	consulAddr := closedLoopbackAddr(t)
	consul, err := consulCtrl.NewConsulControllerWithAddr(consulAddr)
	if err != nil {
		t.Fatalf("NewConsulControllerWithAddr: %v", err)
	}

	client, err := NewActorClientController(&ClientConfig{
		Consul: consul,
		Name:   "client-shutdown-test",
		Host:   "127.0.0.1",
		Port:   0,
	})
	if err != nil {
		t.Fatalf("NewActorClientController: %v", err)
	}

	client.StartClient()
	client.Shutdown()

	if !client.cluster.ActorSystem.IsStopped() {
		t.Fatal("client shutdown did not stop the actor system")
	}
}

func closedLoopbackAddr(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve loopback address: %v", err)
	}
	addr := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatalf("release loopback address: %v", err)
	}
	return addr
}

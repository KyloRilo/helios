package actor

import (
	"testing"

	consulCtrl "github.com/KyloRilo/helios/pkg/controller/consul"
)

func TestClientShutdownSkipsUnstartedGossip(t *testing.T) {
	// This address is intentionally never dialed: shutdown must not depend on
	// a reachable Consul or any pre-bound test socket.
	consul, err := consulCtrl.NewConsulControllerWithAddr("127.0.0.1:1")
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

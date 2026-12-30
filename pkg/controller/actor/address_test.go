package actor

import (
	"testing"
	"time"

	consulCtrl "github.com/KyloRilo/helios/pkg/controller/consul"
	"github.com/asynkron/protoactor-go/actor"
)

func TestSplitAdvertisedHost(t *testing.T) {
	tests := []struct {
		name     string
		value    string
		bindPort int
		wantHost string
		wantPort int
		wantErr  bool
	}{
		{name: "host with bind port", value: "172.19.0.1", bindPort: 43103, wantHost: "172.19.0.1", wantPort: 43103},
		{name: "host and port", value: "172.19.0.1:43103", bindPort: 1, wantHost: "172.19.0.1", wantPort: 43103},
		{name: "hostname", value: "host.docker.internal", bindPort: 43103, wantHost: "host.docker.internal", wantPort: 43103},
		{name: "ipv6 host", value: "fd00::1", bindPort: 43103, wantHost: "fd00::1", wantPort: 43103},
		{name: "ipv6 host and port", value: "[fd00::1]:43103", bindPort: 1, wantHost: "fd00::1", wantPort: 43103},
		{name: "empty", value: "", bindPort: 43103, wantErr: true},
		{name: "host without port defers to listener", value: "172.19.0.1", wantHost: "172.19.0.1", wantPort: 0},
		{name: "empty port", value: "172.19.0.1:", bindPort: 43103, wantErr: true},
		{name: "invalid port", value: "172.19.0.1:not-a-port", bindPort: 43103, wantErr: true},
		{name: "zero port", value: "172.19.0.1:0", bindPort: 43103, wantErr: true},
		{name: "empty host", value: ":43103", bindPort: 43103, wantErr: true},
		{name: "extra separator", value: "host:12345:extra", bindPort: 43103, wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			host, port, err := splitAdvertisedHost(tc.value, tc.bindPort)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected %q to fail", tc.value)
				}
				return
			}
			if err != nil {
				t.Fatalf("splitAdvertisedHost(%q): %v", tc.value, err)
			}
			if host != tc.wantHost || port != tc.wantPort {
				t.Fatalf("host=%q port=%d, want %q %d", host, port, tc.wantHost, tc.wantPort)
			}
		})
	}
}

func TestActorClientAdvertisesReachableAddress(t *testing.T) {
	consul, err := consulCtrl.NewConsulControllerWithAddr("127.0.0.1:1")
	if err != nil {
		t.Fatalf("NewConsulControllerWithAddr: %v", err)
	}

	client, err := NewActorClientController(&ClientConfig{
		Consul:         consul,
		Name:           "client-advertised-address-test",
		Host:           "127.0.0.1",
		Port:           43103,
		AdvertisedHost: "172.19.0.1",
	})
	if err != nil {
		t.Fatalf("NewActorClientController: %v", err)
	}

	client.StartClient()
	defer client.Shutdown()

	if got := client.cluster.ActorSystem.Address(); got != "172.19.0.1:43103" {
		t.Fatalf("actor system address = %q, want advertised endpoint", got)
	}

	future := actor.NewFuture(client.cluster.ActorSystem, time.Second)
	if got := future.PID().Address; got != "172.19.0.1:43103" {
		t.Fatalf("future PID address = %q, want advertised endpoint", got)
	}
}

func TestActorClientRejectsInvalidAdvertisedAddress(t *testing.T) {
	consul, err := consulCtrl.NewConsulControllerWithAddr("127.0.0.1:1")
	if err != nil {
		t.Fatalf("NewConsulControllerWithAddr: %v", err)
	}

	for _, advertised := range []string{"172.19.0.1:", "172.19.0.1:not-a-port", "host:12345:extra"} {
		if _, err := NewActorClientController(&ClientConfig{
			Consul:         consul,
			Name:           "client-invalid-advertised-address-test",
			Host:           "127.0.0.1",
			AdvertisedHost: advertised,
		}); err == nil {
			t.Fatalf("expected advertised address %q to be rejected", advertised)
		}
	}
}

func TestActorClientAdvertisesBoundAddressByDefault(t *testing.T) {
	consul, err := consulCtrl.NewConsulControllerWithAddr("127.0.0.1:1")
	if err != nil {
		t.Fatalf("NewConsulControllerWithAddr: %v", err)
	}

	client, err := NewActorClientController(&ClientConfig{
		Consul: consul,
		Name:   "client-default-address-test",
		Host:   "127.0.0.1",
		Port:   0,
	})
	if err != nil {
		t.Fatalf("NewActorClientController: %v", err)
	}

	client.StartClient()
	defer client.Shutdown()

	if got := client.cluster.ActorSystem.Address(); got == "" || got == "nonhost" {
		t.Fatalf("actor system address = %q", got)
	}
}

func TestActorClientCompletesAdvertisedHostWithBoundPort(t *testing.T) {
	consul, err := consulCtrl.NewConsulControllerWithAddr("127.0.0.1:1")
	if err != nil {
		t.Fatalf("NewConsulControllerWithAddr: %v", err)
	}

	client, err := NewActorClientController(&ClientConfig{
		Consul:         consul,
		Name:           "client-advertised-host-test",
		Host:           "127.0.0.1",
		Port:           45678,
		AdvertisedHost: "host.docker.internal",
	})
	if err != nil {
		t.Fatalf("NewActorClientController: %v", err)
	}

	client.StartClient()
	defer client.Shutdown()

	if got := client.cluster.ActorSystem.Address(); got != "host.docker.internal:45678" {
		t.Fatalf("actor system address = %q, want advertised host with bound port", got)
	}
}

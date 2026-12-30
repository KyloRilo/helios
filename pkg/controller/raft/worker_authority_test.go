package raft

import (
	"reflect"
	"strings"
	"testing"

	"github.com/KyloRilo/helios/pkg/infra"
)

func TestWorkerResult_HasNoResourceWriterAuthority(t *testing.T) {
	iface := reflect.TypeOf((*infra.WorkerResultCoordinator)(nil)).Elem()
	for i := 0; i < iface.NumMethod(); i++ {
		name := iface.Method(i).Name
		if strings.Contains(name, "ResourceState") || strings.Contains(name, "SaveResource") {
			t.Fatalf("worker result coordinator exposes resource writer method %s", name)
		}
	}
	allowed := map[string]bool{
		"DispatchWorkerTask":      true,
		"ApplyWorkerTaskResult":   true,
		"RecordWorkerObservation": true,
	}
	if iface.NumMethod() != len(allowed) {
		t.Fatalf("worker result coordinator methods = %d, want %d", iface.NumMethod(), len(allowed))
	}
	for name := range allowed {
		if _, ok := iface.MethodByName(name); !ok {
			t.Fatalf("worker result coordinator missing %s", name)
		}
	}
}

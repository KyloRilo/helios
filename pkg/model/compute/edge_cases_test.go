package compute

import (
	"slices"
	"testing"
)

func TestNewNode_ExplicitInitPreserved(t *testing.T) {
	if got := NewNode().Status; got != Ready {
		t.Fatalf("default status = %s, want %s", got, Ready)
	}
	if got := NewNode(WithStatus(Init)).Status; got != Init {
		t.Fatalf("explicit Init became %s", got)
	}
	if got := NewNode(WithStatus(Created)).Status; got != Created {
		t.Fatalf("explicit Created became %s", got)
	}
}

func TestNodeTransitionGuardrailsAreShared(t *testing.T) {
	if !CanPerformLifecycleOperation(ResContainer, Ready, LifecycleCreate) {
		t.Fatal("container create from Ready should be allowed")
	}
	if CanPerformLifecycleOperation(ResContainer, Ready, LifecycleStart) {
		t.Fatal("container start from Ready should be rejected")
	}
	if !CanPerformLifecycleOperation(ResVPC, Created, LifecycleRemove) {
		t.Fatal("vpc remove from Created should be allowed")
	}
	if CanPerformLifecycleOperation(ResVPC, Created, LifecycleStart) {
		t.Fatal("vpc start should be rejected")
	}
	if CanPerformLifecycleOperation(ResVPC, Ready, LifecycleStop) {
		t.Fatal("vpc stop should be rejected")
	}
}

func TestLifecycleStatuses(t *testing.T) {
	cases := []struct {
		name string
		rt   ResourceType
		op   LifecycleOperation
		want []Status
	}{
		{"create full lifecycle", ResContainer, LifecycleCreate, []Status{Ready, Destroyed}},
		{"create only lifecycle", ResVPC, LifecycleCreate, []Status{Ready, Destroyed}},
		{"start full lifecycle", ResContainer, LifecycleStart, []Status{Created, Down}},
		{"start instance", ResInstance, LifecycleStart, []Status{Created, Down}},
		{"start create-only resource", ResVPC, LifecycleStart, nil},
		{"stop full lifecycle", ResContainer, LifecycleStop, []Status{Up}},
		{"stop create-only resource", ResVPC, LifecycleStop, nil},
		{"remove full lifecycle", ResContainer, LifecycleRemove, []Status{Created, Down}},
		{"remove create-only resource", ResVPC, LifecycleRemove, []Status{Created}},
		{"unknown operation", ResContainer, LifecycleOperation("unknown"), nil},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := LifecycleStatuses(tc.rt, tc.op)
			if !slices.Equal(got, tc.want) {
				t.Fatalf("LifecycleStatuses(%q, %q) = %v, want %v", tc.rt, tc.op, got, tc.want)
			}
			for _, status := range allStatuses() {
				want := slices.Contains(tc.want, status)
				if got := CanPerformLifecycleOperation(tc.rt, status, tc.op); got != want {
					t.Fatalf("CanPerformLifecycleOperation(%q, %q, %q) = %v, want %v", tc.rt, status, tc.op, got, want)
				}
			}
		})
	}
}

func TestCanPerformLifecycleOperationRejectsUnknownStatus(t *testing.T) {
	if CanPerformLifecycleOperation(ResContainer, Status("unknown"), LifecycleCreate) {
		t.Fatal("unknown status should not satisfy lifecycle operation")
	}
}

func allStatuses() []Status {
	return []Status{Init, Ready, Created, Updating, Up, Down, Destroyed, Error}
}

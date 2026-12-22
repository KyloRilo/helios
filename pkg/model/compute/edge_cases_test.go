package compute

import "testing"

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

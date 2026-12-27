package infra

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"
)

func testWorkerKey(seed byte) []byte {
	key := make([]byte, 32)
	for i := range key {
		key[i] = seed + byte(i)
	}
	return key
}

func testAuthMessage() WorkerAuthMessage {
	return WorkerAuthMessage{
		ProtocolVersion:       WorkerProtocolVersion,
		MessageKind:           "establish",
		ClusterName:           "cluster-a",
		CoordinatorID:         "leader-a",
		CoordinatorInstance:   "coord-instance-a",
		WorkerID:              "worker-a",
		WorkerInstance:        "worker-instance-a",
		KeyID:                 "0011223344556677",
		Generation:            7,
		EstablishmentSequence: 3,
		HeartbeatSequence:     9,
		DispatchID:            "dispatch-a",
		TaskID:                "task-a",
		OperationID:           "operation-a",
		ResourceName:          "api",
		Action:                "create",
		PayloadSHA256:         "abc123",
		ResultID:              "result-a",
	}
}

func TestWorkerAuth_ProofBindsAllFields(t *testing.T) {
	key, err := NewWorkerCoordinationKey(testWorkerKey(1))
	if err != nil {
		t.Fatal(err)
	}
	msg := testAuthMessage()
	msg.KeyID = key.ID()
	proof, err := SignWorkerMessage(key, msg)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyWorkerMessage(WorkerKeyring{Current: key}, msg, proof); err != nil {
		t.Fatalf("valid proof rejected: %v", err)
	}

	tests := map[string]func(*WorkerAuthMessage){
		"protocol version":       func(m *WorkerAuthMessage) { m.ProtocolVersion++ },
		"message kind":           func(m *WorkerAuthMessage) { m.MessageKind = "heartbeat" },
		"cluster":                func(m *WorkerAuthMessage) { m.ClusterName = "cluster-b" },
		"coordinator id":         func(m *WorkerAuthMessage) { m.CoordinatorID = "leader-b" },
		"coordinator instance":   func(m *WorkerAuthMessage) { m.CoordinatorInstance = "coord-instance-b" },
		"worker id":              func(m *WorkerAuthMessage) { m.WorkerID = "worker-b" },
		"worker instance":        func(m *WorkerAuthMessage) { m.WorkerInstance = "worker-instance-b" },
		"key id":                 func(m *WorkerAuthMessage) { m.KeyID = "8877665544332211" },
		"generation":             func(m *WorkerAuthMessage) { m.Generation++ },
		"establishment sequence": func(m *WorkerAuthMessage) { m.EstablishmentSequence++ },
		"heartbeat sequence":     func(m *WorkerAuthMessage) { m.HeartbeatSequence++ },
		"dispatch id":            func(m *WorkerAuthMessage) { m.DispatchID = "dispatch-b" },
		"task id":                func(m *WorkerAuthMessage) { m.TaskID = "task-b" },
		"operation id":           func(m *WorkerAuthMessage) { m.OperationID = "operation-b" },
		"resource name":          func(m *WorkerAuthMessage) { m.ResourceName = "web" },
		"action":                 func(m *WorkerAuthMessage) { m.Action = "delete" },
		"payload sha256":         func(m *WorkerAuthMessage) { m.PayloadSHA256 = "def456" },
		"result id":              func(m *WorkerAuthMessage) { m.ResultID = "result-b" },
	}
	for name, mutate := range tests {
		t.Run(name, func(t *testing.T) {
			tampered := msg
			mutate(&tampered)
			if err := VerifyWorkerMessage(WorkerKeyring{Current: key}, tampered, proof); err == nil {
				t.Fatalf("tampered %s was accepted", name)
			}
		})
	}
}

func TestWorkerAuth_RejectsTamperedPayload(t *testing.T) {
	key, err := NewWorkerCoordinationKey(testWorkerKey(2))
	if err != nil {
		t.Fatal(err)
	}
	msg := testAuthMessage()
	proof, err := SignWorkerMessage(key, msg)
	if err != nil {
		t.Fatal(err)
	}
	proof = strings.Repeat("00", len(proof)/2)
	if err := VerifyWorkerMessage(WorkerKeyring{Current: key}, msg, proof); err == nil {
		t.Fatal("tampered payload proof was accepted")
	}
}

func TestWorkerAuth_RejectsUnknownKeyID(t *testing.T) {
	key, err := NewWorkerCoordinationKey(testWorkerKey(3))
	if err != nil {
		t.Fatal(err)
	}
	msg := testAuthMessage()
	msg.KeyID = "ffffffffffffffff"
	proof, err := SignWorkerMessage(key, msg)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyWorkerMessage(WorkerKeyring{Current: key}, msg, proof); err != ErrUnknownWorkerKey {
		t.Fatalf("expected ErrUnknownWorkerKey, got %v", err)
	}
}

func TestWorkerAuth_CurrentAndPreviousRotationKeys(t *testing.T) {
	oldKey, err := NewWorkerCoordinationKey(testWorkerKey(4))
	if err != nil {
		t.Fatal(err)
	}
	newKey, err := NewWorkerCoordinationKey(testWorkerKey(5))
	if err != nil {
		t.Fatal(err)
	}
	msg := testAuthMessage()
	msg.KeyID = oldKey.ID()
	proof, err := SignWorkerMessage(oldKey, msg)
	if err != nil {
		t.Fatal(err)
	}

	ring := WorkerKeyring{Current: newKey, Previous: &oldKey}
	if err := VerifyWorkerMessage(ring, msg, proof); err != nil {
		t.Fatalf("previous key should verify during rotation: %v", err)
	}
	if err := VerifyWorkerMessage(WorkerKeyring{Current: newKey}, msg, proof); err != ErrUnknownWorkerKey {
		t.Fatalf("removed previous key should not verify: %v", err)
	}

	msg.KeyID = newKey.ID()
	currentProof, err := SignWorkerMessage(newKey, msg)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyWorkerMessage(ring, msg, currentProof); err != nil {
		t.Fatalf("current key should sign while previous remains for verification: %v", err)
	}
}

func TestWorkerAuth_ErrorsDoNotContainKeyMaterial(t *testing.T) {
	raw := testWorkerKey(6)
	key, err := NewWorkerCoordinationKey(raw)
	if err != nil {
		t.Fatal(err)
	}
	msg := testAuthMessage()
	msg.KeyID = key.ID()
	proof, err := SignWorkerMessage(key, msg)
	if err != nil {
		t.Fatal(err)
	}
	msg.Generation++
	err = VerifyWorkerMessage(WorkerKeyring{Current: key}, msg, proof)
	if err == nil {
		t.Fatal("expected verification error")
	}
	rawHex := hex.EncodeToString(raw)
	rawText := string(raw)
	for _, sensitive := range []string{rawHex, rawText, proof} {
		if sensitive == "" {
			continue
		}
		if strings.Contains(err.Error(), sensitive) {
			t.Fatalf("error leaked key/proof material: %v", err)
		}
	}
	if _, marshaled := err.(interface{ MarshalJSON() ([]byte, error) }); marshaled {
		t.Fatal("auth errors must not expose custom JSON key material")
	}
	encodedKey, _ := key.MarshalJSON()
	if bytes.Contains(encodedKey, raw) {
		t.Fatal("key JSON contains raw key material")
	}
}

func TestWorkerAuth_CanonicalEncodingDeterministic(t *testing.T) {
	msg := testAuthMessage()
	first := CanonicalWorkerAuthBytes(msg)
	second := CanonicalWorkerAuthBytes(msg)
	if !bytes.Equal(first, second) {
		t.Fatal("canonical encoding differs between identical messages")
	}
	clone := msg
	clone.WorkerInstance = "other"
	if bytes.Equal(CanonicalWorkerAuthBytes(clone), first) {
		t.Fatal("canonical encoding did not bind worker instance")
	}
	if bytes.Contains(first, []byte(msg.WorkerInstance)) && !bytes.Contains(first, []byte("worker-instance-a")) {
		t.Fatal("unexpected canonical encoding")
	}
}

func TestWorkerAuth_RejectsShortKey(t *testing.T) {
	if _, err := NewWorkerCoordinationKey(make([]byte, 31)); err != ErrInvalidWorkerKey {
		t.Fatalf("expected ErrInvalidWorkerKey, got %v", err)
	}
}

func TestWorkerKeyID_IsFirstEightSHA256BytesHex(t *testing.T) {
	raw := testWorkerKey(7)
	key, err := NewWorkerCoordinationKey(raw)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	want := hex.EncodeToString(sum[:8])
	if key.ID() != want {
		t.Fatalf("key ID = %q, want %q", key.ID(), want)
	}
}

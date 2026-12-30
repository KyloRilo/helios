package infra

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

const WorkerProtocolVersion uint32 = 1

var (
	ErrInvalidWorkerKey = errors.New("invalid worker coordination key")
	ErrUnknownWorkerKey = errors.New("unknown worker coordination key")
)

// WorkerAuthMessage contains every identity, generation, sequence, and
// payload-binding field covered by the coordinator proof.
type WorkerAuthMessage struct {
	ProtocolVersion       uint32
	MessageKind           string
	ClusterName           string
	CoordinatorID         string
	CoordinatorInstance   string
	WorkerID              string
	WorkerInstance        string
	KeyID                 string
	Generation            uint64
	EstablishmentSequence uint64
	HeartbeatSequence     uint64
	DispatchID            string
	TaskID                string
	OperationID           string
	ResourceName          string
	Action                string
	PayloadSHA256         string
	ResultID              string
}

// WorkerCoordinationKey is raw HMAC key material. It intentionally exposes
// no JSON/text serialization of the secret bytes.
type WorkerCoordinationKey struct {
	raw []byte
	id  string
}

func NewWorkerCoordinationKey(raw []byte) (WorkerCoordinationKey, error) {
	if len(raw) < 32 {
		return WorkerCoordinationKey{}, ErrInvalidWorkerKey
	}
	clone := append([]byte(nil), raw...)
	sum := sha256.Sum256(clone)
	return WorkerCoordinationKey{
		raw: clone,
		id:  hex.EncodeToString(sum[:8]),
	}, nil
}

func (k WorkerCoordinationKey) ID() string { return k.id }

func (k WorkerCoordinationKey) String() string {
	return "WorkerCoordinationKey{key_id=" + k.id + "}"
}

func (k WorkerCoordinationKey) GoString() string {
	return k.String()
}

func (k WorkerCoordinationKey) Format(state fmt.State, verb rune) {
	_, _ = io.WriteString(state, k.String())
}

func (k WorkerCoordinationKey) Equal(other WorkerCoordinationKey) bool {
	return hmac.Equal(k.raw, other.raw)
}

func (k WorkerCoordinationKey) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		KeyID string `json:"key_id"`
	}{KeyID: k.id})
}

// WorkerKeyring verifies with current and, during rotation, previous keys.
type WorkerKeyring struct {
	Current  WorkerCoordinationKey
	Previous *WorkerCoordinationKey
}

func (r WorkerKeyring) keyForID(keyID string) (WorkerCoordinationKey, error) {
	if keyID == "" {
		return WorkerCoordinationKey{}, ErrUnknownWorkerKey
	}
	if r.Current.id != "" && r.Current.id == keyID {
		return r.Current, nil
	}
	if r.Previous != nil && r.Previous.id != "" && r.Previous.id == keyID {
		return *r.Previous, nil
	}
	return WorkerCoordinationKey{}, ErrUnknownWorkerKey
}

func canonicalField(dst []byte, value string) []byte {
	dst = binary.BigEndian.AppendUint64(dst, uint64(len(value)))
	return append(dst, value...)
}

func CanonicalWorkerAuthBytes(msg WorkerAuthMessage) []byte {
	out := make([]byte, 0, 512)
	out = binary.BigEndian.AppendUint32(out, msg.ProtocolVersion)
	out = binary.BigEndian.AppendUint64(out, msg.Generation)
	out = binary.BigEndian.AppendUint64(out, msg.EstablishmentSequence)
	out = binary.BigEndian.AppendUint64(out, msg.HeartbeatSequence)
	for _, field := range []string{
		msg.MessageKind,
		msg.ClusterName,
		msg.CoordinatorID,
		msg.CoordinatorInstance,
		msg.WorkerID,
		msg.WorkerInstance,
		msg.KeyID,
		msg.DispatchID,
		msg.TaskID,
		msg.OperationID,
		msg.ResourceName,
		msg.Action,
		msg.PayloadSHA256,
		msg.ResultID,
	} {
		out = canonicalField(out, field)
	}
	return out
}

func SignWorkerMessage(key WorkerCoordinationKey, msg WorkerAuthMessage) (string, error) {
	if len(key.raw) < 32 || key.id == "" {
		return "", ErrInvalidWorkerKey
	}
	mac := hmac.New(sha256.New, key.raw)
	_, _ = mac.Write(CanonicalWorkerAuthBytes(msg))
	return hex.EncodeToString(mac.Sum(nil)), nil
}

func VerifyWorkerMessage(ring WorkerKeyring, msg WorkerAuthMessage, proof string) error {
	key, err := ring.keyForID(msg.KeyID)
	if err != nil {
		return err
	}
	expected, err := SignWorkerMessage(key, msg)
	if err != nil {
		return err
	}
	provided, err := hex.DecodeString(proof)
	if err != nil {
		return fmt.Errorf("%w: malformed proof", ErrUnknownWorkerKey)
	}
	expectedBytes, _ := hex.DecodeString(expected)
	if !hmac.Equal(provided, expectedBytes) {
		return fmt.Errorf("%w: proof mismatch", ErrUnknownWorkerKey)
	}
	return nil
}

func WorkerPayloadSHA256(payload []byte) string {
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:])
}

// ParseWorkerKeyringFromEnv loads the owner/operator-injected coordination key
// and optional previous key. Empty configuration fails closed for worker
// task/establishment operations. Key material is never logged or serialized.
// Values may be supplied directly as base64 or through a mounted secret file.
func ParseWorkerKeyringFromEnv() (WorkerKeyring, []string, error) {
	current, err := workerKeyMaterial("HELIOS_WORKER_COORDINATION_KEY", "HELIOS_WORKER_COORDINATION_KEY_FILE")
	if err != nil {
		return WorkerKeyring{}, nil, err
	}
	previous, err := workerKeyMaterial("HELIOS_WORKER_COORDINATION_PREVIOUS_KEY", "HELIOS_WORKER_COORDINATION_PREVIOUS_KEY_FILE")
	if err != nil {
		return WorkerKeyring{}, nil, err
	}
	return parseWorkerKeyring(current, previous)
}

func workerKeyMaterial(valueEnv, fileEnv string) ([]byte, error) {
	value := os.Getenv(valueEnv)
	if path := os.Getenv(fileEnv); path != "" {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", fileEnv, err)
		}
		value = strings.TrimSpace(string(data))
	}
	if value == "" {
		return nil, nil
	}
	decoded, err := base64.StdEncoding.DecodeString(value)
	if err != nil {
		return nil, fmt.Errorf("%s: invalid base64 key material", valueEnv)
	}
	return decoded, nil
}

func parseWorkerKeyring(current, previous []byte) (WorkerKeyring, []string, error) {
	if len(current) == 0 {
		return WorkerKeyring{}, nil, nil
	}
	key, err := NewWorkerCoordinationKey(current)
	if err != nil {
		return WorkerKeyring{}, nil, err
	}
	ring := WorkerKeyring{Current: key}
	if len(previous) > 0 {
		old, err := NewWorkerCoordinationKey(previous)
		if err != nil {
			return WorkerKeyring{}, nil, err
		}
		ring.Previous = &old
	}
	return ring, nil, nil
}

// AllowedCoordinatorIDsFromEnv parses the non-secret coordinator allowlist.
func AllowedCoordinatorIDsFromEnv(value string) []string {
	var ids []string
	for _, part := range strings.Split(value, ",") {
		part = strings.TrimSpace(part)
		if part != "" {
			ids = append(ids, part)
		}
	}
	return ids
}

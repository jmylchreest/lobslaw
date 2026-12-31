package turn

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"

	"google.golang.org/protobuf/proto"

	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

// PreparedFingerprint binds approval to all frozen inputs, including redacted credentials.
func PreparedFingerprint(p *pb.PreparedToolCall) (string, error) {
	raw, err := (proto.MarshalOptions{Deterministic: true}).Marshal(p)
	if err != nil {
		return "", fmt.Errorf("encode prepared invocation: %w", err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

// ProjectTaskOperation exposes effective inputs without exposing the private checkpoint.
func ProjectTaskOperation(op *pb.TaskOperation, p *pb.PreparedToolCall) error {
	fingerprint, err := PreparedFingerprint(p)
	if err != nil {
		return err
	}
	op.PreparedFingerprint = fingerprint
	ShowTaskParameters(op, p)
	return nil
}

// ShowTaskParameters fills in the parameters an owner reads before deciding.
func ShowTaskParameters(op *pb.TaskOperation, p *pb.PreparedToolCall) {
	op.Parameters = make(map[string]string, len(p.Params))
	op.HasHiddenParts = false
	// Names are shown as they are, so none are merged.
	for name, value := range p.Params {
		shown, hidden := OwnerParameter(name, value)
		op.Parameters[name] = shown
		op.HasHiddenParts = op.HasHiddenParts || hidden
	}
}

package turn

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"

	"google.golang.org/protobuf/proto"

	"github.com/jmylchreest/lobslaw/internal/logging"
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
	op.Parameters = make(map[string]string, len(p.Params))
	for key, value := range p.Params {
		op.Parameters[logging.SanitizeText(key)] = logging.SanitizeField(key, value)
	}
	return nil
}

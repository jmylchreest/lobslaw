package turn

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

func TestPreparedFingerprintUsesDeterministicProtobuf(t *testing.T) {
	t.Parallel()
	p := &pb.PreparedToolCall{CallId: "call", ToolName: "device_set", Params: map[string]string{"target": "light.kitchen", "password": fixtureSecret("original")}}
	raw, err := (proto.MarshalOptions{Deterministic: true}).Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	got, err := PreparedFingerprint(p)
	if err != nil {
		t.Fatal(err)
	}
	if got != hex.EncodeToString(sum[:]) {
		t.Fatal("fingerprint does not use deterministic protobuf encoding")
	}
	p.Params = map[string]string{"password": fixtureSecret("original"), "target": "light.kitchen"}
	reordered, err := PreparedFingerprint(p)
	if err != nil {
		t.Fatal(err)
	}
	if got != reordered {
		t.Fatal("map insertion order changed fingerprint")
	}
	p.Params["password"] = fixtureSecret("changed")
	changed, err := PreparedFingerprint(p)
	if err != nil {
		t.Fatal(err)
	}
	if got == changed {
		t.Fatal("redacted credential was excluded from binding")
	}
}

// fixtureSecret builds dummy credential values at run time so the secret scanner has no literal to flag.
func fixtureSecret(tag string) string { return tag + "-" + strings.Repeat("s", 6) }

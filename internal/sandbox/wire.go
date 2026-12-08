package sandbox

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
)

// HelperSubcommand is the hidden `lobslaw <sub>` argument that
// dispatches to the reexec sandbox helper. Defined here (rather
// than in the main binary) so callers like Apply and the cmd-line
// dispatch share the same string.
const HelperSubcommand = "sandbox-exec"

// RelaySubcommand is the hidden `lobslaw <sub>` argument for the proxy
// relay the helper starts inside an isolated network namespace.
const RelaySubcommand = "sandbox-relay"

// RelayJVMParam is the egress socket URL parameter that, set to "1" by
// the parent, asks the relay to serve a JVM: Java reads no proxy variables and
// cannot send proxy credentials, so the helper also sets the JVM's proxy
// properties and the relay adds the target's own role credentials to a
// CONNECT that has none. The helper drops the proxy variables from the
// target's environment, so the credentials stay with the relay, and the
// target can reach no host its own role does not allow.
const RelayJVMParam = "jvm"

// RootProbeSubcommand is the hidden `lobslaw <sub>` argument for the
// disposable child PrivateRootWorks builds a private root in.
const RootProbeSubcommand = "sandbox-root-probe"

// PolicyEnvVar is the env variable used to ferry a serialised Policy
// from the parent agent into the sandbox-exec helper child. Chosen
// (rather than argv) so the policy doesn't appear in `ps`.
const PolicyEnvVar = "LOBSLAW_SANDBOX_POLICY"

// EncodePolicy returns the base64(JSON) transport representation of
// p, suitable for assignment to $LOBSLAW_SANDBOX_POLICY. Portable
// across platforms; the decoding side handles non-Linux separately.
func EncodePolicy(p *Policy) (string, error) {
	if p == nil {
		return "", nil
	}
	blob, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(blob), nil
}

// DecodePolicy is the inverse of EncodePolicy. An empty input is
// treated as a zero Policy — helpful for the "dispatch-only" test
// mode where no enforcement is asked for.
func DecodePolicy(raw string) (*Policy, error) {
	if raw == "" {
		return &Policy{}, nil
	}
	blob, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		return nil, fmt.Errorf("decode policy: %w", err)
	}
	var p Policy
	if err := json.Unmarshal(blob, &p); err != nil {
		return nil, fmt.Errorf("unmarshal policy: %w", err)
	}
	return &p, nil
}

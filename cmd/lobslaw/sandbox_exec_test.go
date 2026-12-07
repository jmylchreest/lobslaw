package main

import (
	"strings"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/sandbox"
)

func TestEncodeDecodePolicyRoundTrip(t *testing.T) {
	t.Parallel()
	original := &sandbox.Policy{
		NoNewPrivs:   true,
		AllowedPaths: []string{"/tmp/work"},
		Seccomp:      sandbox.SeccompPolicy{Deny: []string{"ptrace"}},
	}
	encoded, err := sandbox.EncodePolicy(original)
	if err != nil {
		t.Fatal(err)
	}
	if encoded == "" {
		t.Fatal("encode returned empty string for non-nil policy")
	}
	got, err := sandbox.DecodePolicy(encoded)
	if err != nil {
		t.Fatal(err)
	}
	if !got.NoNewPrivs {
		t.Error("NoNewPrivs didn't survive round-trip")
	}
	if len(got.AllowedPaths) != 1 || got.AllowedPaths[0] != "/tmp/work" {
		t.Errorf("AllowedPaths didn't survive: %v", got.AllowedPaths)
	}
	if len(got.Seccomp.Deny) != 1 || got.Seccomp.Deny[0] != "ptrace" {
		t.Errorf("Seccomp didn't survive: %v", got.Seccomp.Deny)
	}
}

func TestDecodePolicyEmptyReturnsZeroPolicy(t *testing.T) {
	t.Parallel()
	p, err := sandbox.DecodePolicy("")
	if err != nil {
		t.Fatal(err)
	}
	if p == nil {
		t.Fatal("should return zero Policy, not nil")
	}
	if p.NoNewPrivs || len(p.AllowedPaths) > 0 {
		t.Errorf("empty input should yield zero Policy; got %+v", *p)
	}
}

func TestDecodePolicyMalformedBase64Errors(t *testing.T) {
	t.Parallel()
	if _, err := sandbox.DecodePolicy("!!!not-base64!!!"); err == nil {
		t.Error("malformed base64 should surface an error")
	}
}

func TestDecodePolicyBase64ButNotJSONErrors(t *testing.T) {
	t.Parallel()
	if _, err := sandbox.DecodePolicy("aGVsbG8gd29ybGQ="); err == nil || !strings.Contains(err.Error(), "unmarshal") {
		t.Errorf("non-JSON base64 should fail with unmarshal error, got %v", err)
	}
}

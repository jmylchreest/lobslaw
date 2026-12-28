package archive

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"filippo.io/age"
)

func fixture() Snapshot {
	return Snapshot{
		Manifest: Manifest{
			SnapshotID:    "test-snapshot",
			CreatedAt:     time.Now().UTC(),
			SourceVersion: "test",
		},
		Records: []Record{
			{
				Kind: "documents",
				ID:   "memory-1",
				Data: json.RawMessage(`{"text":"remember this","owner":"user:alice"}`),
			},
			{
				Kind: "scheduled-tasks",
				ID:   "task-1",
				Data: json.RawMessage(`{"schedule":"0 9 * * *","enabled":true}`),
			},
		},
	}
}

func rewriteArchive(t *testing.T, change func(*tar.Header, []byte) []byte) []byte {
	t.Helper()
	var source, out bytes.Buffer
	if err := Write(&source, fixture()); err != nil {
		t.Fatal(err)
	}
	gz, err := gzip.NewReader(&source)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = gz.Close() }()
	tr := tar.NewReader(gz)
	zipped := gzip.NewWriter(&out)
	tw := tar.NewWriter(zipped)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(tr)
		if err != nil {
			t.Fatal(err)
		}
		data = change(h, data)
		h.Size = int64(len(data))
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := zipped.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func TestArchiveRejectsInvalidSchemaInventoryAndPaths(t *testing.T) {
	changes := map[string]func(*tar.Header, []byte) []byte{
		"schema": func(h *tar.Header, b []byte) []byte {
			if h.Name == manifestName {
				return bytes.Replace(b, []byte(fmt.Sprintf(`"schema_version":%d`, SchemaVersion)), []byte(`"schema_version":999`), 1)
			}
			return b
		},
		"checksum": func(h *tar.Header, b []byte) []byte {
			if h.Name != manifestName {
				return bytes.ReplaceAll(b, []byte("remember"), []byte("modified"))
			}
			return b
		},
		"traversal": func(h *tar.Header, b []byte) []byte {
			if h.Name != manifestName {
				h.Name = "../escape"
			}
			return b
		},
		"symlink": func(h *tar.Header, b []byte) []byte {
			if h.Name != manifestName {
				h.Typeflag = tar.TypeSymlink
				h.Linkname = "/etc/passwd"
				return nil
			}
			return b
		},
		"counts": func(h *tar.Header, b []byte) []byte {
			if h.Name == manifestName {
				return bytes.Replace(b, []byte(`"documents":1`), []byte(`"documents":2`), 1)
			}
			return b
		},
	}
	for name, change := range changes {
		t.Run(name, func(t *testing.T) {
			if _, err := Read(bytes.NewReader(rewriteArchive(t, change))); err == nil {
				t.Fatal("accepted invalid archive")
			}
		})
	}
}

func TestEncryptedRoundTrip(t *testing.T) {
	id, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := Write(&out, fixture(), id.Recipient()); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(out.Bytes(), []byte("remember this")) {
		t.Fatal("plaintext leaked")
	}
	got, err := Read(bytes.NewReader(out.Bytes()), id)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Records) != 2 || got.Manifest.Counts["scheduled-tasks"] != 1 {
		t.Fatalf("unexpected inventory: %+v", got.Manifest)
	}
	if string(got.Records[0].Data) != string(fixture().Records[0].Data) {
		t.Fatal("record content changed")
	}
	if _, err := Read(bytes.NewReader(out.Bytes())); err == nil {
		t.Fatal("encrypted archive accepted without identity")
	}
	for _, n := range []int{1, out.Len() / 2, out.Len() - 1} {
		if _, err := Read(bytes.NewReader(out.Bytes()[:n]), id); err == nil {
			t.Fatalf("accepted truncation at %d", n)
		}
	}
	damaged := bytes.Clone(out.Bytes())
	damaged[len(damaged)-8] ^= 1
	if _, err := Read(bytes.NewReader(damaged), id); err == nil {
		t.Fatal("accepted tampering")
	}
}

func TestArchiveRejectsDuplicateRecordsAndInvalidJSON(t *testing.T) {
	s := fixture()
	s.Records = append(s.Records, s.Records[0])
	if err := Write(&bytes.Buffer{}, s); err == nil {
		t.Fatal("duplicate record accepted")
	}
	s = fixture()
	s.Records[0].Data = json.RawMessage(`broken`)
	if err := Write(&bytes.Buffer{}, s); err == nil {
		t.Fatal("invalid JSON accepted")
	}
}

func TestPlaintextArchiveRoundTripAndTrailingData(t *testing.T) {
	var out bytes.Buffer
	if err := Write(&out, fixture()); err != nil {
		t.Fatal(err)
	}
	if _, err := Read(bytes.NewReader(out.Bytes())); err != nil {
		t.Fatal(err)
	}
	if _, err := Read(bytes.NewReader(append(out.Bytes(), 'x'))); err == nil {
		t.Fatal("trailing data accepted")
	}
}

func TestArchivePreservesStableSourceIdentity(t *testing.T) {
	snapshot := fixture()
	snapshot.Manifest.SourceID = "local-stack"
	var buffer bytes.Buffer
	if err := Write(&buffer, snapshot); err != nil {
		t.Fatal(err)
	}
	restored, err := Read(&buffer)
	if err != nil {
		t.Fatal(err)
	}
	if restored.Manifest.SourceID != "local-stack" {
		t.Fatal("source identity lost")
	}
	if _, err := SourceIdentity(restored.Manifest, "another-stack"); err == nil {
		t.Fatal("accepted conflicting source identity")
	}
	if id, err := SourceIdentity(restored.Manifest, ""); err != nil || id != "local-stack" {
		t.Fatalf("source identity: %q, %v", id, err)
	}
}

func TestSupportsSchemaGovernsImport(t *testing.T) {
	cases := []struct {
		version int
		want    bool
	}{
		{MinSchemaVersion, true},
		{SchemaVersion, true},
		{MinSchemaVersion - 1, false},
		{SchemaVersion + 1, false},
	}
	for _, c := range cases {
		t.Run(fmt.Sprintf("schema %d", c.version), func(t *testing.T) {
			t.Parallel()
			if got := SupportsSchema(c.version); got != c.want {
				t.Fatalf("SupportsSchema(%d) = %v, want %v", c.version, got, c.want)
			}
			data := rewriteArchive(t, func(h *tar.Header, b []byte) []byte {
				if h.Name == manifestName {
					return bytes.Replace(b, []byte(fmt.Sprintf(`"schema_version":%d`, SchemaVersion)), []byte(fmt.Sprintf(`"schema_version":%d`, c.version)), 1)
				}
				return b
			})
			_, err := Read(bytes.NewReader(data))
			if got := err == nil; got != c.want {
				t.Fatalf("Read with schema %d accepted = %v, want %v (err %v)", c.version, got, c.want, err)
			}
			if !c.want {
				requireSchemaDiagnostic(t, err, c.version)
			}
		})
	}
}

func TestWriteEmitsCurrentSchemaVersion(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	if err := Write(&out, fixture()); err != nil {
		t.Fatal(err)
	}
	if _, err := Read(bytes.NewReader(out.Bytes())); err != nil {
		t.Fatal(err)
	}
	// Pin the wire value, not the constant, so bumping the constant alone fails.
	manifest := manifestBytes(t, out.Bytes())
	if !bytes.Contains(manifest, []byte(`"schema_version":3`)) {
		t.Fatalf("manifest does not pin schema_version 3: %s", manifest)
	}
	// Schema 3 is the version gate that keeps pre-local-only builds from importing
	// archives that may carry local-only work: this build must reject any schema
	// newer than the one it writes.
	if err := CheckSchema(SchemaVersion + 1); err == nil {
		t.Fatalf("CheckSchema(%d) accepted a schema newer than this build writes", SchemaVersion+1)
	}
	// A schema 2 archive still reads and upgrades to 3 with every record.
	legacyArchive := rewriteArchive(t, func(h *tar.Header, b []byte) []byte {
		if h.Name == manifestName {
			return bytes.Replace(b, []byte(`"schema_version":3`), []byte(`"schema_version":2`), 1)
		}
		return b
	})
	legacySnap, err := Read(bytes.NewReader(legacyArchive))
	if err != nil {
		t.Fatalf("schema 2 archive rejected: %v", err)
	}
	if legacySnap.Manifest.SchemaVersion != 2 {
		t.Fatalf("schema 2 archive reported schema %d", legacySnap.Manifest.SchemaVersion)
	}
	upgraded, err := Upgrade(t.Context(), legacySnap)
	if err != nil {
		t.Fatalf("schema 2 upgrade failed: %v", err)
	}
	if upgraded.Manifest.SchemaVersion != 3 || len(upgraded.Records) != len(legacySnap.Records) {
		t.Fatalf("schema 2 upgrade produced schema %d with %d records", upgraded.Manifest.SchemaVersion, len(upgraded.Records))
	}
	// A manifest newer than this build is refused, as older builds refuse schema 3.
	if _, err := Read(bytes.NewReader(rewriteArchive(t, func(h *tar.Header, b []byte) []byte {
		if h.Name == manifestName {
			return bytes.Replace(b, []byte(`"schema_version":3`), []byte(`"schema_version":4`), 1)
		}
		return b
	}))); err == nil {
		t.Fatal("a newer-than-this-build manifest was accepted")
	}
}

// manifestBytes returns the raw manifest member of an archive.
func manifestBytes(t *testing.T, data []byte) []byte {
	t.Helper()
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = gz.Close() }()
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if h.Name == manifestName {
			raw, err := io.ReadAll(tr)
			if err != nil {
				t.Fatal(err)
			}
			return raw
		}
	}
	t.Fatal("archive carries no manifest")
	return nil
}

func TestArchiveReadsLegacySchemaWithoutSourceIdentity(t *testing.T) {
	data := rewriteArchive(t, func(h *tar.Header, data []byte) []byte {
		if h.Name == manifestName {
			return bytes.Replace(data, []byte(fmt.Sprintf(`"schema_version":%d`, SchemaVersion)), []byte(`"schema_version":1`), 1)
		}
		return data
	})
	snapshot, err := Read(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Manifest.SchemaVersion != 1 || snapshot.Manifest.SourceID != "" {
		t.Fatal("legacy archive identity changed")
	}
	if id, err := SourceIdentity(snapshot.Manifest, "legacy-local"); err != nil || id != "legacy-local" {
		t.Fatalf("legacy binding: %q, %v", id, err)
	}
}

// requireSchemaDiagnostic checks a refusal names the schema found and the range this build reads.
func requireSchemaDiagnostic(t *testing.T, err error, version int) {
	t.Helper()
	unsupported, ok := errors.AsType[*UnsupportedSchemaError](err)
	if !ok || unsupported.Version != version {
		t.Fatalf("error %v does not report schema %d as unsupported", err, version)
	}
	for _, want := range []string{fmt.Sprintf("schema %d ", version), fmt.Sprintf("schemas %d to %d", MinSchemaVersion, SchemaVersion)} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not mention %q", err, want)
		}
	}
}

// A manifest with a supported schema still fails for its own reason, not as an unsupported schema.
func TestUnsupportedFormatIsNotReportedAsASchema(t *testing.T) {
	data := rewriteArchive(t, func(h *tar.Header, b []byte) []byte {
		if h.Name == manifestName {
			return bytes.Replace(b, []byte(`"format":"`+Format+`"`), []byte(`"format":"something-else"`), 1)
		}
		return b
	})
	_, err := Read(bytes.NewReader(data))
	if err == nil {
		t.Fatal("an archive of another format was accepted")
	}
	if _, ok := errors.AsType[*UnsupportedSchemaError](err); ok {
		t.Fatalf("a format mismatch was reported as a schema problem: %v", err)
	}
}

package legacy

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/store"
)

func TestLargeAttachmentRoundTrip(t *testing.T) {
	if testing.Short() {
		t.Skip("large attachment fixture")
	}
	ctx := context.Background()
	dir := t.TempDir()
	original := filepath.Join(dir, "large fixture.bin")
	file, err := os.Create(original)
	if err != nil {
		t.Fatal(err)
	}
	size := int64(MaxUnpackedTotalSize + 65537)
	if _, err := file.WriteAt([]byte("first payload"), 0); err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteAt([]byte("last payload"), size-int64(len("last payload"))); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	originalHash := hashFile(t, original)
	src := openBackupTestStore(t, filepath.Join(dir, "source.sqlite"))
	added, err := AddAttachment(ctx, src, original)
	if err != nil || added.Bytes != size || added.SHA256 != originalHash {
		t.Fatalf("add: %+v, %v", added, err)
	}
	archive := filepath.Join(dir, "large.linyan")
	if _, err := Export(ctx, src, ExportOptions{OutputPath: archive, Passphrase: "large fixture passphrase"}); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(original); err != nil {
		t.Fatal(err)
	}
	dst := openBackupTestStore(t, filepath.Join(dir, "target.sqlite"))
	result, err := Restore(ctx, dst, archive, RestoreOptions{Passphrase: "large fixture passphrase"})
	if err != nil || result.RestoredAttachments != 1 {
		t.Fatalf("restore: %+v, %v", result, err)
	}
	outDir := t.TempDir()
	out, err := SaveAttachment(ctx, dst, added.ID, outDir)
	if err != nil || hashFile(t, out) != originalHash {
		t.Fatalf("save: %q, %v", out, err)
	}
	if _, err := SaveAttachment(ctx, dst, added.ID, outDir); err == nil {
		t.Fatal("replaced an existing file")
	}
	entries, err := os.ReadDir(outDir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("leftover output files: %v %v", entries, err)
	}
	if _, err := AddAttachment(ctx, dst, outDir); err == nil {
		t.Fatal("added a directory as a file")
	}
	if err := os.Symlink(out, filepath.Join(outDir, "symlink")); err == nil {
		if _, err := AddAttachment(ctx, dst, filepath.Join(outDir, "symlink")); err == nil {
			t.Fatal("added a symlink as a file")
		}
	}
	if _, err := dst.DB().ExecContext(ctx, `UPDATE legacy_attachment_chunks SET data = x'42' WHERE attachment_id = ? AND chunk_number = 0`, added.ID); err != nil {
		t.Fatal(err)
	}
	badArchiveDir := t.TempDir()
	badArchive := filepath.Join(badArchiveDir, "failure.linyan")
	if _, err := Export(ctx, dst, ExportOptions{OutputPath: badArchive}); err == nil {
		t.Fatal("published an archive from corrupt attachment bytes")
	}
	if entries, err := os.ReadDir(badArchiveDir); err != nil || len(entries) != 0 {
		t.Fatalf("failed export left output files: %v %v", entries, err)
	}
	badOut := t.TempDir()
	if _, err := SaveAttachment(ctx, dst, added.ID, badOut); err == nil {
		t.Fatal("saved corrupt bytes")
	}
	entries, err = os.ReadDir(badOut)
	if err != nil || len(entries) != 0 {
		t.Fatalf("failed save left output files: %v %v", entries, err)
	}
}

func TestAttachmentRestoreRejectsLateTamper(t *testing.T) {
	ctx := context.Background()
	src := openBackupTestStore(t, ":memory:")
	dst := openBackupTestStore(t, ":memory:")
	dir := t.TempDir()
	input := filepath.Join(dir, "attachment.txt")
	data := bytes.Repeat([]byte("attachment fixture\n"), 8192)
	if err := os.WriteFile(input, data, 0o600); err != nil {
		t.Fatal(err)
	}
	a, err := AddAttachment(ctx, src, input)
	if err != nil {
		t.Fatal(err)
	}
	if err := src.UpsertMemoryNode(ctx, core.MemoryNode{ID: "attachment-memory", Scope: "personal", Text: "attachment fixture"}); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(dir, "plain.linyan")
	if _, err := Export(ctx, src, ExportOptions{OutputPath: archive, SnapshotID: "attachment-snapshot"}); err != nil {
		t.Fatal(err)
	}
	good, err := os.ReadFile(archive)
	if err != nil {
		t.Fatal(err)
	}
	bad := bytes.Clone(good)
	i := bytes.Index(bad, data)
	if i < 0 {
		t.Fatal("test fixture payload missing")
	}
	bad[i+len(data)-1] ^= 1
	for name, raw := range map[string][]byte{"bad-digest": bad, "extra-data": append(bytes.Clone(good), 1), "missing-trailer": good[:len(good)-1024]} {
		path := filepath.Join(dir, name+".linyan")
		if err := os.WriteFile(path, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Restore(ctx, dst, path, RestoreOptions{}); err == nil {
			t.Fatalf("restored malformed archive %s", name)
		}
	}
	if attachments, err := dst.ListLegacyAttachments(ctx); err != nil || len(attachments) != 0 {
		t.Fatalf("failed restore left attachments: %v %v", attachments, err)
	}
	if ok, err := dst.HasLegacySnapshot(ctx, "attachment-snapshot"); ok || err != nil {
		t.Fatalf("failed restore left snapshot ledger state: %v %v", ok, err)
	}
	if _, err := dst.DB().ExecContext(ctx, `CREATE TRIGGER fail_import BEFORE INSERT ON memory_nodes BEGIN SELECT RAISE(ABORT, 'fixture write failure'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := Restore(ctx, dst, archive, RestoreOptions{}); err == nil {
		t.Fatal("restore accepted a target database write failure")
	}
	if attachments, err := dst.ListLegacyAttachments(ctx); err != nil || len(attachments) != 0 {
		t.Fatalf("target write failure left attachments: %v %v", attachments, err)
	}
	if _, err := dst.DB().ExecContext(ctx, `DROP TRIGGER fail_import`); err != nil {
		t.Fatal(err)
	}
	if _, err := Restore(ctx, dst, archive, RestoreOptions{}); err != nil {
		t.Fatal(err)
	}
	if res, err := Restore(ctx, dst, archive, RestoreOptions{}); err != nil || !res.SkippedReplay || res.RestoredAttachments != 0 {
		t.Fatalf("non-idempotent restore: %+v %v", res, err)
	}
	other := filepath.Join(dir, "other.linyan")
	if _, err := Export(ctx, src, ExportOptions{OutputPath: other}); err != nil {
		t.Fatal(err)
	}
	if res, err := Restore(ctx, dst, other, RestoreOptions{}); err != nil || res.SkippedReplay || res.RestoredAttachments != 0 {
		t.Fatalf("attachment duplication across snapshots: %+v %v", res, err)
	}
	var restored bytes.Buffer
	if err := dst.WriteLegacyAttachment(ctx, a, &restored); err != nil || !bytes.Equal(data, restored.Bytes()) {
		t.Fatalf("wrong restored bytes: %v", err)
	}
}

func TestReadLegacyZIPAndEncryptedWrapper(t *testing.T) {
	var payload bytes.Buffer
	content := []byte("[]")
	sum := sha256.Sum256(content)
	for _, passphrase := range []string{"", "legacy fixture passphrase"} {
		payload.Reset()
		writer := zip.NewWriter(&payload)
		manifest := Manifest{Format: FormatName, FormatVersion: "1.0", SnapshotID: "legacy-fixture", Encrypted: passphrase != "", Files: []ManifestFile{
			{Path: "memory/nodes.json", Bytes: int64(len(content)), SHA256: hex.EncodeToString(sum[:])},
		}}
		manifestWriter, err := writer.Create("manifest.json")
		if err != nil {
			t.Fatal(err)
		}
		if err := json.NewEncoder(manifestWriter).Encode(manifest); err != nil {
			t.Fatal(err)
		}
		entry, err := writer.Create("memory/nodes.json")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := entry.Write(content); err != nil {
			t.Fatal(err)
		}
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
		wrapped, err := encryptPayload(payload.Bytes(), passphrase)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(t.TempDir(), "legacy.linyan")
		if err := os.WriteFile(path, wrapped, 0o600); err != nil {
			t.Fatal(err)
		}
		dst := openBackupTestStore(t, ":memory:")
		if _, err := Restore(context.Background(), dst, path, RestoreOptions{Passphrase: passphrase}); err != nil {
			t.Fatal(err)
		}
		if passphrase != "" {
			if _, err := Inspect(context.Background(), path, "incorrect", nil); !errors.Is(err, ErrWrongPassphrase) {
				t.Fatalf("wrong passphrase: %v", err)
			}
		}
	}
}

func openBackupTestStore(t *testing.T, path string) *store.Store {
	t.Helper()
	st, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func hashFile(t *testing.T, path string) string {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	digest := sha256.New()
	if _, err := io.Copy(digest, file); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(digest.Sum(nil))
}

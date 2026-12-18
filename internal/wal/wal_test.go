package wal

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestWALAppendSealHashAndReplay(t *testing.T) {
	dir := t.TempDir()
	w, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	t0 := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	if err := w.Append("cooldown", t0, map[string]string{"key": "c1:high_cpu"}); err != nil {
		t.Fatalf("Append 1: %v", err)
	}
	if err := w.Append("breach_start", t0.Add(5*time.Second), map[string]string{"kind": "cpu", "id": "c1"}); err != nil {
		t.Fatalf("Append 2: %v", err)
	}

	bytes, recs := w.ActiveSize()
	if bytes <= 0 || recs != 2 {
		t.Fatalf("expected active size > 0 and 2 records, got bytes=%d recs=%d", bytes, recs)
	}

	sealedPath, hash1, err := w.SealActive()
	if err != nil {
		t.Fatalf("SealActive: %v", err)
	}
	if sealedPath == "" || hash1 == "" {
		t.Fatalf("expected non-empty sealedPath and hash, got %q / %q", sealedPath, hash1)
	}

	// Sealing empty active segment should be a no-op.
	emptyPath, emptyHash, err := w.SealActive()
	if err != nil || emptyPath != "" || emptyHash != "" {
		t.Fatalf("expected empty seal to be no-op, got path=%q hash=%q err=%v", emptyPath, emptyHash, err)
	}

	// Hash must be deterministic.
	hash2, err := HashFile(sealedPath)
	if err != nil || hash1 != hash2 {
		t.Fatalf("hash mismatch: %q vs %q (err=%v)", hash1, hash2, err)
	}

	// Simulate process restart: close and reopen WAL, then replay pending segments.
	if err := w.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	w2, err := Open(dir)
	if err != nil {
		t.Fatalf("Reopen: %v", err)
	}
	defer w2.Close()

	var replayed []Record
	if err := w2.ReplayPending(func(r Record) error {
		replayed = append(replayed, r)
		return nil
	}); err != nil {
		t.Fatalf("ReplayPending: %v", err)
	}
	if len(replayed) != 2 {
		t.Fatalf("expected 2 replayed records, got %d", len(replayed))
	}
	if replayed[0].Type != "cooldown" || replayed[1].Type != "breach_start" {
		t.Fatalf("unexpected replayed records: %+v", replayed)
	}

	// Delete reconciled segment.
	if err := w2.DeleteSegment(sealedPath); err != nil {
		t.Fatalf("DeleteSegment: %v", err)
	}
	pending, err := w2.ListPendingSegments()
	if err != nil || len(pending) != 0 {
		t.Fatalf("expected 0 pending segments after delete, got %v (err=%v)", pending, err)
	}
}

func TestReplayToleratesTruncatedLastLine(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "crash.wal.jsonl")
	content := "{\"seq\":1,\"type\":\"cooldown\",\"ts\":\"2026-01-01T12:00:00Z\",\"payload\":{\"k\":\"v\"}}\n{\"seq\":2,\"type\":\"broken"
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	var count int
	if err := ReplayFile(p, func(r Record) error {
		count++
		return nil
	}); err != nil {
		t.Fatalf("ReplayFile should tolerate truncated tail, got: %v", err)
	}
	if count != 1 {
		t.Fatalf("expected 1 valid record, got %d", count)
	}
}

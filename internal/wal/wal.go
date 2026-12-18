package wal

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	segmentExt     = ".wal.jsonl"
	maxScanTokenSz = 4 * 1024 * 1024
)

// Record is a single append-only entry in a WAL segment.
type Record struct {
	Seq       uint64          `json:"seq"`
	Type      string          `json:"type"`
	Timestamp time.Time       `json:"ts"`
	Payload   json.RawMessage `json:"payload"`
}

// WAL manages append-only NDJSON segment files on disk for low-latency state persistence.
type WAL struct {
	dir string

	mu            sync.Mutex
	activeFile    *os.File
	activePath    string
	activeBytes   int64
	activeRecords int64
	seq           uint64
	fileCounter   atomic.Uint64
	closed        bool
}

// Open initializes a WAL directory (<baseDir>/wal) and opens a fresh active segment.
func Open(baseDir string) (*WAL, error) {
	walDir := filepath.Join(baseDir, "wal")
	if err := os.MkdirAll(walDir, 0o700); err != nil {
		return nil, fmt.Errorf("create wal dir: %w", err)
	}
	w := &WAL{dir: walDir}
	if err := w.openNewActiveLocked(); err != nil {
		return nil, err
	}
	return w, nil
}

func (w *WAL) openNewActiveLocked() error {
	n := w.fileCounter.Add(1)
	name := fmt.Sprintf("seg-%020d-%06d%s", time.Now().UTC().UnixNano(), n, segmentExt)
	p := filepath.Join(w.dir, name)
	f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("open wal segment: %w", err)
	}
	w.activeFile = f
	w.activePath = p
	w.activeBytes = 0
	w.activeRecords = 0
	return nil
}

// Append writes a structured record to the active WAL segment without fsyncing on the hot path.
func (w *WAL) Append(recType string, ts time.Time, payload any) error {
	rawPayload, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("marshal wal payload: %w", err)
	}
	if ts.IsZero() {
		ts = time.Now().UTC()
	}

	w.mu.Lock()
	defer w.mu.Unlock()

	if w.closed || w.activeFile == nil {
		return errors.New("wal is closed")
	}

	w.seq++
	rec := Record{
		Seq:       w.seq,
		Type:      recType,
		Timestamp: ts.UTC(),
		Payload:   rawPayload,
	}
	line, err := json.Marshal(rec)
	if err != nil {
		return fmt.Errorf("marshal wal record: %w", err)
	}
	line = append(line, '\n')

	n, err := w.activeFile.Write(line)
	w.activeBytes += int64(n)
	if err != nil {
		return fmt.Errorf("write wal record: %w", err)
	}
	w.activeRecords++
	return nil
}

// ActiveSize returns the number of bytes and records in the currently active segment.
func (w *WAL) ActiveSize() (bytes int64, records int64) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.activeBytes, w.activeRecords
}

// SealActive rotates the active segment if non-empty, syncs it, and returns its path and SHA-256 hash.
// If the active segment has no records, it returns ("", "", nil).
func (w *WAL) SealActive() (sealedPath string, hash string, err error) {
	w.mu.Lock()
	if w.closed || w.activeFile == nil {
		w.mu.Unlock()
		return "", "", errors.New("wal is closed")
	}
	if w.activeRecords == 0 && w.activeBytes == 0 {
		w.mu.Unlock()
		return "", "", nil
	}

	oldFile := w.activeFile
	oldPath := w.activePath

	if err := oldFile.Sync(); err != nil {
		w.mu.Unlock()
		return "", "", fmt.Errorf("sync wal segment: %w", err)
	}
	if err := oldFile.Close(); err != nil {
		w.mu.Unlock()
		return "", "", fmt.Errorf("close wal segment: %w", err)
	}

	if err := w.openNewActiveLocked(); err != nil {
		w.activeFile = nil
		w.activePath = ""
		w.mu.Unlock()
		return "", "", err
	}
	w.mu.Unlock()

	h, err := HashFile(oldPath)
	if err != nil {
		return oldPath, "", err
	}
	return oldPath, h, nil
}

// ListPendingSegments returns all WAL segment paths in the directory except the currently active one, sorted chronologically.
func (w *WAL) ListPendingSegments() ([]string, error) {
	w.mu.Lock()
	active := w.activePath
	w.mu.Unlock()

	entries, err := os.ReadDir(w.dir)
	if err != nil {
		return nil, fmt.Errorf("read wal dir: %w", err)
	}
	var out []string
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), segmentExt) {
			continue
		}
		full := filepath.Join(w.dir, e.Name())
		if full == active {
			continue
		}
		out = append(out, full)
	}
	sort.Strings(out)
	return out, nil
}

// ReplayPending reads all pending (non-active) WAL segments in chronological order.
func (w *WAL) ReplayPending(fn func(Record) error) error {
	paths, err := w.ListPendingSegments()
	if err != nil {
		return err
	}
	for _, p := range paths {
		if err := ReplayFile(p, fn); err != nil {
			return fmt.Errorf("replay %s: %w", filepath.Base(p), err)
		}
	}
	return nil
}

// DeleteSegment removes a reconciled segment file. It refuses to delete the active segment.
func (w *WAL) DeleteSegment(path string) error {
	w.mu.Lock()
	active := w.activePath
	w.mu.Unlock()

	if path == "" || path == active {
		return nil
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// Close syncs and closes the active WAL segment, removing it if it is empty.
func (w *WAL) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.closed {
		return nil
	}
	w.closed = true
	if w.activeFile == nil {
		return nil
	}
	_ = w.activeFile.Sync()
	err := w.activeFile.Close()
	if w.activeRecords == 0 && w.activeBytes == 0 && w.activePath != "" {
		_ = os.Remove(w.activePath)
	}
	w.activeFile = nil
	w.activePath = ""
	return err
}

// HashFile computes the SHA-256 hex digest of a file.
func HashFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("open file for hash: %w", err)
	}
	defer f.Close()

	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", fmt.Errorf("hash file: %w", err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// ReplayFile reads NDJSON records from a segment file, ignoring a truncated trailing line if a crash occurred mid-write.
func ReplayFile(path string, fn func(Record) error) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), maxScanTokenSz)

	var lines [][]byte
	for scanner.Scan() {
		b := strings.TrimSpace(scanner.Text())
		if b == "" {
			continue
		}
		lines = append(lines, []byte(b))
	}
	if err := scanner.Err(); err != nil {
		return fmt.Errorf("scan wal file: %w", err)
	}

	for i, raw := range lines {
		var rec Record
		if err := json.Unmarshal(raw, &rec); err != nil {
			// Tolerate a truncated final line from an abrupt crash.
			if i == len(lines)-1 {
				break
			}
			return fmt.Errorf("corrupt wal record at line %d: %w", i+1, err)
		}
		if err := fn(rec); err != nil {
			return err
		}
	}
	return nil
}

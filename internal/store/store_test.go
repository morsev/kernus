package store

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/morsev/kernus/internal/config"
	"github.com/morsev/kernus/internal/notify"
	"github.com/morsev/kernus/internal/rules"
)

func TestStoreIncidentsAndEncryptedNotifiers(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "kernus.db")
	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer st.Close()

	incID, err := st.SaveIncident(rules.Alert{
		ContainerID:   "cid-1",
		ContainerName: "api",
		HostName:      "vps-1",
		EventType:     "oom_kill",
		Severity:      "critical",
		ExitCode:      137,
		ExitReason:    "oom_killed",
		OOMKilled:     true,
		Summary:       "OOM killed",
		LogLines:      []string{"line 1", "line 2"},
		Timestamp:     time.Now().UTC(),
	})
	if err != nil {
		t.Fatalf("SaveIncident failed: %v", err)
	}

	if err := st.SaveNotificationLog(incID, notify.DeliveryResult{
		NotifierName: "resend-main",
		NotifierType: "resend",
		Status:       "sent",
		SentAt:       time.Now().UTC(),
	}); err != nil {
		t.Fatalf("SaveNotificationLog failed: %v", err)
	}

	items, err := st.ListIncidents(10)
	if err != nil || len(items) != 1 || len(items[0].Deliveries) != 1 || len(items[0].LogLines) != 2 {
		t.Fatalf("unexpected incidents: %+v err=%v", items, err)
	}

	saved, err := st.SaveNotifierConfig(config.NotifierConfig{
		Name:    "my-resend",
		Type:    "resend",
		Enabled: true,
		APIKey:  "re_super_secret",
		From:    "alerts@example.com",
		To:      []string{"dev@example.com"},
	})
	if err != nil {
		t.Fatalf("SaveNotifierConfig failed: %v", err)
	}

	list, err := st.ListNotifierConfigs()
	if err != nil || len(list) != 1 || list[0].APIKey != "re_super_secret" {
		t.Fatalf("expected decrypted notifier config, got %+v err=%v", list, err)
	}

	if err := st.DeleteNotifierConfig(saved.ID); err != nil {
		t.Fatalf("DeleteNotifierConfig failed: %v", err)
	}
}

func TestStoreReconcileWALAndIdempotency(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "kernus.db")
	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer st.Close()

	ts := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	alert := rules.Alert{
		IdempotencyKey: "vps-1:c1:high_cpu:1767268800",
		ContainerID:    "c1",
		ContainerName:  "api",
		HostName:       "vps-1",
		EventType:      "high_cpu",
		Severity:       "warning",
		Summary:        "CPU high",
		Timestamp:      ts,
	}

	// Duplicate SaveIncident with same IdempotencyKey must not create a second row.
	id1, err := st.SaveIncident(alert)
	if err != nil {
		t.Fatalf("SaveIncident 1: %v", err)
	}
	id2, err := st.SaveIncident(alert)
	if err != nil {
		t.Fatalf("SaveIncident 2: %v", err)
	}
	if id1 != id2 {
		t.Fatalf("expected same incident ID on idempotent save, got %q vs %q", id1, id2)
	}

	// ReconcileWAL commits snapshot + pending alert + segment hash.
	pending := rules.Alert{
		IdempotencyKey: "vps-1:c2:crash:1767268810",
		ContainerID:    "c2",
		ContainerName:  "worker",
		HostName:       "vps-1",
		EventType:      "crash",
		Severity:       "critical",
		Summary:        "worker crashed",
		Timestamp:      ts.Add(10 * time.Second),
	}
	snap := []byte(`{"last_alert":{"c1:high_cpu":"2026-01-01T12:00:00Z"}}`)
	already, err := st.ReconcileWAL("hash-abc", "seg-001.wal.jsonl", snap, []rules.Alert{alert, pending})
	if err != nil || already {
		t.Fatalf("ReconcileWAL 1: already=%v err=%v", already, err)
	}

	// Replaying same segment hash must return alreadyDone=true and not duplicate incidents.
	already, err = st.ReconcileWAL("hash-abc", "seg-001.wal.jsonl", snap, []rules.Alert{pending})
	if err != nil || !already {
		t.Fatalf("ReconcileWAL 2: expected already=true, got already=%v err=%v", already, err)
	}

	items, err := st.ListIncidents(10)
	if err != nil || len(items) != 2 {
		t.Fatalf("expected 2 deduplicated incidents, got %d (err=%v)", len(items), err)
	}

	loaded, err := st.LoadEngineState()
	if err != nil || string(loaded) != string(snap) {
		t.Fatalf("LoadEngineState mismatch: got %q err=%v", string(loaded), err)
	}
}

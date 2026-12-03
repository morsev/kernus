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

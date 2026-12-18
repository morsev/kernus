package rules

import (
	"testing"
	"time"

	"github.com/morsev/kernus/internal/agent"
	"github.com/morsev/kernus/internal/config"
	"github.com/morsev/kernus/internal/metrics"
	"github.com/morsev/kernus/internal/wal"
)

func TestEngineOOMAndRecoveryAndForWindow(t *testing.T) {
	cfg := config.Default().Rules
	cfg.CPUPercent.Threshold = 80
	cfg.CPUPercent.For = config.Duration(30 * time.Second)
	cfg.Cooldown = config.Duration(5 * time.Minute)
	cfg.NotifyRecovery = true

	eng := NewEngine("vps-01", cfg)
	t0 := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)

	c1 := agent.ContainerMetric{ID: "c1", Name: "api", Status: "running", Health: "healthy", CPUPercent: 92, MemoryUsed: 100, MemoryLimit: 1000}

	// First cycle: starts CPU breach timer, no alert yet.
	if alerts := eng.Evaluate(t0, []agent.ContainerMetric{c1}, nil, nil); len(alerts) != 0 {
		t.Fatalf("expected 0 alerts before `for` window, got %d", len(alerts))
	}

	// After 35s sustained high CPU: fires high_cpu alert.
	alerts := eng.Evaluate(t0.Add(35*time.Second), []agent.ContainerMetric{c1}, nil, nil)
	if len(alerts) != 1 || alerts[0].EventType != "high_cpu" {
		t.Fatalf("expected high_cpu alert, got %+v", alerts)
	}

	// CPU returns to normal: fires recovery alert.
	c1.CPUPercent = 10
	alerts = eng.Evaluate(t0.Add(50*time.Second), []agent.ContainerMetric{c1}, nil, nil)
	if len(alerts) != 1 || alerts[0].EventType != "recovered" {
		t.Fatalf("expected recovered alert, got %+v", alerts)
	}

	// Container disappears with EventWatcher OOM capture (after 3 empty cycles if list becomes empty,
	// or immediately if another container remains).
	c2 := agent.ContainerMetric{ID: "c2", Name: "db", Status: "running", Health: "healthy"}
	_ = eng.Evaluate(t0.Add(60*time.Second), []agent.ContainerMetric{c1, c2}, nil, nil)

	drainer := func(id string) *agent.CapturedExit {
		if id == "c1" {
			return &agent.CapturedExit{
				ContainerID: "c1", ContainerName: "api",
				ExitCode: 137, OOMKilled: true, ExitReason: "oom_killed",
				LogLines: []string{"fatal error: runtime: out of memory"},
			}
		}
		return nil
	}
	alerts = eng.Evaluate(t0.Add(75*time.Second), []agent.ContainerMetric{c2}, drainer, nil)
	if len(alerts) != 1 || alerts[0].EventType != "oom_kill" || !alerts[0].OOMKilled {
		t.Fatalf("expected oom_kill alert from EventWatcher, got %+v", alerts)
	}
}

func TestEngineLabelOverrideAndHostDisk(t *testing.T) {
	cfg := config.Default().Rules
	cfg.CPUPercent.Threshold = 80
	cfg.CPUPercent.For = 0
	cfg.HostDiskPercent.Enabled = true
	cfg.HostDiskPercent.Threshold = 85
	cfg.HostDiskPercent.For = 0
	cfg.NotifyRecovery = true

	eng := NewEngine("vps-02", cfg)
	t0 := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)

	// Container with CPU 90% would normally trigger 80%, but label raises threshold to 95%.
	c := agent.ContainerMetric{
		ID: "c-lbl", Name: "ml", Status: "running", CPUPercent: 90,
		Labels: map[string]string{"kernus.cpu.threshold": "95"},
	}
	if alerts := eng.Evaluate(t0, []agent.ContainerMetric{c}, nil, nil); len(alerts) != 0 {
		t.Fatalf("expected label override to suppress CPU alert, got %+v", alerts)
	}

	// Host disk at 90% triggers host_disk alert, then recovery at 50%.
	alerts := eng.EvaluateHost(t0, &metrics.Snapshot{DiskUsed: 90, DiskTotal: 100})
	if len(alerts) != 1 || alerts[0].EventType != "host_disk" {
		t.Fatalf("expected host_disk alert, got %+v", alerts)
	}
	alerts = eng.EvaluateHost(t0.Add(time.Minute), &metrics.Snapshot{DiskUsed: 50, DiskTotal: 100})
	if len(alerts) != 1 || alerts[0].EventType != "recovered" {
		t.Fatalf("expected host disk recovery alert, got %+v", alerts)
	}
}

func TestEngineKernusDownLabelWithGraceAndRecovery(t *testing.T) {
	cfg := config.Default().Rules
	cfg.NotifyRecovery = true
	eng := NewEngine("vps-03", cfg)
	t0 := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)

	cCrit := agent.ContainerMetric{
		ID: "pg-1", Name: "postgres", Status: "running",
		Labels: map[string]string{
			"kernus.down":       "true",
			"kernus.down.grace": "30s",
		},
	}
	cKeep := agent.ContainerMetric{ID: "nginx-1", Name: "nginx", Status: "running"}

	_ = eng.Evaluate(t0, []agent.ContainerMetric{cCrit, cKeep}, nil, nil)

	// postgres stops cleanly (exit 0) -> queued for 30s grace period, no immediate alert.
	drainer := func(id string) *agent.CapturedExit {
		if id == "pg-1" {
			return &agent.CapturedExit{ContainerID: "pg-1", ContainerName: "postgres", ExitCode: 0, ExitReason: "clean_stop"}
		}
		return nil
	}
	if alerts := eng.Evaluate(t0.Add(10*time.Second), []agent.ContainerMetric{cKeep}, drainer, nil); len(alerts) != 0 {
		t.Fatalf("expected grace period to hold alert, got %+v", alerts)
	}

	// After 35s still down -> fires container_down alert.
	alerts := eng.Evaluate(t0.Add(45*time.Second), []agent.ContainerMetric{cKeep}, nil, nil)
	if len(alerts) != 1 || alerts[0].EventType != "container_down" {
		t.Fatalf("expected container_down after grace period, got %+v", alerts)
	}

	// New container with same name "postgres" comes back running -> fires recovered alert.
	cCritNew := agent.ContainerMetric{ID: "pg-2", Name: "postgres", Status: "running", Labels: cCrit.Labels}
	alerts = eng.Evaluate(t0.Add(60*time.Second), []agent.ContainerMetric{cCritNew, cKeep}, nil, nil)
	if len(alerts) != 1 || alerts[0].EventType != "recovered" {
		t.Fatalf("expected recovered alert when postgres returns, got %+v", alerts)
	}
}

func TestEngineWALPreservesCooldownAndBreachAcrossRestart(t *testing.T) {
	dir := t.TempDir()
	w1, err := wal.Open(dir)
	if err != nil {
		t.Fatalf("wal.Open: %v", err)
	}

	cfg := config.Default().Rules
	cfg.CPUPercent.Threshold = 80
	cfg.CPUPercent.For = config.Duration(30 * time.Second)
	cfg.Cooldown = config.Duration(10 * time.Minute)
	cfg.NotifyRecovery = true

	eng1 := NewEngine("vps-wal", cfg)
	eng1.SetWAL(w1)

	t0 := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	c1 := agent.ContainerMetric{ID: "c1", Name: "api", Status: "running", CPUPercent: 95}
	c2 := agent.ContainerMetric{ID: "c2", Name: "worker", Status: "running", CPUPercent: 90}

	// Start CPU breach for c1 and c2; c1 fires after 35s, c2 is still at 15s (mid-window).
	if alerts := eng1.Evaluate(t0, []agent.ContainerMetric{c1}, nil, nil); len(alerts) != 0 {
		t.Fatalf("expected 0 alerts at t0, got %d", len(alerts))
	}
	alerts := eng1.Evaluate(t0.Add(35*time.Second), []agent.ContainerMetric{c1, c2}, nil, nil)
	if len(alerts) != 1 || alerts[0].ContainerID != "c1" || alerts[0].IdempotencyKey == "" {
		t.Fatalf("expected c1 high_cpu with IdempotencyKey, got %+v", alerts)
	}

	// Simulate abrupt restart at t0+50s: close w1, open w2, replay pending records into a fresh Engine.
	if err := w1.Close(); err != nil {
		t.Fatalf("w1.Close: %v", err)
	}
	w2, err := wal.Open(dir)
	if err != nil {
		t.Fatalf("wal.Open 2: %v", err)
	}
	defer w2.Close()

	eng2 := NewEngine("vps-wal", cfg)
	restartAt := t0.Add(50 * time.Second)
	if err := w2.ReplayPending(func(rec wal.Record) error {
		return eng2.ApplyWALRecord(rec, restartAt)
	}); err != nil {
		t.Fatalf("ReplayPending: %v", err)
	}
	eng2.SetWAL(w2)

	// At t0+65s (30s since c2 started breaching at t0+35s):
	// - c1 is STILL in 10m cooldown -> MUST NOT fire duplicate alert!
	// - c2 completes its 30s `for` window -> MUST fire high_cpu!
	alerts = eng2.Evaluate(t0.Add(65*time.Second), []agent.ContainerMetric{c1, c2}, nil, nil)
	if len(alerts) != 1 || alerts[0].ContainerID != "c2" || alerts[0].EventType != "high_cpu" {
		t.Fatalf("expected only c2 high_cpu after restart, got %+v", alerts)
	}

	// Snapshot export/restore prunes expired cooldowns while preserving active breach start.
	snap := eng2.ExportSnapshot()
	eng3 := NewEngine("vps-wal", cfg)
	eng3.RestoreSnapshot(snap, t0.Add(20*time.Minute))
	alerts = eng3.Evaluate(t0.Add(20*time.Minute), []agent.ContainerMetric{c1}, nil, nil)
	if len(alerts) != 1 || alerts[0].ContainerID != "c1" || alerts[0].EventType != "high_cpu" {
		t.Fatalf("expected c1 alert after cooldown expired with active breach, got %+v", alerts)
	}
}

func TestEngineHandleCapturedExitAndDaemonRecoveryTruth(t *testing.T) {
	cfg := config.Default().Rules
	cfg.NotifyRecovery = true
	eng := NewEngine("vps-daemon", cfg)

	t0 := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	startedOld := t0.Add(-10 * time.Minute)
	cDown := agent.ContainerMetric{
		ID:           "c1",
		Name:         "api",
		Status:       "running",
		StartedAt:    startedOld,
		RestartCount: 1,
		Labels:       map[string]string{"kernus.down": "true"},
	}
	cOther := agent.ContainerMetric{ID: "c2", Name: "db", Status: "running", StartedAt: startedOld}

	_ = eng.Evaluate(t0, []agent.ContainerMetric{cDown, cOther}, nil, nil)

	// EventWatcher delivers CapturedExit directly via channel -> HandleCapturedExit.
	alerts := eng.HandleCapturedExit(t0.Add(5*time.Second), &agent.CapturedExit{
		ContainerID:   "c1",
		ContainerName: "api",
		ExitCode:      0,
		ExitReason:    "clean_stop",
		LogLines:      []string{"shutting down gracefully"},
	})
	if len(alerts) != 1 || alerts[0].EventType != "container_down" || len(alerts[0].LogLines) != 1 {
		t.Fatalf("expected container_down with logs from HandleCapturedExit, got %+v", alerts)
	}

	// Next polling cycle must NOT emit a duplicate disappearance alert for c1.
	if dup := eng.Evaluate(t0.Add(10*time.Second), []agent.ContainerMetric{cOther}, nil, nil); len(dup) != 0 {
		t.Fatalf("expected 0 duplicate alerts on subsequent poll, got %+v", dup)
	}

	// Stale snapshot with same StartedAt and same RestartCount must NOT emit recovered.
	if stale := eng.Evaluate(t0.Add(15*time.Second), []agent.ContainerMetric{cDown, cOther}, nil, nil); len(stale) != 0 {
		t.Fatalf("expected stale StartedAt/RestartCount NOT to trigger recovered, got %+v", stale)
	}

	// Daemon reports newer StartedAt and incremented RestartCount -> MUST emit recovered.
	cRecovered := cDown
	cRecovered.StartedAt = t0.Add(20 * time.Second)
	cRecovered.RestartCount = 2
	recAlerts := eng.Evaluate(t0.Add(25*time.Second), []agent.ContainerMetric{cRecovered, cOther}, nil, nil)
	if len(recAlerts) != 1 || recAlerts[0].EventType != "recovered" {
		t.Fatalf("expected recovered alert when daemon confirms new StartedAt/RestartCount, got %+v", recAlerts)
	}
}

package docker

import (
	"encoding/binary"
	"testing"
)

func TestParseDockerLogsMultiplexedAndPlain(t *testing.T) {
	msg := []byte("2026-01-01T00:00:00Z hello world\n")
	frame := make([]byte, 8+len(msg))
	frame[0] = 1
	binary.BigEndian.PutUint32(frame[4:8], uint32(len(msg)))
	copy(frame[8:], msg)

	lines := ParseDockerLogs(frame)
	if len(lines) != 1 || lines[0] != "2026-01-01T00:00:00Z hello world" {
		t.Fatalf("unexpected multiplexed parse: %#v", lines)
	}

	plain := ParseDockerLogs([]byte("line1\nline2\r\n"))
	if len(plain) != 2 || plain[0] != "line1" || plain[1] != "line2" {
		t.Fatalf("unexpected plain parse: %#v", plain)
	}
}

func TestClassifyExitReason(t *testing.T) {
	if got := ClassifyExitReason(0, false); got != "clean_stop" {
		t.Fatalf("got %s", got)
	}
	if got := ClassifyExitReason(137, true); got != "oom_killed" {
		t.Fatalf("got %s", got)
	}
	if got := ClassifyExitReason(137, false); got != "force_killed" {
		t.Fatalf("got %s", got)
	}
	if got := ClassifyExitReason(1, false); got != "app_crashed" {
		t.Fatalf("got %s", got)
	}
}

func TestParseStatsMemoryUnderflowProtection(t *testing.T) {
	raw := []byte(`{
		"memory_stats": {
			"usage": 100,
			"limit": 1000,
			"stats": {"cache": 500}
		}
	}`)
	st, err := parseStats(raw)
	if err != nil {
		t.Fatalf("parseStats failed: %v", err)
	}
	if st.Memory.Usage < 0 || st.Memory.Usage != 100 {
		t.Fatalf("expected underflow-safe usage=100, got %d", st.Memory.Usage)
	}
}

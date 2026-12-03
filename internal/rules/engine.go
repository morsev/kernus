package rules

import (
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/morsev/kernus/internal/agent"
	"github.com/morsev/kernus/internal/config"
	"github.com/morsev/kernus/internal/metrics"
)

type Alert struct {
	ID            string    `json:"id"`
	ContainerID   string    `json:"container_id"`
	ContainerName string    `json:"container_name"`
	HostName      string    `json:"host_name"`
	EventType     string    `json:"event_type"` // oom_kill | crash | unhealthy | restart_loop | high_cpu | high_memory | removed | recovered
	Severity      string    `json:"severity"`   // critical | warning | info
	ExitCode      int32     `json:"exit_code"`
	ExitReason    string    `json:"exit_reason"`
	OOMKilled     bool      `json:"oom_killed"`
	Summary       string    `json:"summary"`
	LogLines      []string  `json:"log_lines"`
	CPUPercent    float32   `json:"cpu_percent"`
	MemoryUsed    uint64    `json:"memory_used"`
	MemoryLimit   uint64    `json:"memory_limit"`
	Timestamp     time.Time `json:"timestamp"`
}

// LogFetcher retrieves recent container logs when an alert fires.
type LogFetcher func(containerID string, lines int) []string

// ExitDrainer pops an event-watcher CapturedExit for a container that disappeared.
type ExitDrainer func(containerID string) *agent.CapturedExit

type Engine struct {
	mu       sync.Mutex
	hostName string
	cfg      config.RulesConfig

	prevByID      map[string]agent.ContainerMetric
	emptyCycles   int
	lastAlert     map[string]time.Time   // key: containerID:eventType
	cpuBreachAt   map[string]time.Time   // containerID -> first breach timestamp
	memBreachAt   map[string]time.Time   // containerID -> first breach timestamp
	downPending   map[string]downTrack   // containerID -> pending kernus.down grace tracker
	hostDiskAt    time.Time              // first host disk breach timestamp
	activeBreach  map[string]bool        // key: containerID:eventType (for recovery alerts)
	restartEvents map[string][]time.Time // containerID -> recent restart timestamps
}

type downTrack struct {
	prev      agent.ContainerMetric
	since     time.Time
	grace     time.Duration
	logLines  []string
	exitCode  int32
	exitWhy   string
	oomKilled bool
}

func NewEngine(hostName string, cfg config.RulesConfig) *Engine {
	return &Engine{
		hostName:      hostName,
		cfg:           cfg,
		prevByID:      make(map[string]agent.ContainerMetric),
		lastAlert:     make(map[string]time.Time),
		cpuBreachAt:   make(map[string]time.Time),
		memBreachAt:   make(map[string]time.Time),
		downPending:   make(map[string]downTrack),
		activeBreach:  make(map[string]bool),
		restartEvents: make(map[string][]time.Time),
	}
}

func (e *Engine) UpdateRules(cfg config.RulesConfig) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.cfg = cfg
}

// Evaluate compares the current container snapshot with previous state and returns all alerts to dispatch.
func (e *Engine) Evaluate(now time.Time, containers []agent.ContainerMetric, drain ExitDrainer, fetchLogs LogFetcher) []Alert {
	e.mu.Lock()
	defer e.mu.Unlock()

	const minConfirmedEmptyCycles = 3

	if len(containers) == 0 && len(e.prevByID) == 0 {
		e.emptyCycles = 0
		return nil
	}
	if len(containers) == 0 && len(e.prevByID) > 0 {
		e.emptyCycles++
		if e.emptyCycles < minConfirmedEmptyCycles {
			return nil
		}
	} else {
		e.emptyCycles = 0
	}

	currentByID := make(map[string]agent.ContainerMetric, len(containers))
	for _, c := range containers {
		currentByID[c.ID] = c
	}

	var alerts []Alert

	// 0. Check pending `kernus.down` containers whose grace period elapsed (or recovered by name).
	runningNames := make(map[string]struct{}, len(containers))
	for _, c := range containers {
		if c.Status == "running" {
			runningNames[c.Name] = struct{}{}
		}
	}
	for id, dt := range e.downPending {
		if _, backByName := runningNames[dt.prev.Name]; backByName {
			delete(e.downPending, id)
			continue
		}
		if now.Sub(dt.since) >= dt.grace {
			delete(e.downPending, id)
			if e.canAlert(id, "container_down", now) {
				sev := labelStringOverride(dt.prev.Labels, "kernus.severity", "critical")
				alerts = append(alerts, Alert{
					ContainerID:   dt.prev.ID,
					ContainerName: dt.prev.Name,
					HostName:      e.hostName,
					EventType:     "container_down",
					Severity:      sev,
					ExitCode:      dt.exitCode,
					ExitReason:    dt.exitWhy,
					OOMKilled:     dt.oomKilled,
					Summary:       fmt.Sprintf("Container %s is down (kernus.down=true, %s)", dt.prev.Name, dt.exitWhy),
					LogLines:      dt.logLines,
					MemoryLimit:   dt.prev.MemoryLimit,
					Timestamp:     now,
				})
				e.markAlert(id, "container_down", now)
				e.activeBreach["down:"+dt.prev.Name] = true
			}
		}
	}

	// Notify recovery if a previously `kernus.down` container came back running.
	for name := range runningNames {
		if e.activeBreach["down:"+name] {
			delete(e.activeBreach, "down:"+name)
			if e.cfg.NotifyRecovery {
				alerts = append(alerts, Alert{
					ContainerName: name,
					HostName:      e.hostName,
					EventType:     "recovered",
					Severity:      "info",
					Summary:       fmt.Sprintf("Container %s is back online", name),
					Timestamp:     now,
				})
			}
		}
	}

	// 1. Containers that disappeared since last cycle (die + remove or stopped under running-only scope).
	for _, prev := range e.prevByID {
		if _, exists := currentByID[prev.ID]; exists {
			continue
		}
		var capExit *agent.CapturedExit
		if drain != nil {
			capExit = drain(prev.ID)
		}

		watchDown := labelBool(prev.Labels, "kernus.down")
		downGrace := labelDuration(prev.Labels, "kernus.down.grace", 0)

		alert := Alert{
			ContainerID:   prev.ID,
			ContainerName: prev.Name,
			HostName:      e.hostName,
			Timestamp:     now,
			MemoryLimit:   prev.MemoryLimit,
		}

		if capExit != nil {
			alert.ExitCode = capExit.ExitCode
			alert.OOMKilled = capExit.OOMKilled
			alert.ExitReason = capExit.ExitReason
			alert.LogLines = capExit.LogLines
			if capExit.MemoryLimit > 0 {
				alert.MemoryLimit = capExit.MemoryLimit
			}
			switch {
			case capExit.OOMKilled:
				if !e.cfg.OnOOM && !watchDown {
					continue
				}
				alert.EventType = "oom_kill"
				alert.Severity = labelStringOverride(prev.Labels, "kernus.severity", "critical")
				alert.Summary = fmt.Sprintf("Container %s was OOM killed (exit %d)", prev.Name, capExit.ExitCode)
			case capExit.ExitCode != 0:
				if !e.cfg.OnCrash && !watchDown {
					continue
				}
				alert.EventType = "crash"
				alert.Severity = labelStringOverride(prev.Labels, "kernus.severity", "critical")
				alert.Summary = fmt.Sprintf("Container %s crashed (%s, exit %d)", prev.Name, capExit.ExitReason, capExit.ExitCode)
			default:
				if !watchDown {
					continue
				}
				if downGrace > 0 {
					e.downPending[prev.ID] = downTrack{
						prev: prev, since: now, grace: downGrace,
						logLines: capExit.LogLines, exitCode: capExit.ExitCode, exitWhy: "clean_stop",
					}
					continue
				}
				alert.EventType = "container_down"
				alert.Severity = labelStringOverride(prev.Labels, "kernus.severity", "critical")
				alert.Summary = fmt.Sprintf("Container %s stopped (kernus.down=true, exit 0)", prev.Name)
				e.activeBreach["down:"+prev.Name] = true
			}
		} else {
			var logs []string
			if fetchLogs != nil {
				logs = fetchLogs(prev.ID, 100)
			}
			evType, evReason := InferRemovedFromLogs(logs)
			if evType == "oom_kill" && !e.cfg.OnOOM && !watchDown {
				continue
			}
			if evType == "crash" && !e.cfg.OnCrash && !watchDown {
				continue
			}
			if evType == "removed" {
				if !watchDown {
					continue
				}
				if downGrace > 0 {
					e.downPending[prev.ID] = downTrack{
						prev: prev, since: now, grace: downGrace,
						logLines: logs, exitWhy: "removed",
					}
					continue
				}
				evType = "container_down"
				evReason = "stopped_or_removed"
				e.activeBreach["down:"+prev.Name] = true
			}
			alert.EventType = evType
			alert.ExitReason = evReason
			alert.OOMKilled = evType == "oom_kill"
			alert.Severity = labelStringOverride(prev.Labels, "kernus.severity", "critical")
			alert.LogLines = logs
			alert.Summary = fmt.Sprintf("Container %s disappeared (%s)", prev.Name, evReason)
		}

		e.markAlert(prev.ID, alert.EventType, now)
		alerts = append(alerts, alert)
	}

	// 2. Evaluate currently present containers.
	for _, c := range containers {
		prev, existed := e.prevByID[c.ID]

		// 2a. Transition running -> exited/dead
		if existed && prev.Status == "running" && (c.Status == "exited" || c.Status == "dead") {
			watchDown := labelBool(c.Labels, "kernus.down")
			evType := ""
			severity := labelStringOverride(c.Labels, "kernus.severity", "critical")
			summary := ""
			switch {
			case c.OOMKilled && (e.cfg.OnOOM || watchDown):
				evType = "oom_kill"
				summary = fmt.Sprintf("Container %s was OOM killed (exit %d)", c.Name, c.ExitCode)
			case (c.Status == "dead" || c.ExitCode != 0) && (e.cfg.OnCrash || watchDown):
				evType = "crash"
				summary = fmt.Sprintf("Container %s exited abnormally (%s, exit %d)", c.Name, c.ExitReason, c.ExitCode)
			case watchDown:
				evType = "container_down"
				summary = fmt.Sprintf("Container %s stopped (kernus.down=true, exit %d)", c.Name, c.ExitCode)
				e.activeBreach["down:"+c.Name] = true
			}
			if evType != "" && e.canAlert(c.ID, evType, now) {
				var logs []string
				if fetchLogs != nil {
					logs = fetchLogs(c.ID, 100)
				}
				alerts = append(alerts, Alert{
					ContainerID:   c.ID,
					ContainerName: c.Name,
					HostName:      e.hostName,
					EventType:     evType,
					Severity:      severity,
					ExitCode:      c.ExitCode,
					ExitReason:    c.ExitReason,
					OOMKilled:     c.OOMKilled,
					Summary:       summary,
					LogLines:      logs,
					CPUPercent:    c.CPUPercent,
					MemoryUsed:    c.MemoryUsed,
					MemoryLimit:   c.MemoryLimit,
					Timestamp:     now,
				})
				e.markAlert(c.ID, evType, now)
			}
		}

		// 2b. Unhealthy transition + recovery
		if e.cfg.OnUnhealthy {
			key := c.ID + ":unhealthy"
			if c.Health == "unhealthy" && (!existed || prev.Health != "unhealthy") {
				if e.canAlert(c.ID, "unhealthy", now) {
					var logs []string
					if fetchLogs != nil {
						logs = fetchLogs(c.ID, 50)
					}
					alerts = append(alerts, Alert{
						ContainerID:   c.ID,
						ContainerName: c.Name,
						HostName:      e.hostName,
						EventType:     "unhealthy",
						Severity:      "warning",
						Summary:       fmt.Sprintf("Container %s became unhealthy", c.Name),
						LogLines:      logs,
						CPUPercent:    c.CPUPercent,
						MemoryUsed:    c.MemoryUsed,
						MemoryLimit:   c.MemoryLimit,
						Timestamp:     now,
					})
					e.markAlert(c.ID, "unhealthy", now)
					e.activeBreach[key] = true
				}
			} else if c.Health == "healthy" && e.activeBreach[key] {
				delete(e.activeBreach, key)
				if e.cfg.NotifyRecovery {
					alerts = append(alerts, Alert{
						ContainerID:   c.ID,
						ContainerName: c.Name,
						HostName:      e.hostName,
						EventType:     "recovered",
						Severity:      "info",
						Summary:       fmt.Sprintf("Container %s recovered and is healthy again", c.Name),
						CPUPercent:    c.CPUPercent,
						MemoryUsed:    c.MemoryUsed,
						MemoryLimit:   c.MemoryLimit,
						Timestamp:     now,
					})
				}
			}
		}

		// 2c. Restart loop detection
		if e.cfg.OnRestartLoop.Enabled && existed && c.RestartCount > prev.RestartCount {
			delta := int(c.RestartCount - prev.RestartCount)
			for i := 0; i < delta; i++ {
				e.restartEvents[c.ID] = append(e.restartEvents[c.ID], now)
			}
			window := e.cfg.OnRestartLoop.Window.Std()
			cutoff := now.Add(-window)
			kept := e.restartEvents[c.ID][:0]
			for _, ts := range e.restartEvents[c.ID] {
				if !ts.Before(cutoff) {
					kept = append(kept, ts)
				}
			}
			e.restartEvents[c.ID] = kept

			if len(kept) >= e.cfg.OnRestartLoop.Threshold && e.canAlert(c.ID, "restart_loop", now) {
				var logs []string
				if fetchLogs != nil {
					logs = fetchLogs(c.ID, 100)
				}
				alerts = append(alerts, Alert{
					ContainerID:   c.ID,
					ContainerName: c.Name,
					HostName:      e.hostName,
					EventType:     "restart_loop",
					Severity:      "critical",
					ExitCode:      c.ExitCode,
					ExitReason:    c.ExitReason,
					Summary:       fmt.Sprintf("Container %s restarted %d times within %s", c.Name, len(kept), window),
					LogLines:      logs,
					CPUPercent:    c.CPUPercent,
					MemoryUsed:    c.MemoryUsed,
					MemoryLimit:   c.MemoryLimit,
					Timestamp:     now,
				})
				e.markAlert(c.ID, "restart_loop", now)
			}
		}

		// 2d. High CPU with `for` sustain window + Docker label override + recovery
		if e.cfg.CPUPercent.Enabled && c.Status == "running" {
			threshold := labelFloatOverride(c.Labels, "kernus.cpu.threshold", e.cfg.CPUPercent.Threshold)
			key := c.ID + ":high_cpu"
			if float64(c.CPUPercent) >= threshold {
				first, seen := e.cpuBreachAt[c.ID]
				if !seen {
					e.cpuBreachAt[c.ID] = now
					first = now
				}
				if now.Sub(first) >= e.cfg.CPUPercent.For.Std() && e.canAlert(c.ID, "high_cpu", now) {
					alerts = append(alerts, Alert{
						ContainerID:   c.ID,
						ContainerName: c.Name,
						HostName:      e.hostName,
						EventType:     "high_cpu",
						Severity:      "warning",
						Summary:       fmt.Sprintf("Container %s CPU at %.1f%% (threshold %.0f%%)", c.Name, c.CPUPercent, threshold),
						CPUPercent:    c.CPUPercent,
						MemoryUsed:    c.MemoryUsed,
						MemoryLimit:   c.MemoryLimit,
						Timestamp:     now,
					})
					e.markAlert(c.ID, "high_cpu", now)
					e.activeBreach[key] = true
				}
			} else {
				delete(e.cpuBreachAt, c.ID)
				if e.activeBreach[key] {
					delete(e.activeBreach, key)
					if e.cfg.NotifyRecovery {
						alerts = append(alerts, Alert{
							ContainerID:   c.ID,
							ContainerName: c.Name,
							HostName:      e.hostName,
							EventType:     "recovered",
							Severity:      "info",
							Summary:       fmt.Sprintf("Container %s CPU normalized (%.1f%%)", c.Name, c.CPUPercent),
							CPUPercent:    c.CPUPercent,
							MemoryUsed:    c.MemoryUsed,
							MemoryLimit:   c.MemoryLimit,
							Timestamp:     now,
						})
					}
				}
			}
		}

		// 2e. High Memory with `for` sustain window + Docker label override + recovery
		if e.cfg.MemoryPercent.Enabled && c.Status == "running" && c.MemoryLimit > 0 {
			threshold := labelFloatOverride(c.Labels, "kernus.memory.threshold", e.cfg.MemoryPercent.Threshold)
			key := c.ID + ":high_memory"
			memPct := float64(c.MemoryUsed) / float64(c.MemoryLimit) * 100.0
			if memPct >= threshold {
				first, seen := e.memBreachAt[c.ID]
				if !seen {
					e.memBreachAt[c.ID] = now
					first = now
				}
				if now.Sub(first) >= e.cfg.MemoryPercent.For.Std() && e.canAlert(c.ID, "high_memory", now) {
					alerts = append(alerts, Alert{
						ContainerID:   c.ID,
						ContainerName: c.Name,
						HostName:      e.hostName,
						EventType:     "high_memory",
						Severity:      "warning",
						Summary:       fmt.Sprintf("Container %s memory at %.1f%% (threshold %.0f%%)", c.Name, memPct, threshold),
						CPUPercent:    c.CPUPercent,
						MemoryUsed:    c.MemoryUsed,
						MemoryLimit:   c.MemoryLimit,
						Timestamp:     now,
					})
					e.markAlert(c.ID, "high_memory", now)
					e.activeBreach[key] = true
				}
			} else {
				delete(e.memBreachAt, c.ID)
				if e.activeBreach[key] {
					delete(e.activeBreach, key)
					if e.cfg.NotifyRecovery {
						alerts = append(alerts, Alert{
							ContainerID:   c.ID,
							ContainerName: c.Name,
							HostName:      e.hostName,
							EventType:     "recovered",
							Severity:      "info",
							Summary:       fmt.Sprintf("Container %s memory normalized (%.1f%%)", c.Name, memPct),
							CPUPercent:    c.CPUPercent,
							MemoryUsed:    c.MemoryUsed,
							MemoryLimit:   c.MemoryLimit,
							Timestamp:     now,
						})
					}
				}
			}
		}
	}

	e.prevByID = currentByID
	return alerts
}

func (e *Engine) canAlert(containerID, eventType string, now time.Time) bool {
	last, ok := e.lastAlert[containerID+":"+eventType]
	if !ok {
		return true
	}
	return now.Sub(last) >= e.cfg.Cooldown.Std()
}

func (e *Engine) markAlert(containerID, eventType string, now time.Time) {
	e.lastAlert[containerID+":"+eventType] = now
}

// EvaluateHost checks host-level resource rules (currently disk utilization) and returns alerts.
func (e *Engine) EvaluateHost(now time.Time, snap *metrics.Snapshot) []Alert {
	if snap == nil || snap.DiskTotal <= 0 {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()

	if !e.cfg.HostDiskPercent.Enabled || e.cfg.HostDiskPercent.Threshold <= 0 {
		return nil
	}

	diskPct := float64(snap.DiskUsed) / float64(snap.DiskTotal) * 100.0
	const hostID = "host"
	const key = "host:host_disk"

	if diskPct >= e.cfg.HostDiskPercent.Threshold {
		if e.hostDiskAt.IsZero() {
			e.hostDiskAt = now
		}
		if now.Sub(e.hostDiskAt) >= e.cfg.HostDiskPercent.For.Std() && e.canAlert(hostID, "host_disk", now) {
			e.markAlert(hostID, "host_disk", now)
			e.activeBreach[key] = true
			return []Alert{{
				ContainerID:   hostID,
				ContainerName: e.hostName,
				HostName:      e.hostName,
				EventType:     "host_disk",
				Severity:      "critical",
				Summary:       fmt.Sprintf("Host %s disk usage at %.1f%% (threshold %.0f%%)", e.hostName, diskPct, e.cfg.HostDiskPercent.Threshold),
				Timestamp:     now,
			}}
		}
		return nil
	}

	e.hostDiskAt = time.Time{}
	if e.activeBreach[key] {
		delete(e.activeBreach, key)
		if e.cfg.NotifyRecovery {
			return []Alert{{
				ContainerID:   hostID,
				ContainerName: e.hostName,
				HostName:      e.hostName,
				EventType:     "recovered",
				Severity:      "info",
				Summary:       fmt.Sprintf("Host %s disk usage normalized (%.1f%%)", e.hostName, diskPct),
				Timestamp:     now,
			}}
		}
	}
	return nil
}

func labelFloatOverride(labels map[string]string, key string, fallback float64) float64 {
	if len(labels) == 0 {
		return fallback
	}
	raw := strings.TrimSpace(labels[key])
	if raw == "" {
		return fallback
	}
	if v, err := strconv.ParseFloat(raw, 64); err == nil && v > 0 {
		return v
	}
	return fallback
}

func labelBool(labels map[string]string, key string) bool {
	if len(labels) == 0 {
		return false
	}
	v := strings.TrimSpace(labels[key])
	return v == "1" || strings.EqualFold(v, "true") || strings.EqualFold(v, "yes")
}

func labelDuration(labels map[string]string, key string, fallback time.Duration) time.Duration {
	if len(labels) == 0 {
		return fallback
	}
	raw := strings.TrimSpace(labels[key])
	if raw == "" {
		return fallback
	}
	if d, err := time.ParseDuration(raw); err == nil && d > 0 {
		return d
	}
	return fallback
}

func labelStringOverride(labels map[string]string, key, fallback string) string {
	if len(labels) == 0 {
		return fallback
	}
	if v := strings.TrimSpace(labels[key]); v != "" {
		return v
	}
	return fallback
}

// InferRemovedFromLogs classifies log tail when a container disappeared without an EventWatcher capture.
func InferRemovedFromLogs(logs []string) (eventType string, exitReason string) {
	eventType = "removed"
	exitReason = "unknown"
	if len(logs) == 0 {
		return
	}
	var b strings.Builder
	for _, line := range logs {
		b.WriteString(strings.ToLower(line))
		b.WriteByte('\n')
	}
	j := b.String()
	if strings.Contains(j, "oomkilled") || strings.Contains(j, "out of memory") || strings.Contains(j, "cannot allocate memory") {
		return "oom_kill", "oom_killed"
	}
	if strings.Contains(j, "panic:") || strings.Contains(j, "fatal error") || strings.Contains(j, "segmentation fault") {
		return "crash", "app_crashed"
	}
	return
}

package rules

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/morsev/kernus/internal/agent"
	"github.com/morsev/kernus/internal/config"
	"github.com/morsev/kernus/internal/metrics"
	"github.com/morsev/kernus/internal/wal"
)

type Alert struct {
	ID             string    `json:"id"`
	IdempotencyKey string    `json:"idempotency_key,omitempty"`
	ContainerID    string    `json:"container_id"`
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
	wal      *wal.WAL

	prevByID      map[string]agent.ContainerMetric
	emptyCycles   int
	lastAlert     map[string]time.Time   // key: containerID:eventType
	cpuBreachAt   map[string]time.Time   // containerID -> first breach timestamp
	memBreachAt   map[string]time.Time   // containerID -> first breach timestamp
	downPending   map[string]downTrack       // containerID -> pending kernus.down grace tracker
	downBreaches  map[string]downBreachState // containerName -> daemon state when container went down
	hostDiskAt    time.Time                  // first host disk breach timestamp
	activeBreach  map[string]bool            // key: containerID:eventType (for recovery alerts)
	restartEvents map[string][]time.Time     // containerID -> recent restart timestamps
}

type downBreachState struct {
	DownAt           time.Time `json:"down_at"`
	PrevContainerID  string    `json:"prev_container_id"`
	PrevStartedAt    time.Time `json:"prev_started_at,omitempty"`
	PrevRestartCount uint16    `json:"prev_restart_count,omitempty"`
}

type downBreachPayload struct {
	Name  string           `json:"name"`
	State *downBreachState `json:"state,omitempty"`
	Clear bool             `json:"clear,omitempty"`
}

type downTrack struct {
	Prev      agent.ContainerMetric `json:"prev"`
	Since     time.Time             `json:"since"`
	Grace     time.Duration         `json:"grace"`
	LogLines  []string              `json:"log_lines"`
	ExitCode  int32                 `json:"exit_code"`
	ExitWhy   string                `json:"exit_why"`
	OOMKilled bool                  `json:"oom_killed"`
}

// EngineSnapshot is a serializable checkpoint of Engine's active state for SQLite reconciliation.
type EngineSnapshot struct {
	LastAlert     map[string]time.Time   `json:"last_alert"`
	CPUBreachAt   map[string]time.Time   `json:"cpu_breach_at"`
	MemBreachAt   map[string]time.Time   `json:"mem_breach_at"`
	HostDiskAt    time.Time              `json:"host_disk_at"`
	ActiveBreach  map[string]bool            `json:"active_breach"`
	RestartEvents map[string][]time.Time     `json:"restart_events"`
	DownPending   map[string]downTrack       `json:"down_pending"`
	DownBreaches  map[string]downBreachState `json:"down_breaches,omitempty"`
}

type cooldownPayload struct {
	Key string    `json:"key"`
	At  time.Time `json:"at"`
}

type breachPayload struct {
	Kind  string    `json:"kind"` // cpu | mem | host_disk
	Key   string    `json:"key,omitempty"`
	At    time.Time `json:"at,omitempty"`
	Clear bool      `json:"clear,omitempty"`
}

type activeBreachPayload struct {
	Key    string `json:"key"`
	Active bool   `json:"active"`
}

type restartEventsPayload struct {
	ContainerID string      `json:"container_id"`
	Events      []time.Time `json:"events"`
}

type downPendingPayload struct {
	ID    string     `json:"id"`
	Track *downTrack `json:"track,omitempty"`
	Clear bool       `json:"clear,omitempty"`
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
		downBreaches:  make(map[string]downBreachState),
		activeBreach:  make(map[string]bool),
		restartEvents: make(map[string][]time.Time),
	}
}

func (e *Engine) UpdateRules(cfg config.RulesConfig) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.cfg = cfg
}

// SetWAL attaches an append-only disk WAL to record active state transitions off the SQLite hot path.
func (e *Engine) SetWAL(w *wal.WAL) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.wal = w
}

func (e *Engine) emitWAL(recType string, ts time.Time, payload any) {
	if e.wal == nil {
		return
	}
	_ = e.wal.Append(recType, ts, payload)
}

func (e *Engine) finalizeAlerts(now time.Time, alerts []Alert) []Alert {
	for i := range alerts {
		if alerts[i].Timestamp.IsZero() {
			alerts[i].Timestamp = now
		}
		if alerts[i].IdempotencyKey == "" {
			idKey := alerts[i].ContainerID
			if idKey == "" {
				idKey = alerts[i].ContainerName
			}
			alerts[i].IdempotencyKey = fmt.Sprintf("%s:%s:%s:%d",
				alerts[i].HostName, idKey, alerts[i].EventType, alerts[i].Timestamp.UTC().UnixNano())
		}
		e.emitWAL("alert_emit", alerts[i].Timestamp, alerts[i])
	}
	return alerts
}

// ExportSnapshot returns a deep copy of the engine's active state for SQLite reconciliation.
func (e *Engine) ExportSnapshot() EngineSnapshot {
	e.mu.Lock()
	defer e.mu.Unlock()

	snap := EngineSnapshot{
		LastAlert:     make(map[string]time.Time, len(e.lastAlert)),
		CPUBreachAt:   make(map[string]time.Time, len(e.cpuBreachAt)),
		MemBreachAt:   make(map[string]time.Time, len(e.memBreachAt)),
		HostDiskAt:    e.hostDiskAt,
		ActiveBreach:  make(map[string]bool, len(e.activeBreach)),
		RestartEvents: make(map[string][]time.Time, len(e.restartEvents)),
		DownPending:   make(map[string]downTrack, len(e.downPending)),
		DownBreaches:  make(map[string]downBreachState, len(e.downBreaches)),
	}
	for k, v := range e.lastAlert {
		snap.LastAlert[k] = v
	}
	for k, v := range e.cpuBreachAt {
		snap.CPUBreachAt[k] = v
	}
	for k, v := range e.memBreachAt {
		snap.MemBreachAt[k] = v
	}
	for k, v := range e.activeBreach {
		snap.ActiveBreach[k] = v
	}
	for k, v := range e.restartEvents {
		cp := make([]time.Time, len(v))
		copy(cp, v)
		snap.RestartEvents[k] = cp
	}
	for k, v := range e.downPending {
		snap.DownPending[k] = v
	}
	for k, v := range e.downBreaches {
		snap.DownBreaches[k] = v
	}
	return snap
}

// RestoreSnapshot loads a reconciled EngineSnapshot, pruning entries whose cooldown or window has already expired.
func (e *Engine) RestoreSnapshot(snap EngineSnapshot, now time.Time) {
	e.mu.Lock()
	defer e.mu.Unlock()

	cooldown := e.cfg.Cooldown.Std()
	for k, ts := range snap.LastAlert {
		if cooldown <= 0 || now.Sub(ts) < cooldown {
			e.lastAlert[k] = ts
		}
	}
	for k, ts := range snap.CPUBreachAt {
		e.cpuBreachAt[k] = ts
	}
	for k, ts := range snap.MemBreachAt {
		e.memBreachAt[k] = ts
	}
	if !snap.HostDiskAt.IsZero() {
		e.hostDiskAt = snap.HostDiskAt
	}
	for k, active := range snap.ActiveBreach {
		if active {
			e.activeBreach[k] = true
		}
	}
	win := e.cfg.OnRestartLoop.Window.Std()
	cutoff := now.Add(-win)
	for id, events := range snap.RestartEvents {
		var kept []time.Time
		for _, ts := range events {
			if win <= 0 || !ts.Before(cutoff) {
				kept = append(kept, ts)
			}
		}
		if len(kept) > 0 {
			e.restartEvents[id] = kept
		}
	}
	for id, dt := range snap.DownPending {
		e.downPending[id] = dt
	}
	for name, b := range snap.DownBreaches {
		e.downBreaches[name] = b
	}
}

// ApplyWALRecord replays a single WAL record into the Engine's in-memory state.
func (e *Engine) ApplyWALRecord(rec wal.Record, now time.Time) error {
	e.mu.Lock()
	defer e.mu.Unlock()

	switch rec.Type {
	case "cooldown":
		var p cooldownPayload
		if err := json.Unmarshal(rec.Payload, &p); err != nil {
			return err
		}
		cooldown := e.cfg.Cooldown.Std()
		if cooldown <= 0 || now.Sub(p.At) < cooldown {
			if prev, ok := e.lastAlert[p.Key]; !ok || p.At.After(prev) {
				e.lastAlert[p.Key] = p.At
			}
		}
	case "breach":
		var p breachPayload
		if err := json.Unmarshal(rec.Payload, &p); err != nil {
			return err
		}
		switch p.Kind {
		case "cpu":
			if p.Clear {
				delete(e.cpuBreachAt, p.Key)
			} else {
				e.cpuBreachAt[p.Key] = p.At
			}
		case "mem":
			if p.Clear {
				delete(e.memBreachAt, p.Key)
			} else {
				e.memBreachAt[p.Key] = p.At
			}
		case "host_disk":
			if p.Clear {
				e.hostDiskAt = time.Time{}
			} else {
				e.hostDiskAt = p.At
			}
		}
	case "active_breach":
		var p activeBreachPayload
		if err := json.Unmarshal(rec.Payload, &p); err != nil {
			return err
		}
		if p.Active {
			e.activeBreach[p.Key] = true
		} else {
			delete(e.activeBreach, p.Key)
		}
	case "restart_events":
		var p restartEventsPayload
		if err := json.Unmarshal(rec.Payload, &p); err != nil {
			return err
		}
		win := e.cfg.OnRestartLoop.Window.Std()
		cutoff := now.Add(-win)
		var kept []time.Time
		for _, ts := range p.Events {
			if win <= 0 || !ts.Before(cutoff) {
				kept = append(kept, ts)
			}
		}
		if len(kept) > 0 {
			e.restartEvents[p.ContainerID] = kept
		} else {
			delete(e.restartEvents, p.ContainerID)
		}
	case "down_pending":
		var p downPendingPayload
		if err := json.Unmarshal(rec.Payload, &p); err != nil {
			return err
		}
		if p.Clear || p.Track == nil {
			delete(e.downPending, p.ID)
		} else {
			e.downPending[p.ID] = *p.Track
		}
	case "down_breach":
		var p downBreachPayload
		if err := json.Unmarshal(rec.Payload, &p); err != nil {
			return err
		}
		if p.Clear || p.State == nil {
			delete(e.downBreaches, p.Name)
		} else {
			e.downBreaches[p.Name] = *p.State
		}
	}
	return nil
}

// HandleCapturedExit processes a Docker die event delivered directly from EventWatcher's channel
// in the serialized monitor loop, avoiding map+Drain races and orphaned exit records.
func (e *Engine) HandleCapturedExit(now time.Time, cap *agent.CapturedExit) []Alert {
	if cap == nil {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()

	prev, hasPrev := e.prevByID[cap.ContainerID]
	delete(e.prevByID, cap.ContainerID)

	if !hasPrev {
		prev = agent.ContainerMetric{
			ID:   cap.ContainerID,
			Name: cap.ContainerName,
		}
	}

	watchDown := labelBool(prev.Labels, "kernus.down")
	downGrace := labelDuration(prev.Labels, "kernus.down.grace", 0)

	alert := Alert{
		ContainerID:   cap.ContainerID,
		ContainerName: prev.Name,
		HostName:      e.hostName,
		ExitCode:      cap.ExitCode,
		OOMKilled:     cap.OOMKilled,
		ExitReason:    cap.ExitReason,
		LogLines:      cap.LogLines,
		MemoryLimit:   cap.MemoryLimit,
		Timestamp:     now,
	}
	if alert.ContainerName == "" {
		alert.ContainerName = cap.ContainerName
	}
	if alert.MemoryLimit == 0 {
		alert.MemoryLimit = prev.MemoryLimit
	}

	switch {
	case cap.OOMKilled:
		if !e.cfg.OnOOM && !watchDown {
			return nil
		}
		alert.EventType = "oom_kill"
		alert.Severity = labelStringOverride(prev.Labels, "kernus.severity", "critical")
		alert.Summary = fmt.Sprintf("Container %s was OOM killed (exit %d)", alert.ContainerName, cap.ExitCode)
	case cap.ExitCode != 0:
		if !e.cfg.OnCrash && !watchDown {
			return nil
		}
		alert.EventType = "crash"
		alert.Severity = labelStringOverride(prev.Labels, "kernus.severity", "critical")
		alert.Summary = fmt.Sprintf("Container %s crashed (%s, exit %d)", alert.ContainerName, cap.ExitReason, cap.ExitCode)
	default:
		if !watchDown {
			return nil
		}
		if downGrace > 0 {
			dt := downTrack{
				Prev: prev, Since: now, Grace: downGrace,
				LogLines: cap.LogLines, ExitCode: cap.ExitCode, ExitWhy: "clean_stop",
			}
			e.downPending[cap.ContainerID] = dt
			e.emitWAL("down_pending", now, downPendingPayload{ID: cap.ContainerID, Track: &dt})
			return nil
		}
		alert.EventType = "container_down"
		alert.Severity = labelStringOverride(prev.Labels, "kernus.severity", "critical")
		alert.Summary = fmt.Sprintf("Container %s stopped (kernus.down=true, exit 0)", alert.ContainerName)
		e.setDownBreach(alert.ContainerName, downBreachState{
			DownAt:           now,
			PrevContainerID:  prev.ID,
			PrevStartedAt:    prev.StartedAt,
			PrevRestartCount: prev.RestartCount,
		}, now)
	}

	if !e.canAlert(cap.ContainerID, alert.EventType, now) {
		return nil
	}
	e.markAlert(cap.ContainerID, alert.EventType, now)
	return e.finalizeAlerts(now, []Alert{alert})
}

func (e *Engine) setDownBreach(name string, state downBreachState, now time.Time) {
	e.downBreaches[name] = state
	e.setActiveBreach("down:"+name, true, now)
	e.emitWAL("down_breach", now, downBreachPayload{Name: name, State: &state})
}

func (e *Engine) clearDownBreach(name string, now time.Time) {
	delete(e.downBreaches, name)
	e.setActiveBreach("down:"+name, false, now)
	e.emitWAL("down_breach", now, downBreachPayload{Name: name, Clear: true})
}

func isContainerRecoveredFromDown(c agent.ContainerMetric, b downBreachState, hasState bool) bool {
	if c.Status != "running" {
		return false
	}
	if !hasState {
		return true
	}
	if c.ID != b.PrevContainerID {
		if !c.StartedAt.IsZero() && !b.DownAt.IsZero() {
			return !c.StartedAt.Before(b.DownAt)
		}
		return true
	}
	// Same container ID: require daemon-verified restart or newer StartedAt.
	if !c.StartedAt.IsZero() || !b.PrevStartedAt.IsZero() {
		return c.StartedAt.After(b.PrevStartedAt) || c.RestartCount > b.PrevRestartCount
	}
	if c.RestartCount > b.PrevRestartCount {
		return true
	}
	return false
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
		if _, backByName := runningNames[dt.Prev.Name]; backByName {
			delete(e.downPending, id)
			e.emitWAL("down_pending", now, downPendingPayload{ID: id, Clear: true})
			continue
		}
		if now.Sub(dt.Since) >= dt.Grace {
			delete(e.downPending, id)
			e.emitWAL("down_pending", now, downPendingPayload{ID: id, Clear: true})
			if e.canAlert(id, "container_down", now) {
				sev := labelStringOverride(dt.Prev.Labels, "kernus.severity", "critical")
				alerts = append(alerts, Alert{
					ContainerID:   dt.Prev.ID,
					ContainerName: dt.Prev.Name,
					HostName:      e.hostName,
					EventType:     "container_down",
					Severity:      sev,
					ExitCode:      dt.ExitCode,
					ExitReason:    dt.ExitWhy,
					OOMKilled:     dt.OOMKilled,
					Summary:       fmt.Sprintf("Container %s is down (kernus.down=true, %s)", dt.Prev.Name, dt.ExitWhy),
					LogLines:      dt.LogLines,
					MemoryLimit:   dt.Prev.MemoryLimit,
					Timestamp:     now,
				})
				e.markAlert(id, "container_down", now)
				e.setDownBreach(dt.Prev.Name, downBreachState{
					DownAt:           now,
					PrevContainerID:  dt.Prev.ID,
					PrevStartedAt:    dt.Prev.StartedAt,
					PrevRestartCount: dt.Prev.RestartCount,
				}, now)
			}
		}
	}

	// Notify recovery if a previously `kernus.down` container came back running,
	// verified against Docker daemon StartedAt / RestartCount.
	for _, c := range containers {
		if c.Status != "running" {
			continue
		}
		if e.activeBreach["down:"+c.Name] {
			b, hasState := e.downBreaches[c.Name]
			if !isContainerRecoveredFromDown(c, b, hasState) {
				continue
			}
			e.clearDownBreach(c.Name, now)
			if e.cfg.NotifyRecovery {
				alerts = append(alerts, Alert{
					ContainerID:   c.ID,
					ContainerName: c.Name,
					HostName:      e.hostName,
					EventType:     "recovered",
					Severity:      "info",
					Summary:       fmt.Sprintf("Container %s is back online", c.Name),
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
					dt := downTrack{
						Prev: prev, Since: now, Grace: downGrace,
						LogLines: capExit.LogLines, ExitCode: capExit.ExitCode, ExitWhy: "clean_stop",
					}
					e.downPending[prev.ID] = dt
					e.emitWAL("down_pending", now, downPendingPayload{ID: prev.ID, Track: &dt})
					continue
				}
				alert.EventType = "container_down"
				alert.Severity = labelStringOverride(prev.Labels, "kernus.severity", "critical")
				alert.Summary = fmt.Sprintf("Container %s stopped (kernus.down=true, exit 0)", prev.Name)
				e.setDownBreach(prev.Name, downBreachState{
					DownAt:           now,
					PrevContainerID:  prev.ID,
					PrevStartedAt:    prev.StartedAt,
					PrevRestartCount: prev.RestartCount,
				}, now)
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
					dt := downTrack{
						Prev: prev, Since: now, Grace: downGrace,
						LogLines: logs, ExitWhy: "removed",
					}
					e.downPending[prev.ID] = dt
					e.emitWAL("down_pending", now, downPendingPayload{ID: prev.ID, Track: &dt})
					continue
				}
				evType = "container_down"
				evReason = "stopped_or_removed"
				e.setDownBreach(prev.Name, downBreachState{
					DownAt:           now,
					PrevContainerID:  prev.ID,
					PrevStartedAt:    prev.StartedAt,
					PrevRestartCount: prev.RestartCount,
				}, now)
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
				e.setDownBreach(c.Name, downBreachState{
					DownAt:           now,
					PrevContainerID:  c.ID,
					PrevStartedAt:    c.StartedAt,
					PrevRestartCount: c.RestartCount,
				}, now)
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
					e.setActiveBreach(key, true, now)
				}
			} else if c.Health == "healthy" && e.activeBreach[key] {
				e.setActiveBreach(key, false, now)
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
			e.emitWAL("restart_events", now, restartEventsPayload{ContainerID: c.ID, Events: kept})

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
					e.emitWAL("breach", now, breachPayload{Kind: "cpu", Key: c.ID, At: now})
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
					e.setActiveBreach(key, true, now)
				}
			} else {
				if _, wasBreaching := e.cpuBreachAt[c.ID]; wasBreaching {
					delete(e.cpuBreachAt, c.ID)
					e.emitWAL("breach", now, breachPayload{Kind: "cpu", Key: c.ID, Clear: true})
				}
				if e.activeBreach[key] {
					e.setActiveBreach(key, false, now)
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
					e.emitWAL("breach", now, breachPayload{Kind: "mem", Key: c.ID, At: now})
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
					e.setActiveBreach(key, true, now)
				}
			} else {
				if _, wasBreaching := e.memBreachAt[c.ID]; wasBreaching {
					delete(e.memBreachAt, c.ID)
					e.emitWAL("breach", now, breachPayload{Kind: "mem", Key: c.ID, Clear: true})
				}
				if e.activeBreach[key] {
					e.setActiveBreach(key, false, now)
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
	return e.finalizeAlerts(now, alerts)
}

func (e *Engine) canAlert(containerID, eventType string, now time.Time) bool {
	last, ok := e.lastAlert[containerID+":"+eventType]
	if !ok {
		return true
	}
	return now.Sub(last) >= e.cfg.Cooldown.Std()
}

func (e *Engine) markAlert(containerID, eventType string, now time.Time) {
	key := containerID + ":" + eventType
	e.lastAlert[key] = now
	e.emitWAL("cooldown", now, cooldownPayload{Key: key, At: now})
}

func (e *Engine) setActiveBreach(key string, active bool, now time.Time) {
	if active {
		e.activeBreach[key] = true
	} else {
		delete(e.activeBreach, key)
	}
	e.emitWAL("active_breach", now, activeBreachPayload{Key: key, Active: active})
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
			e.emitWAL("breach", now, breachPayload{Kind: "host_disk", At: now})
		}
		if now.Sub(e.hostDiskAt) >= e.cfg.HostDiskPercent.For.Std() && e.canAlert(hostID, "host_disk", now) {
			e.markAlert(hostID, "host_disk", now)
			e.setActiveBreach(key, true, now)
			return e.finalizeAlerts(now, []Alert{{
				ContainerID:   hostID,
				ContainerName: e.hostName,
				HostName:      e.hostName,
				EventType:     "host_disk",
				Severity:      "critical",
				Summary:       fmt.Sprintf("Host %s disk usage at %.1f%% (threshold %.0f%%)", e.hostName, diskPct, e.cfg.HostDiskPercent.Threshold),
				Timestamp:     now,
			}})
		}
		return nil
	}

	if !e.hostDiskAt.IsZero() {
		e.hostDiskAt = time.Time{}
		e.emitWAL("breach", now, breachPayload{Kind: "host_disk", Clear: true})
	}
	if e.activeBreach[key] {
		e.setActiveBreach(key, false, now)
		if e.cfg.NotifyRecovery {
			return e.finalizeAlerts(now, []Alert{{
				ContainerID:   hostID,
				ContainerName: e.hostName,
				HostName:      e.hostName,
				EventType:     "recovered",
				Severity:      "info",
				Summary:       fmt.Sprintf("Host %s disk usage normalized (%.1f%%)", e.hostName, diskPct),
				Timestamp:     now,
			}})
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

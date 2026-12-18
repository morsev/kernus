package store

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/morsev/kernus/internal/config"
	"github.com/morsev/kernus/internal/notify"
	"github.com/morsev/kernus/internal/rules"
	_ "modernc.org/sqlite"
)

type Store struct {
	db  *sql.DB
	box *SecretBox
}

type Incident struct {
	ID            string            `json:"id"`
	ContainerID   string            `json:"container_id"`
	ContainerName string            `json:"container_name"`
	HostName      string            `json:"host_name"`
	EventType     string            `json:"event_type"`
	Severity      string            `json:"severity"`
	ExitCode      int32             `json:"exit_code"`
	ExitReason    string            `json:"exit_reason"`
	OOMKilled     bool              `json:"oom_killed"`
	Summary       string            `json:"summary"`
	LogLines      []string          `json:"log_lines"`
	CPUPercent    float32           `json:"cpu_percent"`
	MemoryUsed    uint64            `json:"memory_used"`
	MemoryLimit   uint64            `json:"memory_limit"`
	CreatedAt     time.Time         `json:"created_at"`
	Deliveries    []NotificationLog `json:"deliveries,omitempty"`
}

type NotificationLog struct {
	ID           int64     `json:"id"`
	IncidentID   string    `json:"incident_id"`
	NotifierName string    `json:"notifier_name"`
	NotifierType string    `json:"notifier_type"`
	Status       string    `json:"status"`
	ErrorMessage string    `json:"error_message"`
	SentAt       time.Time `json:"sent_at"`
}

type User struct {
	ID           int64
	Username     string
	PasswordHash string
	CreatedAt    time.Time
}

func Open(dbPath string) (*Store, error) {
	if dbPath != ":memory:" {
		if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
			return nil, fmt.Errorf("create sqlite dir: %w", err)
		}
	}

	boxPath := dbPath
	if dbPath == ":memory:" {
		boxPath = filepath.Join(os.TempDir(), "kernus-test", "kernus.db")
	}
	box, err := LoadOrCreateSecretBox(boxPath)
	if err != nil {
		return nil, err
	}

	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	db.SetMaxOpenConns(1)

	s := &Store{db: db, box: box}
	if err := s.migrate(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) SigningKey() []byte {
	if s == nil || s.box == nil {
		return nil
	}
	return s.box.Key()
}

func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

func (s *Store) migrate() error {
	const schema = `
	PRAGMA journal_mode=WAL;
	PRAGMA foreign_keys=ON;

	CREATE TABLE IF NOT EXISTS users (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		username TEXT NOT NULL UNIQUE,
		password_hash TEXT NOT NULL,
		created_at DATETIME NOT NULL
	);

	CREATE TABLE IF NOT EXISTS incidents (
		id TEXT PRIMARY KEY,
		idempotency_key TEXT NOT NULL DEFAULT '',
		container_id TEXT NOT NULL,
		container_name TEXT NOT NULL,
		host_name TEXT NOT NULL,
		event_type TEXT NOT NULL,
		severity TEXT NOT NULL,
		exit_code INTEGER NOT NULL DEFAULT 0,
		exit_reason TEXT NOT NULL DEFAULT '',
		oom_killed INTEGER NOT NULL DEFAULT 0,
		summary TEXT NOT NULL,
		log_lines_json TEXT NOT NULL DEFAULT '[]',
		cpu_percent REAL NOT NULL DEFAULT 0,
		memory_used INTEGER NOT NULL DEFAULT 0,
		memory_limit INTEGER NOT NULL DEFAULT 0,
		created_at DATETIME NOT NULL
	);

	CREATE INDEX IF NOT EXISTS idx_incidents_created_at ON incidents(created_at DESC);

	CREATE TABLE IF NOT EXISTS notification_logs (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		incident_id TEXT NOT NULL,
		notifier_name TEXT NOT NULL,
		notifier_type TEXT NOT NULL,
		status TEXT NOT NULL,
		error_message TEXT NOT NULL DEFAULT '',
		sent_at DATETIME NOT NULL
	);

	CREATE INDEX IF NOT EXISTS idx_notif_incident ON notification_logs(incident_id);

	CREATE TABLE IF NOT EXISTS notifier_configs (
		id TEXT PRIMARY KEY,
		name TEXT NOT NULL,
		type TEXT NOT NULL,
		enabled INTEGER NOT NULL DEFAULT 1,
		config_encrypted TEXT NOT NULL,
		updated_at DATETIME NOT NULL
	);

	CREATE TABLE IF NOT EXISTS rule_overrides (
		key TEXT PRIMARY KEY,
		value_json TEXT NOT NULL,
		updated_at DATETIME NOT NULL
	);

	CREATE TABLE IF NOT EXISTS engine_state (
		key TEXT PRIMARY KEY,
		state_json TEXT NOT NULL,
		updated_at DATETIME NOT NULL
	);

	CREATE TABLE IF NOT EXISTS wal_reconciliations (
		segment_hash TEXT PRIMARY KEY,
		segment_name TEXT NOT NULL,
		reconciled_at DATETIME NOT NULL
	);
	`
	_, err := s.db.Exec(schema)
	if err != nil {
		return fmt.Errorf("sqlite migrate: %w", err)
	}
	if err := s.ensureColumn("incidents", "idempotency_key", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return fmt.Errorf("sqlite migrate idempotency_key: %w", err)
	}
	if _, err := s.db.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_incidents_idempotency ON incidents(idempotency_key) WHERE idempotency_key != ''`); err != nil {
		return fmt.Errorf("sqlite migrate idempotency index: %w", err)
	}
	return nil
}

func (s *Store) ensureColumn(table, column, colDef string) error {
	rows, err := s.db.Query(fmt.Sprintf("PRAGMA table_info(%s)", table))
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull, pk int
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			return err
		}
		if name == column {
			return nil
		}
	}
	_, err = s.db.Exec(fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s %s", table, column, colDef))
	return err
}

func newID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

type sqlExecer interface {
	Exec(query string, args ...any) (sql.Result, error)
	QueryRow(query string, args ...any) *sql.Row
}

func saveIncidentWith(q sqlExecer, alert rules.Alert) (string, error) {
	id := alert.ID
	if id == "" {
		id = newID()
	}
	logsJSON, err := json.Marshal(alert.LogLines)
	if err != nil {
		logsJSON = []byte("[]")
	}
	oom := 0
	if alert.OOMKilled {
		oom = 1
	}
	ts := alert.Timestamp
	if ts.IsZero() {
		ts = time.Now().UTC()
	}

	res, err := q.Exec(`
		INSERT INTO incidents (
			id, idempotency_key, container_id, container_name, host_name, event_type, severity,
			exit_code, exit_reason, oom_killed, summary, log_lines_json,
			cpu_percent, memory_used, memory_limit, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(idempotency_key) WHERE idempotency_key != '' DO NOTHING`,
		id, alert.IdempotencyKey, alert.ContainerID, alert.ContainerName, alert.HostName, alert.EventType, alert.Severity,
		alert.ExitCode, alert.ExitReason, oom, alert.Summary, string(logsJSON),
		alert.CPUPercent, int64(alert.MemoryUsed), int64(alert.MemoryLimit), ts.UTC(),
	)
	if err != nil {
		return "", fmt.Errorf("save incident: %w", err)
	}
	if alert.IdempotencyKey != "" {
		if affected, _ := res.RowsAffected(); affected == 0 {
			var existingID string
			if err := q.QueryRow(`SELECT id FROM incidents WHERE idempotency_key = ?`, alert.IdempotencyKey).Scan(&existingID); err == nil && existingID != "" {
				return existingID, nil
			}
		}
	}
	return id, nil
}

func (s *Store) SaveIncident(alert rules.Alert) (string, error) {
	return saveIncidentWith(s.db, alert)
}

// LoadEngineState returns the last reconciled engine snapshot JSON, or nil if none exists.
func (s *Store) LoadEngineState() ([]byte, error) {
	var raw string
	err := s.db.QueryRow(`SELECT state_json FROM engine_state WHERE key = 'default'`).Scan(&raw)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return []byte(raw), nil
}

// ReconcileWAL atomically commits a sealed WAL segment's pending incidents, engine state snapshot,
// and segment hash into SQLite. If segmentHash was already reconciled, it returns alreadyDone=true without duplicating writes.
func (s *Store) ReconcileWAL(segmentHash, segmentName string, snapshotJSON []byte, pendingAlerts []rules.Alert) (alreadyDone bool, err error) {
	tx, err := s.db.Begin()
	if err != nil {
		return false, fmt.Errorf("begin wal reconcile: %w", err)
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()

	if segmentHash != "" {
		var exists int
		qErr := tx.QueryRow(`SELECT 1 FROM wal_reconciliations WHERE segment_hash = ?`, segmentHash).Scan(&exists)
		if qErr == nil {
			_ = tx.Rollback()
			return true, nil
		}
		if qErr != sql.ErrNoRows {
			return false, fmt.Errorf("check wal_reconciliations: %w", qErr)
		}
	}

	for _, alert := range pendingAlerts {
		if _, err = saveIncidentWith(tx, alert); err != nil {
			return false, err
		}
	}

	now := time.Now().UTC()
	if len(snapshotJSON) > 0 {
		if _, err = tx.Exec(`
			INSERT INTO engine_state (key, state_json, updated_at)
			VALUES ('default', ?, ?)
			ON CONFLICT(key) DO UPDATE SET state_json=excluded.state_json, updated_at=excluded.updated_at`,
			string(snapshotJSON), now,
		); err != nil {
			return false, fmt.Errorf("upsert engine_state: %w", err)
		}
	}

	if segmentHash != "" {
		if _, err = tx.Exec(`
			INSERT INTO wal_reconciliations (segment_hash, segment_name, reconciled_at)
			VALUES (?, ?, ?)`,
			segmentHash, segmentName, now,
		); err != nil {
			return false, fmt.Errorf("insert wal_reconciliations: %w", err)
		}
	}

	if err = tx.Commit(); err != nil {
		return false, fmt.Errorf("commit wal reconcile: %w", err)
	}
	return false, nil
}

func (s *Store) SaveNotificationLog(incidentID string, res notify.DeliveryResult) error {
	_, err := s.db.Exec(`
		INSERT INTO notification_logs (incident_id, notifier_name, notifier_type, status, error_message, sent_at)
		VALUES (?, ?, ?, ?, ?, ?)`,
		incidentID, res.NotifierName, res.NotifierType, res.Status, res.Error, res.SentAt.UTC(),
	)
	return err
}

func (s *Store) ListIncidents(limit int) ([]Incident, error) {
	if limit <= 0 || limit > 500 {
		limit = 50
	}
	rows, err := s.db.Query(`
		SELECT id, container_id, container_name, host_name, event_type, severity,
		       exit_code, exit_reason, oom_killed, summary, log_lines_json,
		       cpu_percent, memory_used, memory_limit, created_at
		FROM incidents
		ORDER BY created_at DESC
		LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Incident
	for rows.Next() {
		var inc Incident
		var oom int
		var logsJSON string
		var memUsed, memLimit int64
		if err := rows.Scan(
			&inc.ID, &inc.ContainerID, &inc.ContainerName, &inc.HostName,
			&inc.EventType, &inc.Severity, &inc.ExitCode, &inc.ExitReason,
			&oom, &inc.Summary, &logsJSON, &inc.CPUPercent, &memUsed, &memLimit, &inc.CreatedAt,
		); err != nil {
			return nil, err
		}
		inc.OOMKilled = oom == 1
		inc.MemoryUsed = uint64(memUsed)
		inc.MemoryLimit = uint64(memLimit)
		_ = json.Unmarshal([]byte(logsJSON), &inc.LogLines)
		out = append(out, inc)
	}

	for i := range out {
		deliveries, _ := s.listDeliveries(out[i].ID)
		out[i].Deliveries = deliveries
	}
	return out, nil
}

func (s *Store) listDeliveries(incidentID string) ([]NotificationLog, error) {
	rows, err := s.db.Query(`
		SELECT id, incident_id, notifier_name, notifier_type, status, error_message, sent_at
		FROM notification_logs
		WHERE incident_id = ?
		ORDER BY sent_at DESC`, incidentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []NotificationLog
	for rows.Next() {
		var l NotificationLog
		if err := rows.Scan(&l.ID, &l.IncidentID, &l.NotifierName, &l.NotifierType, &l.Status, &l.ErrorMessage, &l.SentAt); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, nil
}

func (s *Store) PruneOldIncidents(retentionDays int) error {
	if retentionDays <= 0 {
		return nil
	}
	cutoff := time.Now().UTC().AddDate(0, 0, -retentionDays)
	_, err := s.db.Exec(`DELETE FROM incidents WHERE created_at < ?`, cutoff)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`DELETE FROM notification_logs WHERE sent_at < ?`, cutoff)
	return err
}

// Users (local Web UI auth)

func (s *Store) HasUsers() (bool, error) {
	var count int
	err := s.db.QueryRow(`SELECT COUNT(1) FROM users`).Scan(&count)
	return count > 0, err
}

func (s *Store) CreateUser(username, passwordHash string) error {
	_, err := s.db.Exec(`INSERT INTO users (username, password_hash, created_at) VALUES (?, ?, ?)`,
		username, passwordHash, time.Now().UTC())
	return err
}

func (s *Store) UpsertUserPassword(username, passwordHash string) error {
	_, err := s.db.Exec(`
		INSERT INTO users (username, password_hash, created_at) VALUES (?, ?, ?)
		ON CONFLICT(username) DO UPDATE SET password_hash = excluded.password_hash
	`, username, passwordHash, time.Now().UTC())
	return err
}

func (s *Store) GetUserByUsername(username string) (*User, error) {
	var u User
	err := s.db.QueryRow(`SELECT id, username, password_hash, created_at FROM users WHERE username = ?`, username).
		Scan(&u.ID, &u.Username, &u.PasswordHash, &u.CreatedAt)
	if err != nil {
		return nil, err
	}
	return &u, nil
}

// UI-managed Notifier Configs (encrypted at rest)

func (s *Store) SaveNotifierConfig(cfg config.NotifierConfig) (config.NotifierConfig, error) {
	if cfg.ID == "" {
		cfg.ID = newID()
	}
	cfg.Managed = "ui"
	raw, err := json.Marshal(cfg)
	if err != nil {
		return cfg, err
	}
	enc, err := s.box.Encrypt(raw)
	if err != nil {
		return cfg, err
	}
	enabled := 0
	if cfg.Enabled {
		enabled = 1
	}
	_, err = s.db.Exec(`
		INSERT INTO notifier_configs (id, name, type, enabled, config_encrypted, updated_at)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			name=excluded.name,
			type=excluded.type,
			enabled=excluded.enabled,
			config_encrypted=excluded.config_encrypted,
			updated_at=excluded.updated_at`,
		cfg.ID, cfg.Name, cfg.Type, enabled, enc, time.Now().UTC(),
	)
	return cfg, err
}

func (s *Store) DeleteNotifierConfig(id string) error {
	_, err := s.db.Exec(`DELETE FROM notifier_configs WHERE id = ?`, id)
	return err
}

func (s *Store) ListNotifierConfigs() ([]config.NotifierConfig, error) {
	rows, err := s.db.Query(`SELECT id, config_encrypted FROM notifier_configs ORDER BY updated_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []config.NotifierConfig
	for rows.Next() {
		var id, enc string
		if err := rows.Scan(&id, &enc); err != nil {
			return nil, err
		}
		raw, err := s.box.Decrypt(enc)
		if err != nil {
			continue
		}
		var cfg config.NotifierConfig
		if err := json.Unmarshal(raw, &cfg); err != nil {
			continue
		}
		cfg.ID = id
		cfg.Managed = "ui"
		out = append(out, cfg)
	}
	return out, nil
}

// Rule overrides saved via Web UI

func (s *Store) SaveRulesOverride(r config.RulesConfig) error {
	raw, err := json.Marshal(r)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`
		INSERT INTO rule_overrides (key, value_json, updated_at)
		VALUES ('rules', ?, ?)
		ON CONFLICT(key) DO UPDATE SET value_json=excluded.value_json, updated_at=excluded.updated_at`,
		string(raw), time.Now().UTC(),
	)
	return err
}

func (s *Store) LoadRulesOverride() (*config.RulesConfig, error) {
	var raw string
	err := s.db.QueryRow(`SELECT value_json FROM rule_overrides WHERE key = 'rules'`).Scan(&raw)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var r config.RulesConfig
	if err := json.Unmarshal([]byte(raw), &r); err != nil {
		return nil, err
	}
	return &r, nil
}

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
	`
	_, err := s.db.Exec(schema)
	if err != nil {
		return fmt.Errorf("sqlite migrate: %w", err)
	}
	return nil
}

func newID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (s *Store) SaveIncident(alert rules.Alert) (string, error) {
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

	_, err = s.db.Exec(`
		INSERT INTO incidents (
			id, container_id, container_name, host_name, event_type, severity,
			exit_code, exit_reason, oom_killed, summary, log_lines_json,
			cpu_percent, memory_used, memory_limit, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, alert.ContainerID, alert.ContainerName, alert.HostName, alert.EventType, alert.Severity,
		alert.ExitCode, alert.ExitReason, oom, alert.Summary, string(logsJSON),
		alert.CPUPercent, int64(alert.MemoryUsed), int64(alert.MemoryLimit), ts.UTC(),
	)
	if err != nil {
		return "", fmt.Errorf("save incident: %w", err)
	}
	return id, nil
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

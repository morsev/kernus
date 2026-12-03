package config

import (
	"fmt"
	"os"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Duration wraps time.Duration for human-friendly YAML marshaling (e.g. "15s", "2m").
type Duration time.Duration

func (d *Duration) UnmarshalYAML(value *yaml.Node) error {
	var raw string
	if err := value.Decode(&raw); err != nil {
		return err
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		*d = 0
		return nil
	}
	parsed, err := time.ParseDuration(raw)
	if err != nil {
		return fmt.Errorf("invalid duration %q: %w", raw, err)
	}
	*d = Duration(parsed)
	return nil
}

func (d Duration) MarshalYAML() (any, error) {
	return time.Duration(d).String(), nil
}

func (d Duration) Std() time.Duration {
	return time.Duration(d)
}

type Config struct {
	Host      string           `yaml:"host" json:"host"`
	Interval  Duration         `yaml:"interval" json:"interval"`
	Web       WebConfig        `yaml:"web" json:"web"`
	Storage   StorageConfig    `yaml:"storage" json:"storage"`
	Docker    DockerConfig     `yaml:"docker" json:"docker"`
	Rules     RulesConfig      `yaml:"rules" json:"rules"`
	Notifiers []NotifierConfig `yaml:"notifiers" json:"notifiers"`
}

type WebConfig struct {
	Enabled bool   `yaml:"enabled" json:"enabled"`
	Addr    string `yaml:"addr" json:"addr"`
}

type StorageConfig struct {
	Path          string `yaml:"path" json:"path"`
	RetentionDays int    `yaml:"retention_days" json:"retention_days"`
}

type DockerConfig struct {
	Host          string   `yaml:"host" json:"host"`
	AllContainers bool     `yaml:"all_containers" json:"all_containers"`
	NamePrefixes  []string `yaml:"name_prefixes" json:"name_prefixes"`
	Exclude       []string `yaml:"exclude" json:"exclude"`
}

type RulesConfig struct {
	OnCrash         bool            `yaml:"on_crash" json:"on_crash"`
	OnOOM           bool            `yaml:"on_oom" json:"on_oom"`
	OnUnhealthy     bool            `yaml:"on_unhealthy" json:"on_unhealthy"`
	OnRestartLoop   RestartLoopRule `yaml:"on_restart_loop" json:"on_restart_loop"`
	CPUPercent      ThresholdRule   `yaml:"cpu_percent" json:"cpu_percent"`
	MemoryPercent   ThresholdRule   `yaml:"memory_percent" json:"memory_percent"`
	HostDiskPercent ThresholdRule   `yaml:"host_disk_percent" json:"host_disk_percent"`
	Cooldown        Duration        `yaml:"cooldown" json:"cooldown"`
	NotifyRecovery  bool            `yaml:"notify_recovery" json:"notify_recovery"`
}

type RestartLoopRule struct {
	Enabled   bool     `yaml:"enabled" json:"enabled"`
	Threshold int      `yaml:"threshold" json:"threshold"`
	Window    Duration `yaml:"window" json:"window"`
}

type ThresholdRule struct {
	Enabled   bool     `yaml:"enabled" json:"enabled"`
	Threshold float64  `yaml:"threshold" json:"threshold"`
	For       Duration `yaml:"for" json:"for"`
}

type NotifierConfig struct {
	ID      string `yaml:"-" json:"id,omitempty"`
	Managed string `yaml:"-" json:"managed,omitempty"` // "yaml" or "ui"
	Name    string `yaml:"name" json:"name"`
	Type    string `yaml:"type" json:"type"` // resend | smtp | whatsapp_cloud | twilio | telegram | discord | slack | webhook
	Enabled bool   `yaml:"enabled" json:"enabled"`

	// Resend
	APIKey string `yaml:"api_key,omitempty" json:"api_key,omitempty"`

	// SMTP & Resend shared
	From string   `yaml:"from,omitempty" json:"from,omitempty"`
	To   []string `yaml:"to,omitempty" json:"to,omitempty"`

	// SMTP
	Host     string `yaml:"host,omitempty" json:"host,omitempty"`
	Port     int    `yaml:"port,omitempty" json:"port,omitempty"`
	Username string `yaml:"username,omitempty" json:"username,omitempty"`
	Password string `yaml:"password,omitempty" json:"password,omitempty"`
	TLSMode  string `yaml:"tls_mode,omitempty" json:"tls_mode,omitempty"` // starttls | tls | none

	// WhatsApp Cloud API (Meta)
	PhoneNumberID string `yaml:"phone_number_id,omitempty" json:"phone_number_id,omitempty"`
	AccessToken   string `yaml:"access_token,omitempty" json:"access_token,omitempty"`
	TemplateName  string `yaml:"template_name,omitempty" json:"template_name,omitempty"`
	TemplateLang  string `yaml:"template_lang,omitempty" json:"template_lang,omitempty"`
	UseTextMode   bool   `yaml:"use_text_mode,omitempty" json:"use_text_mode,omitempty"`

	// Twilio
	AccountSID string `yaml:"account_sid,omitempty" json:"account_sid,omitempty"`
	AuthToken  string `yaml:"auth_token,omitempty" json:"auth_token,omitempty"`
	ContentSID string `yaml:"content_sid,omitempty" json:"content_sid,omitempty"`

	// Telegram
	BotToken string `yaml:"bot_token,omitempty" json:"bot_token,omitempty"`
	ChatID   string `yaml:"chat_id,omitempty" json:"chat_id,omitempty"`

	// Discord / Slack / Webhook
	WebhookURL string `yaml:"webhook_url,omitempty" json:"webhook_url,omitempty"`
	URL        string `yaml:"url,omitempty" json:"url,omitempty"`
	Secret     string `yaml:"secret,omitempty" json:"secret,omitempty"`
}

func Default() *Config {
	hn, _ := os.Hostname()
	if strings.TrimSpace(hn) == "" {
		hn = "localhost"
	}
	return &Config{
		Host:     hn,
		Interval: Duration(15 * time.Second),
		Web: WebConfig{
			Enabled: true,
			Addr:    ":8080",
		},
		Storage: StorageConfig{
			Path:          "./data/kernus.db",
			RetentionDays: 30,
		},
		Docker: DockerConfig{
			Exclude: []string{"kernus"},
		},
		Rules: RulesConfig{
			OnCrash:     true,
			OnOOM:       true,
			OnUnhealthy: true,
			OnRestartLoop: RestartLoopRule{
				Enabled:   true,
				Threshold: 3,
				Window:    Duration(10 * time.Minute),
			},
			CPUPercent: ThresholdRule{
				Enabled:   true,
				Threshold: 85,
				For:       Duration(2 * time.Minute),
			},
			MemoryPercent: ThresholdRule{
				Enabled:   true,
				Threshold: 90,
				For:       Duration(2 * time.Minute),
			},
			HostDiskPercent: ThresholdRule{
				Enabled:   true,
				Threshold: 85,
				For:       Duration(1 * time.Minute),
			},
			Cooldown:       Duration(15 * time.Minute),
			NotifyRecovery: true,
		},
	}
}

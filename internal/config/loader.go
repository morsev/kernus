package config

import (
	"fmt"
	"os"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Load reads a kernus.yaml file (if path is provided and exists), expands ${ENV_VAR} references,
// applies environment overrides, and validates the resulting configuration.
func Load(path string) (*Config, error) {
	cfg := Default()

	if strings.TrimSpace(path) != "" {
		raw, err := os.ReadFile(path)
		if err != nil {
			if !os.IsNotExist(err) {
				return nil, fmt.Errorf("read config %s: %w", path, err)
			}
		} else {
			expanded := os.ExpandEnv(string(raw))
			if err := yaml.Unmarshal([]byte(expanded), cfg); err != nil {
				return nil, fmt.Errorf("parse config %s: %w", path, err)
			}
			for i := range cfg.Notifiers {
				cfg.Notifiers[i].Managed = "yaml"
			}
		}
	}

	applyEnvOverrides(cfg)
	applyDefaults(cfg)

	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return cfg, nil
}

func applyEnvOverrides(cfg *Config) {
	if v := strings.TrimSpace(os.Getenv("KERNUS_HOST")); v != "" {
		cfg.Host = v
	}
	if v := strings.TrimSpace(os.Getenv("KERNUS_INTERVAL")); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d > 0 {
			cfg.Interval = Duration(d)
		}
	}
	if v := strings.TrimSpace(os.Getenv("KERNUS_WEB_ADDR")); v != "" {
		cfg.Web.Addr = v
	}
	if v := strings.TrimSpace(os.Getenv("KERNUS_WEB_ENABLED")); v != "" {
		cfg.Web.Enabled = v == "1" || strings.EqualFold(v, "true")
	}
	if v := strings.TrimSpace(os.Getenv("KERNUS_DB_PATH")); v != "" {
		cfg.Storage.Path = v
	}
	if v := strings.TrimSpace(os.Getenv("KERNUS_DOCKER_HOST")); v != "" {
		cfg.Docker.Host = v
	}
	if v := strings.TrimSpace(os.Getenv("KERNUS_ALL_CONTAINERS")); v == "1" || strings.EqualFold(v, "true") {
		cfg.Docker.AllContainers = true
	}
	if v := strings.TrimSpace(os.Getenv("KERNUS_NAME_PREFIXES")); v != "" {
		var prefixes []string
		for _, p := range strings.Split(v, ",") {
			p = strings.TrimSpace(p)
			if p != "" {
				prefixes = append(prefixes, p)
			}
		}
		if len(prefixes) > 0 {
			cfg.Docker.NamePrefixes = prefixes
		}
	}
}

func applyDefaults(cfg *Config) {
	if strings.TrimSpace(cfg.Host) == "" {
		hn, _ := os.Hostname()
		if hn == "" {
			hn = "localhost"
		}
		cfg.Host = hn
	}
	if cfg.Interval.Std() <= 0 {
		cfg.Interval = Duration(15 * time.Second)
	}
	if cfg.Web.Addr == "" {
		cfg.Web.Addr = ":8080"
	}
	if cfg.Storage.Path == "" {
		cfg.Storage.Path = "./data/kernus.db"
	}
	if cfg.Storage.RetentionDays <= 0 {
		cfg.Storage.RetentionDays = 30
	}
	if cfg.Rules.Cooldown.Std() <= 0 {
		cfg.Rules.Cooldown = Duration(15 * time.Minute)
	}
	if cfg.Rules.OnRestartLoop.Threshold <= 0 {
		cfg.Rules.OnRestartLoop.Threshold = 3
	}
	if cfg.Rules.OnRestartLoop.Window.Std() <= 0 {
		cfg.Rules.OnRestartLoop.Window = Duration(10 * time.Minute)
	}
	for i := range cfg.Notifiers {
		if cfg.Notifiers[i].Name == "" {
			cfg.Notifiers[i].Name = fmt.Sprintf("%s-%d", cfg.Notifiers[i].Type, i+1)
		}
		if cfg.Notifiers[i].Type == "smtp" {
			if cfg.Notifiers[i].Port == 0 {
				cfg.Notifiers[i].Port = 587
			}
			if cfg.Notifiers[i].TLSMode == "" {
				cfg.Notifiers[i].TLSMode = "starttls"
			}
		}
		if cfg.Notifiers[i].Type == "whatsapp_cloud" && cfg.Notifiers[i].TemplateLang == "" {
			cfg.Notifiers[i].TemplateLang = "en_US"
		}
	}
}

func (c *Config) Validate() error {
	if c.Interval.Std() < time.Second {
		return fmt.Errorf("interval must be at least 1s")
	}
	if c.Rules.CPUPercent.Enabled && c.Rules.CPUPercent.Threshold <= 0 {
		return fmt.Errorf("rules.cpu_percent.threshold must be > 0")
	}
	if c.Rules.MemoryPercent.Enabled && (c.Rules.MemoryPercent.Threshold <= 0 || c.Rules.MemoryPercent.Threshold > 100) {
		return fmt.Errorf("rules.memory_percent.threshold must be between 1 and 100")
	}
	for i, n := range c.Notifiers {
		if !n.Enabled {
			continue
		}
		if err := ValidateNotifier(n); err != nil {
			return fmt.Errorf("notifiers[%d] (%s): %w", i, n.Name, err)
		}
	}
	return nil
}

func ValidateNotifier(n NotifierConfig) error {
	switch strings.ToLower(strings.TrimSpace(n.Type)) {
	case "resend":
		if n.APIKey == "" {
			return fmt.Errorf("resend requires api_key")
		}
		if n.From == "" || len(n.To) == 0 {
			return fmt.Errorf("resend requires from and at least one recipient in to")
		}
	case "smtp":
		if n.Host == "" || n.From == "" || len(n.To) == 0 {
			return fmt.Errorf("smtp requires host, from, and at least one recipient in to")
		}
	case "whatsapp_cloud":
		if n.PhoneNumberID == "" || n.AccessToken == "" || len(n.To) == 0 {
			return fmt.Errorf("whatsapp_cloud requires phone_number_id, access_token, and to")
		}
		if !n.UseTextMode && n.TemplateName == "" {
			return fmt.Errorf("whatsapp_cloud requires template_name (or set use_text_mode: true)")
		}
	case "twilio":
		if n.AccountSID == "" || n.AuthToken == "" || n.From == "" || len(n.To) == 0 {
			return fmt.Errorf("twilio requires account_sid, auth_token, from, and to")
		}
	case "telegram":
		if n.BotToken == "" || n.ChatID == "" {
			return fmt.Errorf("telegram requires bot_token and chat_id")
		}
	case "discord", "slack":
		if n.WebhookURL == "" {
			return fmt.Errorf("%s requires webhook_url", n.Type)
		}
	case "webhook":
		if n.URL == "" {
			return fmt.Errorf("webhook requires url")
		}
	default:
		return fmt.Errorf("unsupported notifier type %q", n.Type)
	}
	return nil
}

// ExportYAML serializes the config with secret fields redacted as ${ENV_VAR} placeholders
// so users can safely commit the exported file to Git.
func ExportYAML(cfg *Config) ([]byte, error) {
	clone := *cfg
	clone.Notifiers = make([]NotifierConfig, len(cfg.Notifiers))
	for i, n := range cfg.Notifiers {
		copyN := n
		prefix := strings.ToUpper(strings.ReplaceAll(strings.ReplaceAll(copyN.Name, "-", "_"), " ", "_"))
		if copyN.APIKey != "" {
			copyN.APIKey = fmt.Sprintf("${%s_API_KEY}", prefix)
		}
		if copyN.Password != "" {
			copyN.Password = fmt.Sprintf("${%s_PASSWORD}", prefix)
		}
		if copyN.AccessToken != "" {
			copyN.AccessToken = fmt.Sprintf("${%s_ACCESS_TOKEN}", prefix)
		}
		if copyN.AuthToken != "" {
			copyN.AuthToken = fmt.Sprintf("${%s_AUTH_TOKEN}", prefix)
		}
		if copyN.BotToken != "" {
			copyN.BotToken = fmt.Sprintf("${%s_BOT_TOKEN}", prefix)
		}
		if copyN.Secret != "" {
			copyN.Secret = fmt.Sprintf("${%s_SECRET}", prefix)
		}
		clone.Notifiers[i] = copyN
	}
	return yaml.Marshal(&clone)
}

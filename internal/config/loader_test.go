package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadExpandsEnvAndValidates(t *testing.T) {
	t.Setenv("TEST_RESEND_KEY", "re_secret_123")

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "kernus.yaml")
	content := `
host: test-vps
interval: 10s
notifiers:
  - name: resend-main
    type: resend
    enabled: true
    api_key: "${TEST_RESEND_KEY}"
    from: "Kernus <alerts@example.com>"
    to: ["ops@example.com"]
`
	if err := os.WriteFile(cfgPath, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if cfg.Host != "test-vps" {
		t.Fatalf("expected host test-vps, got %s", cfg.Host)
	}
	if len(cfg.Notifiers) != 1 || cfg.Notifiers[0].APIKey != "re_secret_123" {
		t.Fatalf("expected expanded api_key, got %+v", cfg.Notifiers)
	}

	exported, err := ExportYAML(cfg)
	if err != nil {
		t.Fatalf("ExportYAML failed: %v", err)
	}
	if strings.Contains(string(exported), "re_secret_123") {
		t.Fatalf("exported YAML leaked secret key:\n%s", string(exported))
	}
}

func TestValidateNotifierErrors(t *testing.T) {
	if err := ValidateNotifier(NotifierConfig{Type: "resend", Enabled: true}); err == nil {
		t.Fatal("expected error for incomplete resend notifier")
	}
	if err := ValidateNotifier(NotifierConfig{Type: "whatsapp_cloud", Enabled: true, PhoneNumberID: "1", AccessToken: "t", To: []string{"5511"}}); err == nil {
		t.Fatal("expected error when template_name is missing and use_text_mode is false")
	}
	if err := ValidateNotifier(NotifierConfig{Type: "unknown", Enabled: true}); err == nil {
		t.Fatal("expected error for unsupported notifier type")
	}
}

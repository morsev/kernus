package notify

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/morsev/kernus/internal/config"
	"github.com/morsev/kernus/internal/rules"
)

func sampleAlert() rules.Alert {
	return rules.Alert{
		ContainerID:   "abc123456789",
		ContainerName: "payments-api",
		HostName:      "prod-01",
		EventType:     "oom_kill",
		Severity:      "critical",
		ExitCode:      137,
		ExitReason:    "oom_killed",
		OOMKilled:     true,
		Summary:       "Container payments-api was OOM killed",
		LogLines:      []string{"2026-01-01T00:00:00Z [fatal] out of memory"},
		Timestamp:     time.Now().UTC(),
	}
}

func TestResendNotifier(t *testing.T) {
	var authHeader, bodyStr string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authHeader = r.Header.Get("Authorization")
		b, _ := io.ReadAll(r.Body)
		bodyStr = string(b)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"email_123"}`))
	}))
	defer srv.Close()

	n := NewResendNotifier(config.NotifierConfig{
		Name:   "resend-test",
		Type:   "resend",
		APIKey: "re_test_key",
		From:   "Kernus <alerts@example.com>",
		To:     []string{"ops@example.com"},
	})
	n.apiURL = srv.URL

	if err := n.Send(context.Background(), sampleAlert()); err != nil {
		t.Fatalf("Resend Send failed: %v", err)
	}
	if authHeader != "Bearer re_test_key" {
		t.Fatalf("unexpected auth header: %s", authHeader)
	}
	if !strings.Contains(bodyStr, "payments-api") {
		t.Fatalf("expected container name in body: %s", bodyStr)
	}
}

func TestWhatsAppCloudNotifierTemplate(t *testing.T) {
	var gotPath, gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	n := NewWhatsAppCloudNotifier(config.NotifierConfig{
		Name:          "wa-test",
		Type:          "whatsapp_cloud",
		PhoneNumberID: "123456",
		AccessToken:   "ea_token",
		To:            []string{"5511999999999"},
		TemplateName:  "kernus_alert",
		TemplateLang:  "pt_BR",
	})
	n.baseURL = srv.URL

	if err := n.Send(context.Background(), sampleAlert()); err != nil {
		t.Fatalf("WhatsApp Send failed: %v", err)
	}
	if gotPath != "/123456/messages" {
		t.Fatalf("unexpected path: %s", gotPath)
	}
	if !strings.Contains(gotBody, `"type":"template"`) || !strings.Contains(gotBody, "kernus_alert") {
		t.Fatalf("unexpected payload: %s", gotBody)
	}
}

func TestTwilioNotifier(t *testing.T) {
	var gotUser, gotPass, gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotUser, gotPass, _ = r.BasicAuth()
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		w.WriteHeader(http.StatusCreated)
	}))
	defer srv.Close()

	n := NewTwilioNotifier(config.NotifierConfig{
		Name:       "twilio-test",
		Type:       "twilio",
		AccountSID: "AC123",
		AuthToken:  "secret_tok",
		From:       "whatsapp:+14155238886",
		To:         []string{"whatsapp:+5511999999999"},
	})
	n.baseURL = srv.URL

	if err := n.Send(context.Background(), sampleAlert()); err != nil {
		t.Fatalf("Twilio Send failed: %v", err)
	}
	if gotUser != "AC123" || gotPass != "secret_tok" {
		t.Fatalf("unexpected basic auth: %s / %s", gotUser, gotPass)
	}
	if !strings.Contains(gotBody, "payments-api") {
		t.Fatalf("unexpected form body: %s", gotBody)
	}
}

func TestWebhookHMACSignature(t *testing.T) {
	var sig string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sig = r.Header.Get("X-Kernus-Signature")
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	n := NewWebhookNotifier(config.NotifierConfig{
		Name:   "wh-test",
		Type:   "webhook",
		URL:    srv.URL,
		Secret: "my-secret",
	})
	if err := n.Send(context.Background(), sampleAlert()); err != nil {
		t.Fatalf("Webhook Send failed: %v", err)
	}
	if !strings.HasPrefix(sig, "sha256=") {
		t.Fatalf("expected sha256 signature header, got %q", sig)
	}
}

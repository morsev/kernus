package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/morsev/kernus/internal/config"
	"github.com/morsev/kernus/internal/rules"
)

const defaultMetaGraphBaseURL = "https://graph.facebook.com/v21.0"

// WhatsAppCloudNotifier sends alerts via Meta's official WhatsApp Cloud API.
type WhatsAppCloudNotifier struct {
	name          string
	phoneNumberID string
	accessToken   string
	to            []string
	templateName  string
	templateLang  string
	useTextMode   bool
	baseURL       string
	client        *http.Client
}

func NewWhatsAppCloudNotifier(cfg config.NotifierConfig) *WhatsAppCloudNotifier {
	lang := strings.TrimSpace(cfg.TemplateLang)
	if lang == "" {
		lang = "en_US"
	}
	return &WhatsAppCloudNotifier{
		name:          cfg.Name,
		phoneNumberID: strings.TrimSpace(cfg.PhoneNumberID),
		accessToken:   strings.TrimSpace(cfg.AccessToken),
		to:            cfg.To,
		templateName:  strings.TrimSpace(cfg.TemplateName),
		templateLang:  lang,
		useTextMode:   cfg.UseTextMode,
		baseURL:       defaultMetaGraphBaseURL,
		client:        &http.Client{Timeout: 10 * time.Second},
	}
}

func (w *WhatsAppCloudNotifier) Name() string { return w.name }
func (w *WhatsAppCloudNotifier) Type() string { return "whatsapp_cloud" }

func (w *WhatsAppCloudNotifier) Send(ctx context.Context, alert rules.Alert) error {
	endpoint := fmt.Sprintf("%s/%s/messages", strings.TrimRight(w.baseURL, "/"), w.phoneNumberID)

	var errs []string
	for _, recipient := range w.to {
		recipient = strings.TrimSpace(recipient)
		if recipient == "" {
			continue
		}
		payload := w.buildPayload(recipient, alert)
		raw, err := json.Marshal(payload)
		if err != nil {
			errs = append(errs, err.Error())
			continue
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
		if err != nil {
			errs = append(errs, err.Error())
			continue
		}
		req.Header.Set("Authorization", "Bearer "+w.accessToken)
		req.Header.Set("Content-Type", "application/json")

		resp, err := w.client.Do(req)
		if err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", recipient, err))
			continue
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		resp.Body.Close()

		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			errs = append(errs, fmt.Sprintf("%s: status %d: %s", recipient, resp.StatusCode, strings.TrimSpace(string(body))))
		}
	}

	if len(errs) > 0 {
		return fmt.Errorf("whatsapp_cloud errors: %s", strings.Join(errs, "; "))
	}
	return nil
}

func (w *WhatsAppCloudNotifier) buildPayload(recipient string, alert rules.Alert) map[string]any {
	if w.useTextMode || w.templateName == "" {
		return map[string]any{
			"messaging_product": "whatsapp",
			"to":                recipient,
			"type":              "text",
			"text": map[string]any{
				"preview_url": false,
				"body":        FormatShortMessage(alert),
			},
		}
	}

	// Official Meta Template Message (required outside the 24h customer-service window).
	// Template body parameters: {{1}}=container, {{2}}=event, {{3}}=host, {{4}}=summary
	return map[string]any{
		"messaging_product": "whatsapp",
		"to":                recipient,
		"type":              "template",
		"template": map[string]any{
			"name": w.templateName,
			"language": map[string]any{
				"code": w.templateLang,
			},
			"components": []map[string]any{
				{
					"type": "body",
					"parameters": []map[string]any{
						{"type": "text", "text": alert.ContainerName},
						{"type": "text", "text": alert.EventType},
						{"type": "text", "text": alert.HostName},
						{"type": "text", "text": alert.Summary},
					},
				},
			},
		},
	}
}

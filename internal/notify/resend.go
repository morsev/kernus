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

const defaultResendAPIURL = "https://api.resend.com/emails"

type ResendNotifier struct {
	name    string
	apiKey  string
	from    string
	to      []string
	apiURL  string
	client  *http.Client
}

func NewResendNotifier(cfg config.NotifierConfig) *ResendNotifier {
	return &ResendNotifier{
		name:   cfg.Name,
		apiKey: strings.TrimSpace(cfg.APIKey),
		from:   strings.TrimSpace(cfg.From),
		to:     cfg.To,
		apiURL: defaultResendAPIURL,
		client: &http.Client{Timeout: 10 * time.Second},
	}
}

func (r *ResendNotifier) Name() string { return r.name }
func (r *ResendNotifier) Type() string { return "resend" }

func (r *ResendNotifier) Send(ctx context.Context, alert rules.Alert) error {
	payload := map[string]any{
		"from":    r.from,
		"to":      r.to,
		"subject": FormatSubject(alert),
		"html":    FormatHTML(alert),
		"text":    FormatPlainText(alert),
	}

	raw, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("resend marshal: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.apiURL, bytes.NewReader(raw))
	if err != nil {
		return fmt.Errorf("resend request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+r.apiKey)
	req.Header.Set("Content-Type", "application/json")

	resp, err := r.client.Do(req)
	if err != nil {
		return fmt.Errorf("resend send: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("resend status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return nil
}

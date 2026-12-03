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

type SlackNotifier struct {
	name       string
	webhookURL string
	client     *http.Client
}

func NewSlackNotifier(cfg config.NotifierConfig) *SlackNotifier {
	return &SlackNotifier{
		name:       cfg.Name,
		webhookURL: strings.TrimSpace(cfg.WebhookURL),
		client:     &http.Client{Timeout: 10 * time.Second},
	}
}

func (s *SlackNotifier) Name() string { return s.name }
func (s *SlackNotifier) Type() string { return "slack" }

func (s *SlackNotifier) Send(ctx context.Context, alert rules.Alert) error {
	payload := map[string]any{
		"text": FormatShortMessage(alert),
	}

	raw, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("slack marshal: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.webhookURL, bytes.NewReader(raw))
	if err != nil {
		return fmt.Errorf("slack request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := s.client.Do(req)
	if err != nil {
		return fmt.Errorf("slack send: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("slack status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return nil
}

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

type DiscordNotifier struct {
	name       string
	webhookURL string
	client     *http.Client
}

func NewDiscordNotifier(cfg config.NotifierConfig) *DiscordNotifier {
	return &DiscordNotifier{
		name:       cfg.Name,
		webhookURL: strings.TrimSpace(cfg.WebhookURL),
		client:     &http.Client{Timeout: 10 * time.Second},
	}
}

func (d *DiscordNotifier) Name() string { return d.name }
func (d *DiscordNotifier) Type() string { return "discord" }

func (d *DiscordNotifier) Send(ctx context.Context, alert rules.Alert) error {
	color := 0xf59e0b // warning amber
	switch alert.Severity {
	case "critical":
		color = 0xef4444
	case "info":
		color = 0x10b981
	}

	desc := alert.Summary
	if len(alert.LogLines) > 0 {
		tail := alert.LogLines
		if len(tail) > 12 {
			tail = tail[len(tail)-12:]
		}
		joined := strings.Join(tail, "\n")
		if len(joined) > 1500 {
			joined = joined[len(joined)-1500:]
		}
		desc += "\n```log\n" + joined + "\n```"
	}

	fields := []map[string]any{
		{"name": "Host", "value": alert.HostName, "inline": true},
		{"name": "Container", "value": alert.ContainerName, "inline": true},
		{"name": "Event", "value": alert.EventType, "inline": true},
	}
	if alert.ExitCode != 0 || alert.ExitReason != "" {
		fields = append(fields, map[string]any{
			"name":   "Exit",
			"value":  fmt.Sprintf("code=%d (%s)", alert.ExitCode, alert.ExitReason),
			"inline": true,
		})
	}

	payload := map[string]any{
		"username": "Kernus",
		"embeds": []map[string]any{
			{
				"title":       FormatSubject(alert),
				"description": desc,
				"color":       color,
				"fields":      fields,
				"timestamp":   alert.Timestamp.UTC().Format(time.RFC3339),
			},
		},
	}

	raw, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("discord marshal: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.webhookURL, bytes.NewReader(raw))
	if err != nil {
		return fmt.Errorf("discord request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := d.client.Do(req)
	if err != nil {
		return fmt.Errorf("discord send: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("discord status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return nil
}

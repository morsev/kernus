package notify

import (
	"context"
	"fmt"
	"strings"

	"github.com/morsev/kernus/internal/config"
	"github.com/morsev/kernus/internal/rules"
)

type Notifier interface {
	Name() string
	Type() string
	Send(ctx context.Context, alert rules.Alert) error
}

// Build creates a Notifier instance from a NotifierConfig.
func Build(cfg config.NotifierConfig) (Notifier, error) {
	if err := config.ValidateNotifier(cfg); err != nil {
		return nil, err
	}
	switch strings.ToLower(strings.TrimSpace(cfg.Type)) {
	case "resend":
		return NewResendNotifier(cfg), nil
	case "smtp":
		return NewSMTPNotifier(cfg), nil
	case "whatsapp_cloud":
		return NewWhatsAppCloudNotifier(cfg), nil
	case "twilio":
		return NewTwilioNotifier(cfg), nil
	case "telegram":
		return NewTelegramNotifier(cfg), nil
	case "discord":
		return NewDiscordNotifier(cfg), nil
	case "slack":
		return NewSlackNotifier(cfg), nil
	case "webhook":
		return NewWebhookNotifier(cfg), nil
	default:
		return nil, fmt.Errorf("unsupported notifier type %q", cfg.Type)
	}
}

package notify

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/morsev/kernus/internal/config"
	"github.com/morsev/kernus/internal/rules"
)

const defaultTwilioBaseURL = "https://api.twilio.com/2010-04-01"

// TwilioNotifier sends SMS or WhatsApp alerts via Twilio's REST API without external SDK bloat.
type TwilioNotifier struct {
	name       string
	accountSID string
	authToken  string
	from       string
	to         []string
	contentSID string
	baseURL    string
	client     *http.Client
}

func NewTwilioNotifier(cfg config.NotifierConfig) *TwilioNotifier {
	return &TwilioNotifier{
		name:       cfg.Name,
		accountSID: strings.TrimSpace(cfg.AccountSID),
		authToken:  strings.TrimSpace(cfg.AuthToken),
		from:       strings.TrimSpace(cfg.From),
		to:         cfg.To,
		contentSID: strings.TrimSpace(cfg.ContentSID),
		baseURL:    defaultTwilioBaseURL,
		client:     &http.Client{Timeout: 10 * time.Second},
	}
}

func (t *TwilioNotifier) Name() string { return t.name }
func (t *TwilioNotifier) Type() string { return "twilio" }

func (t *TwilioNotifier) Send(ctx context.Context, alert rules.Alert) error {
	endpoint := fmt.Sprintf("%s/Accounts/%s/Messages.json", strings.TrimRight(t.baseURL, "/"), t.accountSID)
	bodyText := FormatShortMessage(alert)

	var errs []string
	for _, recipient := range t.to {
		recipient = strings.TrimSpace(recipient)
		if recipient == "" {
			continue
		}
		form := url.Values{}
		form.Set("From", t.from)
		form.Set("To", recipient)
		if t.contentSID != "" {
			form.Set("ContentSid", t.contentSID)
			vars, _ := json.Marshal(map[string]string{
				"1": alert.ContainerName,
				"2": alert.EventType,
				"3": alert.HostName,
				"4": alert.Summary,
			})
			form.Set("ContentVariables", string(vars))
		} else {
			form.Set("Body", bodyText)
		}

		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
		if err != nil {
			errs = append(errs, err.Error())
			continue
		}
		req.SetBasicAuth(t.accountSID, t.authToken)
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

		resp, err := t.client.Do(req)
		if err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", recipient, err))
			continue
		}
		respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		resp.Body.Close()

		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			errs = append(errs, fmt.Sprintf("%s: status %d: %s", recipient, resp.StatusCode, strings.TrimSpace(string(respBody))))
		}
	}

	if len(errs) > 0 {
		return fmt.Errorf("twilio errors: %s", strings.Join(errs, "; "))
	}
	return nil
}

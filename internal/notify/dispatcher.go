package notify

import (
	"context"
	"sync"
	"time"

	"github.com/morsev/kernus/internal/config"
	"github.com/morsev/kernus/internal/rules"
)

type DeliveryResult struct {
	NotifierName string
	NotifierType string
	Status       string // sent | failed
	Error        string
	SentAt       time.Time
}

type ResultHook func(incidentID string, res DeliveryResult)

type Dispatcher struct {
	mu        sync.RWMutex
	notifiers []Notifier
	onResult  ResultHook
}

func NewDispatcher(cfgs []config.NotifierConfig, hook ResultHook) (*Dispatcher, []error) {
	d := &Dispatcher{onResult: hook}
	errs := d.Reload(cfgs)
	return d, errs
}

func (d *Dispatcher) Reload(cfgs []config.NotifierConfig) []error {
	var built []Notifier
	var errs []error
	for _, cfg := range cfgs {
		if !cfg.Enabled {
			continue
		}
		n, err := Build(cfg)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		built = append(built, n)
	}
	d.mu.Lock()
	d.notifiers = built
	d.mu.Unlock()
	return errs
}

func (d *Dispatcher) Count() int {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return len(d.notifiers)
}

// Dispatch sends an alert to all active notifiers concurrently with up to 3 attempts on failure.
func (d *Dispatcher) Dispatch(ctx context.Context, incidentID string, alert rules.Alert) []DeliveryResult {
	d.mu.RLock()
	targets := make([]Notifier, len(d.notifiers))
	copy(targets, d.notifiers)
	hook := d.onResult
	d.mu.RUnlock()

	if len(targets) == 0 {
		return nil
	}

	results := make([]DeliveryResult, len(targets))
	var wg sync.WaitGroup
	for i, n := range targets {
		wg.Add(1)
		go func(idx int, notifier Notifier) {
			defer wg.Done()
			res := sendWithRetry(ctx, notifier, alert)
			results[idx] = res
			if hook != nil {
				hook(incidentID, res)
			}
		}(i, n)
	}
	wg.Wait()
	return results
}

func sendWithRetry(ctx context.Context, n Notifier, alert rules.Alert) DeliveryResult {
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		sendCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		err := n.Send(sendCtx, alert)
		cancel()
		if err == nil {
			return DeliveryResult{
				NotifierName: n.Name(),
				NotifierType: n.Type(),
				Status:       "sent",
				SentAt:       time.Now().UTC(),
			}
		}
		lastErr = err
		if attempt < 2 {
			wait := time.Duration(1<<attempt) * time.Second
			select {
			case <-ctx.Done():
				break
			case <-time.After(wait):
			}
		}
	}
	errMsg := ""
	if lastErr != nil {
		errMsg = lastErr.Error()
	}
	return DeliveryResult{
		NotifierName: n.Name(),
		NotifierType: n.Type(),
		Status:       "failed",
		Error:        errMsg,
		SentAt:       time.Now().UTC(),
	}
}

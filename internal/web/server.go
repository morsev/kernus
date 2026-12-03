package web

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/morsev/kernus/internal/agent"
	"github.com/morsev/kernus/internal/config"
	"github.com/morsev/kernus/internal/metrics"
	"github.com/morsev/kernus/internal/notify"
	"github.com/morsev/kernus/internal/rules"
	"github.com/morsev/kernus/internal/store"
)

//go:embed ui/*
var uiFS embed.FS

type MetricPoint struct {
	CPU float32 `json:"c"`
	Mem float32 `json:"m"`
}

type LiveState struct {
	HostName   string                   `json:"host_name"`
	UpdatedAt  time.Time                `json:"updated_at"`
	Containers []agent.ContainerMetric  `json:"containers"`
	History    map[string][]MetricPoint `json:"history,omitempty"`
	Host       *metrics.Snapshot        `json:"host,omitempty"`
}

type Server struct {
	addr       string
	baseCfg    *config.Config
	store      *store.Store
	engine     *rules.Engine
	dispatcher *notify.Dispatcher
	sessions   *SessionManager
	limiter    *loginRateLimiter

	stateMu sync.RWMutex
	state   LiveState
	history map[string][]MetricPoint

	sseMu   sync.Mutex
	clients map[chan []byte]struct{}

	httpServer *http.Server
}

func NewServer(addr string, cfg *config.Config, st *store.Store, eng *rules.Engine, disp *notify.Dispatcher) *Server {
	s := &Server{
		addr:       addr,
		baseCfg:    cfg,
		store:      st,
		engine:     eng,
		dispatcher: disp,
		sessions:   NewSessionManager(st.SigningKey()),
		limiter:    newLoginRateLimiter(),
		history:    make(map[string][]MetricPoint),
		clients:    make(map[chan []byte]struct{}),
		state: LiveState{
			HostName:   cfg.Host,
			UpdatedAt:  time.Now().UTC(),
			Containers: []agent.ContainerMetric{},
		},
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/health", s.handleHealth)
	mux.HandleFunc("GET /api/auth/status", s.handleAuthStatus)
	mux.HandleFunc("POST /api/auth/setup", s.handleAuthSetup)
	mux.HandleFunc("POST /api/auth/login", s.handleAuthLogin)
	mux.HandleFunc("POST /api/auth/logout", s.handleAuthLogout)

	mux.HandleFunc("GET /api/state", s.requireAuth(s.handleGetState))
	mux.HandleFunc("GET /api/events", s.requireAuth(s.handleSSE))
	mux.HandleFunc("GET /api/incidents", s.requireAuth(s.handleListIncidents))
	mux.HandleFunc("GET /api/notifiers", s.requireAuth(s.handleListNotifiers))
	mux.HandleFunc("POST /api/notifiers", s.requireAuth(s.handleSaveNotifier))
	mux.HandleFunc("DELETE /api/notifiers/{id}", s.requireAuth(s.handleDeleteNotifier))
	mux.HandleFunc("POST /api/notifiers/test", s.requireAuth(s.handleTestNotifier))
	mux.HandleFunc("GET /api/rules", s.requireAuth(s.handleGetRules))
	mux.HandleFunc("PUT /api/rules", s.requireAuth(s.handleUpdateRules))
	mux.HandleFunc("GET /api/export/yaml", s.requireAuth(s.handleExportYAML))

	sub, _ := fs.Sub(uiFS, "ui")
	fileServer := http.FileServer(http.FS(sub))
	mux.Handle("GET /", fileServer)

	s.httpServer = &http.Server{
		Addr:              addr,
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}
	return s
}

func (s *Server) Start(ctx context.Context) error {
	go func() {
		<-ctx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = s.httpServer.Shutdown(shutCtx)
	}()

	err := s.httpServer.ListenAndServe()
	if err == http.ErrServerClosed {
		return nil
	}
	return err
}

func (s *Server) Handler() http.Handler {
	return s.httpServer.Handler
}

func (s *Server) UpdateLiveState(containers []agent.ContainerMetric, hostSnap *metrics.Snapshot) {
	const maxPoints = 60

	s.stateMu.Lock()
	activeIDs := make(map[string]struct{}, len(containers))
	for _, c := range containers {
		activeIDs[c.ID] = struct{}{}
		var memPct float32
		if c.MemoryLimit > 0 {
			memPct = float32(float64(c.MemoryUsed) / float64(c.MemoryLimit) * 100.0)
		}
		pts := append(s.history[c.ID], MetricPoint{CPU: c.CPUPercent, Mem: memPct})
		if len(pts) > maxPoints {
			pts = pts[len(pts)-maxPoints:]
		}
		s.history[c.ID] = pts
	}
	for id := range s.history {
		if _, ok := activeIDs[id]; !ok {
			delete(s.history, id)
		}
	}

	histCopy := make(map[string][]MetricPoint, len(s.history))
	for id, pts := range s.history {
		cp := make([]MetricPoint, len(pts))
		copy(cp, pts)
		histCopy[id] = cp
	}

	st := LiveState{
		HostName:   s.baseCfg.Host,
		UpdatedAt:  time.Now().UTC(),
		Containers: containers,
		History:    histCopy,
		Host:       hostSnap,
	}
	s.state = st
	s.stateMu.Unlock()

	raw, err := json.Marshal(st)
	if err != nil {
		return
	}
	s.broadcastSSE(raw)
}

func (s *Server) broadcastSSE(payload []byte) {
	s.sseMu.Lock()
	defer s.sseMu.Unlock()
	for ch := range s.clients {
		select {
		case ch <- payload:
		default:
		}
	}
}

func (s *Server) requireAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if _, ok := s.sessions.Validate(r); !ok {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
			return
		}
		next(w, r)
	}
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "host": s.baseCfg.Host})
}

func (s *Server) handleAuthStatus(w http.ResponseWriter, r *http.Request) {
	hasUsers, err := s.store.HasUsers()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	user, loggedIn := s.sessions.Validate(r)
	writeJSON(w, http.StatusOK, map[string]any{
		"needs_setup": !hasUsers,
		"logged_in":   loggedIn,
		"username":    user,
		"host":        s.baseCfg.Host,
	})
}

func (s *Server) handleAuthSetup(w http.ResponseWriter, r *http.Request) {
	hasUsers, err := s.store.HasUsers()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if hasUsers {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "admin already configured"})
		return
	}
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	body.Username = strings.TrimSpace(body.Username)
	if len(body.Username) < 3 || len(body.Password) < 6 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "username (>=3 chars) and password (>=6 chars) required"})
		return
	}
	hash, err := HashPassword(body.Password)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "hash failed"})
		return
	}
	if err := s.store.CreateUser(body.Username, hash); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	s.setSessionCookie(w, s.sessions.Create(body.Username))
	writeJSON(w, http.StatusCreated, map[string]any{"ok": true, "username": body.Username})
}

func (s *Server) handleAuthLogin(w http.ResponseWriter, r *http.Request) {
	if !s.limiter.Allow(r) {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "too many failed login attempts, wait 1 minute"})
		return
	}
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	u, err := s.store.GetUserByUsername(strings.TrimSpace(body.Username))
	if err != nil || !VerifyPassword(u.PasswordHash, body.Password) {
		s.limiter.RecordFailure(r)
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid credentials"})
		return
	}
	s.setSessionCookie(w, s.sessions.Create(u.Username))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "username": u.Username})
}

func (s *Server) handleAuthLogout(w http.ResponseWriter, _ *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) setSessionCookie(w http.ResponseWriter, token string) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    token,
		Path:     "/",
		MaxAge:   int((7 * 24 * time.Hour).Seconds()),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
}

func (s *Server) handleGetState(w http.ResponseWriter, _ *http.Request) {
	s.stateMu.RLock()
	st := s.state
	s.stateMu.RUnlock()
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleSSE(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	ch := make(chan []byte, 4)
	s.sseMu.Lock()
	s.clients[ch] = struct{}{}
	s.sseMu.Unlock()
	defer func() {
		s.sseMu.Lock()
		delete(s.clients, ch)
		s.sseMu.Unlock()
	}()

	// Send initial snapshot immediately
	s.stateMu.RLock()
	initRaw, _ := json.Marshal(s.state)
	s.stateMu.RUnlock()
	fmt.Fprintf(w, "data: %s\n\n", initRaw)
	flusher.Flush()

	keepAlive := time.NewTicker(25 * time.Second)
	defer keepAlive.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case payload := <-ch:
			fmt.Fprintf(w, "data: %s\n\n", payload)
			flusher.Flush()
		case <-keepAlive.C:
			fmt.Fprintf(w, ": ping\n\n")
			flusher.Flush()
		}
	}
}

func (s *Server) handleListIncidents(w http.ResponseWriter, _ *http.Request) {
	items, err := s.store.ListIncidents(100)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if items == nil {
		items = []store.Incident{}
	}
	writeJSON(w, http.StatusOK, items)
}

func (s *Server) mergedNotifiers() ([]config.NotifierConfig, error) {
	uiList, err := s.store.ListNotifierConfigs()
	if err != nil {
		return nil, err
	}
	all := make([]config.NotifierConfig, 0, len(s.baseCfg.Notifiers)+len(uiList))
	for _, n := range s.baseCfg.Notifiers {
		copyN := n
		copyN.Managed = "yaml"
		all = append(all, copyN)
	}
	all = append(all, uiList...)
	return all, nil
}

func (s *Server) reloadNotifiers() error {
	all, err := s.mergedNotifiers()
	if err != nil {
		return err
	}
	s.dispatcher.Reload(all)
	return nil
}

func redactNotifier(n config.NotifierConfig) config.NotifierConfig {
	mask := func(v string) string {
		if v == "" {
			return ""
		}
		return "••••••••"
	}
	n.APIKey = mask(n.APIKey)
	n.Password = mask(n.Password)
	n.AccessToken = mask(n.AccessToken)
	n.AuthToken = mask(n.AuthToken)
	n.BotToken = mask(n.BotToken)
	n.Secret = mask(n.Secret)
	return n
}

func (s *Server) handleListNotifiers(w http.ResponseWriter, _ *http.Request) {
	all, err := s.mergedNotifiers()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	redacted := make([]config.NotifierConfig, len(all))
	for i, n := range all {
		redacted[i] = redactNotifier(n)
	}
	writeJSON(w, http.StatusOK, redacted)
}

func (s *Server) handleSaveNotifier(w http.ResponseWriter, r *http.Request) {
	var cfg config.NotifierConfig
	if err := json.NewDecoder(r.Body).Decode(&cfg); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	if cfg.Name == "" {
		cfg.Name = cfg.Type
	}
	if cfg.Enabled {
		if err := config.ValidateNotifier(cfg); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
	}
	saved, err := s.store.SaveNotifierConfig(cfg)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	_ = s.reloadNotifiers()
	writeJSON(w, http.StatusOK, redactNotifier(saved))
}

func (s *Server) handleDeleteNotifier(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "missing id"})
		return
	}
	if err := s.store.DeleteNotifierConfig(id); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	_ = s.reloadNotifiers()
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleTestNotifier(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ChannelName string `json:"channel_name"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)

	all, err := s.mergedNotifiers()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	testAlert := rules.Alert{
		ContainerID:   "test00000000",
		ContainerName: "kernus-test",
		HostName:      s.baseCfg.Host,
		EventType:     "crash",
		Severity:      "warning",
		ExitCode:      137,
		ExitReason:    "oom_killed",
		OOMKilled:     true,
		Summary:       "Test notification from Kernus Web UI",
		LogLines: []string{
			time.Now().UTC().Format(time.RFC3339) + " [info] Simulated container log line",
			time.Now().UTC().Format(time.RFC3339) + " [fatal] Out of memory: test alert",
		},
		Timestamp: time.Now().UTC(),
	}

	var results []notify.DeliveryResult
	for _, nCfg := range all {
		if !nCfg.Enabled {
			continue
		}
		if req.ChannelName != "" && nCfg.Name != req.ChannelName {
			continue
		}
		notifier, buildErr := notify.Build(nCfg)
		if buildErr != nil {
			results = append(results, notify.DeliveryResult{
				NotifierName: nCfg.Name,
				NotifierType: nCfg.Type,
				Status:       "failed",
				Error:        buildErr.Error(),
				SentAt:       time.Now().UTC(),
			})
			continue
		}
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		err := notifier.Send(ctx, testAlert)
		cancel()
		res := notify.DeliveryResult{
			NotifierName: notifier.Name(),
			NotifierType: notifier.Type(),
			Status:       "sent",
			SentAt:       time.Now().UTC(),
		}
		if err != nil {
			res.Status = "failed"
			res.Error = err.Error()
		}
		results = append(results, res)
	}

	writeJSON(w, http.StatusOK, map[string]any{"results": results})
}

func (s *Server) currentRules() config.RulesConfig {
	if override, err := s.store.LoadRulesOverride(); err == nil && override != nil {
		return *override
	}
	return s.baseCfg.Rules
}

func (s *Server) handleGetRules(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.currentRules())
}

func (s *Server) handleUpdateRules(w http.ResponseWriter, r *http.Request) {
	var body struct {
		OnCrash          bool    `json:"on_crash"`
		OnOOM            bool    `json:"on_oom"`
		OnUnhealthy      bool    `json:"on_unhealthy"`
		NotifyRecovery   bool    `json:"notify_recovery"`
		CooldownSeconds  int     `json:"cooldown_seconds"`
		CPUEnabled       bool    `json:"cpu_enabled"`
		CPUThreshold     float64 `json:"cpu_threshold"`
		CPUForSeconds    int     `json:"cpu_for_seconds"`
		MemEnabled       bool    `json:"mem_enabled"`
		MemThreshold     float64 `json:"mem_threshold"`
		MemForSeconds    int     `json:"mem_for_seconds"`
		RestartEnabled   bool    `json:"restart_enabled"`
		RestartThreshold int     `json:"restart_threshold"`
		RestartWindowSec int     `json:"restart_window_seconds"`
		HostDiskEnabled  bool    `json:"host_disk_enabled"`
		HostDiskThr      float64 `json:"host_disk_threshold"`
		HostDiskForSec   int     `json:"host_disk_for_seconds"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	if body.CooldownSeconds < 10 {
		body.CooldownSeconds = 60
	}
	if body.RestartThreshold < 1 {
		body.RestartThreshold = 3
	}
	if body.RestartWindowSec < 60 {
		body.RestartWindowSec = 600
	}

	updated := config.RulesConfig{
		OnCrash:        body.OnCrash,
		OnOOM:          body.OnOOM,
		OnUnhealthy:    body.OnUnhealthy,
		NotifyRecovery: body.NotifyRecovery,
		Cooldown:       config.Duration(time.Duration(body.CooldownSeconds) * time.Second),
		OnRestartLoop: config.RestartLoopRule{
			Enabled:   body.RestartEnabled,
			Threshold: body.RestartThreshold,
			Window:    config.Duration(time.Duration(body.RestartWindowSec) * time.Second),
		},
		CPUPercent: config.ThresholdRule{
			Enabled:   body.CPUEnabled,
			Threshold: body.CPUThreshold,
			For:       config.Duration(time.Duration(body.CPUForSeconds) * time.Second),
		},
		MemoryPercent: config.ThresholdRule{
			Enabled:   body.MemEnabled,
			Threshold: body.MemThreshold,
			For:       config.Duration(time.Duration(body.MemForSeconds) * time.Second),
		},
		HostDiskPercent: config.ThresholdRule{
			Enabled:   body.HostDiskEnabled,
			Threshold: body.HostDiskThr,
			For:       config.Duration(time.Duration(body.HostDiskForSec) * time.Second),
		},
	}

	if err := s.store.SaveRulesOverride(updated); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	s.engine.UpdateRules(updated)
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) handleExportYAML(w http.ResponseWriter, _ *http.Request) {
	allNotifiers, err := s.mergedNotifiers()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	exportCfg := *s.baseCfg
	exportCfg.Rules = s.currentRules()
	exportCfg.Notifiers = allNotifiers

	raw, err := config.ExportYAML(&exportCfg)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/x-yaml; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="kernus.yaml"`)
	_, _ = w.Write(raw)
}

func writeJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

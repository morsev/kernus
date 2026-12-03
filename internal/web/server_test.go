package web

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/morsev/kernus/internal/config"
	"github.com/morsev/kernus/internal/notify"
	"github.com/morsev/kernus/internal/rules"
	"github.com/morsev/kernus/internal/store"
)

func TestWebAuthSetupAndExportYAML(t *testing.T) {
	cfg := config.Default()
	cfg.Storage.Path = filepath.Join(t.TempDir(), "kernus.db")

	st, err := store.Open(cfg.Storage.Path)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer st.Close()

	eng := rules.NewEngine(cfg.Host, cfg.Rules)
	disp, _ := notify.NewDispatcher(cfg.Notifiers, nil)
	srv := NewServer(":0", cfg, st, eng, disp)

	// Unauthenticated request to /api/state must return 401
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/state", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", rec.Code)
	}

	// Setup admin user
	setupBody, _ := json.Marshal(map[string]string{"username": "admin", "password": "strongpassword"})
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/auth/setup", bytes.NewReader(setupBody)))
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201 on setup, got %d: %s", rec.Code, rec.Body.String())
	}
	cookies := rec.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatal("expected session cookie after setup")
	}

	// Authenticated request to /api/export/yaml succeeds
	req := httptest.NewRequest(http.MethodGet, "/api/export/yaml", nil)
	req.AddCookie(cookies[0])
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on export yaml, got %d", rec.Code)
	}

	// Cookie must remain valid across server restart (HMAC signed with persisted store key)
	srvRestarted := NewServer(":0", cfg, st, eng, disp)
	req2 := httptest.NewRequest(http.MethodGet, "/api/state", nil)
	req2.AddCookie(cookies[0])
	rec2 := httptest.NewRecorder()
	srvRestarted.Handler().ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("expected signed cookie to survive restart, got %d", rec2.Code)
	}

	// Brute-force protection: 5 failed logins trigger 429 on the 6th attempt
	badBody, _ := json.Marshal(map[string]string{"username": "admin", "password": "wrong"})
	for i := 0; i < 5; i++ {
		r := httptest.NewRequest(http.MethodPost, "/api/auth/login", bytes.NewReader(badBody))
		r.RemoteAddr = "192.0.2.55:12345"
		w := httptest.NewRecorder()
		srvRestarted.Handler().ServeHTTP(w, r)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: expected 401, got %d", i+1, w.Code)
		}
	}
	r6 := httptest.NewRequest(http.MethodPost, "/api/auth/login", bytes.NewReader(badBody))
	r6.RemoteAddr = "192.0.2.55:12345"
	w6 := httptest.NewRecorder()
	srvRestarted.Handler().ServeHTTP(w6, r6)
	if w6.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 after 5 failed attempts, got %d", w6.Code)
	}
}

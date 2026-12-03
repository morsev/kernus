package web

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"
)

const sessionCookieName = "kernus_session"

// SessionManager issues and validates HMAC-SHA256 signed cookies so logins survive container restarts.
type SessionManager struct {
	signingKey []byte
}

func NewSessionManager(signingKey []byte) *SessionManager {
	key := make([]byte, len(signingKey))
	copy(key, signingKey)
	if len(key) == 0 {
		sum := sha256.Sum256([]byte("kernus-ephemeral-fallback"))
		key = sum[:]
	}
	return &SessionManager{signingKey: key}
}

func (sm *SessionManager) Create(username string) string {
	exp := time.Now().Add(7 * 24 * time.Hour).Unix()
	payload := fmt.Sprintf("%s|%d", username, exp)
	encoded := base64.RawURLEncoding.EncodeToString([]byte(payload))
	sig := sm.sign(encoded)
	return encoded + "." + sig
}

func (sm *SessionManager) Validate(r *http.Request) (string, bool) {
	c, err := r.Cookie(sessionCookieName)
	if err != nil || c.Value == "" {
		return "", false
	}
	parts := strings.Split(c.Value, ".")
	if len(parts) != 2 {
		return "", false
	}
	expectedSig := sm.sign(parts[0])
	if !hmac.Equal([]byte(parts[1]), []byte(expectedSig)) {
		return "", false
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return "", false
	}
	fields := strings.Split(string(raw), "|")
	if len(fields) != 2 {
		return "", false
	}
	exp, err := strconv.ParseInt(fields[1], 10, 64)
	if err != nil || time.Now().Unix() > exp {
		return "", false
	}
	return fields[0], true
}

func (sm *SessionManager) sign(data string) string {
	mac := hmac.New(sha256.New, sm.signingKey)
	mac.Write([]byte(data))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func HashPassword(password string) (string, error) {
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return "", err
	}
	return string(hash), nil
}

func VerifyPassword(hash, password string) bool {
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil
}

// loginRateLimiter limits failed login attempts per IP (max 5 attempts per minute).
type loginRateLimiter struct {
	mu       sync.Mutex
	attempts map[string][]time.Time
}

func newLoginRateLimiter() *loginRateLimiter {
	return &loginRateLimiter{attempts: make(map[string][]time.Time)}
}

func clientIP(r *http.Request) string {
	if xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); xff != "" {
		return strings.TrimSpace(strings.Split(xff, ",")[0])
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err == nil && host != "" {
		return host
	}
	return r.RemoteAddr
}

func (l *loginRateLimiter) Allow(r *http.Request) bool {
	ip := clientIP(r)
	now := time.Now()
	cutoff := now.Add(-1 * time.Minute)

	l.mu.Lock()
	defer l.mu.Unlock()

	recent := l.attempts[ip][:0]
	for _, ts := range l.attempts[ip] {
		if ts.After(cutoff) {
			recent = append(recent, ts)
		}
	}
	l.attempts[ip] = recent
	return len(recent) < 5
}

func (l *loginRateLimiter) RecordFailure(r *http.Request) {
	ip := clientIP(r)
	l.mu.Lock()
	l.attempts[ip] = append(l.attempts[ip], time.Now())
	l.mu.Unlock()
}

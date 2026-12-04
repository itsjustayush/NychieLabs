package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestChessOnlyListenerIsolationAndAuth(t *testing.T) {
	initChessService()
	chessCfg := &NychieConfig{
		BindAddr:       "127.0.0.1:8082",
		ApiToken:       "chess-secret-token",
		RateLimitPerMn: 120,
	}
	handler := securityMiddleware(chessCfg, newIPRateLimiter(120), buildChessOnlyMux())

	// 1. Public healthz
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on /healthz, got %d", rec.Code)
	}

	// 2. Unauthenticated chess state rejected
	req = httptest.NewRequest(http.MethodGet, "/api/chess/state", nil)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 unauthenticated, got %d", rec.Code)
	}

	// 3. General Nychie token rejected on Chess listener
	req = httptest.NewRequest(http.MethodGet, "/api/chess/state", nil)
	req.Header.Set("Authorization", "Bearer general-nychie-token")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for non-chess token, got %d", rec.Code)
	}

	// 4. Valid Chess token succeeds on /api/chess/state
	req = httptest.NewRequest(http.MethodGet, "/api/chess/state", nil)
	req.Header.Set("Authorization", "Bearer chess-secret-token")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 with chess token, got %d", rec.Code)
	}

	// 5. General / dangerous routes blocked (404) even with valid Chess token
	for _, blocked := range []string{"/api/status", "/api/exec", "/api/db/sql", "/metrics", "/api/pc/telemetry", "/api/jobs"} {
		req = httptest.NewRequest(http.MethodGet, blocked, nil)
		req.Header.Set("Authorization", "Bearer chess-secret-token")
		rec = httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("expected 404 for %s on chess listener, got %d", blocked, rec.Code)
		}
	}
}

package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func setupTestServer(t *testing.T) (*NychieConfig, http.Handler) {
	t.Helper()
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "nychie.sqlite")
	logPath := filepath.Join(tmpDir, "nychie-labs.jsonl")
	backupDir := filepath.Join(tmpDir, "backups")

	cfg := &NychieConfig{
		BindAddr:       "127.0.0.1:8080",
		DataDir:        tmpDir,
		DbPath:         dbPath,
		LogPath:        logPath,
		BackupDir:      backupDir,
		ApiToken:       "test-secret-token-0123456789abcdef",
		EnableAI:       false,
		EnableTelegram: false,
		EnableReviewer: false,
		RateLimitPerMn: 120,
		ServerStart:    time.Now(),
	}
	cfgGlobal = cfg
	loggerGlobal = NewStructuredLogger(logPath)
	store, err := NewSQLiteStore(dbPath)
	if err != nil {
		t.Fatalf("failed to init sqlite store: %v", err)
	}
	storeGlobal = store
	emergencyStop.Store(false)

	limiter := newIPRateLimiter(cfg.RateLimitPerMn)
	handler := securityMiddleware(cfg, limiter, buildApplianceMux(cfg))
	return cfg, handler
}

func TestPublicHealthAndReadyEndpoints(t *testing.T) {
	_, handler := setupTestServer(t)

	for _, path := range []string{"/healthz", "/readyz"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s expected 200, got %d: %s", path, rec.Code, rec.Body.String())
		}
		if rec.Header().Get("Access-Control-Allow-Origin") != "" {
			t.Fatalf("%s leaked Access-Control-Allow-Origin header", path)
		}
	}
}

func TestAuthRequiredOnPrivateEndpoints(t *testing.T) {
	_, handler := setupTestServer(t)

	endpoints := []string{"/api/status", "/api/jobs", "/api/logs", "/api/audit", "/metrics", "/openapi.json", "/"}
	for _, ep := range endpoints {
		req := httptest.NewRequest(http.MethodGet, ep, nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401 without token on %s, got %d", ep, rec.Code)
		}
	}
}

func TestLegacyExecAndSqlDisabled(t *testing.T) {
	cfg, handler := setupTestServer(t)

	for _, ep := range []string{"/api/exec", "/api/db/sql"} {
		req := httptest.NewRequest(http.MethodPost, ep, bytes.NewBufferString(`{"cmd":"id"}`))
		req.Header.Set("Authorization", "Bearer "+cfg.ApiToken)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusGone {
			t.Fatalf("expected 410 Gone on %s, got %d", ep, rec.Code)
		}
	}
}

func TestJobPersistenceAndAuditLogging(t *testing.T) {
	cfg, handler := setupTestServer(t)

	// 1. Disallowed job type rejected
	badReq := httptest.NewRequest(http.MethodPost, "/api/jobs", bytes.NewBufferString(`{"type":"shell","payload":"whoami"}`))
	badReq.Header.Set("Authorization", "Bearer "+cfg.ApiToken)
	badRec := httptest.NewRecorder()
	handler.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for disallowed job type, got %d", badRec.Code)
	}

	// 2. Allowed health_check job persisted with 202 Accepted
	goodReq := httptest.NewRequest(http.MethodPost, "/api/jobs", bytes.NewBufferString(`{"type":"health_check","payload":{"source":"unit_test"}}`))
	goodReq.Header.Set("Authorization", "Bearer "+cfg.ApiToken)
	goodRec := httptest.NewRecorder()
	handler.ServeHTTP(goodRec, goodReq)
	if goodRec.Code != http.StatusAccepted {
		t.Fatalf("expected 202 Accepted, got %d: %s", goodRec.Code, goodRec.Body.String())
	}

	var resp map[string]interface{}
	if err := json.Unmarshal(goodRec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("invalid JSON response: %v", err)
	}
	jobID, _ := resp["job_id"].(string)
	if jobID == "" {
		t.Fatalf("missing job_id in response")
	}

	// 3. Confirm persisted in SQLite across fresh store handle
	reopened, err := NewSQLiteStore(cfg.DbPath)
	if err != nil {
		t.Fatalf("reopen sqlite failed: %v", err)
	}
	job, found, err := reopened.GetJob(jobID)
	if err != nil || !found || job.Type != "health_check" {
		t.Fatalf("expected persisted job in SQLite, found=%v err=%v", found, err)
	}

	// 4. Confirm structured JSONL log written
	if _, err := os.Stat(cfg.LogPath); err != nil {
		t.Fatalf("expected JSONL log file at %s: %v", cfg.LogPath, err)
	}
	entries := loggerGlobal.ReadRecent("SERVER", 20)
	if len(entries) == 0 {
		t.Fatalf("expected at least 1 structured log entry")
	}
}

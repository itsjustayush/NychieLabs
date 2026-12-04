package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

const (
	ApplianceVersion = "3.2.0-phase1"
	MaxBodyBytes     = 1 << 20 // 1 MB max JSON payload
	MinReadyRamMb    = 96
)

// NychieConfig holds runtime configuration loaded from environment variables.
type NychieConfig struct {
	BindAddr       string
	ChessBindAddr  string
	DataDir        string
	DbPath         string
	LogPath        string
	BackupDir      string
	ApiToken       string
	ChessApiToken  string
	EnableAI       bool
	EnableTelegram bool
	EnableReviewer bool
	RateLimitPerMn int
	ServerStart    time.Time
}

func loadNychieConfig() *NychieConfig {
	dataDir := envOrDefault("NYCHIE_DATA_DIR", "/storage/6328-1917/nychie")
	dbPath := envOrDefault("NYCHIE_DB_PATH", filepath.Join(dataDir, "db", "nychie.sqlite"))
	logPath := envOrDefault("NYCHIE_LOG_PATH", filepath.Join(dataDir, "logs", "nychie-labs.jsonl"))
	backupDir := envOrDefault("NYCHIE_BACKUP_DIR", filepath.Join(dataDir, "backups"))
	rateLimit := 120
	if raw := strings.TrimSpace(os.Getenv("NYCHIE_RATE_LIMIT_PER_MIN")); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 {
			rateLimit = parsed
		}
	}
	return &NychieConfig{
		BindAddr:       envOrDefault("NYCHIE_BIND", "127.0.0.1:8080"),
		ChessBindAddr:  envOrDefault("NYCHIE_CHESS_BIND", "127.0.0.1:8082"),
		DataDir:        dataDir,
		DbPath:         dbPath,
		LogPath:        logPath,
		BackupDir:      backupDir,
		ApiToken:       strings.TrimSpace(os.Getenv("NYCHIE_API_TOKEN")),
		ChessApiToken:  strings.TrimSpace(os.Getenv("NYCHIE_CHESS_API_TOKEN")),
		EnableAI:       envBool("NYCHIE_ENABLE_AI", false),
		EnableTelegram: envBool("NYCHIE_ENABLE_TELEGRAM", false),
		EnableReviewer: envBool("NYCHIE_ENABLE_REVIEWER", false),
		RateLimitPerMn: rateLimit,
		ServerStart:    time.Now(),
	}
}

func envOrDefault(key, fallback string) string {
	if val := strings.TrimSpace(os.Getenv(key)); val != "" {
		return val
	}
	return fallback
}

func envBool(key string, fallback bool) bool {
	val := strings.ToLower(strings.TrimSpace(os.Getenv(key)))
	switch val {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	default:
		return fallback
	}
}

func newRandomHexID(prefix string, numBytes int) string {
	buf := make([]byte, numBytes)
	if _, err := rand.Read(buf); err != nil {
		return fmt.Sprintf("%s%d", prefix, time.Now().UnixNano())
	}
	return prefix + hex.EncodeToString(buf)
}

func redactSensitive(s string) string {
	if s == "" {
		return ""
	}
	if cfgGlobal != nil && cfgGlobal.ApiToken != "" {
		s = strings.ReplaceAll(s, cfgGlobal.ApiToken, "[REDACTED_TOKEN]")
	}
	if len(s) > 400 {
		return s[:400] + "..."
	}
	return s
}

// ==========================================
// STRUCTURED JSON LINES LOGGER + AUDIT STORE
// ==========================================

type StructuredLogEntry struct {
	EventID       string `json:"event_id"`
	Timestamp     string `json:"timestamp"`
	Component     string `json:"component"`
	Severity      string `json:"severity"`
	Action        string `json:"action"`
	Actor         string `json:"actor"`
	JobID         string `json:"job_id,omitempty"`
	CorrelationID string `json:"correlation_id,omitempty"`
	Result        string `json:"result"`
	ErrorDetails  string `json:"error_details,omitempty"`
}

type StructuredLogger struct {
	mu      sync.Mutex
	logPath string
	maxSize int64
}

func NewStructuredLogger(logPath string) *StructuredLogger {
	_ = os.MkdirAll(filepath.Dir(logPath), 0755)
	return &StructuredLogger{
		logPath: logPath,
		maxSize: 2 * 1024 * 1024, // 2 MB rotation threshold
	}
}

func (l *StructuredLogger) Log(entry StructuredLogEntry) StructuredLogEntry {
	if entry.EventID == "" {
		entry.EventID = newRandomHexID("evt_", 8)
	}
	if entry.Timestamp == "" {
		entry.Timestamp = time.Now().UTC().Format(time.RFC3339Nano)
	}
	if entry.Component == "" {
		entry.Component = "SERVER"
	}
	if entry.Severity == "" {
		entry.Severity = "INFO"
	}
	if entry.Actor == "" {
		entry.Actor = "system"
	}
	entry.ErrorDetails = redactSensitive(entry.ErrorDetails)

	lineBytes, err := json.Marshal(entry)
	if err == nil {
		l.mu.Lock()
		_ = os.MkdirAll(filepath.Dir(l.logPath), 0755)
		if info, statErr := os.Stat(l.logPath); statErr == nil && info.Size() >= l.maxSize {
			_ = os.Rename(l.logPath, l.logPath+".1")
		}
		if f, openErr := os.OpenFile(l.logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600); openErr == nil {
			_, _ = f.Write(append(lineBytes, '\n'))
			_ = f.Close()
		}
		l.mu.Unlock()
	}
	return entry
}

func (l *StructuredLogger) ReadRecent(componentFilter string, limit int) []StructuredLogEntry {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	filter := strings.ToUpper(strings.TrimSpace(componentFilter))

	l.mu.Lock()
	data, err := os.ReadFile(l.logPath)
	l.mu.Unlock()
	if err != nil {
		return []StructuredLogEntry{}
	}

	rawLines := strings.Split(strings.TrimSpace(string(data)), "\n")
	out := make([]StructuredLogEntry, 0, limit)
	for i := len(rawLines) - 1; i >= 0 && len(out) < limit; i-- {
		line := strings.TrimSpace(rawLines[i])
		if line == "" {
			continue
		}
		var entry StructuredLogEntry
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			continue
		}
		if filter != "" && filter != "ALL" {
			if filter == "ERROR" {
				if entry.Severity != "ERROR" && entry.Severity != "CRITICAL" && entry.Severity != "WARN" {
					continue
				}
			} else if !strings.EqualFold(entry.Component, filter) {
				continue
			}
		}
		out = append(out, entry)
	}
	return out
}

// ==========================================
// SQLITE PERSISTENCE ENGINE (PARAMETERIZED)
// ==========================================

type PersistedJob struct {
	ID          string      `json:"id"`
	Type        string      `json:"type"`
	Payload     interface{} `json:"payload,omitempty"`
	Status      string      `json:"status"`
	Result      interface{} `json:"result,omitempty"`
	Error       string      `json:"error,omitempty"`
	CreatedAt   int64       `json:"created_at"`
	StartedAt   int64       `json:"started_at,omitempty"`
	CompletedAt int64       `json:"completed_at,omitempty"`
}

type SQLiteStore struct {
	mu        sync.Mutex
	dbPath    string
	pythonBin string
}

func detectPythonBinary() string {
	candidates := []string{
		"/data/data/com.termux/files/usr/bin/python3",
		"/data/data/com.termux/files/usr/bin/python",
	}
	for _, c := range candidates {
		if _, err := os.Stat(c); err == nil {
			return c
		}
	}
	for _, name := range []string{"python", "python3"} {
		if p, err := exec.LookPath(name); err == nil {
			if strings.Contains(strings.ToLower(p), "windowsapps") {
				continue
			}
			if exec.Command(p, "-c", "import sqlite3").Run() == nil {
				return p
			}
		}
	}
	return "python3"
}

const sqliteHelperScript = `
import json, os, sqlite3, sys

req = json.load(sys.stdin)
db_path = req["db_path"]
op = req["op"]
os.makedirs(os.path.dirname(db_path), exist_ok=True)
conn = sqlite3.connect(db_path, timeout=10.0)
conn.row_factory = sqlite3.Row
conn.execute("PRAGMA journal_mode=TRUNCATE")
conn.execute("PRAGMA synchronous=NORMAL")

def init_schema():
    conn.executescript("""
        CREATE TABLE IF NOT EXISTS jobs (
            id TEXT PRIMARY KEY,
            type TEXT NOT NULL,
            payload_json TEXT NOT NULL,
            status TEXT NOT NULL,
            result_json TEXT,
            error TEXT,
            created_at INTEGER NOT NULL,
            started_at INTEGER DEFAULT 0,
            completed_at INTEGER DEFAULT 0
        );
        CREATE TABLE IF NOT EXISTS audit_events (
            event_id TEXT PRIMARY KEY,
            timestamp TEXT NOT NULL,
            component TEXT NOT NULL,
            severity TEXT NOT NULL,
            action TEXT NOT NULL,
            actor TEXT NOT NULL,
            job_id TEXT DEFAULT '',
            correlation_id TEXT DEFAULT '',
            result TEXT NOT NULL,
            error_details TEXT DEFAULT '',
            export_status TEXT DEFAULT 'pending_export'
        );
        CREATE TABLE IF NOT EXISTS alarms (
            id TEXT PRIMARY KEY,
            hour INTEGER NOT NULL,
            minute INTEGER NOT NULL,
            label TEXT NOT NULL,
            enabled INTEGER NOT NULL,
            repeat_days TEXT NOT NULL,
            sound TEXT NOT NULL,
            vibrate INTEGER NOT NULL,
            snooze_minutes INTEGER NOT NULL,
            updated_at INTEGER NOT NULL
        );
        CREATE TABLE IF NOT EXISTS chess_games (
            id TEXT PRIMARY KEY,
            mode TEXT NOT NULL,
            fen TEXT NOT NULL,
            position_hash TEXT NOT NULL,
            status TEXT NOT NULL,
            winner TEXT DEFAULT '',
            history_json TEXT NOT NULL,
            pgn TEXT DEFAULT '',
            updated_at INTEGER NOT NULL
        );
        CREATE INDEX IF NOT EXISTS idx_jobs_created ON jobs(created_at DESC);
        CREATE INDEX IF NOT EXISTS idx_audit_ts ON audit_events(timestamp DESC);
        CREATE INDEX IF NOT EXISTS idx_chess_updated ON chess_games(updated_at DESC);
    """)
    conn.commit()

try:
    init_schema()
    if op == "ping":
        row = conn.execute("SELECT COUNT(*) AS jobs_cnt FROM jobs").fetchone()
        aud = conn.execute("SELECT COUNT(*) AS audit_cnt FROM audit_events").fetchone()
        print(json.dumps({"ok": True, "jobs_count": row["jobs_cnt"], "audit_count": aud["audit_cnt"]}))
    elif op == "insert_job":
        j = req["job"]
        conn.execute(
            "INSERT INTO jobs (id, type, payload_json, status, result_json, error, created_at, started_at, completed_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)",
            (j["id"], j["type"], json.dumps(j.get("payload") or {}), j["status"], "", "", j["created_at"], 0, 0),
        )
        conn.commit()
        print(json.dumps({"ok": True}))
    elif op == "update_job":
        j = req["job"]
        conn.execute(
            "UPDATE jobs SET status = ?, result_json = ?, error = ?, started_at = ?, completed_at = ? WHERE id = ?",
            (j["status"], json.dumps(j.get("result")) if j.get("result") is not None else "", j.get("error", ""), j.get("started_at", 0), j.get("completed_at", 0), j["id"]),
        )
        conn.commit()
        print(json.dumps({"ok": True}))
    elif op == "get_job":
        row = conn.execute("SELECT * FROM jobs WHERE id = ?", (req["id"],)).fetchone()
        if not row:
            print(json.dumps({"ok": False, "not_found": True}))
        else:
            d = dict(row)
            print(json.dumps({"ok": True, "job": d}))
    elif op == "list_jobs":
        limit = int(req.get("limit", 50))
        rows = conn.execute("SELECT * FROM jobs ORDER BY created_at DESC LIMIT ?", (limit,)).fetchall()
        print(json.dumps({"ok": True, "jobs": [dict(r) for r in rows]}))
    elif op == "recover_jobs":
        rows = conn.execute("SELECT * FROM jobs WHERE status IN ('queued', 'running') ORDER BY created_at ASC").fetchall()
        print(json.dumps({"ok": True, "jobs": [dict(r) for r in rows]}))
    elif op == "insert_audit":
        e = req["event"]
        conn.execute(
            "INSERT OR IGNORE INTO audit_events (event_id, timestamp, component, severity, action, actor, job_id, correlation_id, result, error_details, export_status) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'pending_export')",
            (e["event_id"], e["timestamp"], e["component"], e["severity"], e["action"], e["actor"], e.get("job_id", ""), e.get("correlation_id", ""), e["result"], e.get("error_details", "")),
        )
        conn.commit()
        print(json.dumps({"ok": True}))
    elif op == "list_audit":
        limit = int(req.get("limit", 100))
        comp = req.get("component", "").upper()
        if comp and comp != "ALL":
            if comp == "ERROR":
                rows = conn.execute("SELECT * FROM audit_events WHERE severity IN ('ERROR','CRITICAL','WARN') ORDER BY timestamp DESC LIMIT ?", (limit,)).fetchall()
            else:
                rows = conn.execute("SELECT * FROM audit_events WHERE UPPER(component) = ? ORDER BY timestamp DESC LIMIT ?", (comp, limit)).fetchall()
        else:
            rows = conn.execute("SELECT * FROM audit_events ORDER BY timestamp DESC LIMIT ?", (limit,)).fetchall()
        print(json.dumps({"ok": True, "events": [dict(r) for r in rows]}))
    elif op == "backup":
        dest = req["dest_path"]
        os.makedirs(os.path.dirname(dest), exist_ok=True)
        bconn = sqlite3.connect(dest)
        conn.backup(bconn)
        bconn.close()
        print(json.dumps({"ok": True, "backup_path": dest, "size_bytes": os.path.getsize(dest)}))
    elif op == "save_chess_game":
        g = req["game"]
        conn.execute(
            "INSERT OR REPLACE INTO chess_games (id, mode, fen, position_hash, status, winner, history_json, pgn, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)",
            (g["id"], g["mode"], g["fen"], g["position_hash"], g["status"], g.get("winner", ""), g.get("history_json", "[]"), g.get("pgn", ""), g["updated_at"]),
        )
        conn.commit()
        print(json.dumps({"ok": True}))
    elif op == "get_chess_game":
        row = conn.execute("SELECT * FROM chess_games WHERE id = ?", (req["id"],)).fetchone()
        if not row:
            print(json.dumps({"ok": False, "not_found": True}))
        else:
            print(json.dumps({"ok": True, "game": dict(row)}))
    elif op == "get_latest_chess_game":
        row = conn.execute("SELECT * FROM chess_games ORDER BY updated_at DESC LIMIT 1").fetchone()
        if not row:
            print(json.dumps({"ok": False, "not_found": True}))
        else:
            print(json.dumps({"ok": True, "game": dict(row)}))
    elif op == "list_chess_games":
        limit = int(req.get("limit", 20))
        rows = conn.execute("SELECT id, mode, status, winner, updated_at FROM chess_games ORDER BY updated_at DESC LIMIT ?", (limit,)).fetchall()
        print(json.dumps({"ok": True, "games": [dict(r) for r in rows]}))
    else:
        print(json.dumps({"ok": False, "error": "unknown op"}))
finally:
    conn.close()
`

func NewSQLiteStore(dbPath string) (*SQLiteStore, error) {
	store := &SQLiteStore{
		dbPath:    dbPath,
		pythonBin: detectPythonBinary(),
	}
	if _, err := store.call(map[string]interface{}{"op": "ping"}); err != nil {
		return store, err
	}
	return store, nil
}

func (s *SQLiteStore) call(payload map[string]interface{}) (map[string]interface{}, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	payload["db_path"] = s.dbPath
	inBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}

	cmd := exec.Command(s.pythonBin, "-c", sqliteHelperScript)
	cmd.Stdin = bytes.NewReader(inBytes)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("sqlite bridge failed: %v (%s)", err, strings.TrimSpace(stderr.String()))
	}

	var out map[string]interface{}
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
		return nil, fmt.Errorf("invalid sqlite bridge output: %v (%s)", err, stdout.String())
	}
	if ok, _ := out["ok"].(bool); !ok {
		if nf, _ := out["not_found"].(bool); nf {
			return out, nil
		}
		errMsg, _ := out["error"].(string)
		return out, fmt.Errorf("sqlite error: %s", errMsg)
	}
	return out, nil
}

func (s *SQLiteStore) Ping() (int, int, error) {
	out, err := s.call(map[string]interface{}{"op": "ping"})
	if err != nil {
		return 0, 0, err
	}
	jc, _ := out["jobs_count"].(float64)
	ac, _ := out["audit_count"].(float64)
	return int(jc), int(ac), nil
}

func decodeRowToJob(raw map[string]interface{}) *PersistedJob {
	job := &PersistedJob{
		ID:     strField(raw, "id"),
		Type:   strField(raw, "type"),
		Status: strField(raw, "status"),
		Error:  strField(raw, "error"),
	}
	if v, ok := raw["created_at"].(float64); ok {
		job.CreatedAt = int64(v)
	}
	if v, ok := raw["started_at"].(float64); ok {
		job.StartedAt = int64(v)
	}
	if v, ok := raw["completed_at"].(float64); ok {
		job.CompletedAt = int64(v)
	}
	if pStr := strField(raw, "payload_json"); pStr != "" {
		var p interface{}
		if json.Unmarshal([]byte(pStr), &p) == nil {
			job.Payload = p
		}
	}
	if rStr := strField(raw, "result_json"); rStr != "" {
		var r interface{}
		if json.Unmarshal([]byte(rStr), &r) == nil {
			job.Result = r
		}
	}
	return job
}

func strField(m map[string]interface{}, k string) string {
	v, _ := m[k].(string)
	return v
}

func (s *SQLiteStore) InsertJob(job *PersistedJob) error {
	_, err := s.call(map[string]interface{}{"op": "insert_job", "job": job})
	return err
}

func (s *SQLiteStore) UpdateJob(job *PersistedJob) error {
	_, err := s.call(map[string]interface{}{"op": "update_job", "job": job})
	return err
}

func (s *SQLiteStore) GetJob(id string) (*PersistedJob, bool, error) {
	out, err := s.call(map[string]interface{}{"op": "get_job", "id": id})
	if err != nil {
		return nil, false, err
	}
	if nf, _ := out["not_found"].(bool); nf {
		return nil, false, nil
	}
	raw, _ := out["job"].(map[string]interface{})
	return decodeRowToJob(raw), true, nil
}

func (s *SQLiteStore) ListJobs(limit int) ([]*PersistedJob, error) {
	out, err := s.call(map[string]interface{}{"op": "list_jobs", "limit": limit})
	if err != nil {
		return nil, err
	}
	rawList, _ := out["jobs"].([]interface{})
	jobs := make([]*PersistedJob, 0, len(rawList))
	for _, item := range rawList {
		if m, ok := item.(map[string]interface{}); ok {
			jobs = append(jobs, decodeRowToJob(m))
		}
	}
	return jobs, nil
}

func (s *SQLiteStore) RecoverPendingJobs() ([]*PersistedJob, error) {
	out, err := s.call(map[string]interface{}{"op": "recover_jobs"})
	if err != nil {
		return nil, err
	}
	rawList, _ := out["jobs"].([]interface{})
	jobs := make([]*PersistedJob, 0, len(rawList))
	for _, item := range rawList {
		if m, ok := item.(map[string]interface{}); ok {
			jobs = append(jobs, decodeRowToJob(m))
		}
	}
	return jobs, nil
}

func (s *SQLiteStore) InsertAudit(entry StructuredLogEntry) error {
	_, err := s.call(map[string]interface{}{"op": "insert_audit", "event": entry})
	return err
}

func (s *SQLiteStore) ListAudit(component string, limit int) ([]StructuredLogEntry, error) {
	out, err := s.call(map[string]interface{}{"op": "list_audit", "component": component, "limit": limit})
	if err != nil {
		return nil, err
	}
	rawList, _ := out["events"].([]interface{})
	events := make([]StructuredLogEntry, 0, len(rawList))
	for _, item := range rawList {
		if m, ok := item.(map[string]interface{}); ok {
			events = append(events, StructuredLogEntry{
				EventID:       strField(m, "event_id"),
				Timestamp:     strField(m, "timestamp"),
				Component:     strField(m, "component"),
				Severity:      strField(m, "severity"),
				Action:        strField(m, "action"),
				Actor:         strField(m, "actor"),
				JobID:         strField(m, "job_id"),
				CorrelationID: strField(m, "correlation_id"),
				Result:        strField(m, "result"),
				ErrorDetails:  strField(m, "error_details"),
			})
		}
	}
	return events, nil
}

func (s *SQLiteStore) BackupDB(destPath string) (map[string]interface{}, error) {
	return s.call(map[string]interface{}{"op": "backup", "dest_path": destPath})
}

// ==========================================
// PERSISTENT JOB RUNNER & GLOBAL STATE
// ==========================================

var (
	cfgGlobal      *NychieConfig
	loggerGlobal   *StructuredLogger
	storeGlobal    *SQLiteStore
	persistedQueue = make(chan *PersistedJob, 64)
	emergencyStop  atomic.Bool
	totalHTTPReqs  atomic.Int64
	totalAuthFails atomic.Int64
)

func recordEvent(component, severity, action, actor, jobID, result, errDetails string) {
	entry := StructuredLogEntry{
		EventID:      newRandomHexID("evt_", 8),
		Timestamp:    time.Now().UTC().Format(time.RFC3339Nano),
		Component:    component,
		Severity:     severity,
		Action:       action,
		Actor:        actor,
		JobID:        jobID,
		Result:       result,
		ErrorDetails: errDetails,
	}
	if loggerGlobal != nil {
		entry = loggerGlobal.Log(entry)
	}
	if storeGlobal != nil {
		_ = storeGlobal.InsertAudit(entry)
	}
}

func isAllowedJobType(jobType string) bool {
	switch jobType {
	case "health_check", "noop_test", "backup_db", "log_rotate":
		return true
	default:
		return false
	}
}

func startPersistedJobWorker() {
	if storeGlobal != nil {
		if pending, err := storeGlobal.RecoverPendingJobs(); err == nil && len(pending) > 0 {
			recordEvent("SERVER", "WARN", "recover_jobs", "startup", "", fmt.Sprintf("recovered=%d", len(pending)), "")
			for _, j := range pending {
				j.Status = "queued"
				_ = storeGlobal.UpdateJob(j)
				select {
				case persistedQueue <- j:
				default:
				}
			}
		}
	}

	go func() {
		for job := range persistedQueue {
			if storeGlobal != nil {
				fresh, found, err := storeGlobal.GetJob(job.ID)
				if err == nil && found && fresh.Status == "cancelled" {
					continue
				}
			}

			job.Status = "running"
			job.StartedAt = time.Now().Unix()
			if storeGlobal != nil {
				_ = storeGlobal.UpdateJob(job)
			}
			recordEvent("SERVER", "INFO", "job_started", "worker", job.ID, job.Type, "")

			var result interface{}
			var execErr error

			switch job.Type {
			case "health_check":
				sys := collectSystemStatus()
				result = map[string]interface{}{
					"ram_avail_mb": sys.RamAvailMb,
					"battery_pct":  sys.BatteryPct,
					"battery_temp": sys.BatteryTemp,
					"sd_free_mb":   sys.SdFreeMb,
					"ai_enabled":   cfgGlobal != nil && cfgGlobal.EnableAI,
				}
			case "noop_test":
				time.Sleep(150 * time.Millisecond)
				result = map[string]interface{}{"echo": job.Payload, "verified": true}
			case "backup_db":
				if storeGlobal == nil || cfgGlobal == nil {
					execErr = fmt.Errorf("storage not initialized")
				} else {
					backupFile := filepath.Join(cfgGlobal.BackupDir, fmt.Sprintf("nychie-%s.sqlite", time.Now().Format("20060102-150405")))
					result, execErr = storeGlobal.BackupDB(backupFile)
				}
			case "log_rotate":
				if loggerGlobal != nil {
					loggerGlobal.mu.Lock()
					if info, err := os.Stat(loggerGlobal.logPath); err == nil && info.Size() > 0 {
						_ = os.Rename(loggerGlobal.logPath, loggerGlobal.logPath+"."+time.Now().Format("20060102-150405"))
					}
					loggerGlobal.mu.Unlock()
				}
				result = map[string]interface{}{"rotated": true}
			default:
				execErr = fmt.Errorf("disallowed job type: %s", job.Type)
			}

			job.CompletedAt = time.Now().Unix()
			if execErr != nil {
				job.Status = "failed"
				job.Error = execErr.Error()
				recordEvent("SERVER", "ERROR", "job_failed", "worker", job.ID, job.Type, execErr.Error())
			} else {
				job.Status = "completed"
				job.Result = result
				recordEvent("SERVER", "INFO", "job_completed", "worker", job.ID, job.Type, "")
			}

			if storeGlobal != nil {
				_ = storeGlobal.UpdateJob(job)
			}
		}
	}()
}

// ==========================================
// SECURITY MIDDLEWARE (AUTH, RATE LIMIT, SIZE)
// ==========================================

type ipRateLimiter struct {
	mu      sync.Mutex
	buckets map[string][]time.Time
	limit   int
	window  time.Duration
}

func newIPRateLimiter(limit int) *ipRateLimiter {
	if limit <= 0 {
		limit = 120
	}
	return &ipRateLimiter{
		buckets: make(map[string][]time.Time),
		limit:   limit,
		window:  time.Minute,
	}
}

func (rl *ipRateLimiter) allow(ip string) bool {
	rl.mu.Lock()
	defer rl.mu.Unlock()

	now := time.Now()
	cutoff := now.Add(-rl.window)
	times := rl.buckets[ip]
	kept := times[:0]
	for _, t := range times {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	if len(kept) >= rl.limit {
		rl.buckets[ip] = kept
		return false
	}
	kept = append(kept, now)
	rl.buckets[ip] = kept
	return true
}

// secureResponseWriter strips wildcard CORS headers so legacy handlers cannot expose cross-origin access.
type secureResponseWriter struct {
	http.ResponseWriter
	wroteHeader bool
}

func (w *secureResponseWriter) Header() http.Header {
	return w.ResponseWriter.Header()
}

func (w *secureResponseWriter) WriteHeader(code int) {
	if !w.wroteHeader {
		w.ResponseWriter.Header().Del("Access-Control-Allow-Origin")
		w.ResponseWriter.Header().Set("X-Content-Type-Options", "nosniff")
		w.wroteHeader = true
		w.ResponseWriter.WriteHeader(code)
	}
}

func (w *secureResponseWriter) Write(b []byte) (int, error) {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(b)
}

func extractClientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func extractBearerToken(r *http.Request) string {
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(auth) > 7 && strings.EqualFold(auth[:7], "Bearer ") {
		return strings.TrimSpace(auth[7:])
	}
	return ""
}

func tokensEqual(provided, expected string) bool {
	if expected == "" || len(provided) != len(expected) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(provided), []byte(expected)) == 1
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]interface{}{"error": msg})
}

func securityMiddleware(cfg *NychieConfig, limiter *ipRateLimiter, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		totalHTTPReqs.Add(1)
		sw := &secureResponseWriter{ResponseWriter: w}
		clientIP := extractClientIP(r)

		if !limiter.allow(clientIP) {
			recordEvent("SERVER", "WARN", "rate_limited", clientIP, "", r.URL.Path, "")
			writeJSONError(sw, http.StatusTooManyRequests, "rate limit exceeded")
			return
		}

		// Public minimal health checks and static NyRook web shell only
		if r.URL.Path == "/healthz" || r.URL.Path == "/readyz" || r.URL.Path == "/nyrook" || r.URL.Path == "/chess" {
			next.ServeHTTP(sw, r)
			return
		}

		// Reject unconfigured server token (fail-closed)
		if cfg.ApiToken == "" {
			totalAuthFails.Add(1)
			writeJSONError(sw, http.StatusServiceUnavailable, "server api token not configured")
			return
		}

		// Enforce Bearer Auth on all private endpoints
		provided := extractBearerToken(r)
		if !tokensEqual(provided, cfg.ApiToken) {
			totalAuthFails.Add(1)
			recordEvent("SERVER", "WARN", "auth_failed", clientIP, "", r.URL.Path, "invalid or missing bearer token")
			writeJSONError(sw, http.StatusUnauthorized, "unauthorized: valid bearer token required")
			return
		}

		// Enforce JSON body limit for non-upload endpoints
		if r.Body != nil && r.URL.Path != "/api/upload" {
			r.Body = http.MaxBytesReader(sw, r.Body, MaxBodyBytes)
		}

		next.ServeHTTP(sw, r)
	})
}

// ==========================================
// PHASE 1 HTTP HANDLERS
// ==========================================

func healthzHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	uptime := 0.0
	if cfgGlobal != nil {
		uptime = time.Since(cfgGlobal.ServerStart).Seconds()
	}
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"status":         "ok",
		"service":        "nychie-labs",
		"version":        ApplianceVersion,
		"uptime_secs":    uptime,
		"ai_enabled":     cfgGlobal != nil && cfgGlobal.EnableAI,
		"emergency_stop": emergencyStop.Load(),
	})
}

func readyzHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	w.Header().Set("Content-Type", "application/json")

	dbOK := false
	jobsCnt, auditCnt := 0, 0
	var dbErr string
	if storeGlobal != nil {
		jc, ac, err := storeGlobal.Ping()
		if err == nil {
			dbOK = true
			jobsCnt = jc
			auditCnt = ac
		} else {
			dbErr = err.Error()
		}
	}

	sys := collectSystemStatus()
	ramOK := sys.RamAvailMb == 0 || sys.RamAvailMb >= MinReadyRamMb
	ready := dbOK && ramOK

	statusCode := http.StatusOK
	statusLabel := "ready"
	if !ready {
		statusCode = http.StatusServiceUnavailable
		statusLabel = "degraded"
	}

	w.WriteHeader(statusCode)
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"status":         statusLabel,
		"db_ok":          dbOK,
		"db_error":       redactSensitive(dbErr),
		"jobs_count":     jobsCnt,
		"audit_count":    auditCnt,
		"ram_avail_mb":   sys.RamAvailMb,
		"ram_total_mb":   sys.RamTotalMb,
		"sd_mounted":     sys.SdMounted,
		"sd_free_mb":     sys.SdFreeMb,
		"battery_pct":    sys.BatteryPct,
		"battery_temp":   sys.BatteryTemp,
		"ai_status":      aiStateLabel(),
		"emergency_stop": emergencyStop.Load(),
	})
}

func aiStateLabel() string {
	if cfgGlobal != nil && !cfgGlobal.EnableAI {
		return "disabled"
	}
	return "unloaded"
}

func metricsHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	sys := collectSystemStatus()
	jobsCnt, auditCnt := 0, 0
	if storeGlobal != nil {
		jobsCnt, auditCnt, _ = storeGlobal.Ping()
	}
	uptime := 0.0
	if cfgGlobal != nil {
		uptime = time.Since(cfgGlobal.ServerStart).Seconds()
	}
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"version":           ApplianceVersion,
		"uptime_secs":       uptime,
		"http_requests":     totalHTTPReqs.Load(),
		"auth_failures":     totalAuthFails.Load(),
		"jobs_total":        jobsCnt,
		"audit_events":      auditCnt,
		"ram_avail_mb":      sys.RamAvailMb,
		"ram_total_mb":      sys.RamTotalMb,
		"battery_pct":       sys.BatteryPct,
		"battery_temp_tenths_c": sys.BatteryTemp,
		"sd_free_mb":        sys.SdFreeMb,
		"emergency_stop":    emergencyStop.Load(),
	})
}

func openAPIHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	spec := map[string]interface{}{
		"openapi": "3.0.3",
		"info": map[string]interface{}{
			"title":   "NychieLabs Server API",
			"version": ApplianceVersion,
		},
		"paths": map[string]interface{}{
			"/healthz":            map[string]interface{}{"get": map[string]string{"summary": "Liveness check (public)"}},
			"/readyz":             map[string]interface{}{"get": map[string]string{"summary": "Readiness & SQLite/RAM check (public)"}},
			"/metrics":            map[string]interface{}{"get": map[string]string{"summary": "Runtime and hardware metrics"}},
			"/api/status":         map[string]interface{}{"get": map[string]string{"summary": "Full hardware telemetry"}},
			"/api/jobs":           map[string]interface{}{"get": map[string]string{"summary": "List persisted SQLite jobs"}, "post": map[string]string{"summary": "Enqueue allowlisted async job (202 Accepted)"}},
			"/api/jobs/{id}":      map[string]interface{}{"get": map[string]string{"summary": "Get persisted job state"}},
			"/api/logs":           map[string]interface{}{"get": map[string]string{"summary": "Structured JSONL logs"}},
			"/api/audit":          map[string]interface{}{"get": map[string]string{"summary": "Persisted SQLite audit events"}},
			"/api/emergency-stop": map[string]interface{}{"post": map[string]string{"summary": "Toggle global emergency stop"}},
		},
	}
	_ = json.NewEncoder(w).Encode(spec)
}

func jobsCollectionHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if storeGlobal == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "sqlite store unavailable")
		return
	}

	switch r.Method {
	case http.MethodGet:
		limit := 50
		if raw := r.URL.Query().Get("limit"); raw != "" {
			if n, err := strconv.Atoi(raw); err == nil && n > 0 && n <= 200 {
				limit = n
			}
		}
		jobs, err := storeGlobal.ListJobs(limit)
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, err.Error())
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]interface{}{"jobs": jobs, "count": len(jobs)})

	case http.MethodPost:
		if emergencyStop.Load() {
			writeJSONError(w, http.StatusServiceUnavailable, "emergency stop is active; new jobs paused")
			return
		}
		var req struct {
			Type    string      `json:"type"`
			Payload interface{} `json:"payload"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid JSON payload")
			return
		}
		req.Type = strings.TrimSpace(req.Type)
		if !isAllowedJobType(req.Type) {
			recordEvent("SERVER", "WARN", "job_rejected", extractClientIP(r), "", req.Type, "disallowed job type")
			writeJSONError(w, http.StatusBadRequest, "disallowed job type; allowed: health_check, noop_test, backup_db, log_rotate")
			return
		}

		job := &PersistedJob{
			ID:        newRandomHexID("job_", 6),
			Type:      req.Type,
			Payload:   req.Payload,
			Status:    "queued",
			CreatedAt: time.Now().Unix(),
		}
		if err := storeGlobal.InsertJob(job); err != nil {
			writeJSONError(w, http.StatusInternalServerError, err.Error())
			return
		}
		recordEvent("SERVER", "INFO", "job_enqueued", extractClientIP(r), job.ID, job.Type, "")

		select {
		case persistedQueue <- job:
		default:
			job.Status = "failed"
			job.Error = "queue full"
			_ = storeGlobal.UpdateJob(job)
			writeJSONError(w, http.StatusServiceUnavailable, "job queue full")
			return
		}

		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"accepted":   true,
			"job_id":     job.ID,
			"status":     job.Status,
			"status_url": "/api/jobs/" + job.ID,
		})

	default:
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func jobItemHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if storeGlobal == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "sqlite store unavailable")
		return
	}

	path := strings.TrimPrefix(r.URL.Path, "/api/jobs/")
	if path == "" {
		writeJSONError(w, http.StatusBadRequest, "missing job id")
		return
	}

	if strings.HasSuffix(path, "/cancel") && r.Method == http.MethodPost {
		id := strings.TrimSuffix(path, "/cancel")
		job, found, err := storeGlobal.GetJob(id)
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if !found {
			writeJSONError(w, http.StatusNotFound, "job not found")
			return
		}
		if job.Status != "queued" {
			writeJSONError(w, http.StatusConflict, "only queued jobs can be cancelled")
			return
		}
		job.Status = "cancelled"
		job.CompletedAt = time.Now().Unix()
		_ = storeGlobal.UpdateJob(job)
		recordEvent("SERVER", "INFO", "job_cancelled", extractClientIP(r), job.ID, "cancelled", "")
		_ = json.NewEncoder(w).Encode(job)
		return
	}

	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	job, found, err := storeGlobal.GetJob(path)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !found {
		writeJSONError(w, http.StatusNotFound, "job not found")
		return
	}
	_ = json.NewEncoder(w).Encode(job)
}

func structuredLogsHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	comp := r.URL.Query().Get("component")
	limit := 100
	if raw := r.URL.Query().Get("limit"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 && n <= 300 {
			limit = n
		}
	}
	var entries []StructuredLogEntry
	if loggerGlobal != nil {
		entries = loggerGlobal.ReadRecent(comp, limit)
	} else {
		entries = []StructuredLogEntry{}
	}
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"component": comp,
		"count":     len(entries),
		"events":    entries,
	})
}

func auditEventsHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if storeGlobal == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "sqlite store unavailable")
		return
	}
	comp := r.URL.Query().Get("component")
	limit := 100
	if raw := r.URL.Query().Get("limit"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 && n <= 300 {
			limit = n
		}
	}
	events, err := storeGlobal.ListAudit(comp, limit)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"count":  len(events),
		"events": events,
	})
}

func emergencyStopHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	var req struct {
		Enabled bool `json:"enabled"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}
	emergencyStop.Store(req.Enabled)
	recordEvent("SERVER", "WARN", "emergency_stop_toggle", extractClientIP(r), "", fmt.Sprintf("enabled=%v", req.Enabled), "")
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"emergency_stop": emergencyStop.Load(),
	})
}

func disabledEndpointHandler(msg string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		recordEvent("SERVER", "WARN", "blocked_legacy_endpoint", extractClientIP(r), "", r.URL.Path, msg)
		writeJSONError(w, http.StatusGone, msg)
	}
}

func buildApplianceMux(cfg *NychieConfig) *http.ServeMux {
	mux := http.NewServeMux()

	// Phase 1 Core Health, Metrics, OpenAPI
	mux.HandleFunc("/healthz", healthzHandler)
	mux.HandleFunc("/readyz", readyzHandler)
	mux.HandleFunc("/metrics", metricsHandler)
	mux.HandleFunc("/openapi.json", openAPIHandler)

	// Telemetry & Config
	mux.HandleFunc("/api/status", getStatusHandler)
	mux.HandleFunc("/api/pc/telemetry", pcTelemetryHandler)
	mux.HandleFunc("/api/theme", themeHandler)
	mux.HandleFunc("/api/speak", speakHandler)
	mux.HandleFunc("/api/config", configHandler)
	mux.HandleFunc("/api/docs", openAPIHandler)
	mux.HandleFunc("/api", openAPIHandler)

	// Phase 1 Persisted Jobs, Structured Logs, Audit, Emergency Stop
	mux.HandleFunc("/api/jobs", jobsCollectionHandler)
	mux.HandleFunc("/api/jobs/", jobItemHandler)
	mux.HandleFunc("/api/logs", structuredLogsHandler)
	mux.HandleFunc("/api/audit", auditEventsHandler)
	mux.HandleFunc("/api/emergency-stop", emergencyStopHandler)

	// Phase 2 Chess, Stockfish UCI & NychieChess Local AI Engine
	mux.HandleFunc("/nyrook", nyrookWebHandler)
	mux.HandleFunc("/chess", nyrookWebHandler)
	mux.HandleFunc("/api/chess/state", chessStateHandler)
	mux.HandleFunc("/api/chess/game", chessCreateHandler)
	mux.HandleFunc("/api/chess/game/", chessGameDispatchHandler)
	mux.HandleFunc("/api/chess/stockfish/stop", chessStopEngineHandler)
	mux.HandleFunc("/api/chess/nychiechess/status", chessNychieStatusHandler)
	mux.HandleFunc("/api/chess/nychiechess/move", chessNychieMoveHandler)
	mux.HandleFunc("/api/chess/nychiechess/unload", chessNychieUnloadHandler)
	mux.HandleFunc("/api/chess/selfplay/status", chessSelfPlayStatusHandler)
	mux.HandleFunc("/api/chess/selfplay/start", chessSelfPlayStartHandler)
	mux.HandleFunc("/api/chess/selfplay/stop", chessSelfPlayStopHandler)
	mux.HandleFunc("/api/chess/selfplay/sync-pgn", chessSelfPlaySyncPGNHandler)
	mux.HandleFunc("/api/chess/pgn/ingest", chessPGNIngestHandler)
	mux.HandleFunc("/v1/chat/completions", chessOpenAICompletionsHandler)
	mux.HandleFunc("/chat/completions", chessOpenAICompletionsHandler)

	// Explicitly Disabled Arbitrary Execution Endpoints
	mux.HandleFunc("/api/exec", disabledEndpointHandler("arbitrary shell execution disabled by Nychie security policy"))
	mux.HandleFunc("/api/db/sql", disabledEndpointHandler("arbitrary SQL endpoint disabled; use typed API endpoints"))

	// Retained Safe Subsystems (all Bearer-authenticated via middleware)
	mux.HandleFunc("/api/system/logs", systemLogsHandler)
	mux.HandleFunc("/api/storage/index", storageIndexHandler)
	mux.HandleFunc("/api/storage/backup", storageBackupHandler)
	mux.HandleFunc("/api/files", filesHandler)
	mux.HandleFunc("/download", downloadHandler)
	mux.HandleFunc("/api/ai/status", func(w http.ResponseWriter, r *http.Request) {
		if !cfg.EnableAI {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"online":  false,
				"enabled": false,
				"status":  "disabled",
				"message": "AI runtime disabled for Phase 1 appliance baseline",
			})
			return
		}
		aiStatusHandler(w, r)
	})
	mux.HandleFunc("/api/ai/chat", func(w http.ResponseWriter, r *http.Request) {
		if !cfg.EnableAI || emergencyStop.Load() {
			writeJSONError(w, http.StatusServiceUnavailable, "AI runtime is disabled")
			return
		}
		aiChatHandler(w, r)
	})
	mux.HandleFunc("/api/ai/control", func(w http.ResponseWriter, r *http.Request) {
		if !cfg.EnableAI {
			writeJSONError(w, http.StatusServiceUnavailable, "AI control is disabled in Phase 1")
			return
		}
		aiControlHandler(w, r)
	})
	mux.HandleFunc("/api/actuator/catalog", actuatorCatalogHandler)
	mux.HandleFunc("/api/actuator/exec", func(w http.ResponseWriter, r *http.Request) {
		if emergencyStop.Load() {
			writeJSONError(w, http.StatusServiceUnavailable, "emergency stop active")
			return
		}
		actuatorExecHandler(w, r)
	})
	mux.HandleFunc("/api/wallpaper", wallpaperHandler)

	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"service": "NychieLabs Server",
			"version": ApplianceVersion,
			"health":  "/healthz",
			"ready":   "/readyz",
			"openapi": "/openapi.json",
		})
	})

	return mux
}

func runApplianceServer() {
	cfgGlobal = loadNychieConfig()
	loggerGlobal = NewStructuredLogger(cfgGlobal.LogPath)

	var err error
	storeGlobal, err = NewSQLiteStore(cfgGlobal.DbPath)
	if err != nil {
		log.Printf("[NychieLab] SQLite init warning (%s): %v", cfgGlobal.DbPath, err)
		recordEvent("STORAGE", "ERROR", "sqlite_init", "startup", "", "failed", err.Error())
	} else {
		recordEvent("STORAGE", "INFO", "sqlite_init", "startup", "", "ready", "")
	}

	startPersistedJobWorker()
	initChessService()

	if cfgGlobal.EnableTelegram {
		startTelegramSupervisor()
	}
	if cfgGlobal.EnableReviewer {
		startReviewerSupervisor()
	}

	limiter := newIPRateLimiter(cfgGlobal.RateLimitPerMn)
	handler := securityMiddleware(cfgGlobal, limiter, buildApplianceMux(cfgGlobal))

	server := &http.Server{
		Addr:         cfgGlobal.BindAddr,
		Handler:      handler,
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 60 * time.Second,
		IdleTimeout:  60 * time.Second,
	}

	var chessServer *http.Server
	if cfgGlobal.ChessBindAddr != "" {
		chessCfg := &NychieConfig{
			BindAddr:       cfgGlobal.ChessBindAddr,
			ApiToken:       cfgGlobal.ChessApiToken,
			RateLimitPerMn: cfgGlobal.RateLimitPerMn,
		}
		chessHandler := securityMiddleware(chessCfg, newIPRateLimiter(cfgGlobal.RateLimitPerMn), buildChessOnlyMux())
		chessServer = &http.Server{
			Addr:         cfgGlobal.ChessBindAddr,
			Handler:      chessHandler,
			ReadTimeout:  15 * time.Second,
			WriteTimeout: 60 * time.Second,
			IdleTimeout:  60 * time.Second,
		}
		go func() {
			log.Printf("[NychieChess-API %s] Listening on http://%s (isolated chess listener)", ApplianceVersion, cfgGlobal.ChessBindAddr)
			recordEvent("CHESS_API", "INFO", "chess_listener_start", "startup", "", cfgGlobal.ChessBindAddr, "")
			if err := chessServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
				recordEvent("CHESS_API", "ERROR", "chess_listener_err", "runtime", "", "failed", err.Error())
			}
		}()
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	go func() {
		log.Printf("[NychieLabs %s] Listening on http://%s (AI=%v)", ApplianceVersion, cfgGlobal.BindAddr, cfgGlobal.EnableAI)
		recordEvent("SERVER", "INFO", "server_start", "startup", "", cfgGlobal.BindAddr, "")
		if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			recordEvent("SERVER", "CRITICAL", "server_crash", "runtime", "", "failed", err.Error())
			log.Fatalf("Server failed: %v", err)
		}
	}()

	<-ctx.Done()
	recordEvent("SERVER", "INFO", "server_shutdown", "signal", "", "graceful", "")
	if chessGlobal != nil {
		chessGlobal.StopStockfish()
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = server.Shutdown(shutdownCtx)
}

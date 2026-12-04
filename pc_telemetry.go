package main

import (
	"encoding/json"
	"net/http"
	"sync"
	"time"
)

type PCTelemetrySnapshot struct {
	Hostname    string  `json:"hostname"`
	CPUPct      float64 `json:"cpu_pct"`
	RAMUsedMb   int64   `json:"ram_used_mb"`
	RAMTotalMb  int64   `json:"ram_total_mb"`
	DiskCFreeGb float64 `json:"disk_c_free_gb"`
	DiskEFreeGb float64 `json:"disk_e_free_gb"`
	BatteryPct  int     `json:"battery_pct"`
	UptimeSec   int64   `json:"uptime_sec"`
	UpdatedAt   int64   `json:"updated_at"`
	Online      bool    `json:"online"`
}

var (
	pcTelemetryMu   sync.Mutex
	pcTelemetryLast PCTelemetrySnapshot
)

func pcTelemetryHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	switch r.Method {
	case http.MethodPost:
		var snap PCTelemetrySnapshot
		if err := json.NewDecoder(r.Body).Decode(&snap); err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid telemetry payload")
			return
		}
		snap.UpdatedAt = time.Now().Unix()
		snap.Online = true
		pcTelemetryMu.Lock()
		pcTelemetryLast = snap
		pcTelemetryMu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]interface{}{"ok": true, "updated_at": snap.UpdatedAt})
	case http.MethodGet:
		pcTelemetryMu.Lock()
		snap := pcTelemetryLast
		pcTelemetryMu.Unlock()
		if snap.UpdatedAt > 0 && time.Since(time.Unix(snap.UpdatedAt, 0)) < 45*time.Second {
			snap.Online = true
		} else {
			snap.Online = false
		}
		_ = json.NewEncoder(w).Encode(snap)
	default:
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

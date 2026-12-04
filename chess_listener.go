package main

import (
	"encoding/json"
	"net/http"
)

// buildChessOnlyMux exposes strictly the Chess, Stockfish, NychieChess, and health endpoints
// on the isolated Chess listener (default 127.0.0.1:8082), completely excluding general
// appliance telemetry, actuator, file, exec, and SQL routes.
func buildChessOnlyMux() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", healthzHandler)
	mux.HandleFunc("/readyz", readyzHandler)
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

	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			writeJSONError(w, http.StatusNotFound, "route not exposed on chess-only listener")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"service": "NychieChess-API",
			"version": ApplianceVersion,
			"health":  "/healthz",
			"ready":   "/readyz",
		})
	})
	return mux
}

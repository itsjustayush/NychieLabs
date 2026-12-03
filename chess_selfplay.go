package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"nyrook/chess"
)

const (
	maxPendingPGNBytes = 5 * 1024 * 1024 // 5 MB cap on local pending PGNs
	pgnSyncInterval    = 150 * time.Minute // 2.5 hours continuous play
)

type SelfPlayState struct {
	Running           bool              `json:"running"`
	PausedReason      string            `json:"paused_reason,omitempty"`
	GamesPlayed       int               `json:"games_played"`
	WhiteWins         int               `json:"white_wins"`
	BlackWins         int               `json:"black_wins"`
	Draws             int               `json:"draws"`
	CurrentPlies      int               `json:"current_plies"`
	LastResult        string            `json:"last_result,omitempty"`
	LastLoss          float64           `json:"last_loss"`
	LastPolicyLoss    float64           `json:"last_policy_loss"`
	LastValueLoss     float64           `json:"last_value_loss"`
	CheckpointVersion int               `json:"checkpoint_version"`
	StepDelayMs       int               `json:"step_delay_ms"`
	Temperature       float64           `json:"temperature"`
	PendingPGNFiles   int               `json:"pending_pgn_files"`
	PendingPGNBytes   int64             `json:"pending_pgn_bytes"`
	LastCloudSync     string            `json:"last_cloud_sync,omitempty"`
	RamAvailMb        int64             `json:"ram_avail_mb"`
	Game              *ChessGameSession `json:"game,omitempty"`
}

type SelfPlaySupervisor struct {
	mu          sync.Mutex
	state       SelfPlayState
	gameID      string
	samples     []chess.SelfPlaySample
	stopCh      chan struct{}
	cronStarted bool
}

var selfPlayGlobal = &SelfPlaySupervisor{
	state: SelfPlayState{
		StepDelayMs: 1100,
		Temperature: 0.45,
	},
}

func initSelfPlayCron() {
	selfPlayGlobal.mu.Lock()
	if selfPlayGlobal.cronStarted {
		selfPlayGlobal.mu.Unlock()
		return
	}
	selfPlayGlobal.cronStarted = true
	selfPlayGlobal.mu.Unlock()

	// Daily 8:00 PM (20:00) cloud PGN offload cron
	go func() {
		for {
			now := time.Now()
			next8PM := time.Date(now.Year(), now.Month(), now.Day(), 20, 0, 0, 0, now.Location())
			if !next8PM.After(now) {
				next8PM = next8PM.Add(24 * time.Hour)
			}
			timer := time.NewTimer(time.Until(next8PM))
			<-timer.C
			selfPlayGlobal.SyncPendingPGNsToCloud("daily_8pm_cron")
		}
	}()

	// Periodic 2.5-hour continuous play offload check
	go func() {
		ticker := time.NewTicker(pgnSyncInterval)
		defer ticker.Stop()
		for range ticker.C {
			selfPlayGlobal.mu.Lock()
			running := selfPlayGlobal.state.Running
			selfPlayGlobal.mu.Unlock()
			if running {
				selfPlayGlobal.SyncPendingPGNsToCloud("continuous_2h30_cron")
			}
		}
	}()
}

func (s *SelfPlaySupervisor) Start(stepDelayMs int, temperature float64, forceNew bool) (*ChessGameSession, error) {
	if chessGlobal == nil || chessGlobal.nychiechess == nil {
		return nil, fmt.Errorf("nychiechess engine uninitialized")
	}
	initSelfPlayCron()

	s.mu.Lock()
	if stepDelayMs >= 200 && stepDelayMs <= 10000 {
		s.state.StepDelayMs = stepDelayMs
	}
	if temperature > 0.05 && temperature <= 1.5 {
		s.state.Temperature = temperature
	}
	if s.state.Running && s.gameID != "" && !forceNew {
		chessGlobal.mu.Lock()
		sess, ok := chessGlobal.getGameLocked(s.gameID)
		if ok {
			buildSessionView(sess)
		}
		chessGlobal.mu.Unlock()
		s.mu.Unlock()
		if ok {
			return sess, nil
		}
		s.mu.Lock()
	}

	sess := s.newSelfPlayGameLocked()
	alreadyRunning := s.state.Running
	s.state.Running = true
	s.state.PausedReason = ""
	var stopCh chan struct{}
	if !alreadyRunning || s.stopCh == nil {
		s.stopCh = make(chan struct{})
		stopCh = s.stopCh
	}
	s.mu.Unlock()

	if stopCh != nil {
		go s.runLoop(stopCh)
	}
	return sess, nil
}

func (s *SelfPlaySupervisor) Stop() {
	s.mu.Lock()
	ch := s.stopCh
	s.stopCh = nil
	s.state.Running = false
	s.mu.Unlock()
	if ch != nil {
		close(ch)
	}
	if chessGlobal != nil && chessGlobal.nychiechess != nil {
		_ = chessGlobal.nychiechess.SaveWeights()
	}
}

func (s *SelfPlaySupervisor) Status() SelfPlayState {
	sys := collectSystemStatus()
	files, totalBytes := pendingPGNStats()
	s.mu.Lock()
	st := s.state
	st.RamAvailMb = sys.RamAvailMb
	st.PendingPGNFiles = files
	st.PendingPGNBytes = totalBytes
	gid := s.gameID
	s.mu.Unlock()

	if gid != "" && chessGlobal != nil {
		chessGlobal.mu.Lock()
		if sess, ok := chessGlobal.getGameLocked(gid); ok {
			buildSessionView(sess)
			st.Game = sess
		}
		chessGlobal.mu.Unlock()
	}
	return st
}

func (s *SelfPlaySupervisor) newSelfPlayGameLocked() *ChessGameSession {
	board := chess.NewStartBoard()
	chessGlobal.mu.Lock()
	sess := &ChessGameSession{
		ID:         newRandomHexID("rl_", 5),
		Mode:       "ai_vs_ai",
		MoveTimeMs: s.state.StepDelayMs,
		Board:      board,
		UpdatedAt:  time.Now().Unix(),
	}
	buildSessionView(sess)
	chessGlobal.games[sess.ID] = sess
	chessGlobal.latestID = sess.ID
	chessGlobal.persistGameLocked(sess)
	chessGlobal.mu.Unlock()

	s.gameID = sess.ID
	s.samples = s.samples[:0]
	s.state.CurrentPlies = 0
	return sess
}

func (s *SelfPlaySupervisor) runLoop(stopCh chan struct{}) {
	for {
		s.mu.Lock()
		delay := time.Duration(s.state.StepDelayMs) * time.Millisecond
		temp := s.state.Temperature
		gid := s.gameID
		s.mu.Unlock()

		select {
		case <-stopCh:
			return
		case <-time.After(delay):
		}

		if emergencyStop.Load() {
			s.mu.Lock()
			s.state.PausedReason = "emergency_stop active"
			s.mu.Unlock()
			continue
		}

		sys := collectSystemStatus()
		if sys.RamTotalMb > 0 && sys.RamAvailMb < 140 {
			s.mu.Lock()
			s.state.PausedReason = fmt.Sprintf("low RAM guard (%d MB free < 140 MB)", sys.RamAvailMb)
			s.mu.Unlock()
			time.Sleep(3 * time.Second)
			continue
		}

		s.mu.Lock()
		s.state.PausedReason = ""
		s.mu.Unlock()

		chessGlobal.mu.Lock()
		sess, exists := chessGlobal.getGameLocked(gid)
		var boardCopy *chess.Board
		if exists {
			bCopy := *sess.Board
			bCopy.History = append([]chess.MoveRecord(nil), sess.Board.History...)
			boardCopy = &bCopy
		}
		chessGlobal.mu.Unlock()

		if !exists || boardCopy == nil {
			s.mu.Lock()
			s.newSelfPlayGameLocked()
			s.mu.Unlock()
			continue
		}

		st, winner := boardCopy.Status()
		if (st != "ongoing" && st != "check") || len(boardCopy.History) >= 120 {
			s.finishAndLearn(boardCopy, st, winner, stopCh)
			continue
		}

		res, sample, err := chessGlobal.nychiechess.ChooseMoveForSelfPlay(boardCopy, temp)
		if err != nil {
			s.mu.Lock()
			s.state.PausedReason = err.Error()
			s.mu.Unlock()
			continue
		}

		cp := int(res.Value * 500)
		analysis := chess.AnalysisInfo{
			FEN:      boardCopy.FEN(),
			Depth:    1,
			ScoreCP:  &cp,
			BestMove: res.BestMove,
			PV:       []string{res.BestMove},
			TimeMs:   res.LatencyMs,
		}

		var applied *chess.MoveRecord
		var newFEN, newStatus string
		chessGlobal.mu.Lock()
		if fresh, ok := chessGlobal.getGameLocked(gid); ok {
			fresh.LastAnalysis = &analysis
			if rec, err := fresh.Board.ApplyUCIMove(res.BestMove); err == nil {
				applied = &rec
				fresh.UpdatedAt = time.Now().Unix()
				buildSessionView(fresh)
				chessGlobal.persistGameLocked(fresh)
				newFEN = fresh.FEN
				newStatus = fresh.Status
			}
		}
		chessGlobal.mu.Unlock()

		if applied != nil {
			s.mu.Lock()
			if sample != nil {
				s.samples = append(s.samples, *sample)
			}
			s.state.CurrentPlies++
			s.mu.Unlock()

			chessGlobal.broadcastEvent(gid, map[string]interface{}{
				"type":  "move",
				"move":  applied,
				"fen":   newFEN,
				"state": newStatus,
			})
		}
	}
}

func (s *SelfPlaySupervisor) finishAndLearn(board *chess.Board, status, winner string, stopCh chan struct{}) {
	outcome := 0.0
	resultStr := "1/2-1/2"
	if status == "checkmate" {
		if winner == "white" {
			outcome = 1.0
			resultStr = "1-0"
		} else if winner == "black" {
			outcome = -1.0
			resultStr = "0-1"
		}
	}

	s.mu.Lock()
	samples := append([]chess.SelfPlaySample(nil), s.samples...)
	s.mu.Unlock()

	metrics, _ := chessGlobal.nychiechess.ReinforceUpdate(samples, outcome, 0.0008)

	s.mu.Lock()
	s.state.GamesPlayed++
	if resultStr == "1-0" {
		s.state.WhiteWins++
	} else if resultStr == "0-1" {
		s.state.BlackWins++
	} else {
		s.state.Draws++
	}
	s.state.LastResult = resultStr
	s.state.LastLoss = metrics.TotalLoss
	s.state.LastPolicyLoss = metrics.PolicyLoss
	s.state.LastValueLoss = metrics.ValueLoss
	games := s.state.GamesPlayed
	s.mu.Unlock()

	if games%5 == 0 {
		if err := chessGlobal.nychiechess.SaveWeights(); err == nil {
			s.mu.Lock()
			s.state.CheckpointVersion++
			s.mu.Unlock()
		}
	}

	appendPendingPGN(board, resultStr)
	recordEvent("CHESS_RL", "INFO", "selfplay_game_learned", "127.0.0.1", s.gameID, resultStr,
		fmt.Sprintf("plies=%d loss=%.3f", len(samples), metrics.TotalLoss))

	// Pause briefly so viewers can see the checkmate/stalemate ending
	select {
	case <-stopCh:
		return
	case <-time.After(2800 * time.Millisecond):
	}

	s.mu.Lock()
	s.newSelfPlayGameLocked()
	s.mu.Unlock()
}

func pendingPGNDir() string {
	base := "/storage/6328-1917/nychie/games"
	if _, err := os.Stat(base); err != nil {
		base = "."
	}
	dir := filepath.Join(base, "pending")
	_ = os.MkdirAll(dir, 0o755)
	return dir
}

func pendingPGNStats() (int, int64) {
	dir := pendingPGNDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0, 0
	}
	var count int
	var total int64
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".pgn") {
			continue
		}
		if info, err := e.Info(); err == nil {
			count++
			total += info.Size()
		}
	}
	return count, total
}

func appendPendingPGN(board *chess.Board, result string) {
	dir := pendingPGNDir()
	batchName := fmt.Sprintf("batch_%s.pgn", time.Now().Format("20060102_15"))
	path := filepath.Join(dir, batchName)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err == nil {
		_, _ = fmt.Fprintf(f, "[Event \"NychieChess Self-Play RL\"]\n[Date \"%s\"]\n[Result \"%s\"]\n\n%s %s\n\n",
			time.Now().Format("2006.01.02"), result, board.PGN("NychieChess", "NychieChess"), result)
		_ = f.Close()
	}
	prunePendingPGNsIfNeeded(dir)
}

func prunePendingPGNsIfNeeded(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	type fileItem struct {
		path string
		size int64
		mod  time.Time
	}
	var items []fileItem
	var total int64
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".pgn") {
			continue
		}
		if info, err := e.Info(); err == nil {
			items = append(items, fileItem{path: filepath.Join(dir, e.Name()), size: info.Size(), mod: info.ModTime()})
			total += info.Size()
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].mod.Before(items[j].mod) })
	for total > maxPendingPGNBytes && len(items) > 1 {
		_ = os.Remove(items[0].path)
		total -= items[0].size
		items = items[1:]
	}
}

func hasInternetConnectivity() bool {
	conn, err := net.DialTimeout("tcp", "1.1.1.1:443", 3*time.Second)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

func (s *SelfPlaySupervisor) SyncPendingPGNsToCloud(trigger string) map[string]interface{} {
	dir := pendingPGNDir()
	uploadURL := strings.TrimSpace(os.Getenv("NYCHIE_PGN_UPLOAD_URL"))
	uploadToken := strings.TrimSpace(os.Getenv("NYCHIE_PGN_UPLOAD_TOKEN"))

	if !hasInternetConnectivity() {
		res := "offline_deferred"
		s.mu.Lock()
		s.state.LastCloudSync = res
		s.mu.Unlock()
		return map[string]interface{}{"status": res, "trigger": trigger}
	}
	if uploadURL == "" {
		prunePendingPGNsIfNeeded(dir)
		res := "no_cloud_url_configured_local_pruned"
		s.mu.Lock()
		s.state.LastCloudSync = res
		s.mu.Unlock()
		return map[string]interface{}{"status": res, "trigger": trigger}
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		return map[string]interface{}{"status": "read_error", "error": err.Error()}
	}

	client := &http.Client{Timeout: 20 * time.Second}
	uploaded := 0
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".pgn") {
			continue
		}
		fullPath := filepath.Join(dir, e.Name())
		data, err := os.ReadFile(fullPath)
		if err != nil || len(data) == 0 {
			continue
		}
		req, err := http.NewRequest(http.MethodPost, uploadURL, bytes.NewReader(data))
		if err != nil {
			continue
		}
		req.Header.Set("Content-Type", "application/x-chess-pgn")
		req.Header.Set("X-Nychie-Batch", e.Name())
		if uploadToken != "" {
			req.Header.Set("Authorization", "Bearer "+uploadToken)
		}
		resp, err := client.Do(req)
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode >= 200 && resp.StatusCode < 300 {
				_ = os.Remove(fullPath)
				uploaded++
			}
		}
	}

	statusStr := fmt.Sprintf("uploaded_%d_at_%s", uploaded, time.Now().Format("15:04"))
	s.mu.Lock()
	s.state.LastCloudSync = statusStr
	s.mu.Unlock()
	recordEvent("CHESS_RL", "INFO", "pgn_cloud_sync", "127.0.0.1", trigger, statusStr, "")
	return map[string]interface{}{"status": statusStr, "uploaded": uploaded, "trigger": trigger}
}

func chessSelfPlayStatusHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(selfPlayGlobal.Status())
}

func chessSelfPlayStartHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	var req struct {
		StepDelayMs int     `json:"step_delay_ms"`
		Temperature float64 `json:"temperature"`
		ForceNew    bool    `json:"force_new"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	if _, err := selfPlayGlobal.Start(req.StepDelayMs, req.Temperature, req.ForceNew); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	_ = json.NewEncoder(w).Encode(selfPlayGlobal.Status())
}

func chessSelfPlayStopHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	selfPlayGlobal.Stop()
	_ = json.NewEncoder(w).Encode(selfPlayGlobal.Status())
}

func chessSelfPlaySyncPGNHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	res := selfPlayGlobal.SyncPendingPGNsToCloud("manual_api")
	_ = json.NewEncoder(w).Encode(res)
}

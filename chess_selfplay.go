package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"nyrook/chess"
)

type SelfPlayState struct {
	Running           bool               `json:"running"`
	PausedReason      string             `json:"paused_reason,omitempty"`
	GamesPlayed       int                `json:"games_played"`
	WhiteWins         int                `json:"white_wins"`
	BlackWins         int                `json:"black_wins"`
	Draws             int                `json:"draws"`
	CurrentPlies      int                `json:"current_plies"`
	LastResult        string             `json:"last_result,omitempty"`
	LastLoss          float64            `json:"last_loss"`
	LastPolicyLoss    float64            `json:"last_policy_loss"`
	LastValueLoss     float64            `json:"last_value_loss"`
	CheckpointVersion int                `json:"checkpoint_version"`
	StepDelayMs       int                `json:"step_delay_ms"`
	Temperature       float64            `json:"temperature"`
	RamAvailMb        int64              `json:"ram_avail_mb"`
	Game              *ChessGameSession  `json:"game,omitempty"`
}

type SelfPlaySupervisor struct {
	mu      sync.Mutex
	state   SelfPlayState
	gameID  string
	samples []chess.SelfPlaySample
	stopCh  chan struct{}
}

var selfPlayGlobal = &SelfPlaySupervisor{
	state: SelfPlayState{
		StepDelayMs: 1200,
		Temperature: 0.65,
	},
}

func (s *SelfPlaySupervisor) Start(stepDelayMs int, temperature float64) (*ChessGameSession, error) {
	if chessGlobal == nil || chessGlobal.nychiechess == nil {
		return nil, fmt.Errorf("nychiechess engine uninitialized")
	}
	s.mu.Lock()
	if stepDelayMs >= 200 && stepDelayMs <= 10000 {
		s.state.StepDelayMs = stepDelayMs
	}
	if temperature > 0.05 && temperature <= 1.5 {
		s.state.Temperature = temperature
	}
	if s.state.Running && s.gameID != "" {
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
	s.state.Running = true
	s.state.PausedReason = ""
	s.stopCh = make(chan struct{})
	stopCh := s.stopCh
	s.mu.Unlock()

	go s.runLoop(stopCh)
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
	s.mu.Lock()
	st := s.state
	st.RamAvailMb = sys.RamAvailMb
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
			s.finishAndLearn(boardCopy, st, winner)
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

func (s *SelfPlaySupervisor) finishAndLearn(board *chess.Board, status, winner string) {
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

	appendSelfPlayPGN(board, resultStr)
	recordEvent("CHESS_RL", "INFO", "selfplay_game_learned", "127.0.0.1", s.gameID, resultStr,
		fmt.Sprintf("plies=%d loss=%.3f", len(samples), metrics.TotalLoss))

	s.mu.Lock()
	s.newSelfPlayGameLocked()
	s.mu.Unlock()
}

func appendSelfPlayPGN(board *chess.Board, result string) {
	dir := "/storage/6328-1917/nychie/games"
	if _, err := os.Stat(dir); err != nil {
		dir = "."
	}
	path := filepath.Join(dir, "selfplay_rl.pgn")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = fmt.Fprintf(f, "[Event \"NychieChess Self-Play RL\"]\n[Result \"%s\"]\n\n%s %s\n\n",
		result, board.PGN("NychieChess", "NychieChess"), result)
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
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	if _, err := selfPlayGlobal.Start(req.StepDelayMs, req.Temperature); err != nil {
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

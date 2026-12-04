package main

import (
	"bufio"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"nyrook/chess"
)

const MinStockfishRamMb = 180

type ChessGameSession struct {
	ID           string              `json:"id"`
	Mode         string              `json:"mode"` // "human_vs_human", "human_vs_stockfish", "ai_vs_ai"
	MoveTimeMs   int                 `json:"movetime_ms"`
	Board        *chess.Board        `json:"-"`
	FEN          string              `json:"fen"`
	PositionHash string              `json:"position_hash"`
	Turn         string              `json:"turn"`
	Status       string              `json:"status"`
	Winner       string              `json:"winner,omitempty"`
	InCheck      bool                `json:"in_check"`
	LegalMoves   []string            `json:"legal_moves"`
	History      []chess.MoveRecord  `json:"history"`
	LastAnalysis *chess.AnalysisInfo `json:"last_analysis,omitempty"`
	UpdatedAt    int64               `json:"updated_at"`
}

type ChessManager struct {
	mu          sync.Mutex
	games       map[string]*ChessGameSession
	latestID    string
	stockfish   *chess.StockfishSupervisor
	nychiechess *chess.NychieChessEngine
	subsMu      sync.Mutex
	subs        map[string]map[chan []byte]struct{}
}

var chessGlobal *ChessManager

func initChessService() {
	chessGlobal = NewChessManager()
}

func NewChessManager() *ChessManager {
	m := &ChessManager{
		games:       make(map[string]*ChessGameSession),
		stockfish:   chess.NewStockfishSupervisor("", 1, 8, 90*time.Second),
		nychiechess: chess.NewNychieChessEngine(""),
		subs:        make(map[string]map[chan []byte]struct{}),
	}
	m.loadLatestFromSQLite()
	return m
}

func (m *ChessManager) StopStockfish() {
	if m.stockfish != nil {
		m.stockfish.StopEngine()
	}
}

func (m *ChessManager) subscribe(gameID string) chan []byte {
	ch := make(chan []byte, 32)
	m.subsMu.Lock()
	if m.subs[gameID] == nil {
		m.subs[gameID] = make(map[chan []byte]struct{})
	}
	m.subs[gameID][ch] = struct{}{}
	m.subsMu.Unlock()
	return ch
}

func (m *ChessManager) unsubscribe(gameID string, ch chan []byte) {
	m.subsMu.Lock()
	if set, ok := m.subs[gameID]; ok {
		delete(set, ch)
		if len(set) == 0 {
			delete(m.subs, gameID)
		}
	}
	m.subsMu.Unlock()
	close(ch)
}

func (m *ChessManager) broadcastEvent(gameID string, payload interface{}) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return
	}
	m.subsMu.Lock()
	defer m.subsMu.Unlock()
	for ch := range m.subs[gameID] {
		select {
		case ch <- raw:
		default:
		}
	}
}

func buildSessionView(s *ChessGameSession) *ChessGameSession {
	legal := s.Board.LegalMoves()
	uciList := make([]string, 0, len(legal))
	for _, mv := range legal {
		uciList = append(uciList, mv.UCI)
	}
	st, win := s.Board.Status()
	turn := "white"
	if s.Board.SideToMove == chess.Black {
		turn = "black"
	}
	if s.Status == "resigned" {
		st = "resigned"
		win = s.Winner
	}
	s.FEN = s.Board.FEN()
	s.PositionHash = s.Board.PositionHash()
	s.Turn = turn
	s.Status = st
	s.Winner = win
	s.InCheck = s.Board.InCheck(s.Board.SideToMove)
	s.LegalMoves = uciList
	s.History = append([]chess.MoveRecord(nil), s.Board.History...)
	return s
}

func (m *ChessManager) persistGameLocked(s *ChessGameSession) {
	if storeGlobal == nil {
		return
	}
	histBytes, _ := json.Marshal(s.Board.History)
	pgn := s.Board.PGN("Human", "Nychie/Stockfish")
	_, _ = storeGlobal.call(map[string]interface{}{
		"op": "save_chess_game",
		"game": map[string]interface{}{
			"id":            s.ID,
			"mode":          s.Mode,
			"fen":           s.Board.FEN(),
			"position_hash": s.Board.PositionHash(),
			"status":        s.Status,
			"winner":        s.Winner,
			"history_json":  string(histBytes),
			"pgn":           pgn,
			"updated_at":    s.UpdatedAt,
		},
	})
}

func (m *ChessManager) loadLatestFromSQLite() {
	if storeGlobal == nil {
		return
	}
	out, err := storeGlobal.call(map[string]interface{}{"op": "get_latest_chess_game"})
	if err != nil {
		return
	}
	raw, ok := out["game"].(map[string]interface{})
	if !ok {
		return
	}
	sess := decodeSQLiteGame(raw)
	if sess != nil {
		m.games[sess.ID] = sess
		m.latestID = sess.ID
	}
}

func decodeSQLiteGame(raw map[string]interface{}) *ChessGameSession {
	id := strField(raw, "id")
	fen := strField(raw, "fen")
	if id == "" || fen == "" {
		return nil
	}
	b, err := chess.ParseFEN(fen)
	if err != nil {
		return nil
	}
	histStr := strField(raw, "history_json")
	if histStr != "" {
		var hist []chess.MoveRecord
		if json.Unmarshal([]byte(histStr), &hist) == nil {
			b.History = hist
		}
	}
	sess := &ChessGameSession{
		ID:         id,
		Mode:       strField(raw, "mode"),
		MoveTimeMs: 600,
		Board:      b,
		Status:     strField(raw, "status"),
		Winner:     strField(raw, "winner"),
	}
	if v, ok := raw["updated_at"].(float64); ok {
		sess.UpdatedAt = int64(v)
	}
	return buildSessionView(sess)
}

func (m *ChessManager) getGameLocked(id string) (*ChessGameSession, bool) {
	if g, ok := m.games[id]; ok {
		return g, true
	}
	if storeGlobal != nil {
		out, err := storeGlobal.call(map[string]interface{}{"op": "get_chess_game", "id": id})
		if err == nil {
			if raw, ok := out["game"].(map[string]interface{}); ok {
				if sess := decodeSQLiteGame(raw); sess != nil {
					m.games[id] = sess
					return sess, true
				}
			}
		}
	}
	return nil, false
}

func checkChessMemorySafe() error {
	sys := collectSystemStatus()
	if sys.RamTotalMb > 0 && sys.RamAvailMb < MinStockfishRamMb {
		return fmt.Errorf("insufficient free RAM for Stockfish (%d MB free < %d MB threshold)", sys.RamAvailMb, MinStockfishRamMb)
	}
	return nil
}

// ==========================================
// HTTP HANDLERS
// ==========================================

func chessStateHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if chessGlobal == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "chess service uninitialized")
		return
	}
	chessGlobal.mu.Lock()
	defer chessGlobal.mu.Unlock()

	var latest *ChessGameSession
	if chessGlobal.latestID != "" {
		latest, _ = chessGlobal.getGameLocked(chessGlobal.latestID)
		if latest != nil {
			buildSessionView(latest)
		}
	}
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"engine":      chessGlobal.stockfish.Status(),
		"nychiechess": chessGlobal.nychiechess.Status(),
		"active_game": latest,
	})
}

func chessCreateHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if chessGlobal == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "chess service uninitialized")
		return
	}

	var req struct {
		Mode       string `json:"mode"`
		FEN        string `json:"fen"`
		MoveTimeMs int    `json:"movetime_ms"`
		ForceNew   bool   `json:"force_new"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)

	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	switch mode {
	case "", "human_vs_human", "hvh":
		if mode == "" || mode == "hvh" {
			mode = "human_vs_human"
		}
	case "human_vs_stockfish", "hvs", "stockfish":
		mode = "human_vs_stockfish"
	case "human_vs_nychiechess", "hvn", "nychiechess":
		mode = "human_vs_nychiechess"
	case "ai_vs_ai":
		mode = "ai_vs_ai"
	default:
		writeJSONError(w, http.StatusBadRequest, "invalid mode; use human_vs_human, human_vs_stockfish, human_vs_nychiechess, or ai_vs_ai")
		return
	}

	moveTime := req.MoveTimeMs
	if moveTime <= 0 {
		moveTime = 600
	}
	if moveTime > 4000 {
		moveTime = 4000
	}

	if mode == "ai_vs_ai" {
		sess, err := selfPlayGlobal.Start(req.MoveTimeMs, 0.45, req.ForceNew)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		recordEvent("CHESS", "INFO", "game_created", extractClientIP(r), sess.ID, mode, "")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(sess)
		return
	} else {
		selfPlayGlobal.Stop()
	}

	var board *chess.Board
	var err error
	if strings.TrimSpace(req.FEN) != "" {
		board, err = chess.ParseFEN(req.FEN)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
	} else {
		board = chess.NewStartBoard()
	}

	chessGlobal.mu.Lock()
	sess := &ChessGameSession{
		ID:         newRandomHexID("chess_", 5),
		Mode:       mode,
		MoveTimeMs: moveTime,
		Board:      board,
		UpdatedAt:  time.Now().Unix(),
	}
	buildSessionView(sess)
	chessGlobal.games[sess.ID] = sess
	chessGlobal.latestID = sess.ID
	chessGlobal.persistGameLocked(sess)
	chessGlobal.mu.Unlock()

	recordEvent("CHESS", "INFO", "game_created", extractClientIP(r), sess.ID, mode, "")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(sess)
}

func chessGameDispatchHandler(w http.ResponseWriter, r *http.Request) {
	if chessGlobal == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "chess service uninitialized")
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/api/chess/game/")
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	if len(parts) == 0 || parts[0] == "" {
		writeJSONError(w, http.StatusBadRequest, "missing game id")
		return
	}
	gameID := parts[0]
	action := ""
	if len(parts) > 1 {
		action = parts[1]
	}

	switch action {
	case "":
		handleChessGetGame(w, r, gameID)
	case "move":
		handleChessMove(w, r, gameID)
	case "undo":
		handleChessUndo(w, r, gameID)
	case "resign":
		handleChessResign(w, r, gameID)
	case "pgn":
		handleChessPGN(w, r, gameID)
	case "analysis", "analyze":
		handleChessAnalyze(w, r, gameID)
	case "events":
		handleChessWebSocket(w, r, gameID)
	default:
		writeJSONError(w, http.StatusNotFound, "unknown chess route")
	}
}

func handleChessGetGame(w http.ResponseWriter, r *http.Request, gameID string) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	chessGlobal.mu.Lock()
	sess, ok := chessGlobal.getGameLocked(gameID)
	if !ok {
		chessGlobal.mu.Unlock()
		writeJSONError(w, http.StatusNotFound, "chess game not found")
		return
	}
	buildSessionView(sess)
	chessGlobal.mu.Unlock()
	_ = json.NewEncoder(w).Encode(sess)
}

func handleChessMove(w http.ResponseWriter, r *http.Request, gameID string) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	w.Header().Set("Content-Type", "application/json")

	var req struct {
		Move                 string `json:"move"`
		ExpectedPositionHash string `json:"expected_position_hash"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || strings.TrimSpace(req.Move) == "" {
		writeJSONError(w, http.StatusBadRequest, "move field required")
		return
	}

	chessGlobal.mu.Lock()
	sess, ok := chessGlobal.getGameLocked(gameID)
	if !ok {
		chessGlobal.mu.Unlock()
		writeJSONError(w, http.StatusNotFound, "chess game not found")
		return
	}

	curHash := sess.Board.PositionHash()
	if req.ExpectedPositionHash != "" && req.ExpectedPositionHash != curHash {
		chessGlobal.mu.Unlock()
		writeJSONError(w, http.StatusConflict, "stale expected_position_hash")
		return
	}

	if sess.Status == "resigned" {
		chessGlobal.mu.Unlock()
		writeJSONError(w, http.StatusConflict, "game already finished (resigned)")
		return
	}

	st, _ := sess.Board.Status()
	if st != "ongoing" && st != "check" {
		chessGlobal.mu.Unlock()
		writeJSONError(w, http.StatusConflict, "game already finished: "+st)
		return
	}

	rec, err := sess.Board.ApplyUCIMove(req.Move)
	if err != nil {
		chessGlobal.mu.Unlock()
		recordEvent("CHESS", "WARN", "illegal_move_rejected", extractClientIP(r), gameID, req.Move, err.Error())
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	sess.UpdatedAt = time.Now().Unix()
	buildSessionView(sess)
	chessGlobal.persistGameLocked(sess)
	mode := sess.Mode
	moveTime := sess.MoveTimeMs
	fenAfterHuman := sess.FEN
	gameStillLive := sess.Status == "ongoing" || sess.Status == "check"
	chessGlobal.mu.Unlock()

	chessGlobal.broadcastEvent(gameID, map[string]interface{}{
		"type":  "move",
		"move":  rec,
		"fen":   fenAfterHuman,
		"state": sess.Status,
	})

	// If playing against Stockfish or NychieChess and game is ongoing, compute engine reply
	var engineReply *chess.MoveRecord
	var engineErr string
	if mode == "human_vs_nychiechess" && gameStillLive && !emergencyStop.Load() {
		if chessGlobal.nychiechess == nil {
			engineErr = "nychiechess engine uninitialized"
		} else {
			chessGlobal.mu.Lock()
			fresh, exists := chessGlobal.getGameLocked(gameID)
			var boardCopy *chess.Board
			if exists && fresh.Board.FEN() == fenAfterHuman {
				bCopy := *fresh.Board
				bCopy.History = append([]chess.MoveRecord(nil), fresh.Board.History...)
				boardCopy = &bCopy
			}
			chessGlobal.mu.Unlock()

			if boardCopy != nil {
				nRes, nErr := chessGlobal.nychiechess.ChooseMove(boardCopy, 0.25)
				if nErr != nil {
					engineErr = nErr.Error()
				} else if nRes.BestMove != "" {
					cp := int(nRes.Value * 500)
					analysis := chess.AnalysisInfo{
						FEN:      fenAfterHuman,
						Depth:    1,
						ScoreCP:  &cp,
						BestMove: nRes.BestMove,
						PV:       []string{nRes.BestMove},
						TimeMs:   nRes.LatencyMs,
					}
					chessGlobal.mu.Lock()
					if fresh, exists := chessGlobal.getGameLocked(gameID); exists && fresh.Board.FEN() == fenAfterHuman {
						fresh.LastAnalysis = &analysis
						if replyRec, rErr := fresh.Board.ApplyUCIMove(nRes.BestMove); rErr == nil {
							engineReply = &replyRec
							fresh.UpdatedAt = time.Now().Unix()
							buildSessionView(fresh)
							chessGlobal.persistGameLocked(fresh)
							sess = fresh
						}
					}
					chessGlobal.mu.Unlock()

					if engineReply != nil {
						chessGlobal.broadcastEvent(gameID, map[string]interface{}{
							"type":  "move",
							"move":  engineReply,
							"fen":   sess.FEN,
							"state": sess.Status,
						})
					}
				}
			}
		}
	} else if mode == "human_vs_stockfish" && gameStillLive && !emergencyStop.Load() {
		if memErr := checkChessMemorySafe(); memErr != nil {
			engineErr = memErr.Error()
		} else {
			ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
			res, aErr := chessGlobal.stockfish.Analyze(ctx, fenAfterHuman, moveTime, func(info chess.AnalysisInfo) {
				chessGlobal.broadcastEvent(gameID, map[string]interface{}{
					"type":     "analysis",
					"fen":      info.FEN,
					"depth":    info.Depth,
					"score_cp": info.ScoreCP,
					"mate":     info.Mate,
					"best_move": info.BestMove,
					"pv":       info.PV,
					"nodes":    info.Nodes,
					"nps":      info.NPS,
				})
			})
			cancel()

			if aErr != nil {
				engineErr = aErr.Error()
			} else if res.BestMove != "" {
				chessGlobal.mu.Lock()
				if fresh, exists := chessGlobal.getGameLocked(gameID); exists && fresh.Board.FEN() == fenAfterHuman {
					fresh.LastAnalysis = &res
					if replyRec, rErr := fresh.Board.ApplyUCIMove(res.BestMove); rErr == nil {
						engineReply = &replyRec
						fresh.UpdatedAt = time.Now().Unix()
						buildSessionView(fresh)
						chessGlobal.persistGameLocked(fresh)
						sess = fresh
					}
				}
				chessGlobal.mu.Unlock()

				if engineReply != nil {
					chessGlobal.broadcastEvent(gameID, map[string]interface{}{
						"type":  "move",
						"move":  engineReply,
						"fen":   sess.FEN,
						"state": sess.Status,
					})
				}
			}
		}
	}

	recordEvent("CHESS", "INFO", "move_applied", extractClientIP(r), gameID, rec.SAN, engineErr)
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"game":         sess,
		"human_move":   rec,
		"engine_move":  engineReply,
		"engine_error": engineErr,
	})
}

func handleChessUndo(w http.ResponseWriter, r *http.Request, gameID string) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	chessGlobal.mu.Lock()
	sess, ok := chessGlobal.getGameLocked(gameID)
	if !ok {
		chessGlobal.mu.Unlock()
		writeJSONError(w, http.StatusNotFound, "chess game not found")
		return
	}
	if err := sess.Board.Undo(); err != nil {
		chessGlobal.mu.Unlock()
		writeJSONError(w, http.StatusConflict, err.Error())
		return
	}
	sess.Status = "ongoing"
	sess.Winner = ""
	sess.UpdatedAt = time.Now().Unix()
	buildSessionView(sess)
	chessGlobal.persistGameLocked(sess)
	chessGlobal.mu.Unlock()
	_ = json.NewEncoder(w).Encode(sess)
}

func handleChessResign(w http.ResponseWriter, r *http.Request, gameID string) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	chessGlobal.mu.Lock()
	sess, ok := chessGlobal.getGameLocked(gameID)
	if !ok {
		chessGlobal.mu.Unlock()
		writeJSONError(w, http.StatusNotFound, "chess game not found")
		return
	}
	sess.Status = "resigned"
	if sess.Board.SideToMove == chess.White {
		sess.Winner = "black"
	} else {
		sess.Winner = "white"
	}
	sess.UpdatedAt = time.Now().Unix()
	chessGlobal.persistGameLocked(sess)
	chessGlobal.mu.Unlock()
	_ = json.NewEncoder(w).Encode(sess)
}

func handleChessPGN(w http.ResponseWriter, r *http.Request, gameID string) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	chessGlobal.mu.Lock()
	sess, ok := chessGlobal.getGameLocked(gameID)
	if !ok {
		chessGlobal.mu.Unlock()
		writeJSONError(w, http.StatusNotFound, "chess game not found")
		return
	}
	pgn := sess.Board.PGN("Human", "Nychie/Stockfish")
	chessGlobal.mu.Unlock()
	w.Header().Set("Content-Type", "application/x-chess-pgn")
	_, _ = w.Write([]byte(pgn))
}

func handleChessAnalyze(w http.ResponseWriter, r *http.Request, gameID string) {
	if r.Method != http.MethodPost && r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if emergencyStop.Load() {
		writeJSONError(w, http.StatusServiceUnavailable, "emergency stop active")
		return
	}
	if memErr := checkChessMemorySafe(); memErr != nil {
		writeJSONError(w, http.StatusServiceUnavailable, memErr.Error())
		return
	}

	chessGlobal.mu.Lock()
	sess, ok := chessGlobal.getGameLocked(gameID)
	if !ok {
		chessGlobal.mu.Unlock()
		writeJSONError(w, http.StatusNotFound, "chess game not found")
		return
	}
	fen := sess.Board.FEN()
	moveTime := sess.MoveTimeMs
	chessGlobal.mu.Unlock()

	if r.Method == http.MethodPost {
		var req struct {
			MoveTimeMs int `json:"movetime_ms"`
		}
		if json.NewDecoder(r.Body).Decode(&req) == nil && req.MoveTimeMs > 0 {
			moveTime = req.MoveTimeMs
		}
	}

	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

	res, err := chessGlobal.stockfish.Analyze(ctx, fen, moveTime, func(info chess.AnalysisInfo) {
		chessGlobal.broadcastEvent(gameID, map[string]interface{}{
			"type":      "analysis",
			"fen":       info.FEN,
			"depth":     info.Depth,
			"score_cp":  info.ScoreCP,
			"mate":      info.Mate,
			"best_move": info.BestMove,
			"pv":        info.PV,
			"nodes":     info.Nodes,
			"nps":       info.NPS,
		})
	})
	if err != nil {
		writeJSONError(w, http.StatusServiceUnavailable, err.Error())
		return
	}

	chessGlobal.mu.Lock()
	sess.LastAnalysis = &res
	chessGlobal.mu.Unlock()

	_ = json.NewEncoder(w).Encode(res)
}

func chessStopEngineHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if chessGlobal != nil {
		chessGlobal.StopStockfish()
	}
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"stopped": true,
		"engine":  chessGlobal.stockfish.Status(),
	})
}

// ==========================================
// MINIMAL STDLIB RFC 6455 WEBSOCKET STREAM
// ==========================================

func computeWebSocketAccept(key string) string {
	const magicGUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"
	h := sha1.Sum([]byte(key + magicGUID))
	return base64.StdEncoding.EncodeToString(h[:])
}

func writeWebSocketTextFrame(conn net.Conn, payload []byte) error {
	header := make([]byte, 0, 10)
	header = append(header, 0x81) // FIN + text frame
	n := len(payload)
	switch {
	case n < 126:
		header = append(header, byte(n))
	case n <= 65535:
		header = append(header, 126, byte(n>>8), byte(n))
	default:
		header = append(header, 127)
		var b [8]byte
		binary.BigEndian.PutUint64(b[:], uint64(n))
		header = append(header, b[:]...)
	}
	_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if _, err := conn.Write(header); err != nil {
		return err
	}
	_, err := conn.Write(payload)
	return err
}

func handleChessWebSocket(w http.ResponseWriter, r *http.Request, gameID string) {
	if !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		writeJSONError(w, http.StatusBadRequest, "websocket upgrade required")
		return
	}
	wsKey := strings.TrimSpace(r.Header.Get("Sec-WebSocket-Key"))
	if wsKey == "" {
		writeJSONError(w, http.StatusBadRequest, "missing Sec-WebSocket-Key")
		return
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		writeJSONError(w, http.StatusInternalServerError, "websocket hijack unsupported")
		return
	}
	conn, rw, err := hj.Hijack()
	if err != nil {
		return
	}
	defer conn.Close()

	acceptKey := computeWebSocketAccept(wsKey)
	resp := fmt.Sprintf("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: %s\r\n\r\n", acceptKey)
	if _, err := rw.WriteString(resp); err != nil {
		return
	}
	if err := rw.Flush(); err != nil {
		return
	}

	subCh := chessGlobal.subscribe(gameID)
	defer chessGlobal.unsubscribe(gameID, subCh)

	// Send initial snapshot immediately
	chessGlobal.mu.Lock()
	if sess, found := chessGlobal.getGameLocked(gameID); found {
		buildSessionView(sess)
		if initBytes, err := json.Marshal(map[string]interface{}{"type": "snapshot", "game": sess}); err == nil {
			_ = writeWebSocketTextFrame(conn, initBytes)
		}
	}
	chessGlobal.mu.Unlock()

	closed := make(chan struct{})
	go func() {
		defer close(closed)
		reader := bufio.NewReader(conn)
		buf := make([]byte, 256)
		for {
			if _, err := reader.Read(buf); err != nil {
				return
			}
		}
	}()

	pingTicker := time.NewTicker(25 * time.Second)
	defer pingTicker.Stop()

	for {
		select {
		case msg, ok := <-subCh:
			if !ok {
				return
			}
			if err := writeWebSocketTextFrame(conn, msg); err != nil {
				return
			}
		case <-pingTicker.C:
			if err := writeWebSocketTextFrame(conn, []byte(`{"type":"ping"}`)); err != nil {
				return
			}
		case <-closed:
			return
		}
	}
}

func chessNychieStatusHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if chessGlobal == nil || chessGlobal.nychiechess == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "nychiechess engine uninitialized")
		return
	}
	_ = json.NewEncoder(w).Encode(chessGlobal.nychiechess.Status())
}

func chessNychieUnloadHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if chessGlobal != nil && chessGlobal.nychiechess != nil {
		chessGlobal.nychiechess.Unload()
	}
	_ = json.NewEncoder(w).Encode(map[string]interface{}{"unloaded": true})
}

func chessNychieMoveHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if chessGlobal == nil || chessGlobal.nychiechess == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "nychiechess engine uninitialized")
		return
	}
	if emergencyStop.Load() {
		writeJSONError(w, http.StatusServiceUnavailable, "emergency stop active")
		return
	}

	var req struct {
		FEN         string  `json:"fen"`
		LastMove    string  `json:"last_move"`
		Temperature float64 `json:"temperature"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid json payload")
		return
	}

	var board *chess.Board
	var err error
	if strings.TrimSpace(req.FEN) != "" {
		board, err = chess.ParseFEN(req.FEN)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
	} else {
		board = chess.NewStartBoard()
	}

	if lm := strings.TrimSpace(req.LastMove); len(lm) >= 4 {
		board.History = append(board.History, chess.MoveRecord{UCI: lm[:4]})
	}

	res, err := chessGlobal.nychiechess.ChooseMove(board, req.Temperature)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	turn := "white"
	if board.SideToMove == chess.Black {
		turn = "black"
	}
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"model":      "nychiechess_v1",
		"fen":        board.FEN(),
		"turn":       turn,
		"best_move":  res.BestMove,
		"value":      res.Value,
		"candidates": res.Candidates,
		"latency_ms": res.LatencyMs,
	})
}

func chessOpenAICompletionsHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if chessGlobal == nil || chessGlobal.nychiechess == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "nychiechess engine uninitialized")
		return
	}
	var req struct {
		Model    string `json:"model"`
		Messages []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"messages"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid chat completions payload")
		return
	}
	fen := ""
	for _, m := range req.Messages {
		for _, line := range strings.Split(m.Content, "\n") {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "FEN:") {
				fen = strings.TrimSpace(strings.TrimPrefix(trimmed, "FEN:"))
			}
		}
	}
	var board *chess.Board
	var err error
	if fen != "" {
		board, err = chess.ParseFEN(fen)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
	} else {
		board = chess.NewStartBoard()
	}
	res, err := chessGlobal.nychiechess.ChooseMove(board, 0.2)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"id":     "nychie-" + fmt.Sprintf("%d", time.Now().UnixNano()),
		"object": "chat.completion",
		"model":  req.Model,
		"choices": []map[string]interface{}{
			{
				"index":         0,
				"finish_reason": "stop",
				"message": map[string]string{
					"role":    "assistant",
					"content": res.BestMove,
				},
			},
		},
	})
}

func chessPGNIngestHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	var req struct {
		Source string `json:"source"`
		PGN    string `json:"pgn"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || strings.TrimSpace(req.PGN) == "" {
		writeJSONError(w, http.StatusBadRequest, "pgn field required")
		return
	}
	dir := pendingPGNDir()
	src := strings.TrimSpace(req.Source)
	if src == "" {
		src = "web"
	}
	path := fmt.Sprintf("%s/ingest_%s_%s.pgn", dir, src, time.Now().Format("20060102_15"))
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	_, _ = f.WriteString(strings.TrimSpace(req.PGN) + "\n\n")
	_ = f.Close()
	prunePendingPGNsIfNeeded(dir)
	recordEvent("CHESS_DATA", "INFO", "pgn_ingested", extractClientIP(r), src, "", "")
	_ = json.NewEncoder(w).Encode(map[string]interface{}{"ingested": true, "source": src})
}

func nyrookWebHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(nyrookWebHTML))
}

const nyrookWebHTML = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8" />
<meta name="viewport" content="width=device-width,initial-scale=1" />
<title>NyRook // NychieChess Local AI</title>
<style>
  :root { color-scheme: dark; --bg:#0e0e0e; --card:#171717; --border:#2b2b2b; --fg:#e8e8e8; --muted:#9a9a9a; --accent:#4ade80; }
  body { margin:0; font-family: ui-monospace, SFMono-Regular, Menlo, monospace; background:var(--bg); color:var(--fg); padding:16px; }
  .wrap { max-width:960px; margin:0 auto; display:grid; grid-template-columns: 1fr 340px; gap:16px; }
  @media (max-width: 780px) { .wrap { grid-template-columns: 1fr; } }
  .card { background:var(--card); border:1px solid var(--border); border-radius:10px; padding:14px; }
  .board { display:grid; grid-template-columns:repeat(8,1fr); aspect-ratio:1/1; border:2px solid #444; user-select:none; }
  .sq { display:flex; align-items:center; justify-content:center; font-size:clamp(22px,4.5vw,38px); cursor:pointer; }
  .light { background:#d8d8d8; color:#111; }
  .dark { background:#4b5563; color:#f8fafc; }
  .sel { outline:3px solid var(--accent); outline-offset:-3px; }
  .row { display:flex; gap:8px; flex-wrap:wrap; margin-bottom:10px; align-items:center; }
  input, select, button { background:#111; color:var(--fg); border:1px solid #3a3a3a; border-radius:6px; padding:7px 10px; font-family:inherit; font-size:12px; }
  button { cursor:pointer; font-weight:600; }
  button:hover { border-color:var(--accent); }
  .muted { color:var(--muted); font-size:12px; }
  pre { white-space:pre-wrap; word-break:break-word; font-size:11px; color:#cbd5e1; }
</style>
</head>
<body>
<div class="row" style="max-width:960px;margin:0 auto 12px auto;justify-content:space-between;">
  <div><strong>NYROOK // NYCHIECHESS</strong> <span class="muted">Tablet-Local AI Web UI</span></div>
  <div class="row" style="margin:0;">
    <input id="tok" type="password" placeholder="Bearer token" style="width:170px" />
    <select id="mode">
      <option value="ai_vs_ai">AI vs AI (Self-Play RL)</option>
      <option value="human_vs_nychiechess">H vs NychieChess</option>
      <option value="human_vs_stockfish">H vs Stockfish</option>
      <option value="human_vs_human">H vs Human</option>
    </select>
    <button onclick="newGame()">Start / New</button>
  </div>
</div>
<div class="wrap">
  <div class="card"><div id="board" class="board"></div></div>
  <div class="card">
    <div id="status" style="font-weight:700;margin-bottom:8px;">Enter Bearer token &amp; click New Game</div>
    <div id="eval" class="muted" style="margin-bottom:8px;">Value: --</div>
    <div class="row">
      <button onclick="undoMove()">Undo</button>
      <button onclick="askNychie()">Ask NychieChess</button>
      <button onclick="flip=!flip;render()">Flip</button>
    </div>
    <div class="muted">Moves</div>
    <pre id="moves">-</pre>
    <div class="muted">FEN</div>
    <pre id="fen">-</pre>
  </div>
</div>
<script>
const GLYPHS = {P:'♙',N:'♘',B:'♗',R:'♖',Q:'♕',K:'♔',p:'♟',n:'♞',b:'♝',r:'♜',q:'♛',k:'♚'};
let game = null, sel = null, flip = false, rlTimer = null;
const tokEl = document.getElementById('tok');
tokEl.value = localStorage.getItem('nychie_token') || '';
tokEl.addEventListener('change', () => localStorage.setItem('nychie_token', tokEl.value.trim()));

async function pollSelfPlay() {
  if (!game || game.mode !== 'ai_vs_ai') return;
  try {
    const st = await api('/api/chess/selfplay/status');
    if (st.game) { game = st.game; render(); }
    document.getElementById('eval').textContent =
      'RL Games: ' + st.games_played + ' (W:' + st.white_wins + ' D:' + st.draws + ' L:' + st.black_wins + ')' +
      ' | Loss: ' + (st.last_loss || 0).toFixed(2) + ' | v' + st.checkpoint_version +
      (st.paused_reason ? (' | ' + st.paused_reason) : '');
  } catch (_) {}
}

function syncSelfPlayTimer() {
  if (rlTimer) { clearInterval(rlTimer); rlTimer = null; }
  if (game && game.mode === 'ai_vs_ai') {
    rlTimer = setInterval(pollSelfPlay, 1200);
  }
}

async function api(path, method='GET', body=null) {
  const tok = tokEl.value.trim();
  const res = await fetch(path, {
    method,
    headers: { 'Content-Type':'application/json', ...(tok ? {'Authorization':'Bearer ' + tok} : {}) },
    body: body ? JSON.stringify(body) : null
  });
  const data = await res.json();
  if (!res.ok) throw new Error(data.error || ('HTTP ' + res.status));
  return data;
}

function parseFENBoard(fen) {
  const rows = fen.split(' ')[0].split('/');
  const grid = Array(64).fill('');
  for (let r = 0; r < 8; r++) {
    let f = 0;
    for (const ch of rows[r]) {
      if (ch >= '1' && ch <= '8') f += parseInt(ch, 10);
      else { grid[(7 - r) * 8 + f] = ch; f++; }
    }
  }
  return grid;
}

function sqCoord(sq) { return 'abcdefgh'[sq % 8] + (Math.floor(sq / 8) + 1); }

function render() {
  const b = document.getElementById('board');
  b.innerHTML = '';
  if (!game) return;
  const grid = parseFENBoard(game.fen);
  for (let vr = 0; vr < 8; vr++) {
    for (let vf = 0; vf < 8; vf++) {
      const rank = flip ? vr : 7 - vr;
      const file = flip ? 7 - vf : vf;
      const sq = rank * 8 + file;
      const div = document.createElement('div');
      div.className = 'sq ' + (((rank + file) % 2 === 1) ? 'light' : 'dark') + (sel === sq ? ' sel' : '');
      div.textContent = GLYPHS[grid[sq]] || '';
      div.onclick = () => onSquare(sq);
      b.appendChild(div);
    }
  }
  document.getElementById('status').textContent = (game.status || '') + ' | Turn: ' + (game.turn || '');
  document.getElementById('fen').textContent = game.fen || '-';
  document.getElementById('moves').textContent = (game.history || []).map(m => m.san || m.uci).join(' ') || '-';
  if (game.last_analysis) {
    document.getElementById('eval').textContent = 'Best: ' + game.last_analysis.best_move + ' | cp: ' + game.last_analysis.score_cp + ' | ' + (game.last_analysis.time_ms || 0) + 'ms';
  }
}

async function onSquare(sq) {
  if (!game) return;
  if (sel === null) { sel = sq; render(); return; }
  if (sel === sq) { sel = null; render(); return; }
  const move = sqCoord(sel) + sqCoord(sq);
  sel = null;
  try {
    const out = await api('/api/chess/game/' + game.id + '/move', 'POST', { move });
    game = out.game;
    render();
  } catch (e) {
    if (e.message && e.message.toLowerCase().includes('promotion')) {
      const out = await api('/api/chess/game/' + game.id + '/move', 'POST', { move: move + 'q' });
      game = out.game;
    } else {
      document.getElementById('status').textContent = 'Error: ' + e.message;
    }
    render();
  }
}

async function newGame() {
  try {
    game = await api('/api/chess/game', 'POST', { mode: document.getElementById('mode').value, movetime_ms: 1200 });
    sel = null;
    syncSelfPlayTimer();
    render();
  } catch (e) { document.getElementById('status').textContent = 'Error: ' + e.message; }
}

async function undoMove() {
  if (!game) return;
  try { game = await api('/api/chess/game/' + game.id + '/undo', 'POST', {}); render(); }
  catch (e) { document.getElementById('status').textContent = 'Error: ' + e.message; }
}

async function askNychie() {
  if (!game) return;
  try {
    const res = await api('/api/chess/nychiechess/move', 'POST', { fen: game.fen, temperature: 0.25 });
    document.getElementById('eval').textContent = 'NychieChess: ' + res.best_move + ' (val=' + res.value.toFixed(3) + ', ' + res.latency_ms + 'ms)';
  } catch (e) { document.getElementById('status').textContent = 'Error: ' + e.message; }
}
</script>
</body>
</html>`


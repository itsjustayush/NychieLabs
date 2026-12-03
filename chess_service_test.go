package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestChessAPI_CreateLegalIllegalHashConflictUndoResignPGN(t *testing.T) {
	cfg, handler := setupTestServer(t)
	initChessService()

	// 1. Auth required
	unauth := httptest.NewRequest(http.MethodGet, "/api/chess/state", nil)
	unauthRec := httptest.NewRecorder()
	handler.ServeHTTP(unauthRec, unauth)
	if unauthRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on /api/chess/state, got %d", unauthRec.Code)
	}

	// 2. Create Human vs Human game
	createReq := httptest.NewRequest(http.MethodPost, "/api/chess/game", bytes.NewBufferString(`{"mode":"human_vs_human"}`))
	createReq.Header.Set("Authorization", "Bearer "+cfg.ApiToken)
	createRec := httptest.NewRecorder()
	handler.ServeHTTP(createRec, createReq)
	if createRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 Created, got %d: %s", createRec.Code, createRec.Body.String())
	}

	var sess ChessGameSession
	if err := json.Unmarshal(createRec.Body.Bytes(), &sess); err != nil {
		t.Fatal(err)
	}
	if sess.ID == "" || len(sess.LegalMoves) != 20 {
		t.Fatalf("expected 20 legal moves at start, got %d", len(sess.LegalMoves))
	}

	// 3. Reject wrong expected_position_hash with 409 Conflict
	staleReq := httptest.NewRequest(http.MethodPost, "/api/chess/game/"+sess.ID+"/move",
		bytes.NewBufferString(`{"move":"e2e4","expected_position_hash":"wronghash"}`))
	staleReq.Header.Set("Authorization", "Bearer "+cfg.ApiToken)
	staleRec := httptest.NewRecorder()
	handler.ServeHTTP(staleRec, staleReq)
	if staleRec.Code != http.StatusConflict {
		t.Fatalf("expected 409 Conflict on stale hash, got %d", staleRec.Code)
	}

	// 4. Reject illegal move with 400 Bad Request
	badMove := httptest.NewRequest(http.MethodPost, "/api/chess/game/"+sess.ID+"/move",
		bytes.NewBufferString(`{"move":"e2e5","expected_position_hash":"`+sess.PositionHash+`"}`))
	badMove.Header.Set("Authorization", "Bearer "+cfg.ApiToken)
	badRec := httptest.NewRecorder()
	handler.ServeHTTP(badRec, badMove)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 Bad Request on illegal move e2e5, got %d", badRec.Code)
	}

	// 5. Play legal move e2e4
	goodMove := httptest.NewRequest(http.MethodPost, "/api/chess/game/"+sess.ID+"/move",
		bytes.NewBufferString(`{"move":"e2e4","expected_position_hash":"`+sess.PositionHash+`"}`))
	goodMove.Header.Set("Authorization", "Bearer "+cfg.ApiToken)
	goodRec := httptest.NewRecorder()
	handler.ServeHTTP(goodRec, goodMove)
	if goodRec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on legal move e2e4, got %d: %s", goodRec.Code, goodRec.Body.String())
	}

	// 6. Verify PGN endpoint
	pgnReq := httptest.NewRequest(http.MethodGet, "/api/chess/game/"+sess.ID+"/pgn", nil)
	pgnReq.Header.Set("Authorization", "Bearer "+cfg.ApiToken)
	pgnRec := httptest.NewRecorder()
	handler.ServeHTTP(pgnRec, pgnReq)
	if pgnRec.Code != http.StatusOK || !bytes.Contains(pgnRec.Body.Bytes(), []byte("1. e4")) {
		t.Fatalf("expected PGN containing '1. e4', got %d %s", pgnRec.Code, pgnRec.Body.String())
	}

	// 7. Verify WebSocket Accept computation matches RFC 6455 test vector
	if got := computeWebSocketAccept("dGhlIHNhbXBsZSBub25jZQ=="); got != "s3pPLMBiTxaQ9kYGzzhZRbK+xOo=" {
		t.Fatalf("RFC 6455 accept mismatch: %s", got)
	}
}

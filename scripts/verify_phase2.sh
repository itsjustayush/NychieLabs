#!/data/data/com.termux/files/usr/bin/sh
export PATH=/data/data/com.termux/files/usr/bin:$PATH
export HOME=/data/data/com.termux/files/home
. "$HOME/nychie/config/server.env"

BASE="http://127.0.0.1:8080"
AUTH="Authorization: Bearer $NYCHIE_API_TOKEN"

echo "=== 0. MEMORY BASELINE BEFORE STOCKFISH ==="
grep -E 'MemTotal|MemAvailable|MemFree' /proc/meminfo
curl -s -H "$AUTH" "$BASE/api/chess/state"
echo ""

echo "=== 1. CREATE HUMAN_VS_STOCKFISH GAME ==="
CREATE_RESP=$(curl -s -w "\nHTTP %{http_code}" -X POST "$BASE/api/chess/game" \
  -H "$AUTH" -H "Content-Type: application/json" \
  -d '{"mode":"human_vs_stockfish","movetime_ms":650}')
echo "$CREATE_RESP"
GAME_JSON=$(printf "%s" "$CREATE_RESP" | head -n 1)
GAME_ID=$(printf "%s" "$GAME_JSON" | python3 -c "import sys,json; print(json.load(sys.stdin)['id'])")
POS_HASH=$(printf "%s" "$GAME_JSON" | python3 -c "import sys,json; print(json.load(sys.stdin)['position_hash'])")
echo "GAME_ID=$GAME_ID POS_HASH=$POS_HASH"

echo "=== 2. PLAY LEGAL MOVE e2e4 + STOCKFISH AUTO-REPLY ==="
MOVE_RESP=$(curl -s -w "\nHTTP %{http_code}" -X POST "$BASE/api/chess/game/$GAME_ID/move" \
  -H "$AUTH" -H "Content-Type: application/json" \
  -d "{\"move\":\"e2e4\",\"expected_position_hash\":\"$POS_HASH\"}")
echo "$MOVE_RESP"
NEW_HASH=$(printf "%s" "$MOVE_RESP" | head -n 1 | python3 -c "import sys,json; print(json.load(sys.stdin)['game']['position_hash'])")
echo "NEW_HASH=$NEW_HASH"

echo "=== 3. MEMORY & STOCKFISH PROCESS DURING WARM SESSION ==="
grep -E 'MemTotal|MemAvailable|MemFree' /proc/meminfo
ps -eo pid,rss,comm 2>/dev/null | grep -E 'nychie-labs|stockfish' || ps | grep -E 'nychie-labs|stockfish'

echo "=== 4. ILLEGAL MOVE REJECTION (EXPECT 400) ==="
curl -s -w "\nHTTP %{http_code}\n" -X POST "$BASE/api/chess/game/$GAME_ID/move" \
  -H "$AUTH" -H "Content-Type: application/json" \
  -d "{\"move\":\"e1e5\",\"expected_position_hash\":\"$NEW_HASH\"}"

echo "=== 5. STALE HASH CONFLICT (EXPECT 409) ==="
curl -s -w "\nHTTP %{http_code}\n" -X POST "$BASE/api/chess/game/$GAME_ID/move" \
  -H "$AUTH" -H "Content-Type: application/json" \
  -d '{"move":"g1f3","expected_position_hash":"stalehash"}'

echo "=== 6. ANALYZE & PGN & UNDO ==="
curl -s -w "\nHTTP %{http_code}\n" -X POST "$BASE/api/chess/game/$GAME_ID/analyze" \
  -H "$AUTH" -H "Content-Type: application/json" \
  -d '{"movetime_ms":500}'
curl -s -w "\nHTTP %{http_code}\n" -H "$AUTH" "$BASE/api/chess/game/$GAME_ID/pgn"
curl -s -w "\nHTTP %{http_code}\n" -X POST "$BASE/api/chess/game/$GAME_ID/undo" -H "$AUTH" -H "Content-Type: application/json" -d '{}'

echo "=== 7. STOP STOCKFISH & CHECK RAM RECOVERY ==="
curl -s -w "\nHTTP %{http_code}\n" -X POST "$BASE/api/chess/stockfish/stop" -H "$AUTH" -H "Content-Type: application/json" -d '{}'
sleep 2
grep -E 'MemTotal|MemAvailable|MemFree' /proc/meminfo
if pgrep -x stockfish >/dev/null 2>&1; then
  echo "WARNING: stockfish still running"
else
  echo "OK: stockfish stopped cleanly"
fi

echo "=== 8. VERIFY SQLITE PERSISTENCE ==="
python3 -c "import sqlite3; c=sqlite3.connect('/storage/6328-1917/nychie/db/nychie.sqlite'); print('chess_games rows:', c.execute('SELECT COUNT(*) FROM chess_games').fetchone()[0])"
curl -s -H "$AUTH" "$BASE/api/chess/game/$GAME_ID" | python3 -c "import sys,json; d=json.load(sys.stdin); print('persisted status:', d.get('status'), 'ply:', d.get('ply'))"

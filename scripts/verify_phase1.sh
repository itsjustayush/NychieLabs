#!/data/data/com.termux/files/usr/bin/sh
export PATH=/data/data/com.termux/files/usr/bin:$PATH
export HOME=/data/data/com.termux/files/home
. "$HOME/nychie/config/server.env"

echo "=== 0. PROCESS & LOGS ==="
ps -ef 2>/dev/null | grep -E 'nychie-labs|watchdog|llama' | grep -v grep || ps | grep -E 'nychie-labs|watchdog|llama'
tail -n 10 /storage/6328-1917/nychie/logs/watchdog.log 2>/dev/null
tail -n 10 /storage/6328-1917/nychie/logs/nychie-labs-stdout.log 2>/dev/null

echo "=== 1. HEALTHZ ==="
curl -s -w "\nHTTP %{http_code}\n" http://127.0.0.1:8080/healthz

echo "=== 2. READYZ ==="
curl -s -w "\nHTTP %{http_code}\n" http://127.0.0.1:8080/readyz

echo "=== 3. UNAUTHENTICATED PRIVATE ENDPOINTS ==="
echo "/api/status -> HTTP $(curl -s -o /dev/null -w '%{http_code}' http://127.0.0.1:8080/api/status)"
echo "/api/jobs   -> HTTP $(curl -s -o /dev/null -w '%{http_code}' http://127.0.0.1:8080/api/jobs)"
echo "/api/logs   -> HTTP $(curl -s -o /dev/null -w '%{http_code}' http://127.0.0.1:8080/api/logs)"

echo "=== 4. BLOCKED /api/exec WITH AUTH ==="
curl -s -w "\nHTTP %{http_code}\n" -X POST http://127.0.0.1:8080/api/exec \
  -H "Authorization: Bearer $NYCHIE_API_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"cmd":"whoami"}'

echo "=== 5. PERSISTED TEST JOB (202 ACCEPTED) ==="
JOB_RESP=$(curl -s -w "\nHTTP %{http_code}" -X POST http://127.0.0.1:8080/api/jobs \
  -H "Authorization: Bearer $NYCHIE_API_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"type":"health_check","payload":{"verify":"phase1"}}')
echo "$JOB_RESP"
JOB_ID=$(echo "$JOB_RESP" | python3 -c "import sys, json; line=sys.stdin.readline(); print(json.loads(line).get('job_id',''))" 2>/dev/null)
sleep 2

echo "=== 6. JOB STATUS & AUDIT EVENT IN SQLITE ==="
curl -s "http://127.0.0.1:8080/api/jobs/$JOB_ID" -H "Authorization: Bearer $NYCHIE_API_TOKEN"
echo ""
curl -s "http://127.0.0.1:8080/api/audit?limit=3" -H "Authorization: Bearer $NYCHIE_API_TOKEN"
echo ""

echo "=== 7. WATCHDOG KILL & RECOVERY TEST ==="
OLD_PID=$(pgrep -f "nychie-labs" | head -n 1)
echo "Killing nychie-labs PID=$OLD_PID..."
pkill -9 -f "nychie-labs"
sleep 18
NEW_PID=$(pgrep -f "nychie-labs" | head -n 1)
echo "Recovered nychie-labs PID=$NEW_PID"
echo "Post-recovery /healthz -> HTTP $(curl -s -o /dev/null -w '%{http_code}' http://127.0.0.1:8080/healthz)"
echo "Post-recovery job persistence check ($JOB_ID):"
curl -s "http://127.0.0.1:8080/api/jobs/$JOB_ID" -H "Authorization: Bearer $NYCHIE_API_TOKEN"
echo ""
echo "=== 8. JSONL STRUCTURED LOG TAIL ==="
tail -n 3 /storage/6328-1917/nychie/logs/nychie-labs.jsonl

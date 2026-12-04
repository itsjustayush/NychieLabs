#!/data/data/com.termux/files/usr/bin/sh
export PATH=/data/data/com.termux/files/usr/bin:$PATH
export HOME=/data/data/com.termux/files/home
export TMPDIR=/data/data/com.termux/files/usr/tmp
export SSL_CERT_FILE=/data/data/com.termux/files/usr/etc/tls/cert.pem

NYCHIE_HOME="$HOME/nychie"
DATA_DIR="/storage/6328-1917/nychie"
ENV_FILE="$NYCHIE_HOME/config/server.env"
PIDFILE="$NYCHIE_HOME/run/watchdog.pid"
LOG_DIR="$DATA_DIR/logs"
WATCHDOG_LOG="$LOG_DIR/watchdog.log"
SERVER_LOG="$LOG_DIR/nychie-labs-stdout.log"

mkdir -p "$NYCHIE_HOME/bin" "$NYCHIE_HOME/config" "$NYCHIE_HOME/run" "$LOG_DIR" \
         "$DATA_DIR/db" "$DATA_DIR/models" "$DATA_DIR/games" "$DATA_DIR/files" "$DATA_DIR/backups" 2>/dev/null

# Load configuration securely
if [ -f "$ENV_FILE" ]; then
    set -a
    . "$ENV_FILE"
    set +a
fi

# Single instance guard
if [ -f "$PIDFILE" ]; then
    OLDPID=$(cat "$PIDFILE" 2>/dev/null)
    if [ -n "$OLDPID" ] && kill -0 "$OLDPID" 2>/dev/null && [ "$OLDPID" != "$$" ]; then
        echo "[$(date)] Another watchdog instance (PID $OLDPID) is running. Exiting." >> "$WATCHDOG_LOG"
        exit 0
    fi
fi
echo "$$" > "$PIDFILE"

if [ -x /data/data/com.termux/files/usr/bin/termux-wake-lock ]; then
    /data/data/com.termux/files/usr/bin/termux-wake-lock 2>/dev/null
fi

SERVER_BIN="$NYCHIE_HOME/bin/nychie-labs"
if [ ! -x "$SERVER_BIN" ] && [ -x "$NYCHIE_HOME/bin/nychie-server-go" ]; then
    SERVER_BIN="$NYCHIE_HOME/bin/nychie-server-go"
fi

echo "[$(date)] NychieLabs Phase 1 Watchdog started (PID $$, AI=${NYCHIE_ENABLE_AI:-false})." >> "$WATCHDOG_LOG"

while true; do
    if [ -x /data/data/com.termux/files/usr/bin/termux-wake-lock ]; then
        /data/data/com.termux/files/usr/bin/termux-wake-lock 2>/dev/null
    fi

    # 1. Watch nychie-labs via /healthz
    NEED_RESTART=0
    if ! pgrep -f "nychie-labs" > /dev/null 2>&1; then
        NEED_RESTART=1
    else
        if ! /data/data/com.termux/files/usr/bin/curl -sf -m 8 http://127.0.0.1:8080/healthz > /dev/null 2>&1; then
            echo "[$(date)] Watchdog: nychie-labs failed /healthz, restarting..." >> "$WATCHDOG_LOG"
            pkill -f "nychie-labs" 2>/dev/null
            sleep 2
            NEED_RESTART=1
        fi
    fi

    if [ "$NEED_RESTART" -eq 1 ]; then
        echo "[$(date)] Watchdog: Starting $SERVER_BIN..." >> "$WATCHDOG_LOG"
        nohup "$SERVER_BIN" >> "$SERVER_LOG" 2>&1 &
        sleep 2
    fi

    # 2. Watch SSH Daemon (local admin maintenance)
    if [ -x /data/data/com.termux/files/usr/bin/sshd ] && ! pgrep -x "sshd" > /dev/null 2>&1; then
        /data/data/com.termux/files/usr/bin/sshd 2>/dev/null
    fi

    # 3. AI runtime only when explicitly enabled (disabled in Phase 1)
    if [ "${NYCHIE_ENABLE_AI:-false}" = "true" ] || [ "${NYCHIE_ENABLE_AI:-0}" = "1" ]; then
        if ! pgrep -f "llama-server" > /dev/null 2>&1; then
            MODEL_PATH="${NYCHIE_MODEL_PATH:-$DATA_DIR/models/qwen3-0.6b-q4_k_m.gguf}"
            if [ -f "$MODEL_PATH" ]; then
                echo "[$(date)] Watchdog: Starting llama-server..." >> "$WATCHDOG_LOG"
                nohup /data/data/com.termux/files/usr/bin/llama-server \
                    -m "$MODEL_PATH" -c 2048 -t 2 -b 32 --parallel 1 \
                    --host 127.0.0.1 --port 8081 >> "$LOG_DIR/llama-server.log" 2>&1 &
            fi
        fi
    fi

    # 4. Watch ngrok Chess tunnel (port 8082) when NGROK_AUTHTOKEN or ngrok.yml is configured
    NGROK_BIN="$NYCHIE_HOME/bin/ngrok"
    if [ -x "$NGROK_BIN" ] && { [ -n "${NGROK_AUTHTOKEN:-}" ] || [ -f "$HOME/.config/ngrok/ngrok.yml" ]; }; then
        if ! pgrep -f "ngrok http" > /dev/null 2>&1; then
            echo "[$(date)] Watchdog: Starting ngrok Chess tunnel on 8082..." >> "$WATCHDOG_LOG"
            export PROOT_NO_SECCOMP=1
            if [ -n "${NGROK_CHESS_DOMAIN:-}" ]; then
                proot -b /sdcard/resolv.conf:/etc/resolv.conf \
                    -b /data/data/com.termux/files/usr/etc/tls/cert.pem:/etc/ssl/certs/ca-certificates.crt \
                    -b /data/data/com.termux/files/usr/etc/tls/cert.pem:/etc/ssl/cert.pem \
                    "$NGROK_BIN" http --log=stdout --domain="$NGROK_CHESS_DOMAIN" 8082 < /dev/null >> "$LOG_DIR/ngrok-chess.log" 2>&1 &
            else
                proot -b /sdcard/resolv.conf:/etc/resolv.conf \
                    -b /data/data/com.termux/files/usr/etc/tls/cert.pem:/etc/ssl/certs/ca-certificates.crt \
                    -b /data/data/com.termux/files/usr/etc/tls/cert.pem:/etc/ssl/cert.pem \
                    "$NGROK_BIN" http --log=stdout 8082 < /dev/null >> "$LOG_DIR/ngrok-chess.log" 2>&1 &
            fi
        fi
    fi

    # 5. Rotate logs > 2MB
    for LOG in "$WATCHDOG_LOG" "$SERVER_LOG"; do
        if [ -f "$LOG" ]; then
            SIZE=$(wc -c < "$LOG" 2>/dev/null || echo 0)
            if [ "$SIZE" -gt 2097152 ]; then
                tail -n 1000 "$LOG" > "${LOG}.tmp" && mv "${LOG}.tmp" "$LOG"
            fi
        fi
    done

    sleep 15
done

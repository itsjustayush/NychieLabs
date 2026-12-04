#!/data/data/com.termux/files/usr/bin/sh
export PATH=/data/data/com.termux/files/usr/bin:$PATH
export HOME=/data/data/com.termux/files/home

NYCHIE_HOME="$HOME/nychie"
DATA_DIR="/storage/6328-1917/nychie"
ENV_FILE="$NYCHIE_HOME/config/server.env"
PIDFILE="$NYCHIE_HOME/run/watchdog.pid"

mkdir -p "$NYCHIE_HOME/bin" "$NYCHIE_HOME/config" "$NYCHIE_HOME/run" \
         "$DATA_DIR/db" "$DATA_DIR/models" "$DATA_DIR/games" "$DATA_DIR/files" "$DATA_DIR/backups" "$DATA_DIR/logs" 2>/dev/null

if [ ! -f "$ENV_FILE" ]; then
    TOKEN=$(/data/data/com.termux/files/usr/bin/python3 -c "import secrets; print(secrets.token_hex(32))")
    cat > "$ENV_FILE" <<EOF
NYCHIE_BIND=127.0.0.1:8080
NYCHIE_DATA_DIR=$DATA_DIR
NYCHIE_DB_PATH=$DATA_DIR/db/nychie.sqlite
NYCHIE_LOG_PATH=$DATA_DIR/logs/nychie-labs.jsonl
NYCHIE_BACKUP_DIR=$DATA_DIR/backups
NYCHIE_API_TOKEN=$TOKEN
NYCHIE_ENABLE_AI=false
NYCHIE_ENABLE_TELEGRAM=false
NYCHIE_ENABLE_REVIEWER=false
EOF
    chmod 600 "$ENV_FILE"
fi

if ! grep -q '^NYCHIE_CHESS_BIND=' "$ENV_FILE"; then
    echo "NYCHIE_CHESS_BIND=127.0.0.1:8082" >> "$ENV_FILE"
fi
if ! grep -q '^NYCHIE_CHESS_API_TOKEN=' "$ENV_FILE"; then
    CHESS_TOK=$(/data/data/com.termux/files/usr/bin/python3 -c "import secrets; print(secrets.token_hex(32))")
    echo "NYCHIE_CHESS_API_TOKEN=$CHESS_TOK" >> "$ENV_FILE"
fi

if [ -f "$PIDFILE" ] && kill -0 "$(cat "$PIDFILE" 2>/dev/null)" 2>/dev/null; then
    echo "NychieLabs watchdog already running (PID $(cat "$PIDFILE"))."
    exit 0
fi

nohup "$NYCHIE_HOME/bin/watchdog.sh" >> "$DATA_DIR/logs/watchdog.log" 2>&1 &
echo "NychieLabs appliance supervisor started."

#!/data/data/com.termux/files/usr/bin/sh
export PATH=/data/data/com.termux/files/usr/bin:$PATH
export HOME=/data/data/com.termux/files/home

pkill -9 -f nychie-labs 2>/dev/null || true
pkill -9 -f nychie-server-go 2>/dev/null || true
pkill -9 -f fusion-server-go 2>/dev/null || true
pkill -9 -f watchdog.sh 2>/dev/null || true
pkill -9 -f llama-server 2>/dev/null || true
pkill -9 -f cloudflared 2>/dev/null || true
sleep 1

mkdir -p "$HOME/nychie/bin" "$HOME/nychie/config" "$HOME/nychie/run" "$HOME/.termux/boot" \
         /storage/6328-1917/nychie/db /storage/6328-1917/nychie/logs /storage/6328-1917/nychie/backups \
         /storage/6328-1917/nychie/models /storage/6328-1917/nychie/games /storage/6328-1917/nychie/files

cp /sdcard/nychie-labs-new "$HOME/nychie/bin/nychie-labs"
chmod 755 "$HOME/nychie/bin/nychie-labs"
rm -f "$HOME/fusion-server-go" "$HOME/fusion-server" "$HOME/nychie/bin/fusion-server-go" "$HOME/nychie/bin/nychie-server-go"

tr -d '\r' < /sdcard/watchdog.sh > "$HOME/nychie/bin/watchdog.sh"
chmod 755 "$HOME/nychie/bin/watchdog.sh"
cp "$HOME/nychie/bin/watchdog.sh" "$HOME/watchdog.sh"
chmod 755 "$HOME/watchdog.sh"

tr -d '\r' < /sdcard/start_appliance.sh > "$HOME/nychie/bin/start.sh"
chmod 755 "$HOME/nychie/bin/start.sh"

tr -d '\r' < /sdcard/nychie-boot > "$HOME/.termux/boot/nychie-start"
chmod 755 "$HOME/.termux/boot/nychie-start"

sed -i 's/# allow-external-apps = true/allow-external-apps = true/' "$HOME/.termux/termux.properties" 2>/dev/null || true

rm -f /sdcard/nychie-labs-new /sdcard/nychie-server-go-new /sdcard/fusion-server-go-new /sdcard/start_appliance.sh /sdcard/nychie-boot

"$HOME/nychie/bin/start.sh"
sleep 4

echo "=== ENV CONFIG (redacted token) ==="
grep -v 'NYCHIE_API_TOKEN' "$HOME/nychie/config/server.env"
echo "=== PROCESSES ==="
ps -ef 2>/dev/null | grep -E 'nychie-labs|watchdog' || ps | grep -E 'nychie-labs|watchdog'
echo "=== HEALTHZ ==="
/data/data/com.termux/files/usr/bin/curl -s http://127.0.0.1:8080/healthz
echo ""
echo "=== READYZ ==="
/data/data/com.termux/files/usr/bin/curl -s http://127.0.0.1:8080/readyz
echo ""

#!/data/data/com.termux/files/usr/bin/sh
BASHRC="/data/data/com.termux/files/home/.bashrc"
LINE='if ! pgrep -f "watchdog.sh" > /dev/null 2>&1; then nohup /data/data/com.termux/files/home/watchdog.sh > /sdcard/watchdog.log 2>&1 & fi'

if ! grep -q "watchdog.sh" "$BASHRC" 2>/dev/null; then
    echo "$LINE" >> "$BASHRC"
    echo "Added watchdog to .bashrc"
else
    echo "Watchdog already in .bashrc"
fi
cat "$BASHRC"


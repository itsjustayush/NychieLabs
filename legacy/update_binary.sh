#!/data/data/com.termux/files/usr/bin/sh
pkill -9 -f nychie-server-go 2>/dev/null
pkill -9 -f fusion-server-go 2>/dev/null
pkill -9 -f watchdog.sh 2>/dev/null
sleep 1

# Update Go Binary
rm -f /data/data/com.termux/files/home/fusion-server-go
rm -f /data/data/com.termux/files/home/nychie/bin/nychie-server-go
cp /sdcard/nychie-server-go-new /data/data/com.termux/files/home/nychie/bin/nychie-server-go
chmod 755 /data/data/com.termux/files/home/nychie/bin/nychie-server-go
rm -f /sdcard/nychie-server-go-new

# Update Watchdog Script
rm -f /data/data/com.termux/files/home/watchdog.sh
cp /sdcard/watchdog.sh /data/data/com.termux/files/home/nychie/bin/watchdog.sh
chmod 755 /data/data/com.termux/files/home/nychie/bin/watchdog.sh

# Start Watchdog in background (which starts Go server)
cd /data/data/com.termux/files/home
nohup /data/data/com.termux/files/home/nychie/bin/watchdog.sh > /storage/6328-1917/nychie/logs/watchdog.log 2>&1 &
echo "NychieLab v3.2 binary and watchdog supervisor deployed successfully."

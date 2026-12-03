#!/data/data/com.termux/files/usr/bin/sh
export PATH=/data/data/com.termux/files/usr/bin:$PATH
export HOME=/data/data/com.termux/files/home
export TMPDIR=/data/data/com.termux/files/usr/tmp
export PROOT_NO_SECCOMP=1
export SSL_CERT_FILE=/data/data/com.termux/files/usr/etc/tls/cert.pem
export ANDROID_DATA=/data
export ANDROID_ROOT=/system
cd /data/data/com.termux/files/home

# Stop old instances
pkill -f nychie-server-go 2>/dev/null
pkill -f fusion-server-go 2>/dev/null
pkill -f fusion-server 2>/dev/null
sleep 1

# Start Go Server
./nychie/bin/nychie-server-go > /storage/6328-1917/nychie/logs/nychie-server-stdout.log 2>&1 &
sleep 2

# Verify
ps | grep -i nychie
curl -s http://127.0.0.1:8080/healthz


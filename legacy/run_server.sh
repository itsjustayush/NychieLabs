#!/data/data/com.termux/files/usr/bin/sh
export PATH=/data/data/com.termux/files/usr/bin:$PATH
export HOME=/data/data/com.termux/files/home
export TMPDIR=/data/data/com.termux/files/usr/tmp
export PROOT_NO_SECCOMP=1
export SSL_CERT_FILE=/data/data/com.termux/files/usr/etc/tls/cert.pem
export ANDROID_DATA=/data
export ANDROID_ROOT=/system
cd /data/data/com.termux/files/home

# 1. Mount 30GB external MicroSD card symlink
if [ ! -L ~/sdcard_external ]; then
    ln -s /storage/6328-1917 ~/sdcard_external 2>/dev/null
fi

# 2. Stop old daemons
pkill -f nychie-server-go 2>/dev/null
pkill -f fusion-server 2>/dev/null
pkill -f cloudflared 2>/dev/null
pkill -f sshd 2>/dev/null
sleep 1

# 3. Start SSH Server on Port 8022
if [ -f /data/data/com.termux/files/usr/bin/sshd ]; then
    /data/data/com.termux/files/usr/bin/sshd
    echo "SSH Server started on port 8022"
fi

# 4. Start NychieLab Go Web Server
./nychie/bin/nychie-server-go > /storage/6328-1917/nychie/logs/nychie-server-stdout.log 2>&1 &
sleep 2

# 5. Start Cloudflare Tunnel
proot -b /sdcard/resolv.conf:/etc/resolv.conf \
      -b /data/data/com.termux/files/usr/etc/tls/cert.pem:/etc/ssl/certs/ca-certificates.crt \
      -b /data/data/com.termux/files/usr/etc/tls/cert.pem:/etc/ssl/cert.pem \
      ./cloudflared tunnel --url http://127.0.0.1:8080 > /sdcard/cloudflared.log 2>&1 &

sleep 6

echo "=== System Status ==="
curl -s http://127.0.0.1:8080/api/status
echo ""
echo "=== Cloudflare Quick Tunnel URL ==="
cat /sdcard/cloudflared.log | grep -E "https://.*trycloudflare.com"

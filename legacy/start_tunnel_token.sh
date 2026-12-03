#!/data/data/com.termux/files/usr/bin/sh
export PATH=/data/data/com.termux/files/usr/bin:$PATH
export HOME=/data/data/com.termux/files/home
export TMPDIR=/data/data/com.termux/files/usr/tmp
export PROOT_NO_SECCOMP=1
export SSL_CERT_FILE=/data/data/com.termux/files/usr/etc/tls/cert.pem
export ANDROID_DATA=/data
export ANDROID_ROOT=/system
cd /data/data/com.termux/files/home

proot -b /sdcard/resolv.conf:/etc/resolv.conf \
      -b /data/data/com.termux/files/usr/etc/tls/cert.pem:/etc/ssl/certs/ca-certificates.crt \
      -b /data/data/com.termux/files/usr/etc/tls/cert.pem:/etc/ssl/cert.pem \
      ./cloudflared tunnel run --token eyJhIjoiZjRkYzZmZTgxMzJhNGEwMmVmM2MzZGEyNmYxOWFmZDgiLCJ0IjoiZTIxMDA2YzYtZDNkMS00MTI3LTg5MDgtNzUyOGM4ZjgzMTQxIiwicyI6IllUSm1PRGc1WWpNdFpEbG1OUzAwWVRFekxUZ3pNMll0TjJSbVpEaGtaREZrWkdRMyJ9 > /sdcard/cloudflared.log 2>&1 &


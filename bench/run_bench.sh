#!/bin/bash
# Usage: run_bench.sh <server-binary> <tag>
#
# Runs a fixed wrk scenario set against one blackandwhite service on :8080
# and appends results to results.txt. Run services sequentially (they all
# bind :8080):
#
#   cd bench
#   go run gen.go                 # once, to create test images
#   ./run_bench.sh /path/to/go-binary go
#   ./run_bench.sh /path/to/rust-binary rust
#
# Scenarios: POST small/medium/large (4 clients), POST medium single client
# (per-image latency), GET medium (4 clients). Captures peak RSS (VmHWM).
set -u

BIN=$1
TAG=$2
cd "$(dirname "$0")"

# Refuse to run against a stale server already bound to :8080
if curl -s -o /dev/null --max-time 2 http://localhost:8080/stats; then
  echo "ERROR: something is already listening on :8080 - stop it first"
  exit 1
fi

export TEMP_DIR=/tmp/opencode/bench/tmp-$TAG
rm -rf "$TEMP_DIR" && mkdir -p "$TEMP_DIR"

"$BIN" > "server-$TAG.log" 2>&1 &
SRV=$!
sleep 1

if ! curl -s -o /dev/null http://localhost:8080/stats; then
  echo "$TAG failed to start"; cat "server-$TAG.log"; kill "$SRV"; exit 1
fi

# warmup both handlers
for i in $(seq 1 10); do
  curl -s -o /dev/null -H 'Authorization: Bearer changeme' \
    http://localhost:8080/image -F file=@small.jpg
done

post() { # label threads conns dur image
  echo "=== $TAG $1 (threads=$2 conns=$3 dur=$4 file=$5) ===" >> results.txt
  cat > "post-$5.lua" <<EOF
wrk.method = "POST"
wrk.headers["Content-Type"] = "multipart/form-data; boundary=----benchboundary"
wrk.headers["Authorization"] = "Bearer changeme"
local f = io.open("$PWD/$5", "rb")
local data = f:read("*all")
f:close()
wrk.body = "------benchboundary\r\n"
    .. 'Content-Disposition: form-data; name="file"; filename="$5"\r\n'
    .. "Content-Type: image/jpeg\r\n\r\n"
    .. data
    .. "\r\n------benchboundary--\r\n"
EOF
  wrk -t"$2" -c"$3" -d"$4" --latency --timeout 60s \
    -s "post-$5.lua" http://localhost:8080/image >> results.txt 2>&1
}

post "POST small (throughput)"   4 4 15s small.jpg
post "POST medium (throughput)"  4 4 15s medium.jpg
post "POST medium (latency)"     1 1 10s medium.jpg
post "POST large (throughput)"   2 2 15s large.jpg
post "POST huge (memory test)"   2 2 10s huge.jpg

# GET scenario: upload once, fetch repeatedly
ID=$(curl -s -H 'Authorization: Bearer changeme' \
  http://localhost:8080/image -F file=@medium.jpg \
  | grep -o '[a-f0-9-]\{36\}')
cat > get.lua <<EOF
wrk.method = "GET"
wrk.headers["Authorization"] = "Bearer changeme"
wrk.path = "/image?id=$ID"
EOF
echo "=== $TAG GET medium (throughput, id=$ID) ===" >> results.txt
wrk -t4 -c4 -d15s --latency --timeout 60s \
  -s get.lua http://localhost:8080/image >> results.txt 2>&1

echo "=== $TAG RSS (VmHWM) ===" >> results.txt
grep VmHWM "/proc/$SRV/status" >> results.txt

kill "$SRV" 2>/dev/null
wait "$SRV" 2>/dev/null
echo "$TAG done"

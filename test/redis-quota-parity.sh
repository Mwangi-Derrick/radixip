#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.."

export GOMAXPROCS="${GOMAXPROCS:-2}" CARGO_BUILD_JOBS="${CARGO_BUILD_JOBS:-2}"
cargo +stable test --locked -p radixip-grpc-interceptor --no-run
# Avoid crossing the fixed-window boundary between the Go and Rust assertions.
second=$(( $(date -u +%s) % 86400 ))
if (( second > 86360 )); then sleep "$((86401 - second))"; fi

container="$(docker run -d -p 127.0.0.1::6379 redis:7.2-alpine redis-server \
  --rename-command EVAL '' --rename-command EVALSHA '' --rename-command SCRIPT '')"
trap 'docker rm -f "$container" >/dev/null' EXIT
for _ in {1..30}; do
  if docker exec "$container" redis-cli ping >/dev/null 2>&1; then break; fi
  sleep 1
done
docker exec "$container" redis-cli ping
export RADIXIP_TEST_REDIS_URL="redis://$(docker port "$container" 6379/tcp)"
export RADIXIP_TEST_NAMESPACE=parity
RADIXIP_TEST_QUOTA_PHASE=go-first go -C lib/go/adapters/grpc-interceptor test -p 2 -count=1 -run '^TestRedisQuotaParity$'
cargo +stable test --locked -p radixip-grpc-interceptor redis_quota_parity
RADIXIP_TEST_QUOTA_PHASE=go-last go -C lib/go/adapters/grpc-interceptor test -p 2 -count=1 -run '^TestRedisQuotaParity$'

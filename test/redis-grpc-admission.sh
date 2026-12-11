#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.."
work="$(mktemp -d)"
go_pid=
rust_pid=
container=
cleanup() {
  for pid in "$go_pid" "$rust_pid"; do
    if [[ -n "$pid" ]]; then kill "$pid" 2>/dev/null || true; wait "$pid" 2>/dev/null || true; fi
  done
  if [[ -n "$container" ]]; then docker rm -f "$container" >/dev/null 2>&1 || true; fi
  rm -rf "$work"
}
trap cleanup EXIT

export GOMAXPROCS="${GOMAXPROCS:-2}" CARGO_BUILD_JOBS="${CARGO_BUILD_JOBS:-2}"
go -C cmd/grpc-server-go build -p 2 -o "$work/go-sidecar" .
go -C cmd/grpc-probe-go build -p 2 -o "$work/probe" .
cargo +stable build --locked -p radixip-grpc-server

read -r go_port rust_port go_metrics rust_metrics < <(python3 - <<'PY'
import socket
sockets = [socket.socket() for _ in range(4)]
for s in sockets:
    s.bind(("127.0.0.1", 0))
print(*(s.getsockname()[1] for s in sockets))
PY
)
container="$(docker run -d -p 127.0.0.1::6379 redis:7.2-alpine redis-server \
  --rename-command EVAL '' --rename-command EVALSHA '' --rename-command SCRIPT '')"
for _ in {1..30}; do
  if docker exec "$container" redis-cli ping >/dev/null 2>&1; then break; fi
  sleep 1
done
docker exec "$container" redis-cli ping
export RADIXIP_RATE_LIMIT_REDIS_URL="redis://$(docker port "$container" 6379/tcp)"
export RADIXIP_RATE_LIMIT_NAMESPACE=grpc-smoke RADIXIP_RATE_LIMIT_MODE=atomic
export RADIXIP_CONFIG="$work/radixip.yaml"
cat > "$RADIXIP_CONFIG" <<'YAML'
radixip:
  middleware:
    trusted_proxies: ['127.0.0.1/32', '::1/128']
  rate_limit:
    enabled: true
    algorithm: fixed_window_counter
    capacity: 2
    window_seconds: 86400
YAML
GRPC_PORT="$go_port" METRICS_PORT="$go_metrics" "$work/go-sidecar" >"$work/go.log" 2>&1 &
go_pid=$!
GRPC_PORT="$rust_port" METRICS_PORT="$rust_metrics" target/debug/radixip-grpc-server >"$work/rust.log" 2>&1 &
rust_pid=$!
for _ in {1..50}; do
  if curl -fsS "http://127.0.0.1:$go_metrics/metrics" >/dev/null 2>&1 &&
    curl -fsS "http://127.0.0.1:$rust_metrics/metrics" >/dev/null 2>&1; then
    break
  fi
  sleep 0.2
done
probe() {
  local output
  output="$("$work/probe" -target "127.0.0.1:$1" -ip "$2" -requests "$3" -concurrency 1)"
  if ! grep -qx "$4, $3" <<< "$output"; then
    printf '%s\n' "$output"
    cat "$work/go.log" "$work/rust.log"
    return 1
  fi
}
probe "$go_port" 198.51.100.8 2 OK
probe "$rust_port" 198.51.100.8 1 ResourceExhausted
probe "$rust_port" 198.51.100.9 2 OK
probe "$go_port" 198.51.100.9 1 ResourceExhausted
docker stop -t 1 "$container" >/dev/null
probe "$go_port" 198.51.100.10 1 Unavailable
probe "$rust_port" 198.51.100.10 1 Unavailable
echo 'Cross-sidecar gRPC admission and Redis outage verified.'

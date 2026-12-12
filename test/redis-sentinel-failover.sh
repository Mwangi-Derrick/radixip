#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.."

export GOMAXPROCS="${GOMAXPROCS:-2}" CARGO_BUILD_JOBS="${CARGO_BUILD_JOBS:-2}"
cargo +stable test --locked -p radixip-grpc-interceptor --no-run
# Avoid crossing the fixed-window boundary between the Go and Rust assertions.
second=$(( $(date -u +%s) % 86400 ))
if (( second > 86360 )); then sleep "$((86401 - second))"; fi
image="${REDIS_TEST_IMAGE:-redis:7.2-alpine}"
containers=()
cleanup() {
  if (("${#containers[@]}")); then docker rm -f "${containers[@]}" >/dev/null 2>&1 || true; fi
}
trap cleanup EXIT

read -r primary replica first second third < <(python3 - <<'PY'
import socket

sockets = [socket.socket() for _ in range(5)]
for s in sockets:
    s.bind(("127.0.0.1", 0))
print(*(s.getsockname()[1] for s in sockets))
PY
)
wait_for() {
  for _ in {1..80}; do
    if "$@"; then return 0; fi
    sleep 0.25
  done
  return 1
}
primary_id="$(docker run -d --network host "$image" redis-server --bind 127.0.0.1 --port "$primary" --save '' --rename-command EVAL '' --rename-command EVALSHA '')"
containers+=("$primary_id")
replica_id="$(docker run -d --network host "$image" redis-server --bind 127.0.0.1 --port "$replica" --save '' --replicaof 127.0.0.1 "$primary" --rename-command EVAL '' --rename-command EVALSHA '')"
containers+=("$replica_id")
for port in "$first" "$second" "$third"; do
  id="$(docker run -d --network host "$image" sh -c '
    printf "bind 127.0.0.1\nport %s\nsentinel monitor quota 127.0.0.1 %s 2\nsentinel down-after-milliseconds quota 500\nsentinel failover-timeout quota 5000\n" "$1" "$2" >/tmp/quota.conf
    exec redis-server /tmp/quota.conf --sentinel
  ' _ "$port" "$primary")"
  containers+=("$id")
done
sentinel_id="${containers[2]}"
replica_online() {
  docker exec "$replica_id" redis-cli -p "$replica" INFO replication |
    tr -d '\r' | grep -qx 'master_link_status:up'
}
sentinel_quorum() {
  docker exec "$sentinel_id" redis-cli -p "$first" SENTINEL CKQUORUM quota | grep -q '^OK '
}
wait_for replica_online
wait_for sentinel_quorum
export RADIXIP_TEST_REDIS_URL="redis://127.0.0.1:$primary"
export RADIXIP_TEST_NAMESPACE=sentinel
export RADIXIP_TEST_SENTINELS="127.0.0.1:$first,127.0.0.1:$second,127.0.0.1:$third"
RADIXIP_TEST_QUOTA_PHASE=go-first go -C lib/go/adapters/grpc-interceptor test -p 2 -count=1 -run '^TestRedisQuotaParity$'
replicated() {
  test "$(docker exec "$replica_id" redis-cli -p "$replica" DBSIZE)" = 3
}
wait_for replicated
docker stop -t 2 "$primary_id" >/dev/null
promoted() {
  test "$(docker exec "$sentinel_id" redis-cli -p "$first" SENTINEL get-master-addr-by-name quota | tail -n 1)" = "$replica"
}
wait_for promoted
cargo +stable test --locked -p radixip-grpc-interceptor redis_quota_parity
RADIXIP_TEST_QUOTA_PHASE=go-last go -C lib/go/adapters/grpc-interceptor test -p 2 -count=1 -run '^TestRedisQuotaParity$'

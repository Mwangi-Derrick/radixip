#!/usr/bin/env bash
set -euo pipefail

library_dir="$(realpath "${1:?provide the directory containing the release libraries}")"
test_dir="$(mktemp -d)"
trap 'rm -rf "$test_dir"' EXIT

cc -std=c11 -Wall -Wextra -Werror -Ilib/cpp/include -Ilib/rust/ffi \
  test/c-binding-policy.c -L"$library_dir" -lradixip -lradixip_policy_ffi \
  -o "$test_dir/c-binding-policy"

for algorithm in token_bucket leaky_bucket fixed_window_counter sliding_window_log sliding_window_counter; do
  cat > "$test_dir/$algorithm.yaml" <<YAML
radixip:
  rate_limit:
    enabled: true
    algorithm: $algorithm
    capacity: 1
    refill_rate: 1
    window_seconds: 60
YAML
done

LD_LIBRARY_PATH="$library_dir${LD_LIBRARY_PATH:+:$LD_LIBRARY_PATH}" \
  "$test_dir/c-binding-policy" "$test_dir"/*.yaml
echo "C engine and all five rate limit algorithms passed"

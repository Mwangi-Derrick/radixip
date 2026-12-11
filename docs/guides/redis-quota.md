# Shared Redis quotas for gRPC

Configure `radixip.rate_limit` in the sidecar's policy YAML. Keep its namespace and
rules consistent across the Go and Rust instances serving the same traffic. Set:

```sh
export RADIXIP_RATE_LIMIT_REDIS_URL=redis://redis.internal:6379/0
export RADIXIP_RATE_LIMIT_NAMESPACE=payments
export RADIXIP_RATE_LIMIT_MODE=atomic
```

Without a quota Redis endpoint, applications and sidecars use the local policy.
Quota keys are separate from the Redis-backed XDP blocklist. Both sidecars use
ordinary Redis commands and compute the admission transitions in compiled code.

- **Atomic** supports token bucket, leaky bucket, fixed window, sliding log, and
  sliding counter. When a policy selects both IP and subnet, Redis commits both
  charges together. Each decision has a Redis round trip. Transaction conflicts
  can be retried, while an uncertain commit returns gRPC `UNAVAILABLE`.
- **Reserved** works with token bucket and fixed window using a single IP or
  subnet key. The server deducts a grant of up to eight admissions and limits
  outstanding grants to the lower of quota capacity and 32 admissions per key.
  A grant lasts at most 250 ms and a fixed-window grant ends by the next boundary.
  The sidecar spends valid grants in memory, then starts a jittered refill.
  An empty reservation can need a Redis round trip. Unused grants expire without
  refund, and a token bucket can briefly admit already reserved work later than
  the original accounting time.

Exhausted quota returns `RESOURCE_EXHAUSTED`. A backend outage or pending
reservation can return `UNAVAILABLE`. Reserved mode can spend existing grants
until expiry. Keep Redis persistence and any eviction policy aligned with
the deployment's acceptable quota resets.

## Sentinel

Set the same data Redis URL for data-node credentials and database selection.
Set `RADIXIP_RATE_LIMIT_SENTINELS` to comma-separated host:port addresses and
`RADIXIP_RATE_LIMIT_SENTINEL_MASTER` to the monitored primary name. For authenticated
Sentinels, use `RADIXIP_RATE_LIMIT_SENTINEL_USERNAME` and
`RADIXIP_RATE_LIMIT_SENTINEL_PASSWORD`.

Redis replication is asynchronous. After promotion, the primary may have lost
an acknowledged counter write. Rehearse the promotion and confirm the sidecars
resume quota decisions against the new primary. If your Kubernetes Redis
operator exposes a primary service, the sidecars can use that service as their
direct quota endpoint. [Redis Sentinel](https://redis.io/docs/latest/operate/oss_and_stack/management/sentinel/).

## Upgrade from script-backed operator deployments

Upgrade both sidecars and the RadixIP operator before turning on shared quotas.
Remove Helm Lua mounts and configuration overrides. Existing policy
`spec.redis.scriptSHA` fields are accepted during the transition. The operator
derives status from pod inventory.

The mixed-language quota check uses a disposable Redis with scripting disabled:

```sh
bash test/redis-quota-parity.sh
```

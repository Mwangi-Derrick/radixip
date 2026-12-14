# Rate limiting configuration

Go and Rust read YAML through their config packages. Node.js and Python use
the same Rust policy loader through the native bindings. The shared runnable
example is [`config/examples/rate-limit-algorithms.yaml`](../config/examples/rate-limit-algorithms.yaml).
It contains one route for each supported algorithm; use the route that matches
your application or copy its `rate_limit` block into the global section.

## Algorithm selection

Choose an algorithm based on the bursts the route can tolerate and how closely
it needs to enforce a rolling quota. The settings below are illustrative.

| Value | Traffic pattern | Example settings | Trade-off |
|---|---|---|---|
| `token_bucket` | Interactive APIs or clients that send short batches after idle periods. | `capacity: 20`, `refill_rate: 5` | An idle client can send 20 requests together. Over time the budget replenishes at 5 requests per second. |
| `leaky_bucket` | Webhook receivers or ingestion endpoints where you budget how much burst traffic to admit before rejecting more. | `capacity: 50`, `refill_rate: 10` | Up to 50 requests can arrive together when there is headroom. Headroom recovers at 10 requests per second. RadixIP rejects excess requests immediately and does not pace delivery. |
| `fixed_window_counter` | Periodic polling or quotas that reset on a known interval, where a burst at the boundary is acceptable. | `capacity: 100`, `window_seconds: 60` | A client can use 100 requests at the end of one minute and another 100 at the start of the next. |
| `sliding_window_log` | Low-volume, costly routes such as password-reset requests, where the last 60 seconds must be counted exactly for each tracked key. | `capacity: 5`, `window_seconds: 60` | Stores a timestamp for each accepted request in the window. Memory use grows with the number of active keys and accepted requests. |
| `sliding_window_counter` | Busy public APIs that need to reduce the fixed-window boundary burst and can tolerate an estimate. | `capacity: 1000`, `window_seconds: 60` | Weights the previous window by its overlap and adds the current count. It uses compact state and can allow or reject differently from an exact log. Capacity is at most 65,535. |

Start with token bucket when the goal is a sustained rate with room for normal
client bursts. In RadixIP, token bucket and leaky bucket both make an immediate
admission decision and can pass an idle burst downstream. Set `capacity` to
the burst the route can handle all at once. To deliver accepted work at a steady
pace, use a queue or scheduler downstream.

Window limits apply per key while its state is retained. With IP-based keys,
clients behind the same NAT can share a budget. For quotas shared across
sidecars, [Redis atomic mode](guides/redis-quota.md) supports all five
algorithms. Reserved mode supports token bucket and fixed-window counter.

## Fields

Every global or route-level `rate_limit` block accepts these fields:

| Field | Meaning |
|---|---|
| `enabled` | Turns that limiter on. A route limiter overrides the global limiter when the route and method match. |
| `algorithm` | Chooses one of the five names above. Defaults to `token_bucket`. |
| `capacity` | Token/leaky bucket burst capacity, or the maximum request count in a window for the counter/log algorithms. Must be positive when enabled. |
| `refill_rate` | Token refill or leaky headroom recovery per second. Required by token and leaky buckets; unused by the window algorithms. |
| `window_seconds` | Window length for fixed counter, sliding log, and sliding counter. It is ignored by token and leaky buckets. |
| `bucket_mode` | `ip` creates a bucket per client IP; `subnet` uses the configured IPv4/IPv6 prefix depth; `both` checks both exact-IP and subnet buckets. |
| `max_buckets` | Maximum tracked keys in the bounded Rust policy cache. Go's current in-memory limiter maps do not evict at this limit. |
| `ttl_seconds` | Idle cache lifetime in Rust; Go token/leaky buckets use lazy idle reset. Current Go counter and log state is retained until process restart. |

For subnet and both modes, set `depth_v4` and `depth_v6` under `bucket_mode`.
The defaults are `/24` and `/48`; the depths are ignored in `ip` mode. A
subnet depth groups addresses within that network, such as `198.51.100.0/24`.
In the Rust local limiter, subnet grouping applies when the client IP matches a
RadixIP policy entry; otherwise it falls back to an exact-IP bucket. Go's Redis
quota limiter groups by subnet directly. Check the behavior of the adapter and
quota mode you deploy. Only trust forwarded IP headers from proxies
that are listed in `middleware.trusted_proxies`; otherwise a client may choose
its own rate-limit key.

## Route policies

`rate_limit_routes.enabled` enables method/path-specific overrides. Each entry
has a `path`, a list of `methods`, and its own `rate_limit` block. Route
configuration uses the same algorithm names and fields as the global policy.
If no route matches, the global rate limiter applies.

The complete example covers all five algorithms and can be loaded directly by
the Go and Rust YAML watchers, Node's `RadixPolicy.fromYaml`, and Python's
`RadixPolicy.from_yaml`.

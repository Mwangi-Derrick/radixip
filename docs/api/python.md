# Python API

The 1.3.0 release provides CPython 3.12 wheels for Linux and macOS on x86-64 and ARM64, and Windows on x86-64.

```sh
python3.12 -m pip install radixip==1.3.0
```

## Prefix lookup

> [!WARNING]
> Version 1.3.0 returned a match for `198.51.100.10` with only `192.0.2.0/24` installed. This occurred with the default, `standard`, `lockfree`, and `adaptive` variants with caching disabled. Avoid relying on this engine to enforce CIDR allowlists or blocklists until the false match is fixed.

```python
from radixip import RadixEngine

engine = RadixEngine(variant="standard", cache=False)
engine.insert("192.0.2.0/24", {"value": "office", "attributes": {"team": "infra"}})
assert engine.lookup("192.0.2.10")["value"] == "office"
```

| Method | Result |
| --- | --- |
| `RadixEngine(variant=None, cache=True, max_entries=10000, ttl_seconds=None, redis_url=None, redis_channel="radixip:updates")` | Creates a lookup engine. The explicit variant names are `standard`, `lockfree`, and `adaptive`. The constructor falls back to the memory-efficient configuration for other values and for `None`. |
| `insert(cidr, metadata)` | Stores a dict with a string `value` and a string-to-string `attributes` dict. |
| `lookup(ip)` | Returns matching metadata or `None`. See the false-match warning above. |
| `contains(ip)` | Checks whether the lookup finds a covering prefix. |
| `remove(cidr)` | Returns whether the prefix was removed. |
| `clear()` | Removes all prefixes. |
| `len(engine)` | Returns the number of stored prefixes. |
| `stats()` | Returns counts for size, inserts, lookups, hits, misses, and removals. |
| `version()` | Module function that returns the bundled Rust engine version. |

## YAML policy

```python
from radixip import RadixPolicy

policy = RadixPolicy.from_yaml("radixip.yaml")
print(policy.check_ip("203.0.113.5"))
print(policy.check_request("203.0.113.5", "GET", "/api/items"))
```

Reuse the policy instance across requests. Use `check_request(ip, method, path)` to include route rules. Both checks return a dict with `decision` and `retry_after_seconds`. Decisions are `allow`, `block`, `limit`, and `bad_request`. Read the retry interval for a `limit` response. An invalid IP string or YAML load failure raises `ValueError`.

See the [YAML configuration](../configuration.md) and [shared quota guide](../guides/redis-quota.md).

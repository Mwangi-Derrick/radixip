# C ABI

The [C and C++ 1.3.0 release](https://github.com/Mwangi-Derrick/radixip/releases/tag/c-lib-v1.3.0) provides two independent shared libraries.

| Header | Library | Purpose |
| --- | --- | --- |
| [`radixip.h`](../../lib/cpp/include/radixip.h) | `radixip` | Insert, remove, and look up IP prefixes. |
| [`radixip_policy.h`](../../lib/rust/ffi/radixip_policy.h) | `radixip_policy_ffi` | Load YAML and evaluate IP policy and rate limits. |
| [`RadixEngine.hpp`](../../lib/cpp/include/RadixEngine.hpp) | `radixip` | C++17 RAII wrapper for the prefix engine. |

See the [C and C++ integration guide](../../lib/cpp/README.md) for library names and compiler flags.

## Prefix lookup

| Function | Result |
| --- | --- |
| `radix_engine_new()` | Returns a new engine handle. |
| `radix_engine_insert(engine, cidr, metadata)` | Takes a CIDR and a UTF-8 string. Pass JSON with `value` and `attributes` for structured metadata. Returns `0` on success or `-1` on error. |
| `radix_engine_match(engine, ip)` | Returns an owned JSON string or `NULL` on miss or invalid input. Release a returned string with `radix_engine_free_string`. |
| `radix_engine_contains(engine, ip)` | Checks whether a prefix covers the address. |
| `radix_engine_remove(engine, cidr)` | Returns `0` if removed or `-1` if missing or invalid. |
| `radix_engine_clear(engine)`, `radix_engine_size(engine)` | Clear or count entries. |
| `radix_engine_version()` | Returns a borrowed version string. |
| `radix_engine_free(engine)` | Releases the engine handle. |

> [!WARNING]
> In the released 1.3.0 Linux lookup library, inserting `192.0.2.0/24` made `radix_engine_contains` return true for `198.51.100.10`. Avoid relying on this lookup library to enforce CIDR allowlists or blocklists until the false match is fixed.

## YAML policy

```c
#include "radixip_policy.h"

int main(void) {
    int error = 0;
    RadixPolicyHandle *policy = radix_policy_new_from_yaml("radixip.yaml", &error);
    if (!policy) return 1;

    RadixIpValue ip = { .family = 4, .bytes = {203, 0, 113, 5} };
    RadixPolicyResult result;
    int status = radix_policy_check(policy, &ip, &result);
    radix_policy_free(policy);
    return status == 0 && result.decision == RADIX_POLICY_ALLOW ? 0 : 1;
}
```

`radix_policy_new_from_yaml` returns a handle or `NULL`. Its optional error output uses `0` for success, `1` for a null path, `2` for an invalid UTF-8 path, `3` for a config error, and `4` for a runtime error.

Populate `RadixIpValue` with network-order bytes. Family `4` uses the first four bytes and family `6` uses all sixteen. `radix_policy_check` returns `0` and fills the result on success, `1` for a null pointer, or `2` for an invalid family. Its decisions are `RADIX_POLICY_ALLOW`, `RADIX_POLICY_BLOCK`, `RADIX_POLICY_LIMIT`, and `RADIX_POLICY_BAD_REQUEST`. Read `retry_after_seconds` for a limit decision. Keep the handle across requests to retain local limiter state, then free it after the last check.

# Go API

The module path is `github.com/Mwangi-Derrick/radixip/lib/go/engine`. The package name is `radixip`. To fetch the engine from the current source branch, run the following from your Go module. Go records the resolved version in `go.mod`.

```sh
go get github.com/Mwangi-Derrick/radixip/lib/go/engine@main
```

## Prefix lookup

The example uses the adaptive radix tree via `NewARTEngineAdapter()`. It normalizes IPv4-mapped addresses during lookup.

```go
package main

import (
    "fmt"
    "net"

    radixip "github.com/Mwangi-Derrick/radixip/lib/go/engine"
)

func main() {
    engine := radixip.NewARTEngineAdapter()
    _, prefix, err := net.ParseCIDR("192.0.2.0/24")
    if err != nil {
        panic(err)
    }
    metadata := radixip.NewMetadata("office").WithAttribute("team", "infra")
    if err := engine.Insert(prefix, *metadata); err != nil {
        panic(err)
    }
    match := engine.Lookup(net.ParseIP("192.0.2.10"))
    if match == nil || match.Value != "office" {
        panic("expected an office match")
    }
    if engine.Lookup(net.ParseIP("198.51.100.10")) != nil {
        panic("expected a miss")
    }
    fmt.Println(match.Value)
}
```

| Method | Result |
| --- | --- |
| `Insert(prefix *net.IPNet, metadata Metadata) error` | Stores metadata at the prefix. |
| `Lookup(ip net.IP) *Metadata` | Returns the longest-prefix match or `nil`. |
| `Contains(prefix *net.IPNet) bool` | Checks for a stored prefix. Use `Lookup` to check if an address is covered. |
| `Remove(prefix *net.IPNet) *Metadata` | Returns the removed metadata or `nil`. |
| `Clear()`, `Size() int`, `Stats() *EngineStats` | Clears the engine, counts entries, or reads statistics. |

Use valid IPs and parsed, non-nil prefixes as inputs. Metadata stores a string `Value` and optional string attributes.

## Rate limiting and HTTP

- `config.LoadFromFile(path)` loads YAML for adapters and applications.
- `policy.NewConfiguredRateLimiter(cfg)` builds an in-process limiter from a `config.RateLimitConfig`. Keep one instance and call `Allow(key)` on each request with a consistent key.
- The `net_http` adapter exposes `MiddlewareFromYAML(path, engine)`. It returns a handler wrapper, a cleanup function, and an error. Call cleanup at shutdown.
- The Go and Rust gRPC sidecars support [shared Redis quotas](../guides/redis-quota.md).

See the [middleware guide](../middleware.md) for adapter imports and deployment examples.

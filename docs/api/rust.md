# Rust API

Add the engine from crates.io. The package is named `radixip_rs`. Rust source imports it as `radixip`.

```sh
cargo add radixip_rs@1.2.1
cargo add ipnetwork@0.20
cargo add tokio --features macros,rt-multi-thread
```

## Prefix lookup

```rust
use radixip::{EngineVariant, Metadata, NodeVariant, RadixConfig};
use std::net::IpAddr;

#[tokio::main]
async fn main() -> Result<(), Box<dyn std::error::Error>> {
    let mut config = RadixConfig::new();
    config.engine_variant = EngineVariant::Standard;
    config.node_variant = NodeVariant::NormalTrieNode;
    config.read_compressed = false;
    config.write_compressed = false;
    config.cache_enabled = false;
    let engine = radixip::new(config).await;

    let prefix: ipnetwork::IpNetwork = "192.0.2.0/24".parse()?;
    let ip: IpAddr = "192.0.2.10".parse()?;
    engine.insert(prefix, Metadata::new("office").with_attribute("team", "infra"))?;
    assert_eq!(engine.lookup(&ip).unwrap().value, "office");
    assert!(engine.lookup(&"198.51.100.10".parse()?).is_none());
    Ok(())
}
```

`new(config)`, `new_balanced()`, `new_high_performance()`, and `new_memory_efficient()` are async constructors returning `Box<dyn RadixEngine>`. The engine trait is `Send + Sync`.

| Method | Result |
| --- | --- |
| `insert(prefix: IpNetwork, metadata: Metadata) -> Result<(), String>` | Stores metadata at a prefix. |
| `lookup(ip: &IpAddr) -> Option<Metadata>` | Returns the metadata for the longest-prefix match. |
| `contains(prefix: &IpNetwork) -> bool` | Checks for a stored prefix. Use `lookup` for address coverage. |
| `remove(prefix: &IpNetwork) -> Option<Metadata>` | Returns the removed metadata when present. |
| `clear()`, `size()`, `stats()` | Clear entries, count entries, or read engine statistics. |

## YAML and policy

Add `radixip-config@0.2.1` and `radixip-policy@0.2.1` for policy decisions. `RadixIpConfig` describes YAML policy and differs from the engine's `RadixConfig`.

```rust
use radixip_config::RadixIpConfig;
use radixip_policy::{PackedIp, PolicyDecisionCode, PolicyHandle};
use std::{net::IpAddr, sync::Arc};

#[tokio::main]
async fn main() -> Result<(), Box<dyn std::error::Error>> {
    let config = RadixIpConfig::from_file("radixip.yaml")?;
    let engine = Arc::new(radixip::new_balanced().await);
    let policy = PolicyHandle::new(engine, &config);
    let ip = PackedIp::from("203.0.113.5".parse::<IpAddr>()?);

    if let Some(result) = policy.check_request(ip, "GET", "/api/items") {
        if result.decision == PolicyDecisionCode::Limit {
            println!("retry in {} seconds", result.retry_after_seconds);
        }
    }
    Ok(())
}
```

Use `check(PackedIp)` for IP-only policy checks. `check_request` includes route rules. Both return `None` for an invalid packed address family. Reuse the policy handle to retain local limiter state.

See the [engine rustdoc](https://docs.rs/radixip_rs), [YAML configuration](../configuration.md), and [middleware guide](../middleware.md).

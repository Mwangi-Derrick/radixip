# RadixIP

RadixIP provides IPv4 and IPv6 prefix lookup, blocklists, and rate limiting for Go and Rust applications. Embed it as middleware, use the gRPC sidecar for a separate policy process, or sync IP policy to Linux XDP.

## Get started

Install the Rust engine or the Go module:

```sh
cargo add radixip_rs
go get github.com/Mwangi-Derrick/radixip/lib/go/engine
```

For HTTP applications, start with the [middleware guide](docs/middleware.md). For a gRPC deployment, use the [configuration guide](docs/configuration.md) and [Redis quota guide](docs/guides/redis-quota.md).

## Documentation

| Task | Guide |
| --- | --- |
| Configure policies and limits | [Configuration](docs/configuration.md) · [Rate-limiting algorithms](docs/rate-limiting.md) |
| Integrate a runtime | [Go](docs/api/go.md) · [Rust](docs/api/rust.md) · [Node.js](docs/api/node.md) · [Python](docs/api/python.md) · [C ABI](docs/api/c_api.md) |
| Understand request flow | [Architecture](ARCHITECTURE.md) · [Redis cache synchronization](docs/guides/redis-cache-sync.md) · [XDP integration](docs/guides/ebpf-xdp-integration.md) |
| Reproduce numbers | [Benchmark methodology](docs/guides/benchmark-methodology.md) · [Project design and benchmark results](docs/guides/project-overview.md) |
| Deploy on Kubernetes | [RadixIP operator](deploy/operator/README.md) |

## Redis HA Failover

The sidecar Redis quota guide covers standalone endpoints, Sentinel primary discovery, and connecting through an existing Redis operator’s primary service. Validate promotion and outage behavior in the deployment environment before relying on global quotas during failover.

# ⚠️ This repository has been archived and moved

**RadixIP has moved to [resplix/radixip](https://github.com/resplix/radixip).**

This personal repository is no longer maintained and has been archived in read-only mode. All active development, issue tracking, releases, and documentation now happen under the **[Resplix](https://github.com/resplix)** organization.

### Where to go next
* **Main Repository:** [github.com/resplix/radixip](https://github.com/resplix/radixip)
* **Issues & Bug Reports:** [https://github.com/resplix/radixip/issues/new](https://github.com/resplix/radixip/issues/new)
* **Releases:** [https://github.com/resplix/radixip/releases/latest](https://github.com/resplix/radixip/releases/latest)

### Updating your local Git remote
If you have cloned this repository locally, update your `origin` remote to point to the new location:

```bash
git remote set-url origin https://github.com/resplix/radixip.git
```


MIT licensed.

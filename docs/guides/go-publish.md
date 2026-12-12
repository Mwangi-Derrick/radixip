
## Release a Go module

Run **Verify and publish Go modules** from the Actions tab on `main`. Select one module and an explicit semantic version such as `v0.1.0`. The workflow checks the module independently of the workspace, pushes a tag such as `lib/go/config/v0.1.0`, checks installation through the Go proxy, and reports the versioned pkg.go.dev docs links.

For the first release, publish engine, config, protobuf, and operator before policy. Publish `net_http` before Chi. For later releases, publish dependency modules before bumping to their versions in dependents. A rerun of the same workflow can resume proxy or pkg.go.dev verification for the same immutable tag.
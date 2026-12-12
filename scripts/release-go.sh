#!/usr/bin/env bash
set -euo pipefail

root="$(git rev-parse --show-toplevel)"
cd "$root"

case "$MODULE_DIR" in
  lib/go/engine|lib/go/config|lib/go/policy|lib/go/adapters/net_http|lib/go/adapters/chi|\
  lib/go/adapters/gin|lib/go/adapters/echo|lib/go/adapters/fiber|lib/go/adapters/grpc-interceptor|\
  proto/radixip|deploy/operator) ;;
  *) echo "Unknown Go module: $MODULE_DIR" >&2; exit 1 ;;
esac

export GOWORK=off
module="github.com/Mwangi-Derrick/radixip/$MODULE_DIR"
actual="$(go -C "$MODULE_DIR" list -m -f '{{.Path}}')"
if [[ "$actual" != "$module" ]]; then
  echo "Expected module $module, found $actual" >&2
  exit 1
fi

step="${1:?Pass verify, tag, proxy, or pkgsite}"
if [[ "$step" != verify && ! "${MODULE_VERSION:-}" =~ ^v[01]\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$ ]]; then
  echo "Expected an explicit stable v0 or v1 semantic version" >&2
  exit 1
fi

retry() {
  local attempt
  for attempt in {1..8}; do
    if "$@"; then return 0; fi
    if (( attempt < 8 )); then sleep "$(( attempt * 5 ))"; fi
  done
  return 1
}

check_pkgsite() {
  local url="$1" resolved
  resolved="$(curl --fail --silent --show-error --location --max-time 10 --output /dev/null \
    --write-out '%{url_effective}' "$url")" || return 1
  [[ "$resolved" == *"@$MODULE_VERSION" || "$resolved" == *"@$MODULE_VERSION/"* || "$resolved" == *"@$MODULE_VERSION?"* ]]
}

public_packages() {
  case "$MODULE_DIR" in
    deploy/operator) printf '%s\n' "$module/api/v1alpha1" "$module/controllers" ;;
    proto/radixip) printf '%s\n' "$module/v1" ;;
    lib/go/engine) printf '%s\n' "$module" "$module/art" ;;
    lib/go/policy) printf '%s\n' "$module" "$module/ratelimit" ;;
    *) printf '%s\n' "$module" ;;
  esac
}

case "$step" in
  verify)
    if rg -q '^replace([[:space:]]|$)|v0\.0\.0-00010101000000-000000000000' "$MODULE_DIR/go.mod"; then
      echo "$MODULE_DIR contains a release-incompatible dependency directive" >&2
      exit 1
    fi
    go -C "$MODULE_DIR" mod tidy -diff
    go -C "$MODULE_DIR" build -mod=readonly ./...
    go -C "$MODULE_DIR" test -mod=readonly ./...
    ;;
  tag)
    tag="$MODULE_DIR/$MODULE_VERSION"
    sha="$(git rev-parse HEAD)"
    remote="$(git ls-remote origin "refs/tags/$tag" "refs/tags/$tag^{}")"
    if [[ -z "$remote" ]]; then
      git push origin "$sha:refs/tags/$tag"
    else
      tagged="$(awk -v ref="refs/tags/$tag^{}" '$2 == ref { print $1 }' <<< "$remote")"
      if [[ -z "$tagged" ]]; then tagged="$(awk '{print $1; exit}' <<< "$remote")"; fi
      if [[ "$tagged" != "$sha" ]]; then
        git fetch --no-tags origin "refs/tags/$tag:refs/tags/$tag"
        tagged_tree="$(git rev-parse "$tag:$MODULE_DIR")"
        current_tree="$(git rev-parse "$sha:$MODULE_DIR")"
        if [[ "$tagged_tree" != "$current_tree" ]]; then
          echo "$tag already points to $tagged with different module contents. Published tags are immutable." >&2
          exit 1
        fi
      fi
      echo "Resuming verification of $tag with unchanged module contents."
    fi
    ;;
  proxy)
    temporary="$(mktemp -d)"
    trap 'chmod -R u+w "$temporary" 2>/dev/null || true; rm -rf "$temporary"' EXIT
    cd "$temporary"
    export GOPROXY=https://proxy.golang.org GONOPROXY=none GOSUMDB=sum.golang.org
    export GOMODCACHE="$temporary/modcache" GOBIN="$temporary/bin"
    go mod init resplix.example/consumer
    retry go mod download "$module@$MODULE_VERSION"
    while IFS= read -r package; do
      go get "$package@$MODULE_VERSION"
      go build "$package"
    done < <(public_packages)
    if [[ "$MODULE_DIR" == deploy/operator ]]; then
      go install "$module@$MODULE_VERSION"
    fi
    printf 'Go module proxy and consumer checks passed for `%s@%s`.\n' "$module" "$MODULE_VERSION" >> "${GITHUB_STEP_SUMMARY:-/dev/stdout}"
    ;;
  pkgsite)
    status=0
    while IFS= read -r package; do
      url="https://pkg.go.dev/$module@$MODULE_VERSION${package#"$module"}"
      if retry check_pkgsite "$url"; then
        printf -- '- [%s@%s](%s)\n' "$package" "$MODULE_VERSION" "$url" >> "${GITHUB_STEP_SUMMARY:-/dev/stdout}"
      else
        printf -- '- Awaiting pkg.go.dev indexing for [%s@%s](%s). Rerun this workflow to retry.\n' "$package" "$MODULE_VERSION" "$url" >> "${GITHUB_STEP_SUMMARY:-/dev/stdout}"
        status=1
      fi
    done < <(public_packages)
    exit "$status"
    ;;
  *) echo "Unknown release step: $step" >&2; exit 1 ;;
esac

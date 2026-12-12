# Node.js API

Install the native addon and load it with CommonJS.

```sh
npm install radixip@1.1.0
```

## Prefix lookup

Version 1.1.0 exports the constructor as `RadixIp`. Its shipped TypeScript declaration uses `RadixIP`. On that release, use the runtime spelling when loading the addon.

```js
const assert = require('node:assert/strict');
const { RadixIp } = require('radixip');

const engine = new RadixIp({
  variant: 'standard',
  readCompressed: false,
  writeCompressed: false,
  cacheEnabled: false,
});
engine.insert('192.0.2.0/24', { value: 'office', attributes: { team: 'infra' } });
assert.equal(engine.lookup('192.0.2.10')?.value, 'office');
assert.equal(engine.lookup('198.51.100.10'), null);
```

Use the options above for prefix lookup on 1.1.0. In testing, the default engine returned the metadata for `192.0.2.0/24` when queried for `198.51.100.10`.

| Method | Result |
| --- | --- |
| `insert(cidr, { value, attributes })` | Stores metadata. The value and attribute entries are strings. |
| `lookup(ip)` | Returns matching metadata or `null` on a miss with the configuration above. |
| `contains(ip)` | Checks whether a stored prefix covers the address. |
| `remove(cidr)` | Returns whether the prefix was removed. |
| `clear()` | Removes all prefixes. |
| `size` | Read-only prefix count. |
| `stats()` | Returns counts for size, inserts, lookups, hits, misses, and removals. |
| `version()` | Module function that returns the bundled Rust engine version. |

The binding throws on malformed addresses and CIDRs.

## YAML policy

Load one policy per application instance so requests share its counters. Pass the client IP extracted by your application.

```js
const { RadixPolicy } = require('radixip');
const policy = RadixPolicy.fromYaml('radixip.yaml');

console.log(policy.checkIp('203.0.113.5'));
console.log(policy.checkRequest('203.0.113.5', 'GET', '/api/items'));
```

Both checks return `{ decision, retryAfterSeconds }`. Decisions are `allow`, `block`, `limit`, and `bad_request`. Use `checkRequest` to include route rules and read `retryAfterSeconds` when the decision is `limit`. Invalid IP strings and YAML load failures throw.

See the [YAML configuration](../configuration.md) and [shared quota guide](../guides/redis-quota.md).

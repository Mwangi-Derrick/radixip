# Node.js API

Install the native addon and load it with CommonJS.

```sh
npm install radixip@1.1.1
```

## Prefix lookup

The addon exports the constructor as `RadixIp`. The shipped TypeScript declaration uses `RadixIP`. Use the runtime spelling when loading the addon.

```js
const assert = require('node:assert/strict');
const { RadixIp } = require('radixip');

const engine = new RadixIp();
engine.insert('192.0.2.0/24', { value: 'office', attributes: { team: 'infra' } });
assert.equal(engine.lookup('192.0.2.10')?.value, 'office');
assert.equal(engine.lookup('198.51.100.10'), null);
```

Upgrade to 1.1.1 for the IPv4 CIDR lookup fix. The default engine in 1.1.0 could return matches outside the stored prefix.

| Method | Result |
| --- | --- |
| `insert(cidr, { value, attributes })` | Stores metadata. The value and attribute entries are strings. |
| `lookup(ip)` | Returns matching metadata or `null` on a miss. |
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

const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');

const packageDir = path.resolve(process.argv[2]);
const { RadixPolicy } = require(packageDir);
assert.equal(require(path.join(packageDir, "package.json")).version, process.argv[3]);
const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'radixip-node-'));
try {
  for (const algorithm of [
    'token_bucket', 'leaky_bucket', 'fixed_window_counter',
    'sliding_window_log', 'sliding_window_counter',
  ]) {
    const config = path.join(dir, `${algorithm}.yaml`);
    fs.writeFileSync(config, `radixip:
  rate_limit:
    enabled: true
    algorithm: ${algorithm}
    capacity: 1
    refill_rate: 1
    window_seconds: 60
`);
    const policy = RadixPolicy.fromYaml(config);
    assert.equal(policy.checkIp('203.0.113.5').decision, 'allow', algorithm);
    assert.equal(policy.checkIp('203.0.113.5').decision, 'limit', algorithm);
  }
} finally {
  fs.rmSync(dir, { recursive: true, force: true });
}
console.log('Node package configuration and five rate limit algorithms passed');

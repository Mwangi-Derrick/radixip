# RadixIP WebAssembly playground engine

The `radixip-wasm-playground` package provides the RadixIP compressed Rust trie
for browser demonstrations. It is not a server-side policy or security
boundary. Use the native RadixIP engine for production request enforcement.

```js
import init, { PlaygroundEngine } from 'radixip-wasm-playground';

await init();
const engine = new PlaygroundEngine();
engine.insert('192.0.2.0/24', 'Allow');
engine.insert('192.0.2.128/25', 'Rate limit');
console.log(JSON.parse(engine.lookup('192.0.2.150')));
```

The package is built from the `radixip_rs` engine without its default Redis and
host information features. The npm version follows the core Rust engine
version. Its generated WebAssembly file is a static asset and can be served
from a CDN or static site host.

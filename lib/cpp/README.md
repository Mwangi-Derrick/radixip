# RadixIP for C and C++

The [C and C++ release](https://github.com/Mwangi-Derrick/radixip/releases/tag/c-lib-v1.3.1) includes two shared libraries for Linux and macOS on x86-64 and ARM64, and Windows on x86-64.

| Use case | Header | Linker name |
| --- | --- | --- |
| CIDR lookup in C | `radixip.h` | `radixip` |
| CIDR lookup with a C++17 RAII wrapper | `RadixEngine.hpp` | `radixip` |
| YAML policy and per-IP rate limiting in C or C++ | `radixip_policy.h` | `radixip_policy_ffi` |

On Linux and macOS, save the downloaded libraries under their standard linker names, such as `libradixip.so` and `libradixip_policy_ffi.so` on Linux. On Windows, link against the matching `.lib` and put the DLL beside the executable.

Build from source at the repository root with Cargo.

```bash
cargo build --locked --release -p radixip_rs -p radixip-policy-ffi --features radixip_rs/ffi
```

## Look up an IP address in C++

```cpp
#include "RadixEngine.hpp"

int main() {
    radixip::Engine engine;
    engine.insert("203.0.113.0/24", {}, "allow");
    return engine.lookup("203.0.113.5").has_value() ? 0 : 1;
}
```

On Linux, compile and run the example from the repository root.

```bash
c++ -std=c++17 -Ilib/cpp/include demo.cpp -Ltarget/release -lradixip -o demo
LD_LIBRARY_PATH="$PWD/target/release" ./demo
```

## Apply a policy in C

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

Compile with `-Ilib/rust/ffi -Ltarget/release -lradixip_policy_ffi`. Keep the handle for the lifetime of the application or policy so the limiter retains its in-process counters. IPv4 uses family `4` and the first four bytes. IPv6 uses family `6` and all sixteen bytes.

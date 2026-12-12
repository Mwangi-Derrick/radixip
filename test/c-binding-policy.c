#include "radixip.h"
#include "radixip_policy.h"

#include <assert.h>

int main(int argc, char **argv) {
    RadixEngineHandle *engine = radix_engine_new();
    assert(engine != NULL);
    assert(radix_engine_insert(engine, "203.0.113.0/24", "{}") == 0);
    assert(radix_engine_contains(engine, "203.0.113.5"));
    assert(!radix_engine_contains(engine, "198.51.100.10"));
    radix_engine_free(engine);

    assert(argc > 1);
    for (int i = 1; i < argc; i++) {
        int error = -1;
        RadixPolicyHandle *policy = radix_policy_new_from_yaml(argv[i], &error);
        assert(policy != NULL && error == 0);
        RadixIpValue ip = { .family = 4, .bytes = {203, 0, 113, 5} };
        RadixPolicyResult result;
        assert(radix_policy_check(policy, &ip, &result) == 0);
        assert(result.decision == RADIX_POLICY_ALLOW);
        assert(radix_policy_check(policy, &ip, &result) == 0);
        assert(result.decision == RADIX_POLICY_LIMIT);
        radix_policy_free(policy);
    }
    return 0;
}

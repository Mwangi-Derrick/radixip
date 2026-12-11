package radixipgrpc

import (
	"context"
	"net"
	"os"
	"strings"
	"testing"

	"github.com/Mwangi-Derrick/radixip/lib/go/config"
)

func TestRedisQuotaParity(t *testing.T) {
	address, namespace := os.Getenv("RADIXIP_TEST_REDIS_URL"), os.Getenv("RADIXIP_TEST_NAMESPACE")
	if address == "" || namespace == "" {
		t.Skip("requires the disposable Redis quota fixture")
	}
	var limiter *RedisLimiter
	var err error
	if seeds := os.Getenv("RADIXIP_TEST_SENTINELS"); seeds != "" {
		limiter, err = NewRedisSentinelLimiter(address, namespace, "quota", strings.Split(seeds, ","), "", "")
	} else {
		limiter, err = NewRedisLimiter(address, namespace)
	}
	if err != nil {
		t.Fatal(err)
	}
	defer limiter.Close()
	rule := config.RateLimitConfig{
		Algorithm: "fixed_window_counter", Capacity: 2, RefillRate: 10,
		WindowSeconds: 86400, TTLSeconds: 60, MaxBuckets: 20,
		BucketMode: config.BucketKeyMode{Mode: "both", DepthV4: 24, DepthV6: 64},
	}
	allow := func(policy, address string, expected bool) {
		t.Helper()
		actual, err := limiter.Allow(context.Background(), policy, rule, net.ParseIP(address))
		if err != nil || actual != expected {
			t.Fatalf("allow %s/%s = %v, %v, want %v", policy, address, actual, err, expected)
		}
	}
	switch os.Getenv("RADIXIP_TEST_QUOTA_PHASE") {
	case "go-first":
		allow("go-first", "198.51.100.1", true)
		allow("go-first", "198.51.100.1", true)
		rule.BucketMode = config.BucketKeyMode{Mode: "ip"}
		limiter.EnableReservations()
		for range 2 {
			allow("reserved-go", "198.51.100.1", true)
		}
	case "go-last":
		allow("rust-first", "198.51.100.2", false)
		allow("rust-first", "198.51.101.2", true)
		rule.BucketMode = config.BucketKeyMode{Mode: "ip"}
		allow("reserved-rust", "198.51.100.1", false)
	default:
		t.Fatal("unknown parity phase")
	}
}

func TestGrantBoundAndWindow(t *testing.T) {
	rule := config.RateLimitConfig{Algorithm: "fixed_window_counter", Capacity: 10, WindowSeconds: 1}
	var state quotaState
	now := int64(9999)
	first, expires := reserveQuota(&state, rule, now)
	second, _ := reserveQuota(&state, rule, now)
	third, _ := reserveQuota(&state, rule, now)
	if first != 8 || second != 2 || third != 0 || expires != 10000 {
		t.Fatalf("unexpected grants %d %d %d expiring at %d", first, second, third, expires)
	}
}

func TestQuotaTransitionBoundaries(t *testing.T) {
	for _, algorithm := range []string{
		"token_bucket", "leaky_bucket", "fixed_window_counter", "sliding_window_log", "sliding_window_counter",
	} {
		t.Run(algorithm, func(t *testing.T) {
			rule := config.RateLimitConfig{Algorithm: algorithm, Capacity: 2, RefillRate: 1, WindowSeconds: 1}
			var state quotaState
			for _, step := range []struct {
				at       int64
				expected bool
			}{{2000, true}, {2000, true}, {2000, false}, {3000, algorithm != "sliding_window_counter"}, {4000, true}} {
				if allow := applyQuota(&state, rule, step.at, 1); allow != step.expected {
					t.Errorf("%s at %d: got %v, want %v", algorithm, step.at, allow, step.expected)
				}
			}
		})
	}
}

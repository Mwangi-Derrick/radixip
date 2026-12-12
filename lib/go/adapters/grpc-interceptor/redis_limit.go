package radixipgrpc

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/Mwangi-Derrick/radixip/lib/go/config"
	"github.com/redis/go-redis/v9"
)

// RedisLimiter coordinates admission with other sidecars using ordinary Redis commands.
type RedisLimiter struct {
	client    *redis.Client
	namespace string
	reserved  bool
	leases    sync.Mutex
	local     map[string]localQuota
}

// NewRedisLimiter constructs a coordinator. It uses no Redis scripting commands.
func NewRedisLimiter(address, namespace string) (*RedisLimiter, error) {
	opts, err := redis.ParseURL(address)
	if err != nil {
		return nil, errors.New("invalid rate-limit Redis URL")
	}
	if namespace == "" || strings.ContainsAny(namespace, ":/{}") {
		return nil, errors.New("invalid rate-limit Redis namespace")
	}
	opts.MaxRetries = -1
	opts.DialTimeout = time.Second
	opts.ReadTimeout = time.Second
	opts.WriteTimeout = time.Second
	opts.ContextTimeoutEnabled = true
	return &RedisLimiter{client: redis.NewClient(opts), namespace: namespace}, nil
}

// NewRedisSentinelLimiter connects to a Sentinel-managed quota primary.
func NewRedisSentinelLimiter(address, namespace, master string, seeds []string, user, password string) (*RedisLimiter, error) {
	if namespace == "" || strings.ContainsAny(namespace, ":/{}") || master == "" || len(seeds) == 0 {
		return nil, errors.New("Sentinel quota requires a namespace, master, and seed addresses")
	}
	opts, err := redis.ParseURL(address)
	if err != nil {
		return nil, errors.New("invalid rate-limit Redis URL")
	}
	for _, seed := range seeds {
		if _, _, err := net.SplitHostPort(seed); err != nil {
			return nil, errors.New("invalid Sentinel host:port")
		}
	}
	client := redis.NewFailoverClient(&redis.FailoverOptions{
		MasterName: master, SentinelAddrs: seeds, SentinelUsername: user, SentinelPassword: password,
		Username: opts.Username, Password: opts.Password, DB: opts.DB, TLSConfig: opts.TLSConfig,
		MaxRetries: -1, DialTimeout: time.Second, ReadTimeout: time.Second, WriteTimeout: time.Second,
		ContextTimeoutEnabled: true,
	})
	return &RedisLimiter{client: client, namespace: namespace}, nil
}

// EnableReservations selects expiring Redis grants for token and fixed-window quotas.
func (l *RedisLimiter) EnableReservations() {
	l.reserved = true
	l.local = make(map[string]localQuota)
}

type lease struct {
	Expires int64 `json:"expires"`
	Count   int64 `json:"count"`
}

type localQuota struct {
	until     time.Time
	remaining int64
	refilling bool
}

func (l *RedisLimiter) Close() error { return l.client.Close() }

type quotaState struct {
	Leases   []lease `json:"leases"`
	Last     int64   `json:"last"`
	Balance  int64   `json:"balance"`
	Window   int64   `json:"window"`
	Current  int64   `json:"current"`
	Previous int64   `json:"previous"`
	Log      []int64 `json:"log"`
}

func sharedKeys(namespace, policy string, ip net.IP, rule config.RateLimitConfig) ([]string, error) {
	if rule.BucketMode.Mode != "" && rule.BucketMode.Mode != "ip" &&
		rule.BucketMode.Mode != "subnet" && rule.BucketMode.Mode != "both" {
		return nil, errors.New("unsupported shared bucket mode")
	}
	if ip.To4() != nil {
		ip = ip.To4()
	}
	if ip == nil {
		return nil, errors.New("missing client IP")
	}
	mode := rule.BucketMode.Mode
	v4, v6 := rule.BucketMode.DepthV4, rule.BucketMode.DepthV6
	if mode == "" || mode == "ip" {
		mode, v4, v6 = "ip", 0, 0
	}
	prefix := fmt.Sprintf("radixip:quota:v1:%s:%s:%s:%d:%d:%d:%s:%d:%d:", namespace,
		hex.EncodeToString([]byte(policy)), rule.Algorithm, rule.Capacity, rule.RefillRate, rule.WindowSeconds,
		mode, v4, v6)
	exact := prefix + "ip:" + ip.String()
	if rule.BucketMode.Mode == "" || rule.BucketMode.Mode == "ip" {
		return []string{exact}, nil
	}
	depth := int(rule.BucketMode.DepthV6)
	if len(ip) == net.IPv4len {
		depth = int(rule.BucketMode.DepthV4)
	}
	mask := net.CIDRMask(depth, len(ip)*8)
	if mask == nil {
		return nil, errors.New("invalid shared quota subnet depth")
	}
	subnet := fmt.Sprintf("%ssubnet:%s/%d", prefix, ip.Mask(mask), depth)
	if rule.BucketMode.Mode == "both" {
		return []string{exact, subnet}, nil
	}
	return []string{subnet}, nil
}

func validateSharedRule(rule config.RateLimitConfig) error {
	if rule.Capacity == 0 || rule.Capacity > math.MaxUint32 || rule.RefillRate > math.MaxUint32 {
		return errors.New("shared quota capacity and refill must fit uint32")
	}
	switch rule.Algorithm {
	case "token_bucket", "leaky_bucket":
		if rule.RefillRate == 0 {
			return errors.New("shared bucket refill must be positive")
		}
	case "sliding_window_log":
		if rule.WindowSeconds == 0 || rule.Capacity > math.MaxUint16 {
			return errors.New("shared sliding log requires a window and capacity up to 65535")
		}
	case "fixed_window_counter", "sliding_window_counter":
		if rule.WindowSeconds == 0 || rule.WindowSeconds > 86400 || rule.Capacity > math.MaxUint16 {
			return errors.New("shared window requires a window up to 86400 seconds and capacity up to 65535")
		}
	default:
		return errors.New("unsupported shared quota algorithm")
	}
	return nil
}

// applyQuota charges an admission against a snapshot. Redis owns the clock,
// and the same integer-millisecond transitions are used by the Rust sidecar.
func applyQuota(state *quotaState, rule config.RateLimitConfig, now, cost int64) bool {
	now = max(now, state.Last)
	capacity := int64(rule.Capacity)
	window := int64(rule.WindowSeconds) * 1000
	switch rule.Algorithm {
	case "token_bucket", "leaky_bucket":
		capacity *= 1000
		cost *= 1000
		rate := int64(rule.RefillRate)
		if state.Last == 0 {
			state.Balance = capacity
		} else {
			elapsed := min(now-state.Last, (capacity+rate-1)/rate)
			state.Balance = min(capacity, state.Balance+elapsed*rate)
		}
		if state.Balance < cost {
			return false
		}
		state.Balance -= cost
	case "sliding_window_log":
		start := 0
		for start < len(state.Log) && state.Log[start] <= now-window {
			start++
		}
		if int64(len(state.Log)-start)+cost > capacity {
			return false
		}
		state.Log = append(state.Log[:0], state.Log[start:]...)
		for range cost {
			state.Log = append(state.Log, now)
		}
	default:
		boundary := now - now%window
		if boundary != state.Window {
			state.Previous = 0
			if state.Window == boundary-window {
				state.Previous = state.Current
			}
			state.Window = boundary
			state.Current = 0
		}
		weighted := (state.Current + cost) * window
		if rule.Algorithm == "sliding_window_counter" {
			weighted += state.Previous * (window - now%window)
		}
		if weighted > capacity*window {
			return false
		}
		state.Current += cost
	}
	state.Last = now
	return true
}

func validQuotaState(state quotaState, rule config.RateLimitConfig) bool {
	cap := int64(rule.Capacity)
	if state.Last < 0 || state.Window < 0 || state.Balance < 0 || state.Balance > cap*1000 ||
		state.Current < 0 || state.Current > cap || state.Previous < 0 || state.Previous > cap ||
		int64(len(state.Log)) > cap || len(state.Leases) > 32 {
		return false
	}
	var previous int64
	for _, timestamp := range state.Log {
		if timestamp < previous || timestamp > state.Last {
			return false
		}
		previous = timestamp
	}
	for _, lease := range state.Leases {
		if lease.Expires < 0 || lease.Count < 1 || lease.Count > 8 {
			return false
		}
	}
	return true
}

func quotaTTL(rule config.RateLimitConfig) time.Duration {
	seconds := max(int64(rule.TTLSeconds), int64(rule.WindowSeconds)*2+1)
	if rule.Algorithm == "token_bucket" || rule.Algorithm == "leaky_bucket" {
		seconds = max(seconds, int64(rule.Capacity/rule.RefillRate)+2)
	}
	return time.Duration(seconds) * time.Second
}

// Allow atomically charges all buckets selected by policy and IP.
func (l *RedisLimiter) Allow(ctx context.Context, policy string, rule config.RateLimitConfig, ip net.IP) (bool, error) {
	if err := validateSharedRule(rule); err != nil {
		return false, err
	}
	keys, err := sharedKeys(l.namespace, policy, ip, rule)
	if err != nil {
		return false, err
	}
	if l.reserved {
		if len(keys) != 1 || (rule.Algorithm != "token_bucket" && rule.Algorithm != "fixed_window_counter") {
			return false, errors.New("reservations require a single bucket and token or fixed-window policy")
		}
		return l.allowReserved(ctx, rule, keys[0])
	}
	grant, _, err := l.charge(ctx, rule, keys, false)
	return grant != 0, err
}

func reserveQuota(state *quotaState, rule config.RateLimitConfig, now int64) (int64, int64) {
	now = max(now, state.Last)
	active := state.Leases[:0]
	var outstanding int64
	for _, lease := range state.Leases {
		if lease.Expires > now {
			active = append(active, lease)
			outstanding += lease.Count
		}
	}
	state.Leases = active
	expires := now + 250
	if rule.Algorithm == "fixed_window_counter" {
		window := int64(rule.WindowSeconds) * 1000
		expires = min(expires, now-now%window+window)
	}
	for count := min(8, min(int64(rule.Capacity), 32)-outstanding); count > 0; count-- {
		copy := *state
		if applyQuota(&copy, rule, now, count) {
			*state = copy
			state.Leases = append(state.Leases, lease{Expires: expires, Count: count})
			return count, expires
		}
	}
	return 0, 0
}

func (l *RedisLimiter) allowReserved(ctx context.Context, rule config.RateLimitConfig, key string) (bool, error) {
	l.leases.Lock()
	entry, exists := l.local[key]
	if !exists && uint64(len(l.local)) >= rule.MaxBuckets {
		now := time.Now()
		for key, lease := range l.local {
			if !lease.refilling && !now.Before(lease.until) {
				delete(l.local, key)
			}
		}
		if uint64(len(l.local)) >= rule.MaxBuckets {
			l.leases.Unlock()
			return false, errors.New("local quota cache is full")
		}
	}
	if entry.remaining > 0 && time.Now().Before(entry.until) {
		entry.remaining--
		if entry.remaining == 0 && !entry.refilling {
			entry.refilling = true
			go func() {
				time.Sleep(time.Duration(time.Now().UnixNano()%11) * time.Millisecond)
				_, _ = l.refill(context.Background(), rule, key, false)
			}()
		}
		l.local[key] = entry
		l.leases.Unlock()
		return true, nil
	}
	if entry.refilling {
		l.leases.Unlock()
		return false, errors.New("quota reservation pending")
	}
	entry.refilling = true
	l.local[key] = entry
	l.leases.Unlock()
	return l.refill(ctx, rule, key, true)
}

func (l *RedisLimiter) refill(ctx context.Context, rule config.RateLimitConfig, key string, consume bool) (bool, error) {
	start := time.Now()
	count, ttl, err := l.charge(ctx, rule, []string{key}, true)
	until := start.Add(time.Duration(ttl) * time.Millisecond)
	usable := count > 0 && time.Now().Before(until)
	l.leases.Lock()
	defer l.leases.Unlock()
	if err != nil || !usable {
		delete(l.local, key)
		return false, err
	}
	if consume {
		count--
	}
	l.local[key] = localQuota{until: until, remaining: count}
	return consume, nil
}

func (l *RedisLimiter) charge(ctx context.Context, rule config.RateLimitConfig, keys []string, reserve bool) (int64, int64, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	for range 4 {
		var grant, validity int64
		err := l.client.Watch(ctx, func(tx *redis.Tx) error {
			now, err := tx.Time(ctx).Result()
			if err != nil {
				return err
			}
			states := make([][]byte, len(keys))
			for index, key := range keys {
				var state quotaState
				raw, err := tx.Get(ctx, key).Bytes()
				if err == nil {
					if err := json.Unmarshal(raw, &state); err != nil {
						return err
					}
				} else if err != redis.Nil {
					return err
				}
				if !validQuotaState(state, rule) {
					return errors.New("invalid shared quota state")
				}
				if reserve {
					var expires int64
					grant, expires = reserveQuota(&state, rule, now.UnixMilli())
					if grant == 0 {
						return nil
					}
					validity = min(expires-now.UnixMilli(), 250)
				} else if !applyQuota(&state, rule, now.UnixMilli(), 1) {
					return nil
				}
				states[index], err = json.Marshal(state)
				if err != nil {
					return err
				}
			}
			_, err = tx.TxPipelined(ctx, func(pipe redis.Pipeliner) error {
				for index, key := range keys {
					pipe.Set(ctx, key, states[index], quotaTTL(rule))
				}
				return nil
			})
			if err == nil && !reserve {
				grant = 1
			}
			return err
		}, keys...)
		if !errors.Is(err, redis.TxFailedErr) {
			return grant, validity, err
		}
	}
	return 0, 0, errors.New("shared quota transaction contention")
}

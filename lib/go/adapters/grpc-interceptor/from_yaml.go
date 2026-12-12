package radixipgrpc

// from_yaml.go — hot-reload integration for gRPC via fsnotify.
//
// Usage:
//
//	interceptor, stop, err := radixipgrpc.NewFromYAML("radixip.yaml", engineAdapter)
//	if err != nil { log.Fatal(err) }
//	defer stop()
//	s := grpc.NewServer(
//	    grpc.UnaryInterceptor(interceptor),
//	    grpc.StreamInterceptor(interceptor),
//	)

import (
	"context"
	"log"
	"net"
	"sync/atomic"

	"github.com/Mwangi-Derrick/radixip/lib/go/config"
	"github.com/Mwangi-Derrick/radixip/lib/go/policy"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

// yamlState bundles a config snapshot with the limiter derived from it.
type yamlState struct {
	cfg       *config.RadixIpConfig
	limiter   policy.RateLimiter
	routeTrie *policy.RouteTrieNode
	autoBan   *policy.AutoBanTracker
}

func newYAMLState(cfg *config.RadixIpConfig, eng Engine) *yamlState {
	rl := cfg.RadixIP.RateLimit
	lim := policy.NewConfiguredRateLimiter(rl)
	var rt *policy.RouteTrieNode
	if cfg.RadixIP.RateLimitRoutes.Enabled {
		rt = policy.NewRouteTrie()
		for _, route := range cfg.RadixIP.RateLimitRoutes.Routes {
			if len(route.Methods) == 0 {
				rt.AddRoute(route.Path, "", route.RateLimit)
			}
			for _, method := range route.Methods {
				rt.AddRoute(route.Path, method, route.RateLimit)
			}
		}
	}

	var ban *policy.AutoBanTracker
	if cfg.RadixIP.AutoBan.Enabled {
		if be, ok := eng.(policy.BanEngine); ok {
			ban = policy.NewAutoBanTracker(cfg.RadixIP.AutoBan, be)
		}
	}
	log.Printf("radixipgrpc: (re)built limiter capacity=%d refill=%d/s auto_ban=%v route_trie=%v",
		rl.Capacity, rl.RefillRate, cfg.RadixIP.AutoBan.Enabled, rt != nil)
	return &yamlState{cfg: cfg, limiter: lim, routeTrie: rt, autoBan: ban}
}

// grpcWatcher holds the atomic hot-swap state.
type grpcWatcher struct {
	watcher *config.Watcher
	state   atomic.Pointer[yamlState]
	engine  Engine
	redis   *RedisLimiter
}

func (g *grpcWatcher) allow(ctx context.Context, s *yamlState, path string, ip net.IP) (bool, error) {
	if g.redis != nil {
		rule := s.cfg.RadixIP.RateLimit
		id := "global"
		if s.routeTrie != nil {
			if route, matched, ok := s.routeTrie.MatchConfig(path, "POST"); ok {
				rule, id = matched, route
			}
		}
		allowed, err := g.redis.Allow(ctx, id, rule, ip)
		if err != nil {
			return false, status.Error(codes.Unavailable, "rate-limit backend unavailable")
		}
		return allowed, nil
	}
	key := bucketKey(ip, s.cfg.RadixIP.RateLimit.BucketMode.Mode)
	if s.routeTrie != nil {
		if limiter := s.routeTrie.Match(path, "POST"); limiter != nil {
			return limiter.Allow(key), nil
		}
	}
	return s.limiter.Allow(key), nil
}

func (g *grpcWatcher) denialCode(local int) codes.Code {
	if g.redis != nil {
		return codes.ResourceExhausted
	}
	return statusCodeToGRPC(local)
}

// UnaryInterceptor implements the gRPC unary interceptor for the watcher.
func (g *grpcWatcher) UnaryInterceptor() grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req interface{}, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (interface{}, error) {
		latest := g.watcher.Current()
		s := g.state.Load()

		// Config pointer changed → rebuild limiter.
		if s.cfg != latest {
			next := newYAMLState(latest, g.engine)
			g.state.Store(next)
			s = next
		}

		mwCfg := latest.RadixIP.Middleware
		trusted := parseCIDRs(mwCfg.TrustedProxies)

		ip, err := extractIPFromContext(ctx, trusted)
		if err != nil {
			return nil, status.Errorf(codes.InvalidArgument, "failed to extract IP: %v", err)
		}
		ipStr := ip.String()

		// Blocklist check.
		if latest.RadixIP.Blocklist.Enabled && g.engine != nil {
			if g.engine.Lookup(ipStr) {
				return nil, status.Errorf(
					statusCodeToGRPC(mwCfg.Responses.Blocked),
					"blocked: IP %s is in blocklist",
					ipStr,
				)
			}
		}

		if latest.RadixIP.RateLimit.Enabled && s.limiter != nil {
			allowed, err := g.allow(ctx, s, info.FullMethod, ip)
			if err != nil {
				return nil, err
			}

			if !allowed {
				if s.autoBan != nil && s.autoBan.RecordViolation(ipStr) {
					return nil, status.Errorf(
						statusCodeToGRPC(mwCfg.Responses.Blocked),
						"auto-banned: IP %s exceeded violation threshold",
						ipStr,
					)
				}
				// Add retry-after to response metadata
				if err := grpc.SetHeader(ctx, metadata.Pairs("retry-after", "1")); err != nil {
					// Log but continue
				}
				return nil, status.Errorf(
					g.denialCode(mwCfg.Responses.RateLimited),
					"rate limited: IP %s exceeded rate limit",
					ipStr,
				)
			}
		}

		return handler(ctx, req)
	}
}

// StreamInterceptor implements the gRPC stream interceptor for the watcher.
func (g *grpcWatcher) StreamInterceptor() grpc.StreamServerInterceptor {
	return func(srv interface{}, ss grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		ctx := ss.Context()
		latest := g.watcher.Current()
		s := g.state.Load()

		// Config pointer changed → rebuild limiter.
		if s.cfg != latest {
			next := newYAMLState(latest, g.engine)
			g.state.Store(next)
			s = next
		}

		mwCfg := latest.RadixIP.Middleware
		trusted := parseCIDRs(mwCfg.TrustedProxies)

		ip, err := extractIPFromContext(ctx, trusted)
		if err != nil {
			return status.Errorf(codes.InvalidArgument, "failed to extract IP: %v", err)
		}
		ipStr := ip.String()

		// Blocklist check.
		if latest.RadixIP.Blocklist.Enabled && g.engine != nil {
			if g.engine.Lookup(ipStr) {
				return status.Errorf(
					statusCodeToGRPC(mwCfg.Responses.Blocked),
					"blocked: IP %s is in blocklist",
					ipStr,
				)
			}
		}

		if latest.RadixIP.RateLimit.Enabled && s.limiter != nil {
			allowed, err := g.allow(ctx, s, info.FullMethod, ip)
			if err != nil {
				return err
			}

			if !allowed {
				if s.autoBan != nil && s.autoBan.RecordViolation(ipStr) {
					return status.Errorf(
						statusCodeToGRPC(mwCfg.Responses.Blocked),
						"auto-banned: IP %s exceeded violation threshold",
						ipStr,
					)
				}
				// Add retry-after to response metadata
				if err := grpc.SetHeader(ctx, metadata.Pairs("retry-after", "1")); err != nil {
					// Log but continue
				}
				return status.Errorf(
					g.denialCode(mwCfg.Responses.RateLimited),
					"rate limited: IP %s exceeded rate limit",
					ipStr,
				)
			}
		}

		return handler(srv, ss)
	}
}

// NewFromYAML creates a hot-reloading gRPC interceptor from a YAML config file.
//
// The engine adapter is passed separately because the ART tree state (blocklist
// data) is managed outside the config lifecycle. Only rate-limit parameters and
// interceptor options are hot-swapped when the file changes.
//
// stop() must be called on server shutdown to release fsnotify resources.
//
// Returns a unary interceptor, stream interceptor, and a stop function.
func NewFromYAML(path string, engine Engine) (grpc.UnaryServerInterceptor, grpc.StreamServerInterceptor, func(), error) {
	return NewFromYAMLWithRedis(path, engine, nil)
}

// NewFromYAMLWithRedis optionally coordinates policy admissions with Redis.
func NewFromYAMLWithRedis(path string, engine Engine, shared *RedisLimiter) (grpc.UnaryServerInterceptor, grpc.StreamServerInterceptor, func(), error) {
	w, err := config.NewWatcher(path)
	if err != nil {
		return nil, nil, nil, err
	}

	gw := &grpcWatcher{watcher: w, engine: engine, redis: shared}
	gw.state.Store(newYAMLState(w.Current(), engine))

	return gw.UnaryInterceptor(), gw.StreamInterceptor(), w.Stop, nil
}

// Alternative: Combined interceptor that returns a single interceptor that works
// for both unary and stream methods. This is useful if you want to use the same
// interceptor for both types.
type CombinedInterceptor interface {
	UnaryInterceptor() grpc.UnaryServerInterceptor
	StreamInterceptor() grpc.StreamServerInterceptor
}

// NewCombinedFromYAML returns a CombinedInterceptor interface that provides
// both unary and stream interceptors from the same YAML config.
func NewCombinedFromYAML(path string, engine Engine) (CombinedInterceptor, func(), error) {
	w, err := config.NewWatcher(path)
	if err != nil {
		return nil, nil, err
	}

	gw := &grpcWatcher{watcher: w, engine: engine}
	gw.state.Store(newYAMLState(w.Current(), engine))

	return gw, w.Stop, nil
}

// // Helper function to convert HTTP status to gRPC status code.
// func statusCodeToGRPC(httpStatus int) codes.Code {
// 	switch httpStatus {
// 	case 403:
// 		return codes.PermissionDenied
// 	case 429:
// 		return codes.ResourceExhausted
// 	case 400:
// 		return codes.InvalidArgument
// 	default:
// 		return codes.Unknown
// 	}
// }

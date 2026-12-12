package main

import (
	"context"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	radixipgrpc "github.com/Mwangi-Derrick/radixip/lib/go/adapters/grpc-interceptor"
	radixipconfig "github.com/Mwangi-Derrick/radixip/lib/go/config"
	radixip "github.com/Mwangi-Derrick/radixip/lib/go/engine"
	radixipxdp "github.com/Mwangi-Derrick/radixip/lib/go/xdp"
	pb "github.com/Mwangi-Derrick/radixip/proto/radixip/v1"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/redis/go-redis/v9"
	"google.golang.org/grpc"
)

type EngineAdapter struct {
	inner *radixip.EngineWrapper
}

func (a *EngineAdapter) Lookup(ipStr string) bool {
	ip := net.ParseIP(ipStr)
	if ip == nil {
		return false
	}
	return a.inner.Lookup(ip) != nil
}

var (
	lookupsTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "radixip_lookups_total",
			Help: "Total number of IP lookups performed",
		},
		[]string{"result"},
	)
	insertsTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "radixip_inserts_total",
			Help: "Total number of prefix insertions",
		},
		[]string{"status"},
	)
	removalsTotal = prometheus.NewCounter(
		prometheus.CounterOpts{
			Name: "radixip_removals_total",
			Help: "Total number of prefix removals",
		},
	)
	lookupDuration = prometheus.NewHistogram(
		prometheus.HistogramOpts{
			Name:    "radixip_lookup_duration_seconds",
			Help:    "Duration of IP lookup requests in seconds",
			Buckets: prometheus.DefBuckets,
		},
	)
	activeRoutes = prometheus.NewGauge(
		prometheus.GaugeOpts{
			Name: "radixip_active_routes",
			Help: "Current total number of active routes in tree",
		},
	)
)

func init() {
	prometheus.MustRegister(lookupsTotal)
	prometheus.MustRegister(insertsTotal)
	prometheus.MustRegister(removalsTotal)
	prometheus.MustRegister(lookupDuration)
	prometheus.MustRegister(activeRoutes)
}

type server struct {
	pb.UnimplementedRadixServiceServer
	engine *radixip.EngineWrapper
}

func newServer() *server {
	engine := radixip.NewEngineWrapperWithTree(radixip.EngineStandard, radixip.AtomicRadixNode, true)
	return &server{engine: engine}
}

func startXDP(cfg *radixipconfig.RadixIpConfig) func() {
	if cfg == nil || !cfg.RadixIP.XDP.Enabled {
		return func() {}
	}

	xdpConfig := cfg.RadixIP.XDP
	redisURL := os.Getenv("RADIXIP_XDP_REDIS_URL")
	if redisURL == "" {
		redisURL = os.Getenv("RADIXIP_REDIS_URL")
	}
	if redisURL == "" {
		redisURL = os.Getenv("REDIS_URL")
	}
	if redisURL == "" {
		redisURL = xdpConfig.Redis.URL
	}
	redisOptions, err := redis.ParseURL(redisURL)
	if err != nil {
		log.Printf("XDP disabled: invalid Redis URL: %v", err)
		return func() {}
	}
	redisOptions.DialTimeout = 5 * time.Second
	redisOptions.ReadTimeout = 5 * time.Second
	redisClient := redis.NewClient(redisOptions)

	neverBlock := make([]netip.Prefix, 0, len(xdpConfig.NeverBlock))
	for _, value := range xdpConfig.NeverBlock {
		prefix, err := netip.ParsePrefix(value)
		if err != nil {
			log.Printf("XDP disabled: invalid never_block prefix %q: %v", value, err)
			_ = redisClient.Close()
			return func() {}
		}
		neverBlock = append(neverBlock, prefix)
	}

	loader, err := radixipxdp.Load(radixipxdp.Config{
		Iface:      xdpConfig.Interface,
		DriverMode: xdpConfig.Mode == "drv",
		AutoMode:   xdpConfig.Mode == "auto" || xdpConfig.Mode == "drv",
		PinDir:     xdpConfig.PinDir,
		MinV4:      xdpConfig.MinV4,
		MinV6:      xdpConfig.MinV6,
		NeverBlock: neverBlock,
	})
	if err != nil {
		log.Printf("XDP unavailable; continuing with userspace filtering: %v", err)
		_ = redisClient.Close()
		return func() {}
	}

	ctx, cancel := context.WithCancel(context.Background())
	bridge := &radixipxdp.Bridge{
		Redis:       redisClient,
		Loader:      loader,
		Channel:     xdpConfig.Redis.Channel,
		SnapshotKey: xdpConfig.Redis.SnapshotKey,
	}
	seeded, seedErr := bridge.Start(ctx)
	if seedErr != nil {
		log.Printf("XDP blocklist seed failed: %v", seedErr)
		if xdpConfig.FailClosed {
			cancel()
			_ = bridge.Close()
			_ = loader.Close()
			_ = redisClient.Close()
			return func() {}
		}
	}
	if err := loader.Attach(); err != nil {
		log.Printf("XDP attach failed; continuing with userspace filtering: %v", err)
		cancel()
		_ = bridge.Close()
		_ = loader.Close()
		_ = redisClient.Close()
		return func() {}
	}
	if loader.FellBack {
		log.Printf("XDP attached on %s in generic (SKB) mode (driver mode unsupported by NIC); seeded %d blocklist prefixes", xdpConfig.Interface, seeded)
	} else {
		log.Printf("XDP attached on %s (%s); seeded %d blocklist prefixes", xdpConfig.Interface, loader.AttachedMode, seeded)
	}

	bridgeDone := make(chan struct{})
	go func() {
		defer close(bridgeDone)
		if err := bridge.Run(ctx); err != nil && ctx.Err() == nil {
			log.Printf("XDP Redis bridge stopped: %v", err)
		}
	}()

	return func() {
		cancel()
		<-bridgeDone
		_ = bridge.Close()
		if err := loader.Close(); err != nil {
			log.Printf("XDP cleanup error: %v", err)
		}
		_ = redisClient.Close()
	}
}

func (s *server) Insert(ctx context.Context, req *pb.InsertRequest) (*pb.InsertResponse, error) {
	_, ipnet, err := net.ParseCIDR(req.Prefix)
	if err != nil {
		insertsTotal.WithLabelValues("error").Inc()
		return &pb.InsertResponse{Success: false, ErrorMessage: err.Error()}, nil
	}

	var meta radixip.Metadata
	if req.Metadata != nil {
		meta.Value = req.Metadata.Value
		if req.Metadata.Attributes != nil {
			meta.Attributes = req.Metadata.Attributes
		}
	}

	err = s.engine.Insert(ipnet, meta)
	if err != nil {
		insertsTotal.WithLabelValues("error").Inc()
		return &pb.InsertResponse{Success: false, ErrorMessage: err.Error()}, nil
	}

	insertsTotal.WithLabelValues("success").Inc()
	activeRoutes.Set(float64(s.engine.Size()))
	return &pb.InsertResponse{Success: true, IsNew: true}, nil
}

func (s *server) Lookup(ctx context.Context, req *pb.LookupRequest) (*pb.LookupResponse, error) {
	start := time.Now()
	defer func() {
		lookupDuration.Observe(time.Since(start).Seconds())
	}()

	ip := net.ParseIP(req.Ip)
	if ip == nil {
		lookupsTotal.WithLabelValues("invalid").Inc()
		return &pb.LookupResponse{Found: false}, nil
	}

	result := s.engine.Lookup(ip)
	if result == nil {
		lookupsTotal.WithLabelValues("miss").Inc()
		return &pb.LookupResponse{Found: false}, nil
	}

	lookupsTotal.WithLabelValues("hit").Inc()
	return &pb.LookupResponse{
		Found: true,
		Metadata: &pb.Metadata{
			Value:      result.Value,
			Attributes: result.Attributes,
		},
	}, nil
}

func (s *server) Remove(ctx context.Context, req *pb.RemoveRequest) (*pb.RemoveResponse, error) {
	_, ipnet, err := net.ParseCIDR(req.Prefix)
	if err != nil {
		return &pb.RemoveResponse{Found: false}, nil
	}

	removed := s.engine.Remove(ipnet)
	if removed == nil {
		return &pb.RemoveResponse{Found: false}, nil
	}

	removalsTotal.Inc()
	activeRoutes.Set(float64(s.engine.Size()))
	return &pb.RemoveResponse{
		Found: true,
		Metadata: &pb.Metadata{
			Value:      removed.Value,
			Attributes: removed.Attributes,
		},
	}, nil
}

func (s *server) Contains(ctx context.Context, req *pb.ContainsRequest) (*pb.ContainsResponse, error) {
	_, ipnet, err := net.ParseCIDR(req.Prefix)
	if err != nil {
		return &pb.ContainsResponse{Contains: false}, nil
	}
	return &pb.ContainsResponse{Contains: s.engine.Contains(ipnet)}, nil
}

func (s *server) Clear(ctx context.Context, req *pb.ClearRequest) (*pb.ClearResponse, error) {
	s.engine.Clear()
	activeRoutes.Set(0)
	return &pb.ClearResponse{Success: true}, nil
}

func (s *server) GetStats(ctx context.Context, req *pb.StatsRequest) (*pb.StatsResponse, error) {
	stats := s.engine.Stats()
	return &pb.StatsResponse{
		Inserts:  int64(stats.Inserts),
		Lookups:  int64(stats.Lookups),
		Hits:     int64(stats.Hits),
		Misses:   int64(stats.Misses),
		Removals: int64(stats.Removals),
		Size:     int64(stats.Size),
	}, nil
}

func (s *server) StreamInsert(stream pb.RadixService_StreamInsertServer) error {
	var count uint64
	for {
		req, err := stream.Recv()
		if err == io.EOF {
			return stream.SendAndClose(&pb.StreamInsertResponse{InsertedCount: count})
		}
		if err != nil {
			return err
		}
		_, ipnet, parseErr := net.ParseCIDR(req.Prefix)
		if parseErr == nil {
			var meta radixip.Metadata
			if req.Metadata != nil {
				meta.Value = req.Metadata.Value
				meta.Attributes = req.Metadata.Attributes
			}
			if err := s.engine.Insert(ipnet, meta); err == nil {
				count++
			}
		}
	}
}

func main() {
	grpcPort := os.Getenv("GRPC_PORT")
	if grpcPort == "" {
		grpcPort = "50051"
	}
	metricsPort := os.Getenv("METRICS_PORT")
	if metricsPort == "" {
		metricsPort = "9090"
	}

	// Start Prometheus HTTP Metrics Server
	go func() {
		http.Handle("/metrics", promhttp.Handler())
		log.Printf("[Go gRPC Server] Metrics endpoint listening on :%s/metrics\n", metricsPort)
		if err := http.ListenAndServe(":"+metricsPort, nil); err != nil {
			log.Fatalf("Metrics server failed: %v", err)
		}
	}()

	// Start gRPC Server
	lis, err := net.Listen("tcp", ":"+grpcPort)
	if err != nil {
		log.Fatalf("Failed to listen on port %s: %v", grpcPort, err)
	}

	configPath := os.Getenv("RADIXIP_CONFIG")
	if configPath == "" {
		configPath = os.Getenv("CONFIG_PATH")
	}
	if configPath == "" {
		configPath = "radixip.yaml"
	}

	var sidecarConfig *radixipconfig.RadixIpConfig
	if _, err := os.Stat(configPath); err == nil {
		loaded, loadErr := radixipconfig.LoadFromFile(configPath)
		if loadErr != nil {
			log.Printf("⚠️ Failed to load RadixIP config from %s: %v", configPath, loadErr)
		} else {
			sidecarConfig = loaded
		}
	}
	xdpStop := startXDP(sidecarConfig)

	srv := newServer()

	var shared *radixipgrpc.RedisLimiter
	if os.Getenv("RADIXIP_RATE_LIMIT_REDIS_URL") == "" && (os.Getenv("RADIXIP_RATE_LIMIT_MODE") != "" || os.Getenv("RADIXIP_RATE_LIMIT_SENTINELS") != "") {
		log.Fatal("distributed quota options require RADIXIP_RATE_LIMIT_REDIS_URL")
	}
	if address := os.Getenv("RADIXIP_RATE_LIMIT_REDIS_URL"); address != "" {
		namespace := os.Getenv("RADIXIP_RATE_LIMIT_NAMESPACE")
		if namespace == "" {
			log.Fatal("distributed quota requires RADIXIP_RATE_LIMIT_NAMESPACE")
		}
		if mode := os.Getenv("RADIXIP_RATE_LIMIT_MODE"); mode != "" && mode != "atomic" && mode != "reserved" {
			log.Fatal("invalid RADIXIP_RATE_LIMIT_MODE")
		}
		if sidecarConfig == nil {
			log.Fatal("distributed quota requires a valid policy config")
		}
		var err error
		if seeds := os.Getenv("RADIXIP_RATE_LIMIT_SENTINELS"); seeds != "" {
			shared, err = radixipgrpc.NewRedisSentinelLimiter(address, namespace,
				os.Getenv("RADIXIP_RATE_LIMIT_SENTINEL_MASTER"), strings.Split(seeds, ","),
				os.Getenv("RADIXIP_RATE_LIMIT_SENTINEL_USERNAME"), os.Getenv("RADIXIP_RATE_LIMIT_SENTINEL_PASSWORD"))
		} else {
			shared, err = radixipgrpc.NewRedisLimiter(address, namespace)
		}
		if err != nil {
			log.Fatal(err)
		}
		if os.Getenv("RADIXIP_RATE_LIMIT_MODE") == "reserved" {
			shared.EnableReservations()
		}
		defer shared.Close()
	}
	var serverOpts []grpc.ServerOption
	if _, err := os.Stat(configPath); err == nil {
		u, s, stopWatcher, err := radixipgrpc.NewFromYAMLWithRedis(configPath, &EngineAdapter{inner: srv.engine}, shared)
		if err != nil {
			if shared != nil {
				log.Fatal("could not initialize distributed quota policy")
			}
			log.Printf("⚠️ Failed to initialize RadixIP YAML watcher from %s: %v", configPath, err)
		} else {
			defer stopWatcher()
			log.Printf("🔥 RadixIP policy hot-reloader active watching %s", configPath)
			serverOpts = append(serverOpts, grpc.UnaryInterceptor(u), grpc.StreamInterceptor(s))
		}
	} else {
		log.Printf("ℹ️ Config file %s not found. Running without policy interceptors.", configPath)
	}

	grpcServer := grpc.NewServer(serverOpts...)
	pb.RegisterRadixServiceServer(grpcServer, srv)

	log.Printf("[Go gRPC Server] RadixIP gRPC service listening on :%s\n", grpcPort)

	// Graceful shutdown handling
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)

	go func() {
		if err := grpcServer.Serve(lis); err != nil {
			log.Fatalf("gRPC server error: %v", err)
		}
	}()

	<-stop
	log.Println("[Go gRPC Server] Shutting down gracefully...")
	grpcServer.GracefulStop()
	xdpStop()
	fmt.Println("Server stopped")
}

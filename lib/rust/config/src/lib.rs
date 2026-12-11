//! RadixIP Configuration
//!
//! Provides typed configuration structs for the engine, middleware, blocklist,
//! and rate limiter. Supports loading from a YAML file or constructing
//! programmatically via the builder pattern.
//!
//! # Example (from file)
//! ```no_run
//! use radixip_config::RadixIpConfig;
//!
//! let cfg = RadixIpConfig::from_file("radixip.yaml").unwrap();
//! ```
//!
//! # Example (programmatic)
//! ```
//! use radixip_config::{BucketKeyMode, RateLimitConfig};
//!
//! let cfg = RateLimitConfig::builder()
//!     .capacity(100)
//!     .refill_rate(10)
//!     .bucket_mode(BucketKeyMode::Subnet { depth_v4: 24, depth_v6: 48 })
//!     .build();
//! ```

use serde::{Deserialize, Serialize};
use std::path::Path;
use std::time::Duration;
use thiserror::Error;

// Error

#[derive(Debug, Error)]
pub enum ConfigError {
    #[error("IO error reading config: {0}")]
    Io(#[from] std::io::Error),
    #[error("YAML parse error: {0}")]
    Yaml(#[from] serde_yaml::Error),
    #[error("Validation error: {0}")]
    Validation(String),
}

// Top-level

#[derive(Debug, Clone, Deserialize, Serialize)]
pub struct RadixIpConfig {
    pub radixip: RootConfig,
}

impl RadixIpConfig {
    /// Load from a YAML file path.
    pub fn from_file(path: impl AsRef<Path>) -> Result<Self, ConfigError> {
        let raw = std::fs::read_to_string(path)?;
        let cfg: Self = serde_yaml::from_str(&raw)?;
        cfg.validate()?;
        Ok(cfg)
    }

    /// Use a pre-parsed config directly (library consumers).
    pub fn from_config(config: RootConfig) -> Result<Self, ConfigError> {
        let this = Self { radixip: config };
        this.validate()?;
        Ok(this)
    }

    fn validate(&self) -> Result<(), ConfigError> {
        let rl = &self.radixip.rate_limit;
        let xdp = &self.radixip.xdp;
        if rl.enabled {
            if rl.capacity == 0 {
                return Err(ConfigError::Validation(
                    "rate_limit.capacity must be > 0".into(),
                ));
            }
            if matches!(
                rl.algorithm,
                RateLimitAlgorithm::TokenBucket | RateLimitAlgorithm::LeakyBucket
            ) && rl.refill_rate == 0
            {
                return Err(ConfigError::Validation(
                    "rate_limit.refill_rate must be > 0".into(),
                ));
            }
            if matches!(
                rl.algorithm,
                RateLimitAlgorithm::FixedWindowCounter
                    | RateLimitAlgorithm::SlidingWindowLog
                    | RateLimitAlgorithm::SlidingWindowCounter
            ) && rl.window_seconds == 0
            {
                return Err(ConfigError::Validation(
                    "rate_limit.window_seconds must be > 0".into(),
                ));
            }
            if rl.algorithm == RateLimitAlgorithm::SlidingWindowCounter
                && rl.capacity > u16::MAX as u64
            {
                return Err(ConfigError::Validation(
                    "sliding_window_counter capacity cannot exceed 65535".into(),
                ));
            }
        }
        if xdp.enabled {
            if xdp.interface.is_empty() {
                return Err(ConfigError::Validation(
                    "xdp.interface must be non-empty when xdp.enabled".into(),
                ));
            }
            if xdp.mode != "skb" && xdp.mode != "eth0" && xdp.mode != "auto" {
                return Err(ConfigError::Validation(
                    "xdp.mode must be 'skb', 'eth0', or 'auto'".into(),
                ));
            }
        }
        Ok(())
    }
}

// Root

#[derive(Debug, Clone, Deserialize, Serialize)]
pub struct RootConfig {
    #[serde(default)]
    pub engine: EngineConfig,
    #[serde(default)]
    pub middleware: MiddlewareConfig,
    #[serde(default)]
    pub blocklist: BlocklistConfig,
    #[serde(default)]
    pub xdp: XdpConfig,
    #[serde(default)]
    pub rate_limit: RateLimitConfig,
    #[serde(default)]
    pub metrics: MetricsConfig,
    #[serde(default)]
    pub auto_ban: AutoBanConfig,
    #[serde(default)]
    pub rate_limit_routes: RateLimitRoutesConfig,
}

#[derive(Debug, Clone, Deserialize, Serialize)]
#[serde(default)]
pub struct XdpConfig {
    pub enabled: bool,
    pub interface: String,
    pub mode: String,
    pub pin_dir: String,
    pub fail_closed: bool,
    pub min_v4_prefix: u8,
    pub min_v6_prefix: u8,
    pub never_block: Vec<String>,
    pub redis: XdpRedisConfig,
}

impl Default for XdpConfig {
    fn default() -> Self {
        Self {
            enabled: false,
            interface: "eth0".into(),
            mode: "skb".into(),
            pin_dir: "/sys/fs/bpf/radixip/v1".into(),
            fail_closed: false,
            min_v4_prefix: 8,
            min_v6_prefix: 16,
            never_block: Vec::new(),
            redis: XdpRedisConfig::default(),
        }
    }
}

#[derive(Debug, Clone, Deserialize, Serialize)]
#[serde(default)]
pub struct XdpRedisConfig {
    pub url: String,
    pub channel: String,
    pub snapshot_key: String,
}

impl Default for XdpRedisConfig {
    fn default() -> Self {
        Self {
            url: "redis://127.0.0.1:6379".into(),
            channel: "security:blocklist".into(),
            snapshot_key: "security:blocklist:set".into(),
        }
    }
}

#[cfg(test)]
mod xdp_config_tests {
    use super::RadixIpConfig;

    #[test]
    fn xdp_defaults_and_redis_overrides_deserialize() {
        let config: RadixIpConfig = serde_yaml::from_str(
            "radixip:\n  xdp:\n    enabled: true\n    redis:\n      url: redis://cache.internal:6379\n      channel: security:flagged\n      snapshot_key: security:flagged:set\n",
        )
        .expect("XDP YAML should deserialize");

        let xdp = config.radixip.xdp;
        assert!(xdp.enabled);
        assert_eq!(xdp.interface, "eth0");
        assert_eq!(xdp.mode, "skb");
        assert_eq!(xdp.redis.url, "redis://cache.internal:6379");
        assert_eq!(xdp.redis.channel, "security:flagged");
        assert_eq!(xdp.redis.snapshot_key, "security:flagged:set");
    }
}

// Engine

#[derive(Debug, Clone, Deserialize, Serialize)]
#[serde(default)]
pub struct EngineConfig {
    pub variant: String,      // "concurrent" | "standard" | "lock_free" | "adaptive"
    pub node_variant: String, // "atomic" | "normal" | "padded" | "lock_free"
    pub num_shards: Option<usize>,
    pub cache: CacheConfig,
}

impl Default for EngineConfig {
    fn default() -> Self {
        Self {
            variant: "concurrent".into(),
            node_variant: "atomic".into(),
            num_shards: Some(16),
            cache: CacheConfig::default(),
        }
    }
}

#[derive(Debug, Clone, Deserialize, Serialize)]
#[serde(default)]
pub struct CacheConfig {
    pub enabled: bool,
    pub max_entries: usize,
    pub ttl_seconds: Option<u64>,
}

impl Default for CacheConfig {
    fn default() -> Self {
        Self {
            enabled: true,
            max_entries: 10_000,
            ttl_seconds: Some(3600),
        }
    }
}

// Middleware

#[derive(Debug, Clone, Deserialize, Serialize)]
#[serde(default)]
pub struct MiddlewareConfig {
    /// Which header to extract the real client IP from.
    pub ip_source: IpSource,
    /// CIDRs of trusted reverse proxies (these are stripped from XFF chains).
    pub trusted_proxies: Vec<ipnetwork::IpNetwork>,
    pub responses: ResponseConfig,
}

impl Default for MiddlewareConfig {
    fn default() -> Self {
        Self {
            ip_source: IpSource::XForwardedFor,
            trusted_proxies: vec![],
            responses: ResponseConfig::default(),
        }
    }
}

#[derive(Debug, Clone, Deserialize, Serialize, PartialEq, Eq)]
#[serde(rename_all = "kebab-case")]
pub enum IpSource {
    XForwardedFor,
    XRealIp,
    RemoteAddr,
}

#[derive(Debug, Clone, Deserialize, Serialize)]
#[serde(default)]
pub struct ResponseConfig {
    pub blocked: u16,      // default 403
    pub rate_limited: u16, // default 429
}

impl Default for ResponseConfig {
    fn default() -> Self {
        Self {
            blocked: 403,
            rate_limited: 429,
        }
    }
}

// Blocklist

#[derive(Debug, Clone, Deserialize, Serialize, Default)]
#[serde(default)]
pub struct BlocklistConfig {
    pub enabled: bool,
    pub sources: Vec<BlocklistSource>,
}

#[derive(Debug, Clone, Deserialize, Serialize)]
#[serde(tag = "type", rename_all = "snake_case")]
pub enum BlocklistSource {
    Inline { subnets: Vec<ipnetwork::IpNetwork> },
    File { path: String },
}

// Rate Limiting

#[derive(Debug, Clone, Deserialize, Serialize)]
#[serde(default)]
pub struct RateLimitConfig {
    pub enabled: bool,
    /// Algorithm used by the policy limiter.
    pub algorithm: RateLimitAlgorithm,
    /// How to key buckets: exact IP, subnet prefix, or both.
    pub bucket_mode: BucketKeyMode,
    /// Maximum allowed requests or bucket capacity, depending on algorithm.
    pub capacity: u64,
    /// Token refill rate in tokens per second.
    pub refill_rate: u64,
    /// Maximum simultaneous tracked IPs. Default 1_000_000.
    pub max_buckets: usize,
    /// Evict idle IPs after this many seconds. Default 60.
    pub ttl_seconds: u64,
    /// Window length used by fixed/sliding window algorithms, in seconds.
    pub window_seconds: u64,
}

impl Default for RateLimitConfig {
    fn default() -> Self {
        Self {
            enabled: false,
            algorithm: RateLimitAlgorithm::TokenBucket,
            bucket_mode: BucketKeyMode::Ip,
            capacity: 100,
            refill_rate: 10,
            max_buckets: 1_000_000,
            ttl_seconds: 60,
            window_seconds: 60,
        }
    }
}

impl RateLimitConfig {
    pub fn builder() -> RateLimitConfigBuilder {
        RateLimitConfigBuilder::default()
    }

    pub fn ttl(&self) -> Duration {
        Duration::from_secs(self.ttl_seconds)
    }
}

#[derive(Debug, Clone, Copy, PartialEq, Eq, Deserialize, Serialize, Default)]
#[serde(rename_all = "snake_case")]
pub enum RateLimitAlgorithm {
    #[default]
    TokenBucket,
    LeakyBucket,
    FixedWindowCounter,
    SlidingWindowLog,
    SlidingWindowCounter,
}

/// How to choose the key for a rate-limit bucket.
#[derive(Debug, Clone, Deserialize, Serialize, Default)]
#[serde(rename_all = "snake_case", tag = "mode")]
pub enum BucketKeyMode {
    /// One bucket per exact client IP (default).
    #[default]
    Ip,
    /// One bucket per longest-prefix-matched CIDR.
    /// Falls back to exact IP if no prefix matches.
    Subnet {
        depth_v4: u8, // typically 24 (class C)
        depth_v6: u8, // typically 48
    },
    /// Two checks: subnet bucket AND exact IP bucket (strictest).
    Both { depth_v4: u8, depth_v6: u8 },
}

// Builder for RateLimitConfig

#[derive(Debug, Default)]
pub struct RateLimitConfigBuilder {
    capacity: Option<u64>,
    refill_rate: Option<u64>,
    bucket_mode: Option<BucketKeyMode>,
    max_buckets: Option<usize>,
    ttl_seconds: Option<u64>,
    window_seconds: Option<u64>,
    algorithm: Option<RateLimitAlgorithm>,
}

impl RateLimitConfigBuilder {
    pub fn capacity(mut self, v: u64) -> Self {
        self.capacity = Some(v);
        self
    }
    pub fn refill_rate(mut self, v: u64) -> Self {
        self.refill_rate = Some(v);
        self
    }
    pub fn bucket_mode(mut self, m: BucketKeyMode) -> Self {
        self.bucket_mode = Some(m);
        self
    }
    pub fn max_buckets(mut self, v: usize) -> Self {
        self.max_buckets = Some(v);
        self
    }
    pub fn ttl_seconds(mut self, v: u64) -> Self {
        self.ttl_seconds = Some(v);
        self
    }
    pub fn window_seconds(mut self, v: u64) -> Self {
        self.window_seconds = Some(v);
        self
    }
    pub fn algorithm(mut self, v: RateLimitAlgorithm) -> Self {
        self.algorithm = Some(v);
        self
    }

    pub fn build(self) -> RateLimitConfig {
        RateLimitConfig {
            enabled: true,
            algorithm: self.algorithm.unwrap_or_default(),
            bucket_mode: self.bucket_mode.unwrap_or_default(),
            capacity: self.capacity.unwrap_or(100),
            refill_rate: self.refill_rate.unwrap_or(10),
            max_buckets: self.max_buckets.unwrap_or(1_000_000),
            ttl_seconds: self.ttl_seconds.unwrap_or(60),
            window_seconds: self.window_seconds.unwrap_or(60),
        }
    }
}

// Metrics

#[derive(Debug, Clone, Deserialize, Serialize)]
#[serde(default)]
pub struct MetricsConfig {
    pub enabled: bool,
    pub prometheus_path: String,
}

impl Default for MetricsConfig {
    fn default() -> Self {
        Self {
            enabled: false,
            prometheus_path: "/metrics".into(),
        }
    }
}

// AutoBanConfig

#[derive(Debug, Clone, Deserialize, Serialize)]
#[serde(default)]
pub struct AutoBanConfig {
    pub enabled: bool,
    /// Number of violations before auto-banning.
    pub threshold_violations: u64,
    /// Sliding window duration (seconds) to count violations.
    pub window_seconds: u64,
    /// Duration (seconds) to keep the IP banned.
    pub ban_duration_seconds: u64,
}

impl Default for AutoBanConfig {
    fn default() -> Self {
        Self {
            enabled: false,
            threshold_violations: 100,
            window_seconds: 60,
            ban_duration_seconds: 3600,
        }
    }
}

// RateLimitRoutesConfig

#[derive(Debug, Clone, Deserialize, Serialize, Default)]
#[serde(default)]
pub struct RateLimitRoutesConfig {
    pub enabled: bool,
    pub routes: Vec<RouteConfig>,
}

#[derive(Debug, Clone, Deserialize, Serialize)]
#[serde(default)]
pub struct RouteConfig {
    /// Route path (e.g., "/api/v1/users").
    pub path: String,
    /// HTTP methods to apply rate limiting to.
    /// If empty, applies to all methods.
    pub methods: Vec<String>,
    /// Rate limiting configuration for this route.
    pub rate_limit: RateLimitConfig,
}

impl Default for RouteConfig {
    fn default() -> Self {
        Self {
            path: "".into(),
            methods: vec![],
            rate_limit: RateLimitConfig::default(),
        }
    }
}

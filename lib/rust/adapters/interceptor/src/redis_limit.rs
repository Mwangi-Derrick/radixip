//! Atomic, Lua-free quota coordination for asynchronous gRPC services.

use std::{
    collections::HashMap,
    fmt::Write as _,
    io,
    net::IpAddr,
    sync::{Arc, Mutex},
    time::{Duration, Instant, SystemTime, UNIX_EPOCH},
};

use radixip_config::{BucketKeyMode, RateLimitAlgorithm, RateLimitConfig};
use redis::{
    aio::MultiplexedConnection,
    cmd,
    sentinel::{SentinelClient, SentinelNodeConnectionInfo, SentinelServerType},
    Client, ConnectionAddr, IntoConnectionInfo, TlsMode, Value,
};
use serde::{Deserialize, Serialize};

#[derive(Clone)]
pub struct RedisLimiter {
    backend: RedisBackend,
    namespace: String,
    local: Option<Arc<Mutex<HashMap<String, LocalQuota>>>>,
}

#[derive(Clone)]
enum RedisBackend {
    Direct(Client),
    Sentinel(Arc<tokio::sync::Mutex<SentinelClient>>),
}

impl RedisBackend {
    async fn connection(&self) -> redis::RedisResult<MultiplexedConnection> {
        match self {
            Self::Direct(client) => client.get_multiplexed_async_connection().await,
            Self::Sentinel(client) => client.lock().await.get_async_connection().await,
        }
    }
}

impl RedisLimiter {
    pub fn new(address: &str, namespace: String) -> io::Result<Self> {
        if namespace.is_empty() || namespace.contains([':', '/', '{', '}']) {
            return Err(invalid("invalid rate-limit Redis namespace"));
        }
        let client = Client::open(address).map_err(|_| invalid("invalid rate-limit Redis URL"))?;
        Ok(Self {
            backend: RedisBackend::Direct(client),
            namespace,
            local: None,
        })
    }

    /// Use Sentinel to discover the writable primary for each new transaction connection.
    pub fn with_sentinel(
        mut self,
        address: &str,
        master: String,
        seeds: &str,
        user: Option<String>,
        password: Option<String>,
    ) -> io::Result<Self> {
        if master.is_empty() || seeds.is_empty() {
            return Err(invalid("Sentinel quota requires a master and seeds"));
        }
        let data = address
            .into_connection_info()
            .map_err(|_| invalid("invalid rate-limit Redis URL"))?;
        let tls_mode = match data.addr {
            ConnectionAddr::TcpTls { insecure: true, .. } => Some(TlsMode::Insecure),
            ConnectionAddr::TcpTls { .. } => Some(TlsMode::Secure),
            ConnectionAddr::Tcp(_, _) => None,
            #[cfg(unix)]
            ConnectionAddr::Unix(_) => {
                return Err(invalid("Sentinel requires TCP Redis addresses"))
            }
        };
        let scheme = if tls_mode.is_some() {
            "rediss"
        } else {
            "redis"
        };
        let sentinels = seeds
            .split(',')
            .map(|seed| {
                let mut info = format!("{scheme}://{seed}")
                    .into_connection_info()
                    .map_err(|_| invalid("invalid Sentinel host:port"))?;
                info.redis.username = user.clone();
                info.redis.password = password.clone();
                Ok(info)
            })
            .collect::<io::Result<Vec<_>>>()?;
        let node = SentinelNodeConnectionInfo {
            tls_mode,
            redis_connection_info: Some(data.redis),
        };
        let client =
            SentinelClient::build(sentinels, master, Some(node), SentinelServerType::Master)
                .map_err(|_| invalid("invalid Sentinel configuration"))?;
        self.backend = RedisBackend::Sentinel(Arc::new(tokio::sync::Mutex::new(client)));
        Ok(self)
    }

    /// Enable bounded local reservations for token and fixed-window quotas.
    pub fn with_reservations(mut self) -> Self {
        self.local = Some(Arc::new(Mutex::new(HashMap::new())));
        self
    }

    /// Charge all applicable quota keys as a single admission.
    pub async fn allow(
        &self,
        policy: &str,
        rule: &RateLimitConfig,
        ip: IpAddr,
    ) -> io::Result<bool> {
        validate(rule)?;
        let keys = shared_keys(&self.namespace, policy, rule, ip)?;
        if let Some(local) = &self.local {
            if keys.len() != 1
                || !matches!(
                    rule.algorithm,
                    RateLimitAlgorithm::TokenBucket | RateLimitAlgorithm::FixedWindowCounter
                )
            {
                return Err(invalid(
                    "reservations require a single bucket and token or fixed-window policy",
                ));
            }
            return self.allow_reserved(local, rule, &keys[0]).await;
        }
        Ok(self.charge(rule, &keys, false).await?.0 != 0)
    }

    async fn allow_reserved(
        &self,
        local: &Arc<Mutex<HashMap<String, LocalQuota>>>,
        rule: &RateLimitConfig,
        key: &str,
    ) -> io::Result<bool> {
        {
            let mut quotas = local
                .lock()
                .map_err(|_| io::Error::other("quota cache lock poisoned"))?;
            let now = Instant::now();
            if !quotas.contains_key(key) && quotas.len() >= rule.max_buckets {
                quotas.retain(|_, quota| quota.refilling || now < quota.until);
                if quotas.len() >= rule.max_buckets {
                    return Err(io::Error::other("local quota cache is full"));
                }
            }
            let entry = quotas.entry(key.to_owned()).or_insert(LocalQuota {
                until: now,
                remaining: 0,
                refilling: false,
            });
            if entry.remaining > 0 && now < entry.until {
                entry.remaining -= 1;
                if entry.remaining == 0 && !entry.refilling {
                    entry.refilling = true;
                    let (coordinator, local, rule, key) =
                        (self.clone(), local.clone(), rule.clone(), key.to_owned());
                    tokio::spawn(async move {
                        let jitter = SystemTime::now()
                            .duration_since(UNIX_EPOCH)
                            .unwrap_or_default()
                            .subsec_nanos()
                            % 11;
                        tokio::time::sleep(Duration::from_millis(u64::from(jitter))).await;
                        let _ = coordinator.refill(&local, &rule, &key, false).await;
                    });
                }
                return Ok(true);
            }
            if entry.refilling {
                return Err(io::Error::other("quota reservation pending"));
            }
            entry.refilling = true;
        }
        self.refill(local, rule, key, true).await
    }

    async fn refill(
        &self,
        local: &Mutex<HashMap<String, LocalQuota>>,
        rule: &RateLimitConfig,
        key: &str,
        consume: bool,
    ) -> io::Result<bool> {
        let mut cleanup = PendingRefill {
            local,
            key,
            complete: false,
        };
        let start = Instant::now();
        let (count, ttl) = self.charge(rule, &[key.to_owned()], true).await?;
        let until = start + Duration::from_millis(ttl);
        if count == 0 || Instant::now() >= until {
            return Ok(false);
        }
        let mut quotas = local
            .lock()
            .map_err(|_| io::Error::other("quota cache lock poisoned"))?;
        quotas.insert(
            key.to_owned(),
            LocalQuota {
                until,
                remaining: count - i64::from(consume),
                refilling: false,
            },
        );
        cleanup.complete = true;
        Ok(consume)
    }

    async fn charge(
        &self,
        rule: &RateLimitConfig,
        keys: &[String],
        reserve: bool,
    ) -> io::Result<(i64, u64)> {
        tokio::time::timeout(Duration::from_secs(1), self.decide(rule, keys, reserve))
            .await
            .map_err(|_| io::Error::new(io::ErrorKind::TimedOut, "quota backend timed out"))?
    }

    async fn decide(
        &self,
        rule: &RateLimitConfig,
        keys: &[String],
        reserve: bool,
    ) -> io::Result<(i64, u64)> {
        let mut connection = self.backend.connection().await.map_err(io::Error::other)?;
        for _ in 0..4 {
            cmd("WATCH")
                .arg(keys)
                .query_async::<()>(&mut connection)
                .await
                .map_err(io::Error::other)?;
            let (seconds, microseconds): (i64, i64) = cmd("TIME")
                .query_async(&mut connection)
                .await
                .map_err(io::Error::other)?;
            let now = seconds * 1000 + microseconds / 1000;
            let blobs: Vec<Option<Vec<u8>>> = cmd("MGET")
                .arg(keys)
                .query_async(&mut connection)
                .await
                .map_err(io::Error::other)?;
            let mut transaction = redis::pipe();
            transaction.atomic();
            let (mut granted, mut validity) = (1, 0);
            for (key, raw) in keys.iter().zip(blobs) {
                let mut state: QuotaState = raw
                    .as_deref()
                    .map(serde_json::from_slice)
                    .transpose()
                    .map_err(io::Error::other)?
                    .unwrap_or_default();
                if !valid_quota_state(&state, rule) {
                    return Err(invalid("invalid shared quota state"));
                }
                if reserve {
                    let (count, expires) = reserve_quota(&mut state, rule, now);
                    if count == 0 {
                        return Ok((0, 0));
                    }
                    granted = count;
                    validity = (expires - now).min(250) as u64;
                } else if !apply_quota(&mut state, rule, now, 1) {
                    return Ok((0, 0));
                }
                let bytes = serde_json::to_vec(&state).map_err(io::Error::other)?;
                transaction
                    .cmd("SET")
                    .arg(key)
                    .arg(bytes)
                    .arg("EX")
                    .arg(ttl(rule));
            }
            let result: Value = transaction
                .query_async(&mut connection)
                .await
                .map_err(io::Error::other)?;
            if result != Value::Nil {
                return Ok((granted, validity));
            }
        }
        Err(io::Error::other("shared quota transaction contention"))
    }
}

struct LocalQuota {
    until: Instant,
    remaining: i64,
    refilling: bool,
}

struct PendingRefill<'a> {
    local: &'a Mutex<HashMap<String, LocalQuota>>,
    key: &'a str,
    complete: bool,
}

impl Drop for PendingRefill<'_> {
    fn drop(&mut self) {
        if !self.complete {
            if let Ok(mut quotas) = self.local.lock() {
                quotas.remove(self.key);
            }
        }
    }
}

#[derive(Clone, Deserialize, Serialize)]
struct Lease {
    expires: i64,
    count: i64,
}

#[derive(Clone, Default, Deserialize, Serialize)]
struct QuotaState {
    #[serde(default)]
    leases: Option<Vec<Lease>>,
    last: i64,
    balance: i64,
    window: i64,
    current: i64,
    previous: i64,
    log: Option<Vec<i64>>,
}

fn invalid(message: &'static str) -> io::Error {
    io::Error::new(io::ErrorKind::InvalidInput, message)
}

fn validate(rule: &RateLimitConfig) -> io::Result<()> {
    use RateLimitAlgorithm::*;
    if rule.capacity == 0
        || rule.capacity > u64::from(u32::MAX)
        || rule.refill_rate > u64::from(u32::MAX)
    {
        return Err(invalid("shared quota capacity and refill must fit uint32"));
    }
    match rule.algorithm {
        TokenBucket | LeakyBucket if rule.refill_rate == 0 => {
            Err(invalid("shared bucket refill must be positive"))
        }
        SlidingWindowLog
            if rule.window_seconds == 0
                || rule.window_seconds > u64::from(u32::MAX)
                || rule.capacity > u64::from(u16::MAX) =>
        {
            Err(invalid(
                "shared sliding log requires a window and capacity up to 65535",
            ))
        }
        FixedWindowCounter | SlidingWindowCounter
            if rule.window_seconds == 0
                || rule.window_seconds > 86400
                || rule.capacity > u64::from(u16::MAX) =>
        {
            Err(invalid(
                "shared window requires a window up to 86400 seconds and capacity up to 65535",
            ))
        }
        _ => Ok(()),
    }
}

fn shared_keys(
    namespace: &str,
    policy: &str,
    rule: &RateLimitConfig,
    ip: IpAddr,
) -> io::Result<Vec<String>> {
    let ip = ip.to_canonical();
    let (mode, v4, v6) = match rule.bucket_mode {
        BucketKeyMode::Ip => ("ip", 0, 0),
        BucketKeyMode::Subnet { depth_v4, depth_v6 } => ("subnet", depth_v4, depth_v6),
        BucketKeyMode::Both { depth_v4, depth_v6 } => ("both", depth_v4, depth_v6),
    };
    let algorithm = match rule.algorithm {
        RateLimitAlgorithm::TokenBucket => "token_bucket",
        RateLimitAlgorithm::LeakyBucket => "leaky_bucket",
        RateLimitAlgorithm::FixedWindowCounter => "fixed_window_counter",
        RateLimitAlgorithm::SlidingWindowLog => "sliding_window_log",
        RateLimitAlgorithm::SlidingWindowCounter => "sliding_window_counter",
    };
    let mut policy_hex = String::with_capacity(policy.len() * 2);
    for byte in policy.bytes() {
        let _ = write!(policy_hex, "{byte:02x}");
    }
    let prefix = format!(
        "radixip:quota:v1:{namespace}:{policy_hex}:{algorithm}:{}:{}:{}:{mode}:{v4}:{v6}:",
        rule.capacity, rule.refill_rate, rule.window_seconds
    );
    let exact = format!("{prefix}ip:{ip}");
    if mode == "ip" {
        return Ok(vec![exact]);
    }
    let (subnet, depth) = match ip {
        IpAddr::V4(address) if v4 <= 32 => {
            let masked = if v4 == 0 {
                0
            } else {
                u32::from(address) & (u32::MAX << (32 - v4))
            };
            (IpAddr::from(masked.to_be_bytes()), v4)
        }
        IpAddr::V6(address) if v6 <= 128 => {
            let masked = if v6 == 0 {
                0
            } else {
                u128::from(address) & (u128::MAX << (128 - v6))
            };
            (IpAddr::from(masked.to_be_bytes()), v6)
        }
        _ => return Err(invalid("invalid shared quota subnet depth")),
    };
    let subnet = format!("{prefix}subnet:{subnet}/{depth}");
    if mode == "both" {
        Ok(vec![exact, subnet])
    } else {
        Ok(vec![subnet])
    }
}

fn apply_quota(state: &mut QuotaState, rule: &RateLimitConfig, now: i64, cost: i64) -> bool {
    use RateLimitAlgorithm::*;
    let now = now.max(state.last);
    let capacity = rule.capacity as i64;
    let window = (rule.window_seconds * 1000) as i64;
    match rule.algorithm {
        TokenBucket | LeakyBucket => {
            let capacity = capacity * 1000;
            let cost = cost * 1000;
            let rate = rule.refill_rate as i64;
            if state.last == 0 {
                state.balance = capacity;
            } else {
                let elapsed = (now - state.last).min((capacity + rate - 1) / rate);
                state.balance = capacity.min(state.balance + elapsed * rate);
            }
            if state.balance < cost {
                return false;
            }
            state.balance -= cost;
        }
        SlidingWindowLog => {
            let log = state.log.get_or_insert_with(Vec::new);
            let start = log.partition_point(|&entry| entry <= now - window);
            if (log.len() - start) as i64 + cost > capacity {
                return false;
            }
            log.drain(..start);
            log.extend(std::iter::repeat_n(now, cost as usize));
        }
        FixedWindowCounter | SlidingWindowCounter => {
            let boundary = now - now % window;
            if state.window != boundary {
                state.previous = if state.window == boundary - window {
                    state.current
                } else {
                    0
                };
                state.current = 0;
                state.window = boundary;
            }
            let previous_weight = if rule.algorithm == SlidingWindowCounter {
                state.previous * (window - now % window)
            } else {
                0
            };
            if (state.current + cost) * window + previous_weight > capacity * window {
                return false;
            }
            state.current += cost;
        }
    }
    state.last = now;
    true
}

fn reserve_quota(state: &mut QuotaState, rule: &RateLimitConfig, now: i64) -> (i64, i64) {
    let now = now.max(state.last);
    let leases = state.leases.get_or_insert_with(Vec::new);
    leases.retain(|lease| lease.expires > now);
    let outstanding = leases.iter().map(|lease| lease.count).sum::<i64>();
    let mut expires = now + 250;
    if rule.algorithm == RateLimitAlgorithm::FixedWindowCounter {
        let window = (rule.window_seconds * 1000) as i64;
        expires = expires.min(now - now % window + window);
    }
    let maximum = 8.min((rule.capacity as i64).min(32) - outstanding);
    for count in (1..=maximum).rev() {
        let mut updated = state.clone();
        if apply_quota(&mut updated, rule, now, count) {
            updated
                .leases
                .get_or_insert_with(Vec::new)
                .push(Lease { expires, count });
            *state = updated;
            return (count, expires);
        }
    }
    (0, 0)
}

fn valid_quota_state(state: &QuotaState, rule: &RateLimitConfig) -> bool {
    let capacity = rule.capacity as i64;
    let log = state.log.as_deref().unwrap_or_default();
    let leases = state.leases.as_deref().unwrap_or_default();
    state.last >= 0
        && state.window >= 0
        && (0..=capacity * 1000).contains(&state.balance)
        && (0..=capacity).contains(&state.current)
        && (0..=capacity).contains(&state.previous)
        && log.len() as i64 <= capacity
        && log.is_sorted()
        && log.iter().all(|entry| (0..=state.last).contains(entry))
        && leases.len() <= 32
        && leases
            .iter()
            .all(|lease| lease.expires >= 0 && (1..=8).contains(&lease.count))
}

fn ttl(rule: &RateLimitConfig) -> u64 {
    let seconds = rule.ttl_seconds.max(rule.window_seconds * 2 + 1);
    if matches!(
        rule.algorithm,
        RateLimitAlgorithm::TokenBucket | RateLimitAlgorithm::LeakyBucket
    ) {
        seconds.max(rule.capacity / rule.refill_rate + 2)
    } else {
        seconds
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[tokio::test]
    async fn redis_quota_parity() {
        let (Ok(address), Ok(namespace)) = (
            std::env::var("RADIXIP_TEST_REDIS_URL"),
            std::env::var("RADIXIP_TEST_NAMESPACE"),
        ) else {
            return;
        };
        let mut limiter = RedisLimiter::new(&address, namespace).unwrap();
        if let Ok(seeds) = std::env::var("RADIXIP_TEST_SENTINELS") {
            limiter = limiter
                .with_sentinel(&address, "quota".into(), &seeds, None, None)
                .unwrap();
        }
        let mut cfg = RateLimitConfig {
            algorithm: RateLimitAlgorithm::FixedWindowCounter,
            capacity: 2,
            refill_rate: 10,
            window_seconds: 86400,
            ttl_seconds: 60,
            max_buckets: 20,
            bucket_mode: BucketKeyMode::Both {
                depth_v4: 24,
                depth_v6: 64,
            },
            ..RateLimitConfig::default()
        };
        assert!(!limiter
            .allow("go-first", &cfg, "198.51.100.2".parse().unwrap())
            .await
            .unwrap());
        assert!(limiter
            .allow("go-first", &cfg, "198.51.101.1".parse().unwrap())
            .await
            .unwrap());
        for _ in 0..2 {
            assert!(limiter
                .allow("rust-first", &cfg, "198.51.100.1".parse().unwrap())
                .await
                .unwrap());
        }
        cfg.bucket_mode = BucketKeyMode::Ip;
        let ip = "198.51.100.1".parse().unwrap();
        assert!(!limiter.allow("reserved-go", &cfg, ip).await.unwrap());
        let reserved = limiter.with_reservations();
        for _ in 0..2 {
            assert!(reserved.allow("reserved-rust", &cfg, ip).await.unwrap());
        }
    }

    #[test]
    fn grant_bound_and_window() {
        let cfg = RateLimitConfig {
            algorithm: RateLimitAlgorithm::FixedWindowCounter,
            capacity: 10,
            window_seconds: 1,
            ..RateLimitConfig::default()
        };
        let mut state = QuotaState::default();
        assert_eq!(reserve_quota(&mut state, &cfg, 9999), (8, 10000));
        assert_eq!(reserve_quota(&mut state, &cfg, 9999), (2, 10000));
        assert_eq!(reserve_quota(&mut state, &cfg, 9999), (0, 0));
    }
    #[test]
    fn quota_transition_boundaries() {
        use RateLimitAlgorithm::*;
        for algorithm in [
            TokenBucket,
            LeakyBucket,
            FixedWindowCounter,
            SlidingWindowLog,
            SlidingWindowCounter,
        ] {
            let cfg = RateLimitConfig {
                algorithm,
                capacity: 2,
                refill_rate: 1,
                window_seconds: 1,
                ..RateLimitConfig::default()
            };
            let mut state = QuotaState::default();
            for (at, expected) in [
                (2000, true),
                (2000, true),
                (2000, false),
                (3000, algorithm != SlidingWindowCounter),
                (4000, true),
            ] {
                assert_eq!(
                    apply_quota(&mut state, &cfg, at, 1),
                    expected,
                    "{algorithm:?} at {at}"
                );
            }
        }
    }
}

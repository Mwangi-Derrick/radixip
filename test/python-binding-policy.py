from importlib.metadata import version
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from radixip import RadixEngine, RadixPolicy

assert version("radixip") == sys.argv[1]
engine = RadixEngine()
engine.insert("192.0.2.0/24", {"value": "office"})
assert engine.lookup("192.0.2.10")["value"] == "office"
assert engine.lookup("198.51.100.10") is None

algorithms = (
    "token_bucket",
    "leaky_bucket",
    "fixed_window_counter",
    "sliding_window_log",
    "sliding_window_counter",
)
with TemporaryDirectory() as directory:
    for algorithm in algorithms:
        config = Path(directory) / f"{algorithm}.yaml"
        config.write_text(
            f"""radixip:
  rate_limit:
    enabled: true
    algorithm: {algorithm}
    capacity: 1
    refill_rate: 1
    window_seconds: 60
""",
            encoding="utf-8",
        )
        policy = RadixPolicy.from_yaml(str(config))
        assert policy.check_ip("203.0.113.5")["decision"] == "allow", algorithm
        assert policy.check_ip("203.0.113.5")["decision"] == "limit", algorithm
print("Python wheel CIDR lookup and five rate limit algorithms passed")

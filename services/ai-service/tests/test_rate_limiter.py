"""S08-07 — RateLimiter (per-provider Redis counters).

Uses fakeredis' async client so the counter/TTL semantics are exercised without
a real Redis. ADR-024: counters track successes + rate-limited attempts, the
limiter fails open on any Redis error, and the 24h window TTL is set on first
write.
"""

from __future__ import annotations

import fakeredis.aioredis
import pytest
from app.rate_limiter import RateLimiter

CAPS = {"groq": 1000, "gemini": 1500, "openrouter": 200}
MARGIN = 20


def _limiter(client: object) -> RateLimiter:
    return RateLimiter("redis://unused", caps=CAPS, safety_margin=MARGIN, client=client)


@pytest.fixture
def fake() -> fakeredis.aioredis.FakeRedis:
    return fakeredis.aioredis.FakeRedis(decode_responses=True)


async def test_should_skip_false_when_below_cap(fake: object) -> None:
    rl = _limiter(fake)
    assert await rl.should_skip("groq") is False  # no usage yet


async def test_should_skip_true_at_cap(fake: fakeredis.aioredis.FakeRedis) -> None:
    rl = _limiter(fake)
    await fake.set(RateLimiter._key("openrouter"), 200)  # cap reached
    assert await rl.should_skip("openrouter") is True


async def test_should_skip_true_within_safety_margin(
    fake: fakeredis.aioredis.FakeRedis,
) -> None:
    rl = _limiter(fake)
    # openrouter cap 200, margin 20 → skip once used >= 180.
    await fake.set(RateLimiter._key("openrouter"), 185)
    assert await rl.should_skip("openrouter") is True


async def test_should_skip_false_just_below_margin(
    fake: fakeredis.aioredis.FakeRedis,
) -> None:
    rl = _limiter(fake)
    await fake.set(RateLimiter._key("openrouter"), 179)
    assert await rl.should_skip("openrouter") is False


async def test_should_skip_false_for_unknown_provider(fake: object) -> None:
    rl = _limiter(fake)
    assert await rl.should_skip("nonexistent") is False


async def test_record_success_increments(fake: fakeredis.aioredis.FakeRedis) -> None:
    rl = _limiter(fake)
    await rl.record_attempt("groq", succeeded=True, rate_limited=False)
    assert await fake.get(RateLimiter._key("groq")) == "1"
    await rl.record_attempt("groq", succeeded=True, rate_limited=False)
    assert await fake.get(RateLimiter._key("groq")) == "2"


async def test_record_rate_limited_increments(
    fake: fakeredis.aioredis.FakeRedis,
) -> None:
    rl = _limiter(fake)
    await rl.record_attempt("gemini", succeeded=False, rate_limited=True)
    assert await fake.get(RateLimiter._key("gemini")) == "1"


async def test_record_server_error_does_not_increment(
    fake: fakeredis.aioredis.FakeRedis,
) -> None:
    rl = _limiter(fake)
    await rl.record_attempt("groq", succeeded=False, rate_limited=False)
    assert await fake.get(RateLimiter._key("groq")) is None


async def test_record_sets_24h_ttl_on_first_write(
    fake: fakeredis.aioredis.FakeRedis,
) -> None:
    rl = _limiter(fake)
    await rl.record_attempt("groq", succeeded=True, rate_limited=False)
    ttl = await fake.ttl(RateLimiter._key("groq"))
    assert 0 < ttl <= 86_400


async def test_ttl_not_reset_on_subsequent_writes(
    fake: fakeredis.aioredis.FakeRedis,
) -> None:
    rl = _limiter(fake)
    await rl.record_attempt("groq", succeeded=True, rate_limited=False)
    # Simulate time passing: shrink the TTL, then record again.
    await fake.expire(RateLimiter._key("groq"), 100)
    await rl.record_attempt("groq", succeeded=True, rate_limited=False)
    ttl = await fake.ttl(RateLimiter._key("groq"))
    assert ttl <= 100  # SET ... NX did not reset the window


async def test_snapshot_reports_used_and_cap(
    fake: fakeredis.aioredis.FakeRedis,
) -> None:
    rl = _limiter(fake)
    await fake.set(RateLimiter._key("groq"), 42)
    snap = await rl.snapshot()
    assert snap is not None
    assert snap["groq"] == {"used": 42, "cap": 1000}
    assert snap["openrouter"] == {"used": 0, "cap": 200}


class _BrokenRedis:
    """A redis client whose every op raises — to exercise the fail-open paths."""

    async def get(self, *_a: object, **_k: object) -> object:
        raise ConnectionError("redis down")

    async def set(self, *_a: object, **_k: object) -> object:
        raise ConnectionError("redis down")

    async def incr(self, *_a: object, **_k: object) -> object:
        raise ConnectionError("redis down")


async def test_fails_open_on_redis_error() -> None:
    rl = _limiter(_BrokenRedis())

    # should_skip fails open (False), snapshot returns None, record swallows.
    assert await rl.should_skip("groq") is False
    assert await rl.snapshot() is None
    await rl.record_attempt("groq", succeeded=True, rate_limited=False)  # no raise

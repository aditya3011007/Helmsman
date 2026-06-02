"""S08-03 — FailoverRouter behaviour.

Covers the chain walk, failover on each error class, the no-failover pinned
path, unconfigured skipping, the all-unconfigured (→503) signal, the
all-exhausted (→502) result, and env-driven chain construction.
"""

from __future__ import annotations

import pytest
from app.providers.exceptions import (
    ProviderNetworkError,
    ProviderRateLimited,
    ProviderServerError,
)
from app.router import AttemptStatus, FailoverRouter

from tests.providers.fakes import FakeProvider


def _rate_limited(provider: str) -> ProviderRateLimited:
    return ProviderRateLimited(
        provider=provider, code=429, duration_ms=12, message="slow down"
    )


def _server_error(provider: str) -> ProviderServerError:
    return ProviderServerError(
        provider=provider, code=503, duration_ms=8, message="upstream down"
    )


def _network_error(provider: str) -> ProviderNetworkError:
    return ProviderNetworkError(
        provider=provider, code=None, duration_ms=25, message="timeout"
    )


async def test_first_provider_success() -> None:
    groq = FakeProvider("groq", result="a summary")
    gemini = FakeProvider("gemini", result="unused")
    router = FailoverRouter([groq, gemini])

    result = await router.invoke("summarize", "sys", "in")

    assert result.ok
    assert result.provider_used == "groq"
    assert result.success is not None and result.success.text == "a summary"
    assert len(result.attempts) == 1
    assert result.attempts[0].status is AttemptStatus.SUCCESS
    assert gemini.calls == 0  # never reached


async def test_failover_groq_429_then_gemini_success() -> None:
    groq = FakeProvider("groq", error=_rate_limited("groq"))
    gemini = FakeProvider("gemini", result="gemini answer")
    openrouter = FakeProvider("openrouter", result="unused")
    router = FailoverRouter([groq, gemini, openrouter])

    result = await router.invoke("generate", "sys", "in")

    assert result.ok
    assert result.provider_used == "gemini"
    assert [a.status for a in result.attempts] == [
        AttemptStatus.RATE_LIMITED,
        AttemptStatus.SUCCESS,
    ]
    assert result.attempts[0].code == 429
    assert result.attempts[0].duration_ms == 12
    assert openrouter.calls == 0


async def test_failover_through_all_to_last() -> None:
    groq = FakeProvider("groq", error=_rate_limited("groq"))
    gemini = FakeProvider("gemini", error=_server_error("gemini"))
    openrouter = FakeProvider("openrouter", result="last resort")
    router = FailoverRouter([groq, gemini, openrouter])

    result = await router.invoke("classify", "sys", "in")

    assert result.ok
    assert result.provider_used == "openrouter"
    assert [a.status for a in result.attempts] == [
        AttemptStatus.RATE_LIMITED,
        AttemptStatus.SERVER_ERROR,
        AttemptStatus.SUCCESS,
    ]


async def test_all_providers_fail_returns_exhausted() -> None:
    groq = FakeProvider("groq", error=_rate_limited("groq"))
    gemini = FakeProvider("gemini", error=_server_error("gemini"))
    openrouter = FakeProvider("openrouter", error=_network_error("openrouter"))
    router = FailoverRouter([groq, gemini, openrouter])

    result = await router.invoke("summarize", "sys", "in")

    assert not result.ok
    assert result.error is not None
    assert not result.error.all_unconfigured()
    assert len(result.error.attempts) == 3
    assert [a.status for a in result.attempts] == [
        AttemptStatus.RATE_LIMITED,
        AttemptStatus.SERVER_ERROR,
        AttemptStatus.NETWORK_ERROR,
    ]
    assert "all providers exhausted" in result.error.message


async def test_pinned_preference_does_not_failover() -> None:
    groq = FakeProvider("groq", result="should not be used")
    gemini = FakeProvider("gemini", error=_rate_limited("gemini"))
    router = FailoverRouter([groq, gemini])

    result = await router.invoke("generate", "sys", "in", preference="gemini")

    assert not result.ok
    assert result.error is not None
    assert len(result.attempts) == 1  # only gemini, no fallback to groq
    assert result.attempts[0].provider == "gemini"
    assert groq.calls == 0


async def test_pinned_preference_success() -> None:
    groq = FakeProvider("groq", result="unused")
    gemini = FakeProvider("gemini", result="pinned answer")
    router = FailoverRouter([groq, gemini])

    result = await router.invoke("generate", "sys", "in", preference="gemini")

    assert result.ok
    assert result.provider_used == "gemini"
    assert groq.calls == 0


async def test_unconfigured_provider_is_skipped() -> None:
    groq = FakeProvider("groq", configured=False)
    gemini = FakeProvider("gemini", result="gemini answer")
    openrouter = FakeProvider("openrouter", result="unused")
    router = FailoverRouter([groq, gemini, openrouter])

    result = await router.invoke("summarize", "sys", "in")

    assert result.ok
    assert result.provider_used == "gemini"
    assert result.attempts[0].status is AttemptStatus.SKIPPED_UNCONFIGURED
    assert groq.calls == 0  # skipped without calling generate
    assert openrouter.calls == 0


async def test_zero_configured_is_all_unconfigured() -> None:
    groq = FakeProvider("groq", configured=False)
    gemini = FakeProvider("gemini", configured=False)
    openrouter = FakeProvider("openrouter", configured=False)
    router = FailoverRouter([groq, gemini, openrouter])

    assert router.configured_count() == 0
    result = await router.invoke("summarize", "sys", "in")

    assert not result.ok
    assert result.error is not None
    assert result.error.all_unconfigured()
    assert all(
        a.status is AttemptStatus.SKIPPED_UNCONFIGURED for a in result.attempts
    )


async def test_unknown_preference_returns_clear_error() -> None:
    router = FailoverRouter([FakeProvider("groq", result="x")])
    result = await router.invoke("summarize", "sys", "in", preference="nonexistent")
    assert not result.ok
    assert result.error is not None
    assert "unknown provider preference" in result.error.message
    assert result.attempts == []


class _FakeLimiter:
    """Minimal RateLimiter stand-in recording record_attempt calls."""

    def __init__(self, skip: set[str] | None = None) -> None:
        self.skip = skip or set()
        self.records: list[tuple[str, bool, bool]] = []

    async def should_skip(self, provider: str) -> bool:
        return provider in self.skip

    async def record_attempt(
        self, provider: str, *, succeeded: bool, rate_limited: bool
    ) -> None:
        self.records.append((provider, succeeded, rate_limited))


async def test_rate_limiter_skips_near_cap_provider() -> None:
    groq = FakeProvider("groq", result="unused")
    gemini = FakeProvider("gemini", result="from gemini")
    limiter = _FakeLimiter(skip={"groq"})
    router = FailoverRouter([groq, gemini], rate_limiter=limiter)  # type: ignore[arg-type]

    result = await router.invoke("summarize", "sys", "in")

    assert result.ok
    assert result.provider_used == "gemini"
    assert result.attempts[0].status is AttemptStatus.SKIPPED_NEAR_CAP
    assert groq.calls == 0  # skipped without an upstream call


async def test_rate_limiter_records_success() -> None:
    groq = FakeProvider("groq", result="ok")
    limiter = _FakeLimiter()
    router = FailoverRouter([groq], rate_limiter=limiter)  # type: ignore[arg-type]

    await router.invoke("summarize", "sys", "in")
    assert ("groq", True, False) in limiter.records


async def test_rate_limiter_records_rate_limited_not_server_error() -> None:
    groq = FakeProvider("groq", error=_rate_limited("groq"))
    gemini = FakeProvider("gemini", error=_server_error("gemini"))
    openrouter = FakeProvider("openrouter", result="ok")
    limiter = _FakeLimiter()
    router = FailoverRouter([groq, gemini, openrouter], rate_limiter=limiter)  # type: ignore[arg-type]

    await router.invoke("summarize", "sys", "in")
    # groq rate-limited → counts; gemini server-error → does NOT count; openrouter success → counts.
    assert ("groq", False, True) in limiter.records
    assert ("gemini", False, False) in limiter.records  # forwarded, but limiter ignores it
    assert ("openrouter", True, False) in limiter.records


def test_configured_count() -> None:
    router = FailoverRouter(
        [
            FakeProvider("groq", configured=True),
            FakeProvider("gemini", configured=False),
            FakeProvider("openrouter", configured=True),
        ]
    )
    assert router.configured_count() == 2


def test_from_env_default_order(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.delenv("AI_PROVIDER_ORDER", raising=False)
    router = FailoverRouter.from_env()
    assert [p.name for p in router.providers] == ["groq", "gemini", "openrouter"]


def test_from_env_custom_order(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setenv("AI_PROVIDER_ORDER", "gemini, groq")
    router = FailoverRouter.from_env()
    assert [p.name for p in router.providers] == ["gemini", "groq"]


def test_from_env_unknown_names_fall_back_to_default(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    monkeypatch.setenv("AI_PROVIDER_ORDER", "bogus,nonsense")
    router = FailoverRouter.from_env()
    assert [p.name for p in router.providers] == ["groq", "gemini", "openrouter"]

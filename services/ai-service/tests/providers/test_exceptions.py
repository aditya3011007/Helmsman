"""S08-02 — duck-typed exception classification.

Exercises every branch of ``classify_exception`` with synthetic exceptions, so
the valuable failover-decision logic is verified without importing any SDK.
"""

from __future__ import annotations

from app.providers.exceptions import (
    ProviderNetworkError,
    ProviderRateLimited,
    ProviderServerError,
    ProviderUnknownError,
    classify_exception,
)

from tests.providers.fakes import FakeException, named_exception


def test_429_status_is_rate_limited() -> None:
    err = classify_exception("groq", FakeException(status_code=429), 10)
    assert isinstance(err, ProviderRateLimited)
    assert err.code == 429
    assert err.duration_ms == 10
    assert err.provider == "groq"


def test_ratelimit_by_name_normalises_code_to_429() -> None:
    err = classify_exception("groq", named_exception("RateLimitError"), 5)
    assert isinstance(err, ProviderRateLimited)
    assert err.code == 429


def test_resource_exhausted_name_is_rate_limited() -> None:
    err = classify_exception("gemini", named_exception("ResourceExhausted"), 0)
    assert isinstance(err, ProviderRateLimited)


def test_5xx_status_is_server_error() -> None:
    err = classify_exception("groq", FakeException(status_code=500), 0)
    assert isinstance(err, ProviderServerError)
    assert err.code == 500


def test_service_unavailable_name_defaults_to_503() -> None:
    err = classify_exception("gemini", named_exception("ServiceUnavailable"), 0)
    assert isinstance(err, ProviderServerError)
    assert err.code == 503


def test_builtin_timeout_is_network_error() -> None:
    assert isinstance(
        classify_exception("x", TimeoutError("slow"), 0), ProviderNetworkError
    )


def test_builtin_connection_is_network_error() -> None:
    assert isinstance(
        classify_exception("x", ConnectionError("refused"), 0), ProviderNetworkError
    )


def test_deadline_exceeded_name_is_network_error() -> None:
    assert isinstance(
        classify_exception("gemini", named_exception("DeadlineExceeded"), 0),
        ProviderNetworkError,
    )


def test_timeout_by_name_is_network_error() -> None:
    assert isinstance(
        classify_exception("groq", named_exception("APITimeoutError"), 0),
        ProviderNetworkError,
    )


def test_non_429_4xx_is_unknown() -> None:
    err = classify_exception("groq", FakeException(status_code=400), 0)
    assert isinstance(err, ProviderUnknownError)
    assert err.code == 400


def test_plain_exception_is_unknown_with_no_code() -> None:
    err = classify_exception("groq", ValueError("weird"), 0)
    assert isinstance(err, ProviderUnknownError)
    assert err.code is None


def test_message_is_preserved() -> None:
    err = classify_exception(
        "groq", FakeException("rate limited hard", status_code=429), 0
    )
    assert "rate limited hard" in err.message

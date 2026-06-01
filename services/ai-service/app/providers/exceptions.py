"""Provider error taxonomy + a duck-typed classifier.

The failover router (S08-03) decides whether to move to the next provider based
on the *kind* of failure, so every SDK exception is normalised into one of four
typed errors. Classification is duck-typed — it reads an HTTP/gRPC status code
off the exception when present and otherwise matches on the exception's class
name — so it is resilient to SDK version churn and, crucially, testable with
synthetic exceptions that never import a real SDK.

Mapping:
  • 429 / RateLimit / ResourceExhausted / TooManyRequests → ProviderRateLimited
  • 5xx / ServiceUnavailable / InternalServerError        → ProviderServerError
  • timeout / connection / DeadlineExceeded               → ProviderNetworkError
  • anything else (incl. non-429 4xx)                     → ProviderUnknownError

All four are retry-eligible from the router's perspective (it moves to the next
provider); the Go worker's ADR-023 classification turns an all-exhausted result
into a capped transient retry.
"""

from __future__ import annotations


class ProviderError(Exception):
    """Base class for a normalised provider failure.

    Carries the originating ``provider`` id, an optional HTTP-ish ``code``, the
    wall-clock ``duration_ms`` the attempt consumed, and a human ``message``.
    """

    def __init__(
        self,
        *,
        provider: str,
        code: int | None,
        duration_ms: int,
        message: str,
    ) -> None:
        self.provider = provider
        self.code = code
        self.duration_ms = duration_ms
        self.message = message
        suffix = f" (code={code})" if code is not None else ""
        super().__init__(f"[{provider}] {message}{suffix}")


class ProviderRateLimited(ProviderError):
    """The provider returned 429 / quota-exhausted. Failover should continue."""


class ProviderServerError(ProviderError):
    """The provider returned 5xx / unavailable. Failover should continue."""


class ProviderNetworkError(ProviderError):
    """A timeout / connection error reaching the provider. Failover continues."""


class ProviderUnknownError(ProviderError):
    """An unclassified failure (e.g. a non-429 4xx, an SDK bug). Treated as
    transient by the router (move to the next provider) but recorded distinctly
    so operators can spot genuinely novel failures."""


# Status attributes various SDKs expose, in priority order.
_STATUS_ATTRS = ("status_code", "http_status", "code")


def _extract_status(exc: BaseException) -> int | None:
    """Best-effort HTTP status extraction across SDK exception shapes.

    Handles the openai/groq ``APIStatusError.status_code``, a bare ``.code``
    (note: for google gRPC errors this may be a gRPC code, not HTTP — name
    heuristics in :func:`classify_exception` take precedence for those), and the
    httpx ``.response.status_code`` nesting.
    """
    for attr in _STATUS_ATTRS:
        val = getattr(exc, attr, None)
        if isinstance(val, int):
            return val
    resp = getattr(exc, "response", None)
    if resp is not None:
        sc = getattr(resp, "status_code", None)
        if isinstance(sc, int):
            return sc
    return None


def classify_exception(
    provider: str, exc: BaseException, duration_ms: int
) -> ProviderError:
    """Normalise an arbitrary SDK exception into a typed :class:`ProviderError`."""
    name = type(exc).__name__
    status = _extract_status(exc)
    message = str(exc) or name

    # ── Rate limiting ────────────────────────────────────────────────
    if status == 429 or any(
        token in name for token in ("RateLimit", "ResourceExhausted", "TooManyRequests")
    ):
        return ProviderRateLimited(
            provider=provider, code=429, duration_ms=duration_ms, message=message
        )

    # ── Server errors ────────────────────────────────────────────────
    if (status is not None and status >= 500) or name in {
        "ServiceUnavailable",
        "InternalServerError",
    } or "ServerError" in name:
        code = status if (status is not None and status >= 500) else 503
        return ProviderServerError(
            provider=provider, code=code, duration_ms=duration_ms, message=message
        )

    # ── Network / timeout ────────────────────────────────────────────
    if isinstance(exc, (TimeoutError, ConnectionError)) or any(
        token in name for token in ("Timeout", "Connection", "DeadlineExceeded")
    ):
        return ProviderNetworkError(
            provider=provider, code=status, duration_ms=duration_ms, message=message
        )

    # ── Everything else (non-429 4xx, novel SDK errors) ──────────────
    return ProviderUnknownError(
        provider=provider, code=status, duration_ms=duration_ms, message=message
    )

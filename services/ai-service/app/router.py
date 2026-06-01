"""The failover router — the heart of Sprint 8.

``FailoverRouter`` walks a priority-ordered list of providers (default
Groq → Gemini → OpenRouter), trying each until one succeeds. A provider that is
unconfigured is skipped instantly; one that fails with a rate-limit / server /
network / unknown error is recorded and the router moves to the next. When every
candidate is exhausted it returns a structured :class:`AllProvidersExhausted`
(never raises into the request path), which the endpoint layer maps to HTTP 502
and the Go worker (ADR-023) treats as a capped transient retry.

The router does **no** inter-provider sleeping: providers fail fast, and
wall-clock backoff is the worker's job (ADR-018 delayed re-enqueue). This keeps a
single AI request bounded to roughly the sum of the providers' own timeouts in
the worst case.

S08-07 inserts a pre-flight ``should_skip`` consultation of the Redis rate-limit
tracker right before each provider call; the ``skipped_near_cap`` status and the
hook point are already wired here so that story is purely additive.
"""

from __future__ import annotations

import logging
import os
import time
from collections.abc import Sequence
from dataclasses import dataclass, field
from enum import StrEnum

from app.providers import (
    GeminiProvider,
    GroqProvider,
    LLMProvider,
    OpenRouterProvider,
    ProviderError,
    ProviderNetworkError,
    ProviderRateLimited,
    ProviderServerError,
)

logger = logging.getLogger("helmsman.ai.router")

# Provider id → factory, for env-driven chain construction.
_PROVIDER_REGISTRY: dict[str, type] = {
    "groq": GroqProvider,
    "gemini": GeminiProvider,
    "openrouter": OpenRouterProvider,
}
_DEFAULT_ORDER = ("groq", "gemini", "openrouter")


class AttemptStatus(StrEnum):
    """Outcome of a single provider attempt, recorded in the attempts trail."""

    SUCCESS = "success"
    RATE_LIMITED = "rate_limited"
    SERVER_ERROR = "server_error"
    NETWORK_ERROR = "network_error"
    UNKNOWN_ERROR = "unknown_error"
    SKIPPED_NEAR_CAP = "skipped_near_cap"  # S08-07
    SKIPPED_UNCONFIGURED = "skipped_unconfigured"


# Maps a typed ProviderError to its attempt status. Order matters: check the
# most specific subclasses before the base. ProviderError (base) is the
# defensive fallback (it shouldn't reach here — unconfigured is pre-skipped).
def _status_for_error(err: ProviderError) -> AttemptStatus:
    if isinstance(err, ProviderRateLimited):
        return AttemptStatus.RATE_LIMITED
    if isinstance(err, ProviderServerError):
        return AttemptStatus.SERVER_ERROR
    if isinstance(err, ProviderNetworkError):
        return AttemptStatus.NETWORK_ERROR
    return AttemptStatus.UNKNOWN_ERROR


@dataclass(frozen=True)
class AttemptRecord:
    """One provider attempt's outcome, surfaced verbatim to the caller."""

    provider: str
    status: AttemptStatus
    code: int | None = None
    duration_ms: int = 0
    retry_after: float | None = None

    def to_dict(self) -> dict[str, object]:
        d: dict[str, object] = {
            "provider": self.provider,
            "status": self.status.value,
            "code": self.code,
            "duration_ms": self.duration_ms,
        }
        if self.retry_after is not None:
            d["retry_after"] = self.retry_after
        return d


@dataclass(frozen=True)
class ProviderResult:
    """A successful generation: the text plus which provider produced it."""

    text: str
    provider: str


class AllProvidersExhausted(Exception):
    """Every candidate provider was skipped or failed.

    Carries the full attempts trail so the endpoint can surface a precise reason
    (and the worker can log which providers were tried). Stored as a *value* on
    :class:`RouterResult.error`; the router never raises it into the request path.
    """

    def __init__(self, message: str, attempts: Sequence[AttemptRecord]) -> None:
        super().__init__(message)
        self.message = message
        self.attempts = list(attempts)

    def all_unconfigured(self) -> bool:
        """True iff every attempt was skipped for want of a key (→ HTTP 503)."""
        return len(self.attempts) > 0 and all(
            a.status is AttemptStatus.SKIPPED_UNCONFIGURED for a in self.attempts
        )


@dataclass
class RouterResult:
    """The outcome of :meth:`FailoverRouter.invoke`.

    Exactly one of ``success`` / ``error`` is set; ``attempts`` is always the
    full trail (including the successful attempt, if any).
    """

    attempts: list[AttemptRecord] = field(default_factory=list)
    success: ProviderResult | None = None
    error: AllProvidersExhausted | None = None

    @property
    def ok(self) -> bool:
        return self.success is not None

    @property
    def provider_used(self) -> str | None:
        return self.success.provider if self.success else None


def _summarise(attempts: Sequence[AttemptRecord]) -> str:
    parts = [f"{a.provider}={a.status.value}" for a in attempts]
    return "all providers exhausted [" + ", ".join(parts) + "]"


class FailoverRouter:
    """Tries providers in priority order until one succeeds."""

    def __init__(self, providers: Sequence[LLMProvider]) -> None:
        self._providers: list[LLMProvider] = list(providers)

    @classmethod
    def from_env(cls) -> FailoverRouter:
        """Build the default chain, honouring ``AI_PROVIDER_ORDER`` if set.

        Unknown ids in the env string are ignored; an empty/garbage value falls
        back to the canonical Groq → Gemini → OpenRouter order.
        """
        raw = os.getenv("AI_PROVIDER_ORDER", "")
        names = [n.strip() for n in raw.split(",") if n.strip()]
        if not names:
            names = list(_DEFAULT_ORDER)
        providers: list[LLMProvider] = [
            _PROVIDER_REGISTRY[n]() for n in names if n in _PROVIDER_REGISTRY
        ]
        if not providers:  # every name was unknown — fall back to the default.
            providers = [_PROVIDER_REGISTRY[n]() for n in _DEFAULT_ORDER]
        return cls(providers)

    @property
    def providers(self) -> list[LLMProvider]:
        return list(self._providers)

    def configured_count(self) -> int:
        """How many providers in the chain currently have a key set."""
        return sum(1 for p in self._providers if p.is_configured())

    def _candidates(self, preference: str) -> list[LLMProvider]:
        """The providers to try, in order, for the given preference.

        ``auto`` → the whole chain. A pinned provider → just that one (no
        failover); an unknown pin → empty (→ exhausted with a clear message).
        """
        if preference == "auto":
            return list(self._providers)
        return [p for p in self._providers if p.name == preference]

    async def invoke(
        self,
        op: str,
        prompt: str,
        input: str,
        preference: str = "auto",
        **kwargs: object,
    ) -> RouterResult:
        """Run ``op`` through the chain; return success or a structured failure."""
        attempts: list[AttemptRecord] = []
        candidates = self._candidates(preference)

        if not candidates:
            err = AllProvidersExhausted(
                f"unknown provider preference {preference!r}", attempts
            )
            return RouterResult(attempts=attempts, error=err)

        for provider in candidates:
            if not provider.is_configured():
                attempts.append(
                    AttemptRecord(provider.name, AttemptStatus.SKIPPED_UNCONFIGURED)
                )
                continue

            # S08-07 hook: a pre-flight rate_limiter.should_skip(provider.name)
            # check inserts an AttemptStatus.SKIPPED_NEAR_CAP record here and
            # `continue`s, without making the upstream call.

            start = time.perf_counter()
            try:
                text = await provider.generate(prompt, input, **kwargs)
            except ProviderError as err:
                attempts.append(
                    AttemptRecord(
                        provider=provider.name,
                        status=_status_for_error(err),
                        code=err.code,
                        duration_ms=err.duration_ms
                        or int((time.perf_counter() - start) * 1000),
                        retry_after=getattr(err, "retry_after", None),
                    )
                )
                logger.info(
                    "ai.attempt op=%s provider=%s status=%s code=%s",
                    op,
                    provider.name,
                    _status_for_error(err).value,
                    err.code,
                )
                continue

            duration_ms = int((time.perf_counter() - start) * 1000)
            attempts.append(
                AttemptRecord(
                    provider.name, AttemptStatus.SUCCESS, 200, duration_ms
                )
            )
            logger.info(
                "ai.attempt op=%s provider=%s status=success duration_ms=%d",
                op,
                provider.name,
                duration_ms,
            )
            return RouterResult(
                attempts=attempts,
                success=ProviderResult(text=text, provider=provider.name),
            )

        exhausted = AllProvidersExhausted(_summarise(attempts), attempts)
        logger.warning("ai.exhausted op=%s %s", op, exhausted.message)
        return RouterResult(attempts=attempts, error=exhausted)

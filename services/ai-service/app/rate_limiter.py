"""Per-provider rate-limit tracking in Redis (S08-07 / ADR-024).

Free tiers have hard daily ceilings. Rather than waste a wall-clock round-trip on
a provider that's guaranteed to 429, the router consults :meth:`should_skip`
before each call and skips a provider within ``safety_margin`` of its cap.

Counters are a sliding 24h window: ``helmsman:ai:provider:<name>:count`` with a
86400s TTL set on first write. This is an **optimisation, not a correctness
invariant** (ADR-024) — every operation fails OPEN (``should_skip`` → False,
``record_attempt`` swallowed, ``snapshot`` → None) so a Redis blip never blocks
AI calls. A Redis restart loses counters; providers' own 429s remain the hard
ceiling.
"""

from __future__ import annotations

import logging
from typing import Any

import redis.asyncio as aioredis

logger = logging.getLogger("helmsman.ai.ratelimit")

_WINDOW_SECONDS = 86_400  # 24h


class RateLimiter:
    """Tracks per-provider request counts and answers near-cap skip queries."""

    def __init__(
        self,
        redis_url: str,
        caps: dict[str, int],
        safety_margin: int,
        *,
        client: Any | None = None,
    ) -> None:
        self._caps = dict(caps)
        self._margin = max(0, safety_margin)
        # Lazy connection: from_url doesn't connect until the first command.
        self._redis = client or aioredis.from_url(redis_url, decode_responses=True)

    @staticmethod
    def _key(provider: str) -> str:
        return f"helmsman:ai:provider:{provider}:count"

    async def should_skip(self, provider: str) -> bool:
        """True iff ``provider`` is within ``safety_margin`` of its daily cap.

        Fails open (returns False) on an unknown provider or any Redis error —
        the optimisation must never *prevent* a call that might have succeeded.
        """
        cap = self._caps.get(provider)
        if cap is None:
            return False
        try:
            raw = await self._redis.get(self._key(provider))
        except Exception as exc:  # noqa: BLE001 — fail open, log once.
            logger.warning("ratelimit should_skip redis error: %s", exc)
            return False
        used = int(raw) if raw else 0
        return used >= cap - self._margin

    async def record_attempt(
        self, provider: str, *, succeeded: bool, rate_limited: bool
    ) -> None:
        """Increment the provider's counter for a consumed-quota attempt.

        We count successes AND rate-limited responses (both consumed the
        provider's budget), but NOT server/network errors (those didn't). The
        ``SET 0 EX NX`` + ``INCR`` pair starts the 24h window on first write and
        is a no-op on the SET for subsequent writes. Best-effort — Redis errors
        are swallowed.
        """
        if not (succeeded or rate_limited):
            return
        key = self._key(provider)
        try:
            await self._redis.set(key, 0, ex=_WINDOW_SECONDS, nx=True)
            await self._redis.incr(key)
        except Exception as exc:  # noqa: BLE001 — best effort.
            logger.warning("ratelimit record_attempt redis error: %s", exc)

    async def snapshot(self) -> dict[str, dict[str, int]] | None:
        """Return ``{provider: {used, cap}}`` for /health, or None on Redis error."""
        out: dict[str, dict[str, int]] = {}
        try:
            for provider, cap in self._caps.items():
                raw = await self._redis.get(self._key(provider))
                out[provider] = {"used": int(raw) if raw else 0, "cap": cap}
        except Exception as exc:  # noqa: BLE001
            logger.warning("ratelimit snapshot redis error: %s", exc)
            return None
        return out

    async def aclose(self) -> None:
        try:
            await self._redis.aclose()
        except Exception:  # noqa: BLE001
            pass

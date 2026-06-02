"""Deterministic mock providers for demos + manual failover smoke (S08-08).

Enabled ONLY when ``AI_TEST_MODE=1``. The failover router then routes across
``MockProvider`` instances whose behaviour is set per-provider via
``AI_TEST_<NAME>`` (one of: ``success`` / ``rate_limited`` / ``server_error`` /
``network_error`` / ``unconfigured``). This lets anyone curl ``/ai/summarize``
and watch Groq → Gemini → OpenRouter failover without holding real keys — handy
for the demo GIF and the RUNBOOK smoke. NEVER enabled in the production compose
block.

The Go integration tests (services/tests/ai_failover_test.go) don't use this —
they point the worker's ai.Client at an in-process httptest server, which is
deterministic without any test-only code in the request path.
"""

from __future__ import annotations

import os
from typing import Any

from app.providers.exceptions import (
    ProviderError,
    ProviderNetworkError,
    ProviderRateLimited,
    ProviderServerError,
)

# Default chain behaviour: Groq is rate-limited, Gemini answers — i.e. the
# canonical "failover in action" demo. Override per provider via env.
_DEFAULT_BEHAVIOUR = {
    "groq": "rate_limited",
    "gemini": "success",
    "openrouter": "rate_limited",
}
_ORDER = ("groq", "gemini", "openrouter")


class MockProvider:
    """A scripted LLMProvider whose outcome is fixed by ``behavior``."""

    def __init__(self, name: str, behavior: str) -> None:
        self.name = name
        self.cap_env_var = f"{name.upper()}_DAILY_LIMIT"
        self._behavior = behavior

    def is_configured(self) -> bool:
        return self._behavior != "unconfigured"

    async def generate(self, prompt: str, input: str, **_kwargs: Any) -> str:
        if self._behavior == "success":
            snippet = input.strip().replace("\n", " ")[:80]
            return f"[mock:{self.name}] summary of: {snippet}"
        if self._behavior == "rate_limited":
            raise ProviderRateLimited(
                provider=self.name, code=429, duration_ms=1, message="mock 429"
            )
        if self._behavior == "server_error":
            raise ProviderServerError(
                provider=self.name, code=503, duration_ms=1, message="mock 503"
            )
        if self._behavior == "network_error":
            raise ProviderNetworkError(
                provider=self.name, code=None, duration_ms=1, message="mock network"
            )
        raise ProviderError(
            provider=self.name, code=None, duration_ms=0, message="mock unconfigured"
        )

    async def embed(self, text: str) -> list[float]:
        raise NotImplementedError


def enabled() -> bool:
    return os.getenv("AI_TEST_MODE") == "1"


def build_mock_providers() -> list[MockProvider]:
    """Build the mock chain, each provider's behaviour read from ``AI_TEST_<NAME>``."""
    return [
        MockProvider(name, os.getenv(f"AI_TEST_{name.upper()}", _DEFAULT_BEHAVIOUR[name]))
        for name in _ORDER
    ]

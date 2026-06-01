"""Groq provider — primary in the failover chain.

Uses the official ``groq`` async SDK (Apache-2.0). Groq's free tier is the
fastest of the three (LPU inference) which is why it leads the chain. The SDK
exposes an OpenAI-compatible ``chat.completions.create`` surface; its exceptions
(``RateLimitError``, ``APIStatusError`` with ``.status_code``, ``APITimeoutError``,
``APIConnectionError``) are normalised by the duck-typed classifier in
``exceptions.py`` — we do not import them here, keeping this module importable
without the SDK installed.
"""

from __future__ import annotations

import os
from typing import Any

from app.config import settings
from app.providers.base import RemoteProvider


class GroqProvider(RemoteProvider):
    name = "groq"
    key_env = "GROQ_API_KEY"
    cap_env_var = "GROQ_DAILY_LIMIT"

    def __init__(self, *, model: str | None = None, timeout_s: float = 25.0) -> None:
        super().__init__(model=model or settings.groq_model, timeout_s=timeout_s)

    def _make_client(self) -> Any:
        from groq import AsyncGroq

        return AsyncGroq(api_key=os.environ["GROQ_API_KEY"], timeout=self._timeout_s)

    async def _invoke(self, prompt: str, input: str, **kwargs: Any) -> str:
        messages: list[dict[str, str]] = []
        if prompt:
            messages.append({"role": "system", "content": prompt})
        messages.append({"role": "user", "content": input})

        resp = await self._client().chat.completions.create(
            model=self._model,
            messages=messages,
            max_tokens=int(kwargs.get("max_tokens", 1024)),
            temperature=float(kwargs.get("temperature", 0.2)),
        )
        return (resp.choices[0].message.content or "").strip()

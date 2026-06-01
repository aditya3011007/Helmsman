"""OpenRouter provider — third (last-resort) in the failover chain.

Reuses the official ``openai`` async SDK (Apache-2.0) pointed at OpenRouter's
OpenAI-compatible endpoint, with a free community model by default. The
``HTTP-Referer`` / ``X-Title`` headers follow OpenRouter's attribution
etiquette. Exception classification is identical to Groq's (same SDK family),
handled duck-typed in ``exceptions.py``.
"""

from __future__ import annotations

import os
from typing import Any

from app.config import settings
from app.providers.base import RemoteProvider


class OpenRouterProvider(RemoteProvider):
    name = "openrouter"
    key_env = "OPENROUTER_API_KEY"
    cap_env_var = "OPENROUTER_DAILY_LIMIT"

    BASE_URL = "https://openrouter.ai/api/v1"
    _ATTRIBUTION_HEADERS = {
        "HTTP-Referer": "https://github.com/helmsman/helmsman",
        "X-Title": "Helmsman",
    }

    def __init__(self, *, model: str | None = None, timeout_s: float = 25.0) -> None:
        super().__init__(model=model or settings.openrouter_model, timeout_s=timeout_s)

    def _make_client(self) -> Any:
        from openai import AsyncOpenAI

        return AsyncOpenAI(
            api_key=os.environ["OPENROUTER_API_KEY"],
            base_url=self.BASE_URL,
            timeout=self._timeout_s,
            default_headers=dict(self._ATTRIBUTION_HEADERS),
        )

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

"""Google Gemini provider — second in the failover chain.

Uses the ``google-generativeai`` SDK (Apache-2.0). Gemini's free tier offers a
large daily allowance and a 1M-token context, making it a strong fallback when
Groq is rate-limited. Unlike the OpenAI-family SDKs, Gemini carries the system
prompt as a per-model ``system_instruction`` and raises ``google.api_core``
exceptions (``ResourceExhausted`` → 429-class, ``ServiceUnavailable`` → 5xx,
``DeadlineExceeded`` → timeout); the duck-typed classifier matches these by name
so we never import the gRPC exception hierarchy here.

NOTE: ``google-generativeai`` is in maintenance (Google's unified ``google-genai``
SDK supersedes it). It remains functional and matches the Sprint-0 .env contract;
a migration is tracked in QUESTIONS.md and is isolated to this module.
"""

from __future__ import annotations

import os
from typing import Any

from app.config import settings
from app.providers.base import RemoteProvider


class GeminiProvider(RemoteProvider):
    name = "gemini"
    key_env = "GEMINI_API_KEY"
    cap_env_var = "GEMINI_DAILY_LIMIT"

    def __init__(self, *, model: str | None = None, timeout_s: float = 25.0) -> None:
        super().__init__(model=model or settings.gemini_model, timeout_s=timeout_s)

    def _make_client(self) -> Any:
        import google.generativeai as genai

        genai.configure(api_key=os.environ["GEMINI_API_KEY"])
        return genai

    async def _invoke(self, prompt: str, input: str, **kwargs: Any) -> str:
        genai = self._client()
        model = genai.GenerativeModel(
            self._model,
            system_instruction=prompt or None,
        )
        resp = await model.generate_content_async(
            input,
            generation_config={
                "max_output_tokens": int(kwargs.get("max_tokens", 1024)),
                "temperature": float(kwargs.get("temperature", 0.2)),
            },
            request_options={"timeout": self._timeout_s},
        )
        return (resp.text or "").strip()

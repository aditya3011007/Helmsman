"""Runtime configuration for the AI service.

Static settings (port, model ids, daily-limit hints) are snapshotted once at
import time into the module-level ``settings`` object. Provider *key presence*
is deliberately read live on every call (``provider_key_presence``) rather than
cached: ``/health`` must reflect the current environment, and tests toggle keys
via ``monkeypatch`` without re-importing the module.

All names mirror the Sprint-0 ``.env.example`` contract verbatim so the compose
stack, CI, and local dev share one vocabulary.
"""

from __future__ import annotations

import os
from dataclasses import dataclass

# Provider id → the env var holding its API key. The single source of truth for
# "which providers exist and how do we detect that they're configured".
PROVIDER_KEY_ENV: dict[str, str] = {
    "groq": "GROQ_API_KEY",
    "gemini": "GEMINI_API_KEY",
    "openrouter": "OPENROUTER_API_KEY",
}


def _env_int(name: str, default: int) -> int:
    """Parse an int env var, falling back to ``default`` on absence or garbage."""
    raw = os.getenv(name)
    if raw is None or raw.strip() == "":
        return default
    try:
        return int(raw)
    except ValueError:
        return default


@dataclass(frozen=True)
class Settings:
    """Immutable snapshot of static service configuration."""

    port: int
    groq_model: str
    gemini_model: str
    openrouter_model: str
    embedding_model: str
    groq_daily_limit: int
    gemini_daily_limit: int
    openrouter_daily_limit: int
    redis_url: str
    safety_margin: int


def load_settings() -> Settings:
    """Build a :class:`Settings` from the current environment.

    Defaults match Sprint-0 ``.env.example`` so a key-less ``docker compose up``
    still boots a healthy service.
    """
    return Settings(
        port=_env_int("AI_SERVICE_PORT", 4200),
        groq_model=os.getenv("GROQ_MODEL", "llama-3.3-70b-versatile"),
        gemini_model=os.getenv("GEMINI_MODEL", "gemini-2.5-flash"),
        openrouter_model=os.getenv(
            "OPENROUTER_MODEL", "meta-llama/llama-3.1-8b-instruct:free"
        ),
        embedding_model=os.getenv(
            "EMBEDDING_MODEL", "sentence-transformers/all-MiniLM-L6-v2"
        ),
        groq_daily_limit=_env_int("GROQ_DAILY_LIMIT", 14400),
        gemini_daily_limit=_env_int("GEMINI_DAILY_LIMIT", 1500),
        openrouter_daily_limit=_env_int("OPENROUTER_DAILY_LIMIT", 200),
        redis_url=os.getenv("REDIS_URL", "redis://redis:6379/9"),
        safety_margin=_env_int("AI_PROVIDER_SAFETY_MARGIN", 20),
    )


# Snapshot at import. Re-import (or call load_settings()) to pick up changes.
settings: Settings = load_settings()


def provider_key_presence() -> dict[str, bool]:
    """Return ``{provider: bool}`` indicating which API keys are set right now.

    Read live (not cached) so ``/health`` is always current and tests can flip
    keys with ``monkeypatch`` between requests. A key counts as "configured"
    only when the env var is present and non-empty after stripping whitespace.
    """
    return {
        provider: bool((os.getenv(env_var) or "").strip())
        for provider, env_var in PROVIDER_KEY_ENV.items()
    }

"""FastAPI dependency providers.

``get_router`` returns a process-wide :class:`FailoverRouter` singleton built
from the environment. Tests override it via ``app.dependency_overrides`` to
inject a router wired with fake providers.
"""

from __future__ import annotations

from functools import lru_cache

from app.router import FailoverRouter


@lru_cache(maxsize=1)
def get_router() -> FailoverRouter:
    """The shared failover router (Groq → Gemini → OpenRouter by default)."""
    return FailoverRouter.from_env()

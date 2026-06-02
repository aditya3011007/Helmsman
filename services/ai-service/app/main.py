"""FastAPI application entrypoint for the Helmsman AI service.

S08-01 ships the app skeleton and a fast, dependency-free ``/health`` probe.
The ``/ai/*`` operation routers land in S08-04 (over the failover router from
S08-03, built on the provider abstraction from S08-02). The local embeddings
endpoint lands in S08-05; per-provider Redis rate-limit tracking in S08-07.

``/health`` performs NO upstream calls — it only reports which provider keys
are configured — so it stays well under the compose healthcheck timeout and the
stack can come up before the operator has obtained any free-tier keys.
"""

from __future__ import annotations

from typing import Annotated

from fastapi import Depends, FastAPI

from app import __version__
from app.config import provider_key_presence
from app.deps import get_router
from app.router import FailoverRouter
from app.routers.ai import router as ai_router

app = FastAPI(
    title="Helmsman AI Service",
    version=__version__,
    summary="Free-tier multi-provider LLM routing for Helmsman ai.* workflow nodes.",
    docs_url="/docs",
    redoc_url=None,
)

app.include_router(ai_router)


@app.get("/health", tags=["meta"])
async def health(fr: Annotated[FailoverRouter, Depends(get_router)]) -> dict[str, object]:
    """Liveness + readiness probe.

    Returns the service status, a per-provider configuration map, and (when Redis
    is reachable) the current per-provider rate-limit counters. The configured
    booleans reflect env-var presence only — they do NOT verify a key is valid or
    a provider reachable (that would make the probe slow). ``rate_limits`` is
    ``null`` when Redis is unreachable; the probe still returns 200 (the limiter
    is an optimisation, not a liveness dependency — ADR-024).
    """
    rate_limits: dict[str, dict[str, int]] | None = None
    limiter = fr.rate_limiter
    if limiter is not None:
        rate_limits = await limiter.snapshot()
    return {
        "status": "ok",
        "version": __version__,
        "providers_configured": provider_key_presence(),
        "rate_limits": rate_limits,
    }

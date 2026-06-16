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

import asyncio
import logging
import os
from collections.abc import AsyncIterator
from contextlib import asynccontextmanager
from typing import Annotated

from fastapi import Depends, FastAPI

from app import __version__
from app.config import provider_key_presence
from app.deps import get_embedder, get_router
from app.router import FailoverRouter
from app.routers.ai import router as ai_router
from app.tracing import setup_tracing

logger = logging.getLogger("helmsman.ai.main")


@asynccontextmanager
async def lifespan(_app: FastAPI) -> AsyncIterator[None]:
    """Warm the embeddings model in the background at startup.

    The model files are baked into the image (Dockerfile pre-warm), but loading
    them into RAM still costs a few seconds. Doing it in a background task here —
    rather than lazily on the first request — means real ``/ai/embed`` traffic is
    fast from the start, while ``/health`` (which doesn't touch the model) comes
    up immediately. Fully guarded: a torch-less environment (unit tests) just
    logs and moves on. Set ``AI_SKIP_WARM=1`` to disable.
    """
    task: asyncio.Task[None] | None = None
    if os.getenv("AI_SKIP_WARM") != "1":

        async def _warm() -> None:
            try:
                await get_embedder().embed("warmup")
                logger.info("embeddings model warmed")
            except Exception as exc:  # noqa: BLE001 — best effort.
                logger.warning("embeddings warm skipped: %s", exc)

        task = asyncio.create_task(_warm())
    try:
        yield
    finally:
        if task is not None and not task.done():
            task.cancel()


app = FastAPI(
    title="Helmsman AI Service",
    version=__version__,
    summary="Free-tier multi-provider LLM routing for Helmsman ai.* workflow nodes.",
    docs_url="/docs",
    redoc_url=None,
    lifespan=lifespan,
)

app.include_router(ai_router)

# OpenTelemetry (Sprint 11 / S11-05, ADR-031). Instruments FastAPI + httpx so
# inbound worker calls continue the run's trace. No-op without an OTLP endpoint.
setup_tracing(app)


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

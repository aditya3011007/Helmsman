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

from fastapi import FastAPI

from app import __version__
from app.config import provider_key_presence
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
async def health() -> dict[str, object]:
    """Liveness + readiness probe.

    Returns the service status and a per-provider configuration map. The booleans
    reflect env-var presence only; they do NOT verify that a key is valid or that
    the provider is reachable (that would make the probe slow and flaky). A
    provider with no key set is simply skipped by the failover router at request
    time, so an all-false map still yields a *live* service.
    """
    return {
        "status": "ok",
        "version": __version__,
        "providers_configured": provider_key_presence(),
    }

"""The ``/ai/*`` operation endpoints (S08-04).

Each endpoint builds an op-specific (system, user) message pair, runs it through
the failover router, and post-processes the model's text into the op's result
shape. Op-specific prompt construction lives here (not in the worker) so the
workflow author's job stays ergonomic — they supply a plain ``prompt`` + ``input``
and get back a structured result.

Status codes (ADR-023): 200 success · 400 invalid_config · 502
all_providers_exhausted · 503 no_keys_configured · 422 request validation.
"""

from __future__ import annotations

import json
import logging
import time
from collections.abc import Callable
from typing import Annotated

from fastapi import APIRouter, Depends
from fastapi.responses import JSONResponse

from app.deps import get_embedder, get_router
from app.providers.local_embeddings import LocalEmbeddingsProvider
from app.router import FailoverRouter
from app.schemas import (
    AIErrorResponse,
    AIResponse,
    ClassifyRequest,
    EmbedRequest,
    ExtractRequest,
    GenerateRequest,
    SummarizeRequest,
)

logger = logging.getLogger("helmsman.ai.endpoints")

router = APIRouter(prefix="/ai", tags=["ai"])

# Annotated dependencies (avoid a call in the default arg — the modern FastAPI idiom).
RouterDep = Annotated[FailoverRouter, Depends(get_router)]
EmbedderDep = Annotated[LocalEmbeddingsProvider, Depends(get_embedder)]

# OpenAPI response documentation shared by every op endpoint.
_RESPONSES: dict[int | str, dict[str, object]] = {
    200: {"model": AIResponse},
    400: {"model": AIErrorResponse, "description": "Invalid configuration"},
    502: {"model": AIErrorResponse, "description": "All providers exhausted"},
    503: {"model": AIErrorResponse, "description": "No provider keys configured"},
}


class InvalidConfig(Exception):
    """Raised by a post-processor when the model output can't satisfy the op
    (e.g. an unmatchable classify label, or unparseable extract JSON) → HTTP 400."""


# ───────────────────────── helpers ──────────────────────────────────


def _levenshtein(a: str, b: str) -> int:
    """Classic DP edit distance — small inputs (label strings) only."""
    if a == b:
        return 0
    prev = list(range(len(b) + 1))
    for i, ca in enumerate(a, start=1):
        cur = [i]
        for j, cb in enumerate(b, start=1):
            cur.append(
                min(
                    prev[j] + 1,
                    cur[j - 1] + 1,
                    prev[j - 1] + (0 if ca == cb else 1),
                )
            )
        prev = cur
    return prev[-1]


def _match_label(text: str, labels: list[str]) -> str:
    """Map free-form model output to one of ``labels``.

    Exact (case-insensitive) → substring containment → nearest by edit distance
    (< 3). Raises :class:`InvalidConfig` if nothing matches.
    """
    cleaned = text.strip().strip('".\'').lower()
    for label in labels:
        if label.lower() == cleaned:
            return label
    for label in labels:
        ll = label.lower()
        if ll and (ll in cleaned or cleaned in ll):
            return label
    best: str | None = None
    best_distance = 1 << 30
    for label in labels:
        d = _levenshtein(cleaned, label.lower())
        if d < best_distance:
            best_distance, best = d, label
    if best is not None and best_distance < 3:
        return best
    raise InvalidConfig(
        f"model output {text!r} did not match any label in {labels}"
    )


def _parse_json_object(text: str) -> dict:
    """Parse the model's text as a JSON object, salvaging an embedded object.

    A single provider call is the *one attempt* (ADR-024): rather than a second
    LLM round-trip on malformed output, we locally salvage the first ``{...}``
    span. Unrecoverable output raises :class:`InvalidConfig` → HTTP 400.
    """
    try:
        parsed = json.loads(text)
        if isinstance(parsed, dict):
            return parsed
    except (json.JSONDecodeError, ValueError):
        pass
    start, end = text.find("{"), text.rfind("}")
    if start != -1 and end > start:
        try:
            salvaged = json.loads(text[start : end + 1])
            if isinstance(salvaged, dict):
                return salvaged
        except (json.JSONDecodeError, ValueError):
            pass
    raise InvalidConfig("model did not return a valid JSON object")


def _error(status: int, code: str, message: str, attempts: list[dict]) -> JSONResponse:
    return JSONResponse(
        status_code=status,
        content={"error": {"code": code, "message": message, "attempts": attempts}},
    )


async def _execute(
    op: str,
    fr: FailoverRouter,
    system: str,
    user: str,
    preference: str,
    max_tokens: int,
    temperature: float,
    post_process: Callable[[str], dict],
) -> JSONResponse:
    """Run one op through the router and shape the response per ADR-023."""
    started = time.perf_counter()
    result = await fr.invoke(
        op, system, user, preference=preference,
        max_tokens=max_tokens, temperature=temperature,
    )
    attempts = [a.to_dict() for a in result.attempts]
    total_ms = int((time.perf_counter() - started) * 1000)
    logger.info(
        "ai.request op=%s preference=%s provider_used=%s attempts=%d total_ms=%d",
        op, preference, result.provider_used, len(attempts), total_ms,
    )

    if result.ok:
        assert result.success is not None  # ok ⇒ success set
        try:
            payload = post_process(result.success.text)
        except InvalidConfig as exc:
            return _error(400, "invalid_config", str(exc), attempts)
        return JSONResponse(
            status_code=200,
            content={
                "result": payload,
                "provider_used": result.provider_used,
                "attempts": attempts,
            },
        )

    assert result.error is not None  # not ok ⇒ error set
    if result.error.all_unconfigured():
        return _error(
            503,
            "no_keys_configured",
            "No AI provider API keys configured; set GROQ_API_KEY / "
            "GEMINI_API_KEY / OPENROUTER_API_KEY.",
            attempts,
        )
    return _error(502, "all_providers_exhausted", result.error.message, attempts)


# ───────────────────────── endpoints ────────────────────────────────


@router.post("/summarize", responses=_RESPONSES)
async def summarize(
    req: SummarizeRequest, fr: RouterDep
) -> JSONResponse:
    limit = req.max_words or 200
    system = "You are a concise summarizer. Produce a faithful, self-contained summary."
    user = f"{req.prompt}\n\n{req.input}\n\nSummary (max {limit} words):"
    return await _execute(
        "summarize", fr, system, user, req.provider_preference,
        req.max_tokens, req.temperature, lambda text: {"text": text},
    )


@router.post("/generate", responses=_RESPONSES)
async def generate(
    req: GenerateRequest, fr: RouterDep
) -> JSONResponse:
    # The user-supplied prompt IS the system instruction for free-form generation.
    return await _execute(
        "generate", fr, req.prompt, req.input, req.provider_preference,
        req.max_tokens, req.temperature, lambda text: {"text": text},
    )


@router.post("/classify", responses=_RESPONSES)
async def classify(
    req: ClassifyRequest, fr: RouterDep
) -> JSONResponse:
    system = (
        "You are a classifier. Choose exactly one label from this list that best "
        f"fits the user's content: {req.labels}. Respond with ONLY the label text."
    )
    user = f"{req.prompt}\n\n{req.input}"

    def post(text: str) -> dict:
        return {"label": _match_label(text, req.labels), "confidence": 0.0}

    return await _execute(
        "classify", fr, system, user, req.provider_preference,
        req.max_tokens, req.temperature, post,
    )


@router.post("/extract", responses=_RESPONSES)
async def extract(
    req: ExtractRequest, fr: RouterDep
) -> JSONResponse:
    system = (
        "You are a structured-data extractor. Extract information from the user's "
        "content as a single JSON object matching this JSON Schema: "
        f"{json.dumps(req.json_schema)}. Respond with ONLY valid JSON, no prose."
    )
    user = f"{req.prompt}\n\n{req.input}"
    return await _execute(
        "extract", fr, system, user, req.provider_preference,
        req.max_tokens, req.temperature, lambda text: {"data": _parse_json_object(text)},
    )


@router.post(
    "/embed",
    responses={
        200: {"model": AIResponse},
        503: {"model": AIErrorResponse, "description": "Embedding model unavailable"},
    },
)
async def embed(req: EmbedRequest, embedder: EmbedderDep) -> JSONResponse:
    """Local embeddings (sentence-transformers) — no provider, no failover, $0."""
    started = time.perf_counter()
    try:
        vector = await embedder.embed(req.input)
    except Exception as exc:  # noqa: BLE001 — model load / encode failure.
        logger.warning("ai.embed failed: %s", exc)
        return _error(503, "embedding_unavailable", str(exc), [])
    duration_ms = int((time.perf_counter() - started) * 1000)
    return JSONResponse(
        status_code=200,
        content={
            "result": {
                "vector": vector,
                "model": embedder.model_name,
                "dims": len(vector),
            },
            "provider_used": "local",
            "attempts": [
                {"provider": "local", "status": "success", "duration_ms": duration_ms}
            ],
        },
    )

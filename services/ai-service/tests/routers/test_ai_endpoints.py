"""S08-04 — /ai/* endpoint behaviour.

Drives the FastAPI app with a router wired to fake providers (no SDK, no
network), asserting status-code mapping, op-specific result shapes, label
matching, JSON salvage, and request validation.
"""

from __future__ import annotations

from collections.abc import Iterator

import pytest
from app.deps import get_router
from app.main import app
from app.router import FailoverRouter
from fastapi.testclient import TestClient

from tests.providers.fakes import FakeProvider


def _client_with(*providers: FakeProvider) -> TestClient:
    router = FailoverRouter(list(providers))
    app.dependency_overrides[get_router] = lambda: router
    return TestClient(app)


@pytest.fixture(autouse=True)
def _clear_overrides() -> Iterator[None]:
    yield
    app.dependency_overrides.clear()


# ───────────────────────── summarize ────────────────────────────────


def test_summarize_happy() -> None:
    client = _client_with(FakeProvider("groq", result="A short summary."))
    resp = client.post(
        "/ai/summarize",
        json={"prompt": "Summarize this", "input": "long text here", "max_words": 50},
    )
    assert resp.status_code == 200
    body = resp.json()
    assert body["result"] == {"text": "A short summary."}
    assert body["provider_used"] == "groq"
    assert body["attempts"][0]["status"] == "success"


# ───────────────────────── generate ─────────────────────────────────


def test_generate_happy() -> None:
    client = _client_with(FakeProvider("groq", result="generated text"))
    resp = client.post("/ai/generate", json={"prompt": "Write a haiku", "input": "spring"})
    assert resp.status_code == 200
    assert resp.json()["result"] == {"text": "generated text"}


def test_generate_pinned_preference_routes_to_that_provider() -> None:
    groq = FakeProvider("groq", result="from groq")
    gemini = FakeProvider("gemini", result="from gemini")
    client = _client_with(groq, gemini)
    resp = client.post(
        "/ai/generate",
        json={"prompt": "p", "input": "i", "provider_preference": "gemini"},
    )
    assert resp.status_code == 200
    assert resp.json()["provider_used"] == "gemini"
    assert groq.calls == 0  # preference pinned → groq never called


# ───────────────────────── classify ─────────────────────────────────


def test_classify_matches_label_case_insensitively() -> None:
    client = _client_with(FakeProvider("groq", result="Foo "))
    resp = client.post(
        "/ai/classify",
        json={"prompt": "Classify", "input": "x", "labels": ["foo", "bar"]},
    )
    assert resp.status_code == 200
    assert resp.json()["result"] == {"label": "foo", "confidence": 0.0}


def test_classify_no_match_returns_400() -> None:
    client = _client_with(FakeProvider("groq", result="zzzzz"))
    resp = client.post(
        "/ai/classify",
        json={"prompt": "Classify", "input": "x", "labels": ["foo", "bar"]},
    )
    assert resp.status_code == 400
    assert resp.json()["error"]["code"] == "invalid_config"


# ───────────────────────── extract ──────────────────────────────────


def test_extract_happy() -> None:
    client = _client_with(FakeProvider("groq", result='{"name": "Ada", "age": 36}'))
    resp = client.post(
        "/ai/extract",
        json={"prompt": "Extract", "input": "Ada is 36", "schema": {"type": "object"}},
    )
    assert resp.status_code == 200
    assert resp.json()["result"] == {"data": {"name": "Ada", "age": 36}}


def test_extract_salvages_embedded_json() -> None:
    client = _client_with(
        FakeProvider("groq", result='Sure! Here is the data: {"ok": true} — done.')
    )
    resp = client.post(
        "/ai/extract",
        json={"prompt": "Extract", "input": "x", "schema": {"type": "object"}},
    )
    assert resp.status_code == 200
    assert resp.json()["result"]["data"] == {"ok": True}


def test_extract_unparseable_returns_400() -> None:
    client = _client_with(FakeProvider("groq", result="not json at all, sorry"))
    resp = client.post(
        "/ai/extract",
        json={"prompt": "Extract", "input": "x", "schema": {"type": "object"}},
    )
    assert resp.status_code == 400
    assert resp.json()["error"]["code"] == "invalid_config"


# ───────────────────────── validation + failure mapping ─────────────


def test_empty_input_returns_422() -> None:
    client = _client_with(FakeProvider("groq", result="x"))
    resp = client.post("/ai/summarize", json={"prompt": "p", "input": ""})
    assert resp.status_code == 422


def test_classify_missing_labels_returns_422() -> None:
    client = _client_with(FakeProvider("groq", result="x"))
    resp = client.post("/ai/classify", json={"prompt": "p", "input": "i"})
    assert resp.status_code == 422


def test_extract_missing_schema_returns_422() -> None:
    client = _client_with(FakeProvider("groq", result="{}"))
    resp = client.post("/ai/extract", json={"prompt": "p", "input": "i"})
    assert resp.status_code == 422


def test_no_keys_configured_returns_503() -> None:
    client = _client_with(
        FakeProvider("groq", configured=False),
        FakeProvider("gemini", configured=False),
        FakeProvider("openrouter", configured=False),
    )
    resp = client.post("/ai/summarize", json={"prompt": "p", "input": "i"})
    assert resp.status_code == 503
    assert resp.json()["error"]["code"] == "no_keys_configured"


def test_all_providers_exhausted_returns_502() -> None:
    from app.providers.exceptions import ProviderRateLimited

    rate_limited = ProviderRateLimited(
        provider="groq", code=429, duration_ms=5, message="429"
    )
    client = _client_with(FakeProvider("groq", error=rate_limited))
    resp = client.post("/ai/summarize", json={"prompt": "p", "input": "i"})
    assert resp.status_code == 502
    body = resp.json()
    assert body["error"]["code"] == "all_providers_exhausted"
    assert body["error"]["attempts"][0]["status"] == "rate_limited"

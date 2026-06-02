"""S08-05 — local embeddings provider + /ai/embed endpoint.

Endpoint + provider logic is tested with a fake encoder (fast, no torch). A
final test exercises the REAL sentence-transformers model when it's installed
(``importorskip``) — in CI/Docker that path is covered; on a torch-less dev box
it skips cleanly.
"""

from __future__ import annotations

from collections.abc import Iterator

import pytest
from app.deps import get_embedder
from app.main import app
from app.providers.local_embeddings import EMBED_DIMS, LocalEmbeddingsProvider
from fastapi.testclient import TestClient

client = TestClient(app)


class _FakeEncoder:
    """Deterministic stand-in for SentenceTransformer.encode."""

    def __init__(self, dims: int = EMBED_DIMS) -> None:
        self._dims = dims

    def encode(self, text: str) -> list[float]:
        # Deterministic pseudo-vector derived from the text length.
        base = float(len(text) % 7)
        return [base + i * 0.0 for i in range(self._dims)]


@pytest.fixture(autouse=True)
def _clear_overrides() -> Iterator[None]:
    yield
    app.dependency_overrides.clear()


def _with_fake_embedder() -> TestClient:
    provider = LocalEmbeddingsProvider(model_name="fake-model", encoder=_FakeEncoder())
    app.dependency_overrides[get_embedder] = lambda: provider
    return client


async def test_provider_embed_returns_float_list() -> None:
    provider = LocalEmbeddingsProvider(model_name="fake", encoder=_FakeEncoder())
    vec = await provider.embed("hello")
    assert isinstance(vec, list)
    assert len(vec) == EMBED_DIMS
    assert all(isinstance(x, float) for x in vec)


def test_embed_endpoint_happy() -> None:
    c = _with_fake_embedder()
    resp = c.post("/ai/embed", json={"input": "embed me"})
    assert resp.status_code == 200
    body = resp.json()
    assert body["provider_used"] == "local"
    assert body["result"]["dims"] == EMBED_DIMS
    assert len(body["result"]["vector"]) == EMBED_DIMS
    assert body["result"]["model"] == "fake-model"
    assert body["attempts"][0]["provider"] == "local"


def test_embed_empty_input_returns_422() -> None:
    c = _with_fake_embedder()
    assert c.post("/ai/embed", json={"input": ""}).status_code == 422


def test_embed_blank_input_returns_422() -> None:
    c = _with_fake_embedder()
    assert c.post("/ai/embed", json={"input": "   "}).status_code == 422


def test_embed_encoder_failure_returns_503() -> None:
    class _BrokenEncoder:
        def encode(self, text: str) -> list[float]:
            raise RuntimeError("model load failed")

    provider = LocalEmbeddingsProvider(model_name="x", encoder=_BrokenEncoder())
    app.dependency_overrides[get_embedder] = lambda: provider
    resp = client.post("/ai/embed", json={"input": "x"})
    assert resp.status_code == 503
    assert resp.json()["error"]["code"] == "embedding_unavailable"


async def test_real_model_embeds_and_is_deterministic() -> None:
    pytest.importorskip("sentence_transformers")
    provider = LocalEmbeddingsProvider()  # real all-MiniLM-L6-v2
    a = await provider.embed("the quick brown fox")
    b = await provider.embed("the quick brown fox")
    assert len(a) == EMBED_DIMS
    # Same input → identical vector (within float tolerance).
    assert max(abs(x - y) for x, y in zip(a, b, strict=True)) < 1e-5

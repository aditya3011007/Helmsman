"""Local, in-process embeddings via sentence-transformers (S08-05).

``all-MiniLM-L6-v2`` (Apache-2.0, 384 dims) runs fully locally — $0 forever, no
provider, no failover, no network. The Docker image pre-warms the model at build
time (see the Dockerfile), so the first ``/ai/embed`` request answers in <500ms
instead of downloading ~80MB on the cold path.

The model is heavy to import, so it loads lazily and is cached at class level
(one instance per process). Tests inject a fake ``encoder`` to exercise the
endpoint logic without pulling torch.
"""

from __future__ import annotations

import asyncio
from typing import Any, Protocol

from app.config import settings

EMBED_DIMS = 384


class Encoder(Protocol):
    """The slice of sentence-transformers' SentenceTransformer we use."""

    def encode(self, text: str) -> Any: ...


class LocalEmbeddingsProvider:
    """Produces embedding vectors locally. Implements only ``embed`` (it is not
    a chat LLM, so it does not participate in the failover router)."""

    name = "local"

    # Class-level cache so the ~80MB model loads at most once per process.
    _model: Encoder | None = None

    def __init__(self, model_name: str | None = None, *, encoder: Encoder | None = None) -> None:
        self._model_name = model_name or settings.embedding_model
        self._injected = encoder

    @property
    def model_name(self) -> str:
        return self._model_name

    def _encoder(self) -> Encoder:
        if self._injected is not None:
            return self._injected
        if LocalEmbeddingsProvider._model is None:
            from sentence_transformers import SentenceTransformer

            LocalEmbeddingsProvider._model = SentenceTransformer(self._model_name)
        return LocalEmbeddingsProvider._model

    async def embed(self, text: str) -> list[float]:
        """Return the embedding for ``text`` as a plain list of floats.

        The synchronous ``encode`` runs in a worker thread so it doesn't block
        the event loop.
        """
        encoder = self._encoder()
        vector = await asyncio.to_thread(encoder.encode, text)
        return [float(x) for x in vector]

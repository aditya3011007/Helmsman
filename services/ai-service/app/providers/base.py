"""The provider contract + a shared base for the remote free-tier providers.

``LLMProvider`` is the structural type the failover router (S08-03) depends on.
``RemoteProvider`` is the concrete base the three free-tier providers extend; it
implements the configured-check, wall-clock timing, and exception classification
once, leaving each subclass to supply only ``_make_client`` (lazy SDK client
construction) and ``_invoke`` (the SDK-specific request). The local embeddings
provider (S08-05) implements ``LLMProvider`` directly rather than extending
``RemoteProvider`` because it never makes a network call.
"""

from __future__ import annotations

import os
import time
from abc import ABC, abstractmethod
from typing import Any, Protocol, runtime_checkable

from app.providers.exceptions import ProviderError, classify_exception


@runtime_checkable
class LLMProvider(Protocol):
    """Structural contract for anything the router can route to.

    ``name`` is the stable provider id used in attempt records and Redis keys.
    ``cap_env_var`` names the env var holding this provider's free-tier daily
    limit (consulted by S08-07's rate-limit tracker).
    """

    name: str
    cap_env_var: str

    def is_configured(self) -> bool:
        """True iff this provider has the credentials it needs to run."""
        ...

    async def generate(self, prompt: str, input: str, **kwargs: Any) -> str:
        """Produce text for the given (optional) system ``prompt`` + ``input``."""
        ...

    async def embed(self, text: str) -> list[float]:
        """Return an embedding vector for ``text`` (local provider only)."""
        ...


class RemoteProvider(ABC):
    """Base for Groq / Gemini / OpenRouter.

    Subclasses set the ``name`` / ``key_env`` / ``cap_env_var`` class attributes
    and implement ``_make_client`` + ``_invoke``. The SDK client is constructed
    lazily and cached on first use, so importing a provider module — and calling
    ``is_configured()`` — never requires an API key. Tests inject a fake client
    by setting ``_client_instance`` directly, or stub ``_invoke`` wholesale.
    """

    name: str
    key_env: str
    cap_env_var: str

    def __init__(self, *, model: str, timeout_s: float = 25.0) -> None:
        self._model = model
        self._timeout_s = timeout_s
        self._client_instance: Any | None = None

    @property
    def model(self) -> str:
        """The model id this provider will request."""
        return self._model

    def is_configured(self) -> bool:
        return bool((os.getenv(self.key_env) or "").strip())

    def _client(self) -> Any:
        """Return the cached SDK client, constructing it lazily on first use."""
        if self._client_instance is None:
            self._client_instance = self._make_client()
        return self._client_instance

    @abstractmethod
    def _make_client(self) -> Any:
        """Construct the SDK client. Called once; requires the API key in env."""

    @abstractmethod
    async def _invoke(self, prompt: str, input: str, **kwargs: Any) -> str:
        """Issue the SDK request and return the model's text output.

        May raise any SDK exception — :meth:`generate` classifies it.
        """

    async def generate(self, prompt: str, input: str, **kwargs: Any) -> str:
        """Configured-check → timed ``_invoke`` → classify any failure.

        Raises :class:`ProviderError` (or a subclass). A pre-existing
        ``ProviderError`` from ``_invoke`` is re-raised unchanged; any other
        exception is classified via :func:`classify_exception`.
        """
        if not self.is_configured():
            raise ProviderError(
                provider=self.name,
                code=None,
                duration_ms=0,
                message=f"provider not configured (missing {self.key_env})",
            )
        start = time.perf_counter()
        try:
            return await self._invoke(prompt, input, **kwargs)
        except ProviderError:
            raise
        except Exception as exc:  # noqa: BLE001 — broad by design; classified below.
            duration_ms = int((time.perf_counter() - start) * 1000)
            raise classify_exception(self.name, exc, duration_ms) from exc

    async def embed(self, text: str) -> list[float]:
        """Remote providers don't serve embeddings — use the local provider."""
        raise NotImplementedError(
            f"{self.name} does not support embeddings; use the local provider"
        )

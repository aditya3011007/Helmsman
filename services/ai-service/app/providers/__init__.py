"""LLM provider implementations.

Each provider implements the ``LLMProvider`` protocol (``base.py``):
``GroqProvider``, ``GeminiProvider``, ``OpenRouterProvider`` (remote, free-tier)
and ``LocalEmbeddingsProvider`` (S08-05, in-process sentence-transformers). The
failover router (S08-03) composes the remote providers in priority order.
"""

from app.providers.base import LLMProvider, RemoteProvider
from app.providers.exceptions import (
    ProviderError,
    ProviderNetworkError,
    ProviderRateLimited,
    ProviderServerError,
    ProviderUnknownError,
    classify_exception,
)
from app.providers.gemini import GeminiProvider
from app.providers.groq import GroqProvider
from app.providers.openrouter import OpenRouterProvider

__all__ = [
    "LLMProvider",
    "RemoteProvider",
    "GroqProvider",
    "GeminiProvider",
    "OpenRouterProvider",
    "ProviderError",
    "ProviderRateLimited",
    "ProviderServerError",
    "ProviderNetworkError",
    "ProviderUnknownError",
    "classify_exception",
]

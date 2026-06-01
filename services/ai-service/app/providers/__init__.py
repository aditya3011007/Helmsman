"""LLM provider implementations.

Each provider implements the ``LLMProvider`` protocol (S08-02, ``base.py``):
``GroqProvider``, ``GeminiProvider``, ``OpenRouterProvider`` (remote, free-tier)
and ``LocalEmbeddingsProvider`` (S08-05, in-process sentence-transformers). The
failover router (S08-03) composes the remote providers in priority order.
"""

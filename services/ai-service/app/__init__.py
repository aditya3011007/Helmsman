"""Helmsman AI Service application package.

A FastAPI service that executes the workflow engine's ``ai.*`` nodes by routing
LLM requests across free-tier providers (Groq → Gemini → OpenRouter) with
backoff, failover, and pre-emptive near-cap skipping. See the package README
for the request/response contract the Go worker depends on.
"""

__version__ = "0.8.0"

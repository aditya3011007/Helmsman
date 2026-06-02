"""Pydantic request/response models for the ``/ai/*`` endpoints (S08-04).

Per-operation request models give automatic 422 validation for op-specific
required fields (``labels`` for classify, ``schema`` for extract) without
hand-rolled checks. ``prompt`` and ``input`` are required and non-blank across
all ops, mirroring the workflow registry's ``aiCommonConfig`` (shared-types).
"""

from __future__ import annotations

from typing import Literal

from pydantic import BaseModel, ConfigDict, Field, field_validator

ProviderPreference = Literal["auto", "groq", "gemini", "openrouter"]


class _AIBase(BaseModel):
    """Fields common to every AI operation request."""

    model_config = ConfigDict(populate_by_name=True)

    prompt: str = Field(min_length=1)
    input: str = Field(min_length=1)
    provider_preference: ProviderPreference = "auto"
    max_tokens: int = Field(default=1024, ge=1, le=8192)
    temperature: float = Field(default=0.2, ge=0.0, le=2.0)

    @field_validator("prompt", "input")
    @classmethod
    def _not_blank(cls, v: str) -> str:
        if not v.strip():
            raise ValueError("must not be blank")
        return v


class SummarizeRequest(_AIBase):
    max_words: int | None = Field(default=None, ge=1, le=2000)


class GenerateRequest(_AIBase):
    """``prompt`` is the system instruction; ``input`` is the user content."""


class ClassifyRequest(_AIBase):
    labels: list[str] = Field(min_length=2, max_length=20)

    @field_validator("labels")
    @classmethod
    def _labels_non_blank(cls, v: list[str]) -> list[str]:
        if any(not label.strip() for label in v):
            raise ValueError("labels must not contain blank entries")
        return v


class ExtractRequest(_AIBase):
    # Aliased to "schema" on the wire; the attribute is renamed to avoid
    # shadowing pydantic's BaseModel internals.
    json_schema: dict = Field(alias="schema")


class EmbedRequest(BaseModel):
    """Local embeddings request — no prompt, no provider (local-only)."""

    input: str = Field(min_length=1)

    @field_validator("input")
    @classmethod
    def _not_blank(cls, v: str) -> str:
        if not v.strip():
            raise ValueError("must not be blank")
        return v


class AIResponse(BaseModel):
    """Successful AI operation response."""

    result: dict
    provider_used: str
    attempts: list[dict]


class AIError(BaseModel):
    code: str
    message: str
    attempts: list[dict]


class AIErrorResponse(BaseModel):
    """Failure envelope returned for 400 / 502 / 503."""

    error: AIError

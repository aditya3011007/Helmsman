"""Shared fakes for provider tests.

These deliberately avoid importing the real SDKs: a provider's SDK client is
constructed lazily inside ``_make_client``, so a test that injects a fake via
``_client_instance`` (or stubs ``_invoke``) never touches the vendor package.
This keeps the unit tests fast, offline, and version-agnostic.
"""

from __future__ import annotations

from typing import Any

from app.providers.exceptions import ProviderError


class FakeProvider:
    """A scriptable ``LLMProvider`` for router tests.

    Structurally satisfies the ``LLMProvider`` protocol. Configure it to be
    unconfigured, to return text, or to raise a specific ``ProviderError`` — and
    it records how many times ``generate`` was called so tests can assert that a
    downstream provider was (or wasn't) reached.
    """

    def __init__(
        self,
        name: str,
        *,
        configured: bool = True,
        result: str | None = None,
        error: ProviderError | None = None,
        cap_env_var: str | None = None,
    ) -> None:
        self.name = name
        self.cap_env_var = cap_env_var or f"{name.upper()}_DAILY_LIMIT"
        self._configured = configured
        self._result = result
        self._error = error
        self.calls = 0

    def is_configured(self) -> bool:
        return self._configured

    async def generate(self, prompt: str, input: str, **kwargs: Any) -> str:
        self.calls += 1
        if self._error is not None:
            raise self._error
        return self._result if self._result is not None else "ok"

    async def embed(self, text: str) -> list[float]:
        raise NotImplementedError


class FakeException(Exception):
    """An SDK-shaped exception carrying a status code, for classifier tests.

    Mirrors the openai/groq ``APIStatusError`` surface (``.status_code``). The
    class *name* is parameterised so name-heuristic classification can be
    exercised independently of the status code.
    """

    def __init__(self, message: str = "boom", status_code: int | None = None) -> None:
        super().__init__(message)
        if status_code is not None:
            self.status_code = status_code


def named_exception(class_name: str, message: str = "boom") -> Exception:
    """Build an exception whose ``type(exc).__name__`` is ``class_name``.

    Used to exercise the name-heuristic branches of ``classify_exception``
    (e.g. ``RateLimitError``, ``ResourceExhausted``, ``APITimeoutError``)
    without importing any SDK.
    """
    exc_type = type(class_name, (Exception,), {})
    return exc_type(message)


class _FakeMessage:
    def __init__(self, content: str | None) -> None:
        self.content = content


class _FakeChoice:
    def __init__(self, content: str | None) -> None:
        self.message = _FakeMessage(content)


class _FakeChatResponse:
    def __init__(self, content: str | None) -> None:
        self.choices = [_FakeChoice(content)]


class FakeChatCompletions:
    """Stands in for ``client.chat.completions`` (openai/groq shape)."""

    def __init__(
        self, content: str | None = "fake output", raises: Exception | None = None
    ) -> None:
        self._content = content
        self._raises = raises
        self.last_kwargs: dict[str, Any] | None = None

    async def create(self, **kwargs: Any) -> _FakeChatResponse:
        self.last_kwargs = kwargs
        if self._raises is not None:
            raise self._raises
        return _FakeChatResponse(self._content)


class FakeChat:
    def __init__(self, completions: FakeChatCompletions) -> None:
        self.completions = completions


class FakeOpenAIStyleClient:
    """A fake AsyncGroq / AsyncOpenAI client exposing ``chat.completions.create``."""

    def __init__(
        self, content: str | None = "fake output", raises: Exception | None = None
    ) -> None:
        self.completions = FakeChatCompletions(content=content, raises=raises)
        self.chat = FakeChat(self.completions)


class _FakeGeminiResponse:
    def __init__(self, text: str | None) -> None:
        self.text = text


class _FakeGeminiModel:
    def __init__(self, text: str | None, raises: Exception | None, model_name: str) -> None:
        self._text = text
        self._raises = raises
        self.model_name = model_name
        self.last_call: dict[str, Any] | None = None

    async def generate_content_async(self, contents: Any, **kwargs: Any) -> _FakeGeminiResponse:
        self.last_call = {"contents": contents, **kwargs}
        if self._raises is not None:
            raise self._raises
        return _FakeGeminiResponse(self._text)


class FakeGenai:
    """A fake ``google.generativeai`` module exposing ``GenerativeModel``."""

    def __init__(
        self, text: str | None = "fake gemini output", raises: Exception | None = None
    ) -> None:
        self._text = text
        self._raises = raises
        self.configured_with: str | None = None
        self.constructed_model: _FakeGeminiModel | None = None
        self.last_system_instruction: str | None = None

    def configure(self, *, api_key: str) -> None:
        self.configured_with = api_key

    def GenerativeModel(  # noqa: N802 — mirrors the SDK's class name.
        self, model_name: str, system_instruction: str | None = None
    ) -> _FakeGeminiModel:
        self.last_system_instruction = system_instruction
        self.constructed_model = _FakeGeminiModel(self._text, self._raises, model_name)
        return self.constructed_model

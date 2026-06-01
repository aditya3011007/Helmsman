"""S08-02 — GroqProvider behaviour.

Injects a fake OpenAI-style client so ``_invoke`` runs for real (message
assembly, kwarg forwarding, text extraction) while the configured-check and
exception classification on ``generate`` are exercised end to end. No real SDK
or network is touched.
"""

from __future__ import annotations

import pytest
from app.providers.exceptions import (
    ProviderError,
    ProviderNetworkError,
    ProviderRateLimited,
    ProviderServerError,
    ProviderUnknownError,
)
from app.providers.groq import GroqProvider

from tests.providers.fakes import FakeException, FakeOpenAIStyleClient, named_exception


@pytest.fixture
def provider(monkeypatch: pytest.MonkeyPatch) -> GroqProvider:
    monkeypatch.setenv("GROQ_API_KEY", "gsk_test_dummy")
    return GroqProvider()


async def test_not_configured_raises_base_provider_error(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    monkeypatch.delenv("GROQ_API_KEY", raising=False)
    p = GroqProvider()
    with pytest.raises(ProviderError) as ei:
        await p.generate("system", "input")
    assert type(ei.value) is ProviderError  # not a transient subclass
    assert ei.value.provider == "groq"
    assert "not configured" in ei.value.message


async def test_happy_path_returns_stripped_text_and_forwards_kwargs(
    provider: GroqProvider,
) -> None:
    provider._client_instance = FakeOpenAIStyleClient(content="  a summary  ")
    out = await provider.generate(
        "system prompt", "user input", max_tokens=64, temperature=0.1
    )
    assert out == "a summary"
    sent = provider._client_instance.completions.last_kwargs
    assert sent is not None
    assert sent["model"] == provider.model
    assert sent["max_tokens"] == 64
    assert sent["temperature"] == 0.1
    assert sent["messages"][0] == {"role": "system", "content": "system prompt"}
    assert sent["messages"][1] == {"role": "user", "content": "user input"}


async def test_empty_prompt_omits_system_message(provider: GroqProvider) -> None:
    provider._client_instance = FakeOpenAIStyleClient(content="x")
    await provider.generate("", "only user")
    msgs = provider._client_instance.completions.last_kwargs["messages"]
    assert len(msgs) == 1
    assert msgs[0]["role"] == "user"


async def test_429_maps_to_rate_limited(provider: GroqProvider) -> None:
    provider._client_instance = FakeOpenAIStyleClient(
        raises=FakeException("slow down", status_code=429)
    )
    with pytest.raises(ProviderRateLimited) as ei:
        await provider.generate("s", "i")
    assert ei.value.code == 429
    assert ei.value.provider == "groq"
    assert ei.value.duration_ms >= 0


async def test_503_maps_to_server_error(provider: GroqProvider) -> None:
    provider._client_instance = FakeOpenAIStyleClient(
        raises=FakeException("upstream down", status_code=503)
    )
    with pytest.raises(ProviderServerError) as ei:
        await provider.generate("s", "i")
    assert ei.value.code == 503


async def test_timeout_maps_to_network_error(provider: GroqProvider) -> None:
    provider._client_instance = FakeOpenAIStyleClient(
        raises=named_exception("APITimeoutError")
    )
    with pytest.raises(ProviderNetworkError):
        await provider.generate("s", "i")


async def test_connection_maps_to_network_error(provider: GroqProvider) -> None:
    provider._client_instance = FakeOpenAIStyleClient(
        raises=named_exception("APIConnectionError")
    )
    with pytest.raises(ProviderNetworkError):
        await provider.generate("s", "i")


async def test_unknown_maps_to_unknown_error(provider: GroqProvider) -> None:
    provider._client_instance = FakeOpenAIStyleClient(raises=ValueError("weird"))
    with pytest.raises(ProviderUnknownError):
        await provider.generate("s", "i")


async def test_embed_not_supported(provider: GroqProvider) -> None:
    with pytest.raises(NotImplementedError):
        await provider.embed("text")


def test_static_metadata() -> None:
    assert GroqProvider.name == "groq"
    assert GroqProvider.key_env == "GROQ_API_KEY"
    assert GroqProvider.cap_env_var == "GROQ_DAILY_LIMIT"

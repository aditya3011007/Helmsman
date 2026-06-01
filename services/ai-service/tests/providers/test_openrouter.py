"""S08-02 — OpenRouterProvider behaviour.

Same OpenAI-family surface as Groq; additionally asserts the OpenRouter
attribution headers + base URL are configured as constants.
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
from app.providers.openrouter import OpenRouterProvider

from tests.providers.fakes import FakeException, FakeOpenAIStyleClient, named_exception


@pytest.fixture
def provider(monkeypatch: pytest.MonkeyPatch) -> OpenRouterProvider:
    monkeypatch.setenv("OPENROUTER_API_KEY", "or_test_dummy")
    return OpenRouterProvider()


async def test_not_configured_raises_base_provider_error(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    monkeypatch.delenv("OPENROUTER_API_KEY", raising=False)
    p = OpenRouterProvider()
    with pytest.raises(ProviderError) as ei:
        await p.generate("system", "input")
    assert type(ei.value) is ProviderError
    assert ei.value.provider == "openrouter"


async def test_happy_path_returns_text(provider: OpenRouterProvider) -> None:
    provider._client_instance = FakeOpenAIStyleClient(content="routed answer")
    out = await provider.generate("sys", "in", max_tokens=128)
    assert out == "routed answer"
    assert provider._client_instance.completions.last_kwargs["max_tokens"] == 128


async def test_empty_prompt_omits_system_message(provider: OpenRouterProvider) -> None:
    provider._client_instance = FakeOpenAIStyleClient(content="x")
    await provider.generate("", "only user")
    msgs = provider._client_instance.completions.last_kwargs["messages"]
    assert len(msgs) == 1 and msgs[0]["role"] == "user"


async def test_429_maps_to_rate_limited(provider: OpenRouterProvider) -> None:
    provider._client_instance = FakeOpenAIStyleClient(
        raises=FakeException(status_code=429)
    )
    with pytest.raises(ProviderRateLimited):
        await provider.generate("s", "i")


async def test_500_maps_to_server_error(provider: OpenRouterProvider) -> None:
    provider._client_instance = FakeOpenAIStyleClient(
        raises=FakeException(status_code=500)
    )
    with pytest.raises(ProviderServerError):
        await provider.generate("s", "i")


async def test_timeout_maps_to_network_error(provider: OpenRouterProvider) -> None:
    provider._client_instance = FakeOpenAIStyleClient(
        raises=named_exception("APITimeoutError")
    )
    with pytest.raises(ProviderNetworkError):
        await provider.generate("s", "i")


async def test_unknown_maps_to_unknown_error(provider: OpenRouterProvider) -> None:
    provider._client_instance = FakeOpenAIStyleClient(raises=RuntimeError("?"))
    with pytest.raises(ProviderUnknownError):
        await provider.generate("s", "i")


async def test_embed_not_supported(provider: OpenRouterProvider) -> None:
    with pytest.raises(NotImplementedError):
        await provider.embed("text")


def test_static_metadata_and_attribution() -> None:
    assert OpenRouterProvider.name == "openrouter"
    assert OpenRouterProvider.key_env == "OPENROUTER_API_KEY"
    assert OpenRouterProvider.cap_env_var == "OPENROUTER_DAILY_LIMIT"
    assert OpenRouterProvider.BASE_URL == "https://openrouter.ai/api/v1"
    assert OpenRouterProvider._ATTRIBUTION_HEADERS["X-Title"] == "Helmsman"
    assert "HTTP-Referer" in OpenRouterProvider._ATTRIBUTION_HEADERS

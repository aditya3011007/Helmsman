"""S08-02 — GeminiProvider behaviour.

Injects a fake ``google.generativeai`` module so ``_invoke`` runs for real
(system-instruction wiring, generation-config forwarding, ``.text`` extraction).
Gemini raises ``google.api_core`` exceptions whose *names* drive classification
(``ResourceExhausted`` → rate-limited, ``ServiceUnavailable`` → server,
``DeadlineExceeded`` → network), verified here without importing the gRPC stack.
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
from app.providers.gemini import GeminiProvider

from tests.providers.fakes import FakeGenai, named_exception


@pytest.fixture
def provider(monkeypatch: pytest.MonkeyPatch) -> GeminiProvider:
    monkeypatch.setenv("GEMINI_API_KEY", "gem_test_dummy")
    return GeminiProvider()


async def test_not_configured_raises_base_provider_error(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    monkeypatch.delenv("GEMINI_API_KEY", raising=False)
    p = GeminiProvider()
    with pytest.raises(ProviderError) as ei:
        await p.generate("system", "input")
    assert type(ei.value) is ProviderError
    assert ei.value.provider == "gemini"


async def test_happy_path_wires_system_instruction_and_config(
    provider: GeminiProvider,
) -> None:
    fake = FakeGenai(text="  gemini text  ")
    provider._client_instance = fake
    out = await provider.generate(
        "system instruction", "input here", max_tokens=32, temperature=0.3
    )
    assert out == "gemini text"
    assert fake.configured_with is None  # _make_client wasn't called (client injected)
    assert fake.last_system_instruction == "system instruction"
    assert fake.constructed_model is not None
    assert fake.constructed_model.model_name == provider.model
    call = fake.constructed_model.last_call
    assert call is not None
    assert call["contents"] == "input here"
    assert call["generation_config"]["max_output_tokens"] == 32
    assert call["generation_config"]["temperature"] == 0.3


async def test_empty_prompt_passes_none_system_instruction(
    provider: GeminiProvider,
) -> None:
    fake = FakeGenai(text="x")
    provider._client_instance = fake
    await provider.generate("", "input")
    assert fake.last_system_instruction is None


async def test_resource_exhausted_maps_to_rate_limited(
    provider: GeminiProvider,
) -> None:
    provider._client_instance = FakeGenai(raises=named_exception("ResourceExhausted"))
    with pytest.raises(ProviderRateLimited):
        await provider.generate("s", "i")


async def test_service_unavailable_maps_to_server_error(
    provider: GeminiProvider,
) -> None:
    provider._client_instance = FakeGenai(raises=named_exception("ServiceUnavailable"))
    with pytest.raises(ProviderServerError):
        await provider.generate("s", "i")


async def test_deadline_exceeded_maps_to_network_error(
    provider: GeminiProvider,
) -> None:
    provider._client_instance = FakeGenai(raises=named_exception("DeadlineExceeded"))
    with pytest.raises(ProviderNetworkError):
        await provider.generate("s", "i")


async def test_unknown_maps_to_unknown_error(provider: GeminiProvider) -> None:
    provider._client_instance = FakeGenai(raises=RuntimeError("???"))
    with pytest.raises(ProviderUnknownError):
        await provider.generate("s", "i")


async def test_embed_not_supported(provider: GeminiProvider) -> None:
    with pytest.raises(NotImplementedError):
        await provider.embed("text")


def test_static_metadata() -> None:
    assert GeminiProvider.name == "gemini"
    assert GeminiProvider.key_env == "GEMINI_API_KEY"
    assert GeminiProvider.cap_env_var == "GEMINI_DAILY_LIMIT"

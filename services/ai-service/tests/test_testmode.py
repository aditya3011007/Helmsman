"""S08-08 — AI_TEST_MODE deterministic mock providers.

Verifies the mock chain drives the failover router deterministically, so the
demo / RUNBOOK smoke (curl /ai/summarize with no real keys) is reproducible.
"""

from __future__ import annotations

import pytest
from app import testmode
from app.router import FailoverRouter


def test_disabled_by_default(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.delenv("AI_TEST_MODE", raising=False)
    assert testmode.enabled() is False


def test_enabled_flag(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setenv("AI_TEST_MODE", "1")
    assert testmode.enabled() is True


def test_default_chain_demonstrates_failover(monkeypatch: pytest.MonkeyPatch) -> None:
    # Defaults: groq rate_limited → gemini success.
    for var in ("AI_TEST_GROQ", "AI_TEST_GEMINI", "AI_TEST_OPENROUTER"):
        monkeypatch.delenv(var, raising=False)
    router = FailoverRouter(testmode.build_mock_providers())
    result = pytest.importorskip("asyncio").run(
        router.invoke("summarize", "Summarize.", "hello world")
    )
    assert result.ok
    assert result.provider_used == "gemini"
    assert [a.status.value for a in result.attempts] == ["rate_limited", "success"]


def test_env_overrides_behaviour(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setenv("AI_TEST_GROQ", "success")
    router = FailoverRouter(testmode.build_mock_providers())
    result = pytest.importorskip("asyncio").run(
        router.invoke("summarize", "Summarize.", "the input text")
    )
    assert result.ok
    assert result.provider_used == "groq"
    assert result.success is not None
    assert "mock:groq" in result.success.text


def test_all_rate_limited_exhausts(monkeypatch: pytest.MonkeyPatch) -> None:
    for var in ("AI_TEST_GROQ", "AI_TEST_GEMINI", "AI_TEST_OPENROUTER"):
        monkeypatch.setenv(var, "rate_limited")
    router = FailoverRouter(testmode.build_mock_providers())
    result = pytest.importorskip("asyncio").run(
        router.invoke("summarize", "Summarize.", "x")
    )
    assert not result.ok
    assert result.error is not None
    assert not result.error.all_unconfigured()

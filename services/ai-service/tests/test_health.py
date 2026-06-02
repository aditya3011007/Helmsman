"""S08-01 — /health endpoint + provider-key-presence reporting.

These tests assert the probe is fast (no upstream calls), reflects the live
environment, and that unmapped routes 404. They use FastAPI's synchronous
TestClient (backed by httpx) so no event loop wiring is needed.
"""

from __future__ import annotations

from collections.abc import Iterator

import pytest
from app.config import PROVIDER_KEY_ENV
from app.deps import get_router
from app.main import app
from app.router import FailoverRouter
from fastapi.testclient import TestClient

client = TestClient(app)


@pytest.fixture(autouse=True)
def _isolate(monkeypatch: pytest.MonkeyPatch) -> Iterator[None]:
    """No-keys baseline + a no-Redis router so /health never touches a real Redis."""
    for env_var in PROVIDER_KEY_ENV.values():
        monkeypatch.delenv(env_var, raising=False)
    # rate_limiter=None → /health reports rate_limits: null without any Redis call.
    app.dependency_overrides[get_router] = lambda: FailoverRouter([], rate_limiter=None)
    yield
    app.dependency_overrides.clear()


def test_health_ok_with_no_keys() -> None:
    resp = client.get("/health")
    assert resp.status_code == 200
    body = resp.json()
    assert body["status"] == "ok"
    assert body["providers_configured"] == {
        "groq": False,
        "gemini": False,
        "openrouter": False,
    }
    assert "version" in body


def test_health_reports_single_configured_provider(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    monkeypatch.setenv("GROQ_API_KEY", "gsk_test_dummy")
    body = client.get("/health").json()
    assert body["providers_configured"] == {
        "groq": True,
        "gemini": False,
        "openrouter": False,
    }


def test_health_reports_all_configured(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setenv("GROQ_API_KEY", "gsk_test_dummy")
    monkeypatch.setenv("GEMINI_API_KEY", "gem_test_dummy")
    monkeypatch.setenv("OPENROUTER_API_KEY", "or_test_dummy")
    body = client.get("/health").json()
    assert body["providers_configured"] == {
        "groq": True,
        "gemini": True,
        "openrouter": True,
    }


def test_whitespace_only_key_counts_as_unconfigured(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    monkeypatch.setenv("GROQ_API_KEY", "   ")
    body = client.get("/health").json()
    assert body["providers_configured"]["groq"] is False


def test_health_rate_limits_null_without_redis() -> None:
    body = client.get("/health").json()
    assert "rate_limits" in body
    assert body["rate_limits"] is None


def test_unmapped_root_returns_404() -> None:
    assert client.get("/").status_code == 404

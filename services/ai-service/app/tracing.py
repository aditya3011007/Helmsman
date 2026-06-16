"""OpenTelemetry tracing setup for the ai-service (Sprint 11 / S11-05, ADR-031).

``setup_tracing(app)`` stands up an OTLP/gRPC exporter to the OTel Collector and
instruments the FastAPI server + the httpx client. Because FastAPI
instrumentation extracts the inbound W3C ``traceparent`` (injected by the
worker's otelhttp transport), the ai-service's request span nests under the
worker's node-execute span — completing the one-trace-per-run picture across the
gateway/engine → worker → ai-service boundary.

Tracing is a no-op unless ``OTEL_EXPORTER_OTLP_ENDPOINT`` is set and
``OTEL_TRACES_ENABLED`` is not falsy, so unit tests and a keyless local boot
need no collector.
"""

from __future__ import annotations

import logging
import os

logger = logging.getLogger("helmsman.ai.tracing")

_FALSY = {"false", "0", "off", "no"}


def _enabled() -> bool:
    if os.getenv("OTEL_TRACES_ENABLED", "").strip().lower() in _FALSY:
        return False
    return bool(os.getenv("OTEL_EXPORTER_OTLP_ENDPOINT", "").strip())


def _endpoint_and_insecure() -> tuple[str, bool]:
    """Split OTEL_EXPORTER_OTLP_ENDPOINT into a gRPC target + TLS flag.

    ``http://`` (or a bare host:port) → insecure; ``https://`` → TLS.
    """
    raw = os.getenv("OTEL_EXPORTER_OTLP_ENDPOINT", "").strip()
    insecure = True
    if raw.startswith("https://"):
        insecure = False
        raw = raw[len("https://") :]
    elif raw.startswith("http://"):
        raw = raw[len("http://") :]
    return raw.rstrip("/"), insecure


def setup_tracing(app: object) -> bool:
    """Configure tracing for ``app``. Returns True when tracing was enabled.

    Imports live inside the function so the OTel packages are only required when
    tracing is actually switched on (the unit-test image can skip them).
    """
    if not _enabled():
        logger.info("tracing disabled (no OTLP endpoint configured)")
        return False

    try:
        from opentelemetry import trace
        from opentelemetry.exporter.otlp.proto.grpc.trace_exporter import OTLPSpanExporter
        from opentelemetry.instrumentation.fastapi import FastAPIInstrumentor
        from opentelemetry.instrumentation.httpx import HTTPXClientInstrumentor
        from opentelemetry.sdk.resources import Resource
        from opentelemetry.sdk.trace import TracerProvider
        from opentelemetry.sdk.trace.export import BatchSpanProcessor
    except ImportError as exc:  # pragma: no cover — only if deps are missing.
        logger.warning("tracing requested but OTel packages missing: %s", exc)
        return False

    from app import __version__

    service_name = os.getenv("OTEL_SERVICE_NAME", "helmsman-ai-service")
    endpoint, insecure = _endpoint_and_insecure()

    resource = Resource.create(
        {"service.name": service_name, "service.version": __version__}
    )
    provider = TracerProvider(resource=resource)
    provider.add_span_processor(
        BatchSpanProcessor(OTLPSpanExporter(endpoint=endpoint, insecure=insecure))
    )
    trace.set_tracer_provider(provider)

    FastAPIInstrumentor.instrument_app(app)
    HTTPXClientInstrumentor().instrument()

    logger.info("tracing enabled → %s (service=%s)", endpoint, service_name)
    return True

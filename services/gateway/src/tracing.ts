// Helmsman gateway — OpenTelemetry bootstrap (Sprint 11 / S11-05, ADR-031).
//
// Loaded via `node --import ./dist/tracing.js dist/index.js` so the SDK starts
// — and registers the ESM module-load hook that auto-instrumentation relies on
// — BEFORE any application module (express/ioredis/pg/http) is imported. The
// SDK reads the standard OTEL_* env vars (service name, OTLP endpoint) set in
// docker-compose; spans export OTLP/gRPC to the OTel Collector, which forwards
// them to Tempo.
//
// The gateway's HTTP server spans form their own traces; the headline
// cross-service trace (engine → worker → ai-service) is propagated separately
// through the job message (see services/internal/jobs + the engine dispatcher).

import { NodeSDK } from '@opentelemetry/sdk-node';
import { OTLPTraceExporter } from '@opentelemetry/exporter-trace-otlp-grpc';
import { getNodeAutoInstrumentations } from '@opentelemetry/auto-instrumentations-node';
import { Resource } from '@opentelemetry/resources';
import { ATTR_SERVICE_NAME, ATTR_SERVICE_VERSION } from '@opentelemetry/semantic-conventions';

// Opt-out switch (tests / local runs that don't want a collector dependency).
const enabled = (process.env.OTEL_TRACES_ENABLED ?? 'true').toLowerCase() !== 'false';

if (enabled) {
  const sdk = new NodeSDK({
    resource: new Resource({
      [ATTR_SERVICE_NAME]: process.env.OTEL_SERVICE_NAME ?? 'helmsman-gateway',
      [ATTR_SERVICE_VERSION]: process.env.GATEWAY_VERSION ?? '0.1.0',
    }),
    // Endpoint/protocol come from OTEL_EXPORTER_OTLP_ENDPOINT (gRPC :4317).
    traceExporter: new OTLPTraceExporter(),
    instrumentations: [
      getNodeAutoInstrumentations({
        // fs spans are noisy and unhelpful here.
        '@opentelemetry/instrumentation-fs': { enabled: false },
        // http/express/ioredis/pg stay on (the gateway's real I/O surfaces).
      }),
    ],
  });

  sdk.start();

  const shutdown = (): void => {
    sdk
      .shutdown()
      .catch(() => undefined)
      .finally(() => process.exit(0));
  };
  process.once('SIGTERM', shutdown);
  process.once('SIGINT', shutdown);
}

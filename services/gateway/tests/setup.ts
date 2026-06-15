// Test environment defaults — applied before any other import. Vitest runs this
// via the `setupFiles` option in vitest.config.ts (added below if needed) OR
// when this file is imported at the top of each test file. We use the
// import-at-top pattern because it makes the dependency on env explicit.

process.env.NODE_ENV ??= 'test';
process.env.LOG_LEVEL ??= 'silent';

// Match the host-side compose port mappings (RUNBOOK).
process.env.DATABASE_URL ??=
  'postgresql://helmsman:helmsman_dev_only_change_me@localhost:5433/helmsman';
process.env.REDIS_URL ??= 'redis://localhost:6380/15'; // DB 15: dedicated test db

process.env.JWT_SECRET ??= 'a-test-secret-only-used-in-the-vitest-process';
process.env.JWT_ACCESS_TTL ??= '15m';
process.env.JWT_REFRESH_TTL ??= '7d';

// AES-256-GCM credentials key (ADR-030) — base64 of 32 bytes, test-only.
process.env.CREDENTIALS_ENCRYPTION_KEY ??= 'kWdxT0dJta+Z0FWtlGDuqSotP92f7/9A1WONuTe99P4=';

// Functional tests share one IP (127.0.0.1) + one redis DB (15), so the
// global per-IP limiter would otherwise throttle the suite itself — and
// flakily so, since files run in parallel and back-to-back reruns share the
// per-minute window. Set a high default so functional flows never self-throttle;
// the limiter's behaviour is asserted explicitly in rate-limit.test.ts, which
// overrides this to a tight value via setConfig().
process.env.RATE_LIMIT_PER_MIN ??= '100000';

process.env.GATEWAY_PORT ??= '4099';

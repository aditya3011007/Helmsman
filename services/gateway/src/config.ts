import { z } from 'zod';

const envSchema = z.object({
  NODE_ENV: z.enum(['development', 'test', 'production']).default('development'),
  LOG_LEVEL: z
    .enum(['fatal', 'error', 'warn', 'info', 'debug', 'trace', 'silent'])
    .default('info'),

  GATEWAY_PORT: z.coerce.number().int().positive().default(4000),

  DATABASE_URL: z.string().url(),

  REDIS_URL: z.string().url(),

  JWT_SECRET: z.string().min(16, 'JWT_SECRET must be at least 16 chars'),
  JWT_ACCESS_TTL: z.string().default('15m'),
  JWT_REFRESH_TTL: z.string().default('7d'),

  // AES-256-GCM key for credentials at rest (Sprint 11 / ADR-030). Base64 of
  // exactly 32 bytes. Validated to decode to 32 bytes in credentials/crypto.ts.
  CREDENTIALS_ENCRYPTION_KEY: z
    .string()
    .min(44, 'CREDENTIALS_ENCRYPTION_KEY must be base64 of 32 bytes (≥44 chars)'),

  RATE_LIMIT_PER_MIN: z.coerce.number().int().positive().default(100),
});

export type Config = z.infer<typeof envSchema>;

let cached: Config | undefined;

/**
 * Load + validate the environment. Memoized. Tests should NOT call this and
 * then mutate process.env — pass a custom config to `buildApp(config)` instead.
 */
export function loadConfig(): Config {
  if (cached) return cached;
  cached = parseConfig(process.env);
  return cached;
}

/** Parse a raw env-shaped object into a typed config. No memoization. */
export function parseConfig(raw: NodeJS.ProcessEnv | Record<string, string | undefined>): Config {
  const parsed = envSchema.safeParse(raw);
  if (!parsed.success) {
    const issues = parsed.error.issues
      .map((i) => `  ${i.path.join('.')}: ${i.message}`)
      .join('\n');
    throw new Error(`Invalid environment configuration:\n${issues}`);
  }
  return parsed.data;
}

/**
 * Seed the memoized config. Subsequent `loadConfig()` calls return this value.
 * Used by tests to override env-derived config without mutating `process.env`.
 */
export function setConfig(cfg: Config): Config {
  cached = cfg;
  return cfg;
}

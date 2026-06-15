import express from 'express';
import type { Express } from 'express';
import { createServer } from 'node:http';
import type { Server as HttpServer } from 'node:http';
import { Server as SocketIOServer } from 'socket.io';
import { pinoHttp } from 'pino-http';
import { logger } from './logger.js';
import { authRouter } from './auth/routes.js';
import { usersRouter } from './routes/users.js';
import { healthRouter } from './routes/health.js';
import { metricsRouter } from './metrics.js';
import { workflowsRouter } from './workflows/routes.js';
import { runsRouter } from './runs/routes.js';
import { credentialsRouter } from './credentials/routes.js';
import { webhooksRouter, workflowWebhooksRouter } from './webhooks/routes.js';
import { hooksRouter } from './hooks/routes.js';
import { schedulesRouter, workflowSchedulesRouter } from './schedules/routes.js';
import { traceIdMiddleware, TRACE_HEADER } from './middleware/traceId.js';
import { rateLimitMiddleware } from './middleware/rateLimit.js';
import { setupRunSockets } from './ws/socket.js';

export interface BuiltApp {
  app: Express;
  httpServer: HttpServer;
  io: SocketIOServer;
}

export function buildApp(): BuiltApp {
  const app = express();

  app.disable('x-powered-by');
  app.use(express.json({ limit: '256kb' }));
  app.use(traceIdMiddleware);
  app.use(
    pinoHttp({
      logger,
      genReqId: (req) => (req as { traceId?: string }).traceId ?? '',
      customProps: (req) => ({ trace_id: (req as { traceId?: string }).traceId }),
      // Health + metrics are scraped frequently; quiet them at info level.
      autoLogging: {
        ignore: (req) => req.url === '/health' || req.url === '/metrics',
      },
    }),
  );

  // /metrics and /health are NOT rate-limited so probes always succeed.
  app.use('/health', healthRouter);
  app.use('/metrics', metricsRouter);

  // /hooks is mounted BEFORE the global IP-scoped rate limiter so it
  // can apply its own per-token bucket (Sprint 7 / S07-01). A noisy
  // webhook must not drain the global IP bucket for the rest of the
  // API.
  app.use('/hooks', hooksRouter);

  // Everything else is rate-limited.
  app.use(rateLimitMiddleware);

  app.use('/auth', authRouter);
  app.use('/users', usersRouter);
  // Owner-scoped webhook CRUD nests under /workflows/:wfId/webhooks so
  // every handler has the workflow id in scope; flat /webhooks/:id is
  // for read/update/delete by id. Same pattern for schedules.
  app.use('/workflows/:wfId/webhooks', workflowWebhooksRouter);
  app.use('/webhooks', webhooksRouter);
  app.use('/workflows/:wfId/schedules', workflowSchedulesRouter);
  app.use('/schedules', schedulesRouter);
  app.use('/workflows', workflowsRouter);
  app.use('/runs', runsRouter);
  app.use('/credentials', credentialsRouter);

  app.use((_req, res) => {
    res.status(404).json({ error: 'not_found' });
  });

  // Centralised error fallback. Express 4 detects 4-arg handlers as errors.
  app.use(
    (err: unknown, req: express.Request, res: express.Response, _next: express.NextFunction) => {
      req.log?.error({ err }, 'unhandled error');
      res.setHeader(TRACE_HEADER, req.traceId);
      res.status(500).json({ error: 'internal_error', trace_id: req.traceId });
    },
  );

  const httpServer = createServer(app);
  const io = new SocketIOServer(httpServer, {
    cors: { origin: '*' },
    path: '/ws',
    // Snappier dead-connection detection for the live view: a client that
    // drops off the network is declared disconnected within ~pingInterval +
    // pingTimeout (~8s) so the browser flips to "Reconnecting" promptly
    // (Sprint 10 / S10-07) rather than waiting out the 45s defaults.
    pingInterval: 5000,
    pingTimeout: 5000,
  });
  // Sprint 10 / ADR-027/028: ticket-authed handshake + per-run room
  // subscribe/snapshot handlers. The redis→room fan-out subscriber is
  // started separately in index.ts (production) / per-test (so buildApp
  // stays free of a live redis subscription).
  setupRunSockets(io);

  return { app, httpServer, io };
}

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
import { traceIdMiddleware, TRACE_HEADER } from './middleware/traceId.js';
import { rateLimitMiddleware } from './middleware/rateLimit.js';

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

  // Everything else is rate-limited.
  app.use(rateLimitMiddleware);

  app.use('/auth', authRouter);
  app.use('/users', usersRouter);
  app.use('/workflows', workflowsRouter);
  app.use('/runs', runsRouter);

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
  });
  // Sprint 10 wires the real run-event handlers; for Sprint 2 we just keep the
  // server attached so the gateway is the single listener on the port.
  io.on('connection', (socket) => {
    logger.debug({ socketId: socket.id }, 'socket connected (no handlers yet)');
  });

  return { app, httpServer, io };
}

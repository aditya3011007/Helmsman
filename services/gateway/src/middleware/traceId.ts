import type { NextFunction, Request, Response } from 'express';
import { ulid } from 'ulid';

export const TRACE_HEADER = 'x-trace-id';

declare module 'express-serve-static-core' {
  interface Request {
    traceId: string;
  }
}

export function traceIdMiddleware(req: Request, res: Response, next: NextFunction): void {
  const incoming = req.header(TRACE_HEADER);
  const traceId = incoming && /^[A-Za-z0-9_-]{1,64}$/.test(incoming) ? incoming : ulid();
  req.traceId = traceId;
  res.setHeader(TRACE_HEADER, traceId);
  next();
}

import { randomBytes } from 'node:crypto';
import { getRedis } from '../redis/client.js';

/**
 * Sprint 10 / ADR-027 — short-lived single-use WebSocket tickets.
 *
 * The browser can't attach the httpOnly `hm_access` JWT to a Socket.io
 * handshake (it lives on the frontend origin and is not JS-readable —
 * ADR-025). Instead the Next BFF (server-side, holding the cookie) calls
 * `POST /auth/ws-ticket`, which mints an opaque ticket here. The browser
 * passes that ticket in the Socket.io handshake `auth` payload; the
 * handshake middleware consumes it (GETDEL — single use) to resolve the
 * user. The ticket is therefore never the long-lived credential: it is
 * 60-second, single-use, and scoped only to opening a WS.
 */

const TICKET_PREFIX = 'helmsman:ws:ticket:';

/** Ticket lifetime. Short on purpose — it only has to survive the round
 * trip from minting it to opening the socket. */
export const TICKET_TTL_SECONDS = 60;

/** Mint a single-use ticket for userId. Returns the opaque ticket string. */
export async function mintTicket(userId: string): Promise<string> {
  const ticket = randomBytes(24).toString('base64url'); // ~192 bits
  await getRedis().set(`${TICKET_PREFIX}${ticket}`, userId, 'EX', TICKET_TTL_SECONDS);
  return ticket;
}

/**
 * Atomically resolve + invalidate a ticket. Returns the userId, or null
 * when the ticket is missing / already consumed / expired. GETDEL makes
 * the read-and-delete atomic so a ticket can never be replayed.
 */
export async function consumeTicket(ticket: unknown): Promise<string | null> {
  if (typeof ticket !== 'string' || ticket.length === 0 || ticket.length > 128) {
    return null;
  }
  const userId = await getRedis().getdel(`${TICKET_PREFIX}${ticket}`);
  return userId ?? null;
}

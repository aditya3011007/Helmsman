import { proxyJson } from "@/lib/gateway";

/**
 * Sprint 10 / S10-02 (ADR-027) — mint a single-use WebSocket ticket (BFF).
 *
 * The browser calls this; the BFF attaches the access bearer (from the
 * httpOnly cookie) and proxies to the gateway's POST /auth/ws-ticket. The
 * browser uses the returned ticket in the Socket.io handshake — it never
 * sees the JWT.
 */
export function POST() {
  return proxyJson("/auth/ws-ticket", { method: "POST" });
}

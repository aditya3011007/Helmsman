"use client";

import * as React from "react";
import { io, type Socket } from "socket.io-client";

import {
  type NodeEventEnvelope,
  type RunEventEnvelope,
  type RunSnapshot,
  useRunStore,
} from "./store";

/**
 * Sprint 10 / S10-02 — live run WebSocket client (ADR-027/028).
 *
 * Mints a single-use ticket via the BFF (`POST /api/ws-ticket`), opens a
 * Socket.io connection to the gateway's `/ws`, subscribes to the run room,
 * and feeds the `run:snapshot` + `run:event` stream into the run store.
 *
 * The browser talks only to the gateway WS (the public surface) — the JWT
 * never leaves the httpOnly cookie. Reconnect-with-re-mint handling lands in
 * S10-07; here the socket lives for the run view and closes on unmount.
 */

// The browser reaches the gateway WS directly. Compose/dev maps the gateway
// to localhost:4001; override via NEXT_PUBLIC_GATEWAY_WS_URL at build time.
const WS_URL =
  process.env.NEXT_PUBLIC_GATEWAY_WS_URL ?? "http://localhost:4001";

export function useRunSocket(runId: string | null, enabled = true): void {
  const reset = useRunStore((s) => s.reset);
  const setConnection = useRunStore((s) => s.setConnection);
  const applySnapshot = useRunStore((s) => s.applySnapshot);
  const applyNodeEvent = useRunStore((s) => s.applyNodeEvent);
  const applyRunEvent = useRunStore((s) => s.applyRunEvent);

  React.useEffect(() => {
    if (!runId || !enabled) return;

    reset(runId);

    // `auth` is a FUNCTION so socket.io re-evaluates it before EVERY
    // (re)connection attempt — minting a fresh single-use ticket each time
    // (the prior one is consumed by the handshake's GETDEL). This is what
    // makes reconnection work with single-use tickets (ADR-027 / S10-07).
    const socket: Socket = io(WS_URL, {
      path: "/ws",
      transports: ["websocket"],
      reconnection: true,
      reconnectionAttempts: 10,
      forceNew: true,
      auth: (cb) => {
        fetch("/api/ws-ticket", { method: "POST" })
          .then((r) => (r.ok ? r.json() : Promise.reject(new Error(String(r.status)))))
          .then(({ ticket }) => cb({ ticket }))
          // Empty ticket → handshake rejects → socket.io retries (bounded).
          .catch(() => cb({ ticket: "" }));
      },
    });

    socket.on("connect", () => {
      // Re-subscribe on every (re)connect; the gateway replays a fresh
      // snapshot, which is the reconciliation point after a drop.
      setConnection("connected");
      socket.emit("subscribe", { run_id: runId });
    });
    socket.on("run:snapshot", (snap: RunSnapshot) => applySnapshot(snap));
    socket.on("run:event", (evt: NodeEventEnvelope | RunEventEnvelope) => {
      if (evt.kind === "node") applyNodeEvent(evt);
      else if (evt.kind === "run") applyRunEvent(evt);
    });
    // Drop → the manager will retry (reconnection: true).
    socket.on("disconnect", () => setConnection("reconnecting"));
    socket.io.on("reconnect_attempt", () => setConnection("reconnecting"));
    socket.io.on("reconnect_failed", () => setConnection("disconnected"));

    return () => {
      socket.close();
    };
  }, [
    runId,
    enabled,
    reset,
    setConnection,
    applySnapshot,
    applyNodeEvent,
    applyRunEvent,
  ]);
}

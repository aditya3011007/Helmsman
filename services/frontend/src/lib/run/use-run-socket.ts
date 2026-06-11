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

    let cancelled = false;
    let socket: Socket | undefined;

    reset(runId);

    void (async () => {
      // 1. Mint a single-use ticket through the BFF.
      let ticket: string;
      try {
        const res = await fetch("/api/ws-ticket", { method: "POST" });
        if (!res.ok) throw new Error(`ticket ${res.status}`);
        ticket = (await res.json()).ticket;
      } catch {
        if (!cancelled) setConnection("disconnected");
        return;
      }
      if (cancelled) return;

      // 2. Open the socket with the ticket in the handshake.
      socket = io(WS_URL, {
        path: "/ws",
        transports: ["websocket"],
        auth: { ticket },
        reconnection: false, // re-mint reconnect lands in S10-07
        forceNew: true,
      });

      socket.on("connect", () => {
        setConnection("connected");
        socket?.emit("subscribe", { run_id: runId });
      });
      socket.on("run:snapshot", (snap: RunSnapshot) => applySnapshot(snap));
      socket.on("run:event", (evt: NodeEventEnvelope | RunEventEnvelope) => {
        if (evt.kind === "node") applyNodeEvent(evt);
        else if (evt.kind === "run") applyRunEvent(evt);
      });
      socket.on("connect_error", () => setConnection("disconnected"));
      socket.on("disconnect", () => setConnection("disconnected"));
    })();

    return () => {
      cancelled = true;
      socket?.close();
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

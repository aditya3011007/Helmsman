import "server-only";

import { cookies } from "next/headers";

/**
 * Server-side gateway access (the BFF half of ADR-025).
 *
 * The browser NEVER calls the gateway directly and never holds the JWT in JS.
 * Next route handlers + server components reach the gateway through this module,
 * attaching the access token read from the httpOnly cookie.
 */

export const ACCESS_COOKIE = "hm_access";
export const REFRESH_COOKIE = "hm_refresh";

const isProd = process.env.NODE_ENV === "production";

// Access cookie ~ access-token TTL (15m); refresh cookie ~ refresh TTL (7d).
export const accessCookieOptions = {
  httpOnly: true,
  sameSite: "lax" as const,
  secure: isProd,
  path: "/",
  maxAge: 60 * 15,
};

export const refreshCookieOptions = {
  ...accessCookieOptions,
  maxAge: 60 * 60 * 24 * 7,
};

/**
 * Base URL for server→gateway calls. In compose this is the internal service
 * name; for local `make dev` point it at the host-mapped gateway (4001).
 */
export const GATEWAY_URL =
  process.env.GATEWAY_INTERNAL_URL ?? "http://localhost:4001";

/** Raw gateway call (no auth) — used by the auth route handlers. */
export function gatewayPost(path: string, body: unknown): Promise<Response> {
  return fetch(`${GATEWAY_URL}${path}`, {
    method: "POST",
    headers: { "content-type": "application/json" },
    body: JSON.stringify(body),
    cache: "no-store",
  });
}

/**
 * Authenticated gateway call for server components / route handlers. Attaches
 * the bearer from the access cookie. Route-guarded pages can assume the access
 * cookie is fresh (the middleware refreshes it before the page renders).
 */
export function gatewayFetch(path: string, init: RequestInit = {}): Promise<Response> {
  const access = cookies().get(ACCESS_COOKIE)?.value;
  const headers = new Headers(init.headers);
  if (access) headers.set("Authorization", `Bearer ${access}`);
  return fetch(`${GATEWAY_URL}${path}`, { ...init, headers, cache: "no-store" });
}

/**
 * Proxy a gateway path straight through to the browser (status + JSON body),
 * attaching the bearer. Used by the `/api/*` BFF route handlers so the browser
 * reaches the gateway only via Next.
 */
export async function proxyJson(
  path: string,
  init: RequestInit = {},
): Promise<Response> {
  const upstream = await gatewayFetch(path, init);
  const body = await upstream.text();
  return new Response(body, {
    status: upstream.status,
    headers: {
      "content-type": upstream.headers.get("content-type") ?? "application/json",
    },
  });
}

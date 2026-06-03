import { type NextRequest, NextResponse } from "next/server";

/**
 * Route guard + transparent access-token refresh (ADR-025).
 *
 * Protects the app routes (/workflows, /runs, /settings). Logic:
 *  - access cookie present  → allow (the 15m token is still valid).
 *  - no access, has refresh → call the gateway to rotate; set the new cookies
 *    on BOTH the forwarded request (so this navigation's RSC sees the fresh
 *    access) and the response (so the browser stores it); allow.
 *  - refresh failed / absent → clear cookies + redirect to /login.
 *
 * Centralising refresh here means server components can assume a valid access
 * cookie and never need to set cookies themselves (which RSCs can't do).
 */

const ACCESS_COOKIE = "hm_access";
const REFRESH_COOKIE = "hm_refresh";
const GATEWAY_URL =
  process.env.GATEWAY_INTERNAL_URL ?? "http://localhost:4001";

const isProd = process.env.NODE_ENV === "production";
const accessOpts = {
  httpOnly: true,
  sameSite: "lax" as const,
  secure: isProd,
  path: "/",
  maxAge: 60 * 15,
};
const refreshOpts = { ...accessOpts, maxAge: 60 * 60 * 24 * 7 };

function redirectToLogin(req: NextRequest): NextResponse {
  const url = new URL("/login", req.url);
  url.searchParams.set("from", req.nextUrl.pathname);
  const res = NextResponse.redirect(url);
  res.cookies.delete(ACCESS_COOKIE);
  res.cookies.delete(REFRESH_COOKIE);
  return res;
}

export async function middleware(req: NextRequest): Promise<NextResponse> {
  const access = req.cookies.get(ACCESS_COOKIE)?.value;
  if (access) return NextResponse.next();

  const refresh = req.cookies.get(REFRESH_COOKIE)?.value;
  if (!refresh) return redirectToLogin(req);

  let rotated: { accessToken: string; refreshToken: string };
  try {
    const r = await fetch(`${GATEWAY_URL}/auth/refresh`, {
      method: "POST",
      headers: { "content-type": "application/json" },
      body: JSON.stringify({ refreshToken: refresh }),
      cache: "no-store",
    });
    if (!r.ok) return redirectToLogin(req);
    rotated = await r.json();
  } catch {
    return redirectToLogin(req);
  }

  // Forward the fresh access to this request's RSC render.
  req.cookies.set(ACCESS_COOKIE, rotated.accessToken);
  const res = NextResponse.next({ request: req });
  res.cookies.set(ACCESS_COOKIE, rotated.accessToken, accessOpts);
  res.cookies.set(REFRESH_COOKIE, rotated.refreshToken, refreshOpts);
  return res;
}

export const config = {
  matcher: ["/workflows/:path*", "/runs/:path*", "/settings/:path*"],
};

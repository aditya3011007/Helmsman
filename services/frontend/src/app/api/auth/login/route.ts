import { NextResponse } from "next/server";

import {
  ACCESS_COOKIE,
  REFRESH_COOKIE,
  accessCookieOptions,
  gatewayPost,
  refreshCookieOptions,
} from "@/lib/gateway";

/** Proxy login to the gateway; on success store the JWT pair as httpOnly cookies. */
export async function POST(req: Request) {
  const body = await req.json().catch(() => ({}));
  const upstream = await gatewayPost("/auth/login", body);
  const data = await upstream.json().catch(() => ({}));
  if (!upstream.ok) {
    return NextResponse.json(data, { status: upstream.status });
  }
  const res = NextResponse.json({ user: data.user });
  res.cookies.set(ACCESS_COOKIE, data.accessToken, accessCookieOptions);
  res.cookies.set(REFRESH_COOKIE, data.refreshToken, refreshCookieOptions);
  return res;
}

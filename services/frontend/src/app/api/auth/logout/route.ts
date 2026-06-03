import { cookies } from "next/headers";
import { NextResponse } from "next/server";

import {
  ACCESS_COOKIE,
  REFRESH_COOKIE,
  gatewayPost,
} from "@/lib/gateway";

/** Revoke the refresh token at the gateway (best-effort) and clear the cookies. */
export async function POST() {
  const refresh = cookies().get(REFRESH_COOKIE)?.value;
  if (refresh) {
    await gatewayPost("/auth/logout", { refreshToken: refresh }).catch(() => {});
  }
  const res = new NextResponse(null, { status: 204 });
  res.cookies.delete(ACCESS_COOKIE);
  res.cookies.delete(REFRESH_COOKIE);
  return res;
}

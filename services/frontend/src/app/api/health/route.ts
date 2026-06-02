import { NextResponse } from "next/server";

/** Liveness probe for the docker-compose healthcheck. No upstream calls. */
export function GET() {
  return NextResponse.json({ status: "ok", service: "helmsman-frontend" });
}

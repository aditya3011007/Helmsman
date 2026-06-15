import { proxyJson } from "@/lib/gateway";

/** List credentials (metadata only — the gateway never returns the value). */
export function GET() {
  return proxyJson("/credentials");
}

/** Create a credential. Body: { name, type, value }. */
export async function POST(req: Request) {
  const body = await req.text();
  return proxyJson("/credentials", {
    method: "POST",
    headers: { "content-type": "application/json" },
    body,
  });
}

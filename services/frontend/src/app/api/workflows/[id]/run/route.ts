import { proxyJson } from "@/lib/gateway";

type Ctx = { params: { id: string } };

/**
 * Sprint 10 / S10-02 — manual run trigger (BFF).
 *
 * Proxies POST /workflows/:id/run to the gateway (bearer attached from the
 * httpOnly cookie). The gateway creates the run skeleton + enqueues it and
 * returns { run_id }; the browser then opens a WS room for that run_id.
 */
export async function POST(req: Request, { params }: Ctx) {
  const search = new URL(req.url).search; // forward ?version=N if present
  const body = await req.text();
  return proxyJson(`/workflows/${params.id}/run${search}`, {
    method: "POST",
    headers: { "content-type": "application/json" },
    body: body || "{}",
  });
}

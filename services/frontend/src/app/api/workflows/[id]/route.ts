import { proxyJson } from "@/lib/gateway";

type Ctx = { params: { id: string } };

/** Single workflow (+ latest version). */
export function GET(_req: Request, { params }: Ctx) {
  return proxyJson(`/workflows/${params.id}`);
}

/** Update a workflow → snapshots a new version. Body: { name?, dag }. */
export async function PUT(req: Request, { params }: Ctx) {
  const body = await req.text();
  return proxyJson(`/workflows/${params.id}`, {
    method: "PUT",
    headers: { "content-type": "application/json" },
    body,
  });
}

/** Delete a workflow. */
export function DELETE(_req: Request, { params }: Ctx) {
  return proxyJson(`/workflows/${params.id}`, { method: "DELETE" });
}

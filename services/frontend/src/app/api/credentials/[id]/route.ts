import { gatewayFetch } from "@/lib/gateway";

/**
 * Delete a credential. The gateway returns 204 (no body); we forward the
 * status with a null body (a 204 cannot carry a body — proxyJson's text()
 * round-trip would throw, so we don't use it here).
 */
export async function DELETE(_req: Request, { params }: { params: { id: string } }) {
  const upstream = await gatewayFetch(`/credentials/${params.id}`, { method: "DELETE" });
  return new Response(null, { status: upstream.status });
}

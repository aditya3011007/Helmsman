import { proxyJson } from "@/lib/gateway";

/** A single run + its node_runs. */
export function GET(_req: Request, { params }: { params: { id: string } }) {
  return proxyJson(`/runs/${params.id}`);
}

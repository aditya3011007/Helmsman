import { proxyJson } from "@/lib/gateway";

/** List the user's workflows. */
export function GET() {
  return proxyJson("/workflows");
}

/** Create a workflow. Body: { name, dag }. */
export async function POST(req: Request) {
  const body = await req.text();
  return proxyJson("/workflows", {
    method: "POST",
    headers: { "content-type": "application/json" },
    body,
  });
}

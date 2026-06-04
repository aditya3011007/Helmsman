import { proxyJson } from "@/lib/gateway";

/** List the user's runs (forwards pagination query params to the gateway). */
export function GET(req: Request) {
  const qs = new URL(req.url).search;
  return proxyJson(`/runs${qs}`);
}

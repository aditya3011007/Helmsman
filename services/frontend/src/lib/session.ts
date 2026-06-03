import "server-only";

import { gatewayFetch } from "./gateway";

export interface SessionUser {
  id: string;
  email: string;
  created_at?: string;
}

/**
 * Resolve the current user from `/users/me` (server-side). Returns null when
 * unauthenticated — callers in route-guarded pages redirect to /login.
 */
export async function getCurrentUser(): Promise<SessionUser | null> {
  try {
    const res = await gatewayFetch("/users/me");
    if (!res.ok) return null;
    const data = (await res.json()) as { user: SessionUser };
    return data.user ?? null;
  } catch {
    return null;
  }
}

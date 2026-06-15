/** Client-side credentials API — calls the Next BFF (`/api/credentials`).
 * The plaintext value is write-only; the server never returns it. */

export interface Credential {
  id: string;
  name: string;
  type: string;
  created_at: string;
}

export async function listCredentials(): Promise<Credential[]> {
  const res = await fetch("/api/credentials");
  if (!res.ok) throw new Error(`Failed to load credentials (${res.status})`);
  return (await res.json()).credentials;
}

export async function createCredential(input: {
  name: string;
  type: string;
  value: string;
}): Promise<Credential> {
  const res = await fetch("/api/credentials", {
    method: "POST",
    headers: { "content-type": "application/json" },
    body: JSON.stringify(input),
  });
  if (!res.ok) {
    const data = await res.json().catch(() => ({}));
    throw new Error(data?.message ?? data?.error ?? `Failed to create credential (${res.status})`);
  }
  return (await res.json()).credential;
}

export async function deleteCredential(id: string): Promise<void> {
  const res = await fetch(`/api/credentials/${id}`, { method: "DELETE" });
  if (!res.ok) throw new Error(`Failed to delete credential (${res.status})`);
}

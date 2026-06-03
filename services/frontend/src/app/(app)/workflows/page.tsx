import { redirect } from "next/navigation";

import { LogoutButton } from "@/components/auth/logout-button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { getCurrentUser } from "@/lib/session";

// Server component: the middleware guarantees a valid session for this route,
// and we resolve the user via the BFF to prove the end-to-end auth loop.
// The full workflows CRUD list replaces this in S09C-01; the app shell wraps
// it in S09A-03.
export default async function WorkflowsPage() {
  const user = await getCurrentUser();
  if (!user) redirect("/login");

  return (
    <main className="mx-auto flex min-h-screen w-full max-w-3xl flex-col gap-6 px-6 py-12">
      <div className="flex items-center justify-between">
        <h1 className="text-2xl font-bold tracking-tight">Workflows</h1>
        <LogoutButton />
      </div>
      <Card>
        <CardHeader>
          <CardTitle className="text-lg">
            Signed in as {user.email}
          </CardTitle>
        </CardHeader>
        <CardContent className="text-sm text-muted-foreground">
          Your session is active (JWT held in an httpOnly cookie — never exposed
          to client JavaScript). The workflows list and the visual editor land in
          the next stories of this sprint.
        </CardContent>
      </Card>
    </main>
  );
}

import { redirect } from "next/navigation";

import { PageHeader } from "@/components/shell/page-header";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
import { getCurrentUser } from "@/lib/session";

export const metadata = { title: "Settings · Helmsman" };

export default async function SettingsPage() {
  const user = await getCurrentUser();
  if (!user) redirect("/login");

  return (
    <div className="mx-auto flex w-full max-w-2xl flex-col gap-4">
      <PageHeader title="Settings" />

      <Card>
        <CardHeader>
          <CardTitle className="text-lg">Account</CardTitle>
          <CardDescription>Your Helmsman identity.</CardDescription>
        </CardHeader>
        <CardContent className="text-sm">
          <span className="text-muted-foreground">Email:</span> {user.email}
        </CardContent>
      </Card>

      <Card>
        <CardHeader>
          <CardTitle className="text-lg">Appearance</CardTitle>
        </CardHeader>
        <CardContent className="text-sm text-muted-foreground">
          Toggle light / dark with the sun-moon button in the top bar. Helmsman
          defaults to dark.
        </CardContent>
      </Card>

      <Card>
        <CardHeader>
          <CardTitle className="text-lg">Credentials</CardTitle>
        </CardHeader>
        <CardContent className="text-sm text-muted-foreground">
          Encrypted storage for free-tier API keys (used by HTTP nodes) is
          implemented in a later sprint. Your LLM provider keys live in the
          server&apos;s environment for now.
        </CardContent>
      </Card>
    </div>
  );
}

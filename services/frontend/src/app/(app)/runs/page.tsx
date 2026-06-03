import { PageHeader } from "@/components/shell/page-header";
import { Card, CardContent } from "@/components/ui/card";

export const metadata = { title: "Runs · Helmsman" };

// The live runs list (backed by a new gateway GET /runs) lands in S09C-02.
export default function RunsPage() {
  return (
    <div className="mx-auto w-full max-w-4xl">
      <PageHeader
        title="Runs"
        description="Execution history across your workflows."
      />
      <Card>
        <CardContent className="py-10 text-center text-sm text-muted-foreground">
          No runs yet. A run appears here each time a workflow is triggered by a
          webhook or a cron schedule. Triggering a run by hand arrives with the
          live-execution view.
        </CardContent>
      </Card>
    </div>
  );
}

import { PageHeader } from "@/components/shell/page-header";
import { Card, CardContent } from "@/components/ui/card";

// Renders inside the app shell. The full workflows list (create / rename /
// delete + cards) replaces this body in S09C-01; the editor canvas is S09B.
export default function WorkflowsPage() {
  return (
    <div className="mx-auto w-full max-w-4xl">
      <PageHeader
        title="Workflows"
        description="Build and manage your automation workflows."
      />
      <Card>
        <CardContent className="py-10 text-center text-sm text-muted-foreground">
          The workflows list and the visual editor land in the next stories of
          this sprint. Your session is active and the shell is wired.
        </CardContent>
      </Card>
    </div>
  );
}

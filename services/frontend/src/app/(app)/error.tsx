"use client";

import { AlertTriangle } from "lucide-react";

import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";

/** App-group error boundary — a real recovery UI, never a raw stack trace. */
export default function AppError({
  error,
  reset,
}: {
  error: Error & { digest?: string };
  reset: () => void;
}) {
  return (
    <div className="mx-auto flex w-full max-w-md flex-col items-center gap-4 py-16 text-center">
      <Card className="flex flex-col items-center gap-4 p-8">
        <AlertTriangle className="h-8 w-8 text-destructive" />
        <div>
          <p className="font-medium">Something went wrong</p>
          <p className="mt-1 text-sm text-muted-foreground">
            {error.message || "An unexpected error occurred."}
          </p>
        </div>
        <Button onClick={reset}>Try again</Button>
      </Card>
    </div>
  );
}

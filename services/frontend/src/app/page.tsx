import { Anchor, GitBranch, Sparkles, Workflow } from "lucide-react";
import Link from "next/link";

import { Button } from "@/components/ui/button";

const FEATURES = [
  {
    icon: Workflow,
    title: "Visual workflows",
    body: "Drag nodes onto a canvas, wire them together, configure each — no YAML.",
  },
  {
    icon: Sparkles,
    title: "AI nodes, $0",
    body: "Summarize, classify, extract, generate — Groq → Gemini → OpenRouter free-tier failover.",
  },
  {
    icon: GitBranch,
    title: "Distributed engine",
    body: "A Go worker pool executes your DAG concurrently with retries and live status.",
  },
];

export default function LandingPage() {
  return (
    <main className="flex min-h-screen flex-col items-center justify-center gap-12 px-6 py-16">
      <div className="flex flex-col items-center gap-4 text-center">
        <div className="flex items-center gap-3">
          <Anchor className="h-10 w-10 text-primary" aria-hidden />
          <h1 className="text-4xl font-bold tracking-tight sm:text-5xl">Helmsman</h1>
        </div>
        <p className="max-w-xl text-balance text-lg text-muted-foreground">
          A self-hosted AI workflow automation engine. Build automations
          visually, run them on a distributed worker pool, watch every node
          execute live.
        </p>
        <div className="mt-2 flex gap-3">
          <Button asChild size="lg">
            <Link href="/login">Log in</Link>
          </Button>
          <Button asChild size="lg" variant="outline">
            <Link href="/register">Create account</Link>
          </Button>
        </div>
      </div>

      <div className="grid w-full max-w-4xl gap-4 sm:grid-cols-3">
        {FEATURES.map(({ icon: Icon, title, body }) => (
          <div
            key={title}
            className="rounded-lg border bg-card p-5 text-card-foreground"
          >
            <Icon className="mb-3 h-6 w-6 text-primary" aria-hidden />
            <h2 className="mb-1 font-semibold">{title}</h2>
            <p className="text-sm text-muted-foreground">{body}</p>
          </div>
        ))}
      </div>
    </main>
  );
}

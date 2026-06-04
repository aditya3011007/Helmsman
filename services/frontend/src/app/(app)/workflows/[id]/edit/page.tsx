import { notFound, redirect } from "next/navigation";

import type { Dag } from "@helmsman/shared-types";

import { WorkflowCanvas } from "@/components/editor/canvas";
import { gatewayFetch } from "@/lib/gateway";

interface WorkflowDetailResponse {
  workflow: { id: string; name: string };
  version: { version: number; dag_json: Dag } | null;
}

// An empty workflow starts with a single manual trigger so the canvas is never blank.
const EMPTY_DAG: Dag = {
  nodes: [
    {
      id: "n_start",
      type: "trigger.manual",
      position: { x: 80, y: 80 },
      config: {},
    },
  ],
  edges: [],
} as Dag;

export default async function EditWorkflowPage({
  params,
}: {
  params: { id: string };
}) {
  const res = await gatewayFetch(`/workflows/${params.id}`);
  if (res.status === 401) redirect("/login");
  if (res.status === 404) notFound();
  if (!res.ok) {
    throw new Error(`Failed to load workflow (${res.status})`);
  }

  const data = (await res.json()) as WorkflowDetailResponse;
  const dag = data.version?.dag_json ?? EMPTY_DAG;

  return (
    <WorkflowCanvas
      workflowId={data.workflow.id}
      name={data.workflow.name}
      dag={dag}
    />
  );
}

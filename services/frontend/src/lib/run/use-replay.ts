"use client";

import * as React from "react";

import type { NodeRun } from "@/lib/api/runs";

/**
 * History replay (Sprint 10 / S10-06). Presentation-only: steps the canvas
 * through the recorded node transitions (ordered by start time) so a finished
 * run can be re-watched for the demo. It re-executes nothing — it just drives
 * an overlay status map that the run canvas renders in place of the real
 * (final) statuses while a replay is in progress.
 */

const sleep = (ms: number) => new Promise<void>((r) => setTimeout(r, ms));

export function useReplay(nodeRuns: NodeRun[] | undefined) {
  const [replayStatuses, setReplayStatuses] = React.useState<
    Record<string, string> | null
  >(null);
  const [isReplaying, setIsReplaying] = React.useState(false);
  const cancelled = React.useRef(false);

  // Stop any in-flight replay if the component unmounts.
  React.useEffect(
    () => () => {
      cancelled.current = true;
    },
    [],
  );

  const replay = React.useCallback(async () => {
    if (!nodeRuns || nodeRuns.length === 0 || isReplaying) return;
    cancelled.current = false;
    setIsReplaying(true);

    // Execution order: by started_at (ISO strings sort chronologically),
    // unstarted nodes last.
    const order = [...nodeRuns].sort((a, b) => {
      const as = a.started_at ?? "￿";
      const bs = b.started_at ?? "￿";
      return as < bs ? -1 : as > bs ? 1 : 0;
    });

    const acc: Record<string, string> = {};
    for (const n of nodeRuns) acc[n.node_id] = "pending";
    setReplayStatuses({ ...acc });
    await sleep(300);

    for (const n of order) {
      if (cancelled.current) return;
      acc[n.node_id] = "running";
      setReplayStatuses({ ...acc });
      await sleep(550);
      if (cancelled.current) return;
      acc[n.node_id] = n.status; // settle to the recorded terminal status
      setReplayStatuses({ ...acc });
      await sleep(250);
    }

    setIsReplaying(false);
    // Hold the final frame briefly, then hand back to the real statuses.
    await sleep(1500);
    if (!cancelled.current) setReplayStatuses(null);
  }, [nodeRuns, isReplaying]);

  return { replayStatuses, isReplaying, replay };
}

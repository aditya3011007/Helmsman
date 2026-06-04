import { describe, expect, it } from "vitest";

import { getNodeDescriptor } from "@helmsman/shared-types";
import type { Dag } from "@helmsman/shared-types";

import { dagToFlow, flowToDag } from "./dag";
import { defaultConfig, zodToFormFields } from "./zod-form";

describe("zodToFormFields", () => {
  it("maps action.http fields to the right kinds", () => {
    const fields = zodToFormFields(getNodeDescriptor("action.http")!.configSchema)!;
    const byName = Object.fromEntries(fields.map((f) => [f.name, f]));
    expect(byName.method.kind).toBe("select");
    expect(byName.method.options).toContain("GET");
    expect(byName.url.kind).toBe("text");
    expect(byName.url.required).toBe(true);
    expect(byName.headers.kind).toBe("json");
    expect(byName.timeoutMs.kind).toBe("number");
    // the advanced retry override is omitted from the basic form
    expect(byName.retry).toBeUndefined();
  });

  it("maps ai.classify (prompt/input textarea, labels string-array)", () => {
    const fields = zodToFormFields(getNodeDescriptor("ai.classify")!.configSchema)!;
    const byName = Object.fromEntries(fields.map((f) => [f.name, f]));
    expect(byName.prompt.kind).toBe("textarea");
    expect(byName.input.kind).toBe("textarea");
    expect(byName.provider.kind).toBe("select");
    expect(byName.labels.kind).toBe("string-array");
  });

  it("returns an empty field list for the config-less manual trigger", () => {
    const fields = zodToFormFields(getNodeDescriptor("trigger.manual")!.configSchema);
    expect(fields).toEqual([]);
  });

  it("seeds defaults (provider=auto, http method/timeout)", () => {
    expect(defaultConfig(getNodeDescriptor("ai.summarize")!.configSchema)).toMatchObject({
      provider: "auto",
    });
    expect(defaultConfig(getNodeDescriptor("action.http")!.configSchema)).toMatchObject({
      timeoutMs: 15000,
    });
  });
});

describe("DAG round-trip", () => {
  it("dagToFlow → flowToDag preserves nodes, edges, configs, positions", () => {
    const dag: Dag = {
      nodes: [
        { id: "n_a", type: "trigger.manual", position: { x: 10, y: 20 }, config: {} },
        {
          id: "n_b",
          type: "action.http",
          position: { x: 200, y: 60 },
          config: { method: "GET", url: "https://example.com", headers: {}, timeoutMs: 15000 },
        },
      ],
      edges: [{ source: "n_a", target: "n_b" }],
    } as Dag;

    const flow = dagToFlow(dag);
    expect(flow.nodes).toHaveLength(2);
    expect(flow.edges).toHaveLength(1);

    const back = flowToDag(flow.nodes, flow.edges);
    expect(back).toEqual(dag);
  });
});

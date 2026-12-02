// @vitest-environment node
import { describe, expect, it } from "vitest";
import {
  computeEdgeGeometry,
  computeFitTransform,
  createGraphSimulation,
  settleSimulation,
  type GraphPoint,
} from "./graph-layout";

describe("graph-layout", () => {
  it("settles deterministically and separates overlapping nodes", () => {
    const nodes = [
      { id: "n1", radius: 14, degree: 2 },
      { id: "n2", radius: 12, degree: 1 },
      { id: "n3", radius: 12, degree: 1 },
      { id: "n4", radius: 9, degree: 0 },
    ];
    const edges = [
      { source: "n1", target: "n2", kind: "dependency" as const },
      { source: "n1", target: "n3", kind: "parent" as const },
    ];

    const simA = createGraphSimulation(nodes, edges);
    settleSimulation(simA);
    const simB = createGraphSimulation(nodes, edges);
    settleSimulation(simB);

    expect(simA.alpha).toBe(0);
    expect(simA.nodes.map((n) => [n.id, n.x, n.y])).toEqual(
      simB.nodes.map((n) => [n.id, n.x, n.y]),
    );

    // Every pair of nodes should be cleanly separated without overlapping.
    for (let i = 0; i < simA.nodes.length; i++) {
      for (let j = i + 1; j < simA.nodes.length; j++) {
        const a = simA.nodes[i]!;
        const b = simA.nodes[j]!;
        const dist = Math.hypot(b.x - a.x, b.y - a.y);
        expect(dist).toBeGreaterThan(a.radius + b.radius);
      }
    }
  });

  it("preserves prior node positions across updates", () => {
    const prev = new Map<string, GraphPoint>([
      ["n1", { x: 100, y: -40 }],
      ["n2", { x: 240, y: -40 }],
    ]);
    const sim = createGraphSimulation(
      [
        { id: "n1", radius: 12, degree: 1 },
        { id: "n2", radius: 12, degree: 1 },
      ],
      [{ source: "n1", target: "n2", kind: "dependency" }],
      prev,
    );

    expect(sim.nodeById.get("n1")?.x).toBe(100);
    expect(sim.nodeById.get("n2")?.x).toBe(240);
    expect(sim.alpha).toBeLessThan(1);
  });

  it("fits nodes cleanly within viewport bounds", () => {
    const fit = computeFitTransform(
      [
        { x: -200, y: -150, radius: 12 },
        { x: 200, y: 150, radius: 12 },
      ],
      800,
      600,
    );

    expect(fit.scale).toBeGreaterThanOrEqual(0.25);
    expect(fit.scale).toBeLessThanOrEqual(1.25);
    // Horizontal midpoint lands centered; vertical midpoint shifts slightly up
    // to leave room for labels rendered below the bottom row of nodes.
    expect(fit.x).toBeCloseTo(400, 0);
    expect(fit.y).toBeGreaterThan(250);
    expect(fit.y).toBeLessThan(310);
  });

  it("renders straight paths for single edges and opposing curves for parallel edges", () => {
    const single = computeEdgeGeometry(
      { x: 0, y: 0 },
      { x: 200, y: 0 },
      10,
      10,
      "a",
      "b",
      0,
      1,
    );
    expect(single.path).toContain(" L ");
    expect(single.midY).toBeCloseTo(0, 5);

    const parallel0 = computeEdgeGeometry(
      { x: 0, y: 0 },
      { x: 200, y: 0 },
      10,
      10,
      "a",
      "b",
      0,
      2,
    );
    const parallel1 = computeEdgeGeometry(
      { x: 200, y: 0 },
      { x: 0, y: 0 },
      10,
      10,
      "b",
      "a",
      1,
      2,
    );
    expect(parallel0.path).toContain(" Q ");
    expect(parallel1.path).toContain(" Q ");
    // Opposite sides of the chord so edges never collide.
    expect(parallel0.midY).toBeLessThan(0);
    expect(parallel1.midY).toBeGreaterThan(0);
  });
});

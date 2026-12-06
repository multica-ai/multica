import type { GraphEdgeKind } from "./graph-model";

export interface LayoutNodeInput {
  id: string;
  radius: number;
  degree: number;
}

export interface LayoutEdgeInput {
  source: string;
  target: string;
  kind: GraphEdgeKind;
}

export interface LayoutNode {
  id: string;
  x: number;
  y: number;
  vx: number;
  vy: number;
  radius: number;
  degree: number;
  fx: number | null;
  fy: number | null;
}

export interface GraphSimulation {
  nodes: LayoutNode[];
  nodeById: Map<string, LayoutNode>;
  edges: LayoutEdgeInput[];
  alpha: number;
}

export interface GraphPoint {
  x: number;
  y: number;
}

export interface GraphTransform {
  x: number;
  y: number;
  scale: number;
}

export interface EdgeGeometry {
  path: string;
  midX: number;
  midY: number;
}

const GOLDEN_ANGLE = Math.PI * (3 - Math.sqrt(5));

const EDGE_REST_LENGTH: Record<GraphEdgeKind, number> = {
  parent: 170,
  dependency: 220,
  duplicate: 165,
};

const EDGE_STIFFNESS: Record<GraphEdgeKind, number> = {
  parent: 0.065,
  dependency: 0.055,
  duplicate: 0.06,
};

const ALPHA_DECAY = 0.965;
const ALPHA_MIN = 0.006;
const VELOCITY_DAMPING = 0.78;
const MAX_DISPLACEMENT = 28;
const LABEL_CLEARANCE_X = 115;
const LABEL_CLEARANCE_Y = 66;

/**
 * Deterministic initial placement + simulation state.
 * Preserves existing node positions across live updates so the user's mental
 * map stays stable when a single issue or edge changes.
 */
export function createGraphSimulation(
  nodeInputs: readonly LayoutNodeInput[],
  edges: readonly LayoutEdgeInput[],
  previousPositions?: ReadonlyMap<string, GraphPoint>,
): GraphSimulation {
  const connected = nodeInputs.filter((n) => n.degree > 0);
  const isolated = nodeInputs.filter((n) => n.degree === 0);

  const nodes: LayoutNode[] = [];
  const nodeById = new Map<string, LayoutNode>();

  let connectedMaxR = 160;
  for (let i = 0; i < connected.length; i++) {
    const input = connected[i]!;
    const prev = previousPositions?.get(input.id);
    const angle = i * GOLDEN_ANGLE;
    const r = i === 0 ? 0 : 96 + 64 * Math.sqrt(i);
    if (r > connectedMaxR) connectedMaxR = r;
    const node: LayoutNode = {
      id: input.id,
      x: prev ? prev.x : Math.cos(angle) * r,
      y: prev ? prev.y : Math.sin(angle) * r,
      vx: 0,
      vy: 0,
      radius: input.radius,
      degree: input.degree,
      fx: null,
      fy: null,
    };
    nodes.push(node);
    nodeById.set(node.id, node);
  }

  // Place isolated issues neatly in an outer ring (or compact spiral when all
  // nodes are isolated) so they never overlap the connected core.
  const allIsolated = connected.length === 0;
  const ringBase = allIsolated ? 0 : Math.max(290, connectedMaxR + 135);
  for (let i = 0; i < isolated.length; i++) {
    const input = isolated[i]!;
    const prev = previousPositions?.get(input.id);
    let x: number;
    let y: number;
    if (prev) {
      x = prev.x;
      y = prev.y;
    } else if (allIsolated) {
      const angle = i * GOLDEN_ANGLE;
      const r = i === 0 ? 0 : 108 * Math.sqrt(i);
      x = Math.cos(angle) * r;
      y = Math.sin(angle) * r;
    } else {
      const angle = (i / Math.max(1, isolated.length)) * Math.PI * 2 - Math.PI / 2;
      const ringLayer = Math.floor(i / 24);
      const r = ringBase + ringLayer * 96;
      x = Math.cos(angle) * r;
      y = Math.sin(angle) * r;
    }
    const node: LayoutNode = {
      id: input.id,
      x,
      y,
      vx: 0,
      vy: 0,
      radius: input.radius,
      degree: input.degree,
      fx: null,
      fy: null,
    };
    nodes.push(node);
    nodeById.set(node.id, node);
  }

  const validEdges = edges.filter(
    (edge) =>
      edge.source !== edge.target &&
      nodeById.has(edge.source) &&
      nodeById.has(edge.target),
  );

  // When reusing mostly-existing positions, start with lower energy so minor
  // edits glide softly instead of exploding the canvas.
  const preservedCount = previousPositions
    ? nodes.filter((n) => previousPositions.has(n.id)).length
    : 0;
  const alpha =
    nodes.length <= 1
      ? 0
      : preservedCount === nodes.length && preservedCount > 0
        ? 0.25
        : 1;

  return {
    nodes,
    nodeById,
    edges: validEdges,
    alpha,
  };
}

/** Advance the force-directed simulation by one or more physics ticks. */
export function stepSimulation(sim: GraphSimulation, iterations = 1): boolean {
  const { nodes, nodeById, edges } = sim;
  const count = nodes.length;
  if (count <= 1 || sim.alpha < ALPHA_MIN) {
    sim.alpha = 0;
    return false;
  }

  for (let iter = 0; iter < iterations; iter++) {
    if (sim.alpha < ALPHA_MIN) {
      sim.alpha = 0;
      return false;
    }

    const alpha = sim.alpha;
    const fxArr = new Float64Array(count);
    const fyArr = new Float64Array(count);

    // 1. Pairwise repulsion + collision separation
    for (let i = 0; i < count; i++) {
      const a = nodes[i]!;
      for (let j = i + 1; j < count; j++) {
        const b = nodes[j]!;
        let dx = b.x - a.x;
        let dy = b.y - a.y;
        let distSq = dx * dx + dy * dy;
        if (distSq < 1) {
          // Deterministic micro-nudge to break coincident overlap
          const angle = ((i * 31 + j * 17) % 360) * (Math.PI / 180);
          dx = Math.cos(angle);
          dy = Math.sin(angle);
          distSq = 1;
        }
        const dist = Math.sqrt(distSq);
        const nx = dx / dist;
        const ny = dy / dist;

        const repulsionStrength =
          10500 + 750 * Math.sqrt(a.degree + b.degree);
        let force = repulsionStrength / (distSq + 400);

        // Elliptical label-aware collision keeps circles and their 2-line
        // labels from overlapping even in dense hubs.
        const minDistX = a.radius + b.radius + LABEL_CLEARANCE_X;
        const minDistY = a.radius + b.radius + LABEL_CLEARANCE_Y;
        const ex = dx / minDistX;
        const ey = dy / minDistY;
        const ellipseDist = Math.sqrt(ex * ex + ey * ey);
        if (ellipseDist < 1) {
          force += (1 - ellipseDist) * 28;
        }

        const pushX = nx * force * alpha;
        const pushY = ny * force * alpha;
        fxArr[i] = (fxArr[i] ?? 0) - pushX;
        fyArr[i] = (fyArr[i] ?? 0) - pushY;
        fxArr[j] = (fxArr[j] ?? 0) + pushX;
        fyArr[j] = (fyArr[j] ?? 0) + pushY;
      }
    }

    // 2. Edge spring attraction
    const indexById = new Map<string, number>();
    for (let i = 0; i < count; i++) {
      indexById.set(nodes[i]!.id, i);
    }

    for (const edge of edges) {
      const si = indexById.get(edge.source);
      const ti = indexById.get(edge.target);
      if (si === undefined || ti === undefined) continue;
      const source = nodes[si]!;
      const target = nodes[ti]!;
      const dx = target.x - source.x;
      const dy = target.y - source.y;
      const dist = Math.sqrt(dx * dx + dy * dy) || 1;
      const rest = EDGE_REST_LENGTH[edge.kind];
      const stiffness = EDGE_STIFFNESS[edge.kind];
      const displacement = dist - rest;
      const force = displacement * stiffness * alpha;
      const pullX = (dx / dist) * force;
      const pullY = (dy / dist) * force;

      const sourceMass = 1 + source.degree * 0.14;
      const targetMass = 1 + target.degree * 0.14;
      const totalMass = sourceMass + targetMass;
      const sourceWeight = targetMass / totalMass;
      const targetWeight = sourceMass / totalMass;

      fxArr[si] = (fxArr[si] ?? 0) + pullX * sourceWeight * 2;
      fyArr[si] = (fyArr[si] ?? 0) + pullY * sourceWeight * 2;
      fxArr[ti] = (fxArr[ti] ?? 0) - pullX * targetWeight * 2;
      fyArr[ti] = (fyArr[ti] ?? 0) - pullY * targetWeight * 2;
    }

    // 3. Gentle center gravity (so disconnected clusters remain compact)
    const hasConnected = edges.length > 0;
    for (let i = 0; i < count; i++) {
      const node = nodes[i]!;
      const gravity = node.degree > 0 || !hasConnected ? 0.015 : 0.008;
      fxArr[i] = (fxArr[i] ?? 0) - node.x * gravity * alpha;
      fyArr[i] = (fyArr[i] ?? 0) - node.y * gravity * alpha;
    }

    // 4. Integrate velocities & positions
    for (let i = 0; i < count; i++) {
      const node = nodes[i]!;
      if (node.fx !== null && node.fy !== null) {
        node.x = node.fx;
        node.y = node.fy;
        node.vx = 0;
        node.vy = 0;
        continue;
      }
      node.vx = (node.vx + fxArr[i]!) * VELOCITY_DAMPING;
      node.vy = (node.vy + fyArr[i]!) * VELOCITY_DAMPING;
      const speed = Math.sqrt(node.vx * node.vx + node.vy * node.vy);
      if (speed > MAX_DISPLACEMENT) {
        const clamp = MAX_DISPLACEMENT / speed;
        node.vx *= clamp;
        node.vy *= clamp;
      }
      node.x += node.vx;
      node.y += node.vy;
    }

    // Keep nodeById references consistent (same objects mutated in-place)
    void nodeById;
    sim.alpha *= ALPHA_DECAY;
  }

  return sim.alpha >= ALPHA_MIN;
}

/** Run the simulation synchronously until settled (for crisp initial layout and reduced motion). */
export function settleSimulation(sim: GraphSimulation, maxSteps = 160): void {
  if (sim.nodes.length <= 1) {
    sim.alpha = 0;
    return;
  }
  for (let i = 0; i < maxSteps; i++) {
    if (!stepSimulation(sim, 1)) break;
  }
  sim.alpha = 0;
}

/** Compute pan/zoom transform that fits all nodes comfortably inside the viewport. */
export function computeFitTransform(
  nodes: readonly Pick<LayoutNode, "x" | "y" | "radius">[],
  viewportWidth: number,
  viewportHeight: number,
  padding = 72,
): GraphTransform {
  if (viewportWidth <= 0 || viewportHeight <= 0) {
    return { x: 0, y: 0, scale: 1 };
  }
  if (nodes.length === 0) {
    return { x: viewportWidth / 2, y: viewportHeight / 2, scale: 1 };
  }
  if (nodes.length === 1) {
    const only = nodes[0]!;
    return {
      x: viewportWidth / 2 - only.x,
      y: viewportHeight / 2 - only.y,
      scale: 1,
    };
  }

  let minX = Infinity;
  let maxX = -Infinity;
  let minY = Infinity;
  let maxY = -Infinity;

  // Include room for node circles and labels below each node
  const labelMarginX = 72;
  const labelMarginY = 44;
  for (const node of nodes) {
    minX = Math.min(minX, node.x - node.radius - labelMarginX);
    maxX = Math.max(maxX, node.x + node.radius + labelMarginX);
    minY = Math.min(minY, node.y - node.radius - 24);
    maxY = Math.max(maxY, node.y + node.radius + labelMarginY);
  }

  const graphWidth = Math.max(1, maxX - minX);
  const graphHeight = Math.max(1, maxY - minY);
  const availWidth = Math.max(1, viewportWidth - padding * 2);
  const availHeight = Math.max(1, viewportHeight - padding * 2);

  const scale = Math.min(1.25, Math.max(0.25, Math.min(availWidth / graphWidth, availHeight / graphHeight)));
  const centerX = (minX + maxX) / 2;
  const centerY = (minY + maxY) / 2;

  return {
    x: viewportWidth / 2 - centerX * scale,
    y: viewportHeight / 2 - centerY * scale,
    scale,
  };
}

/**
 * Compute SVG path + label midpoint for an edge trimmed to node boundaries.
 * Multiple edges between the same pair bow symmetrically so every relationship
 * remains clearly visible.
 */
export function computeEdgeGeometry(
  source: GraphPoint,
  target: GraphPoint,
  sourceRadius: number,
  targetRadius: number,
  sourceId: string,
  targetId: string,
  pairIndex: number,
  pairCount: number,
): EdgeGeometry {
  const dx = target.x - source.x;
  const dy = target.y - source.y;
  const dist = Math.sqrt(dx * dx + dy * dy);
  if (dist < 0.001) {
    return {
      path: `M ${source.x} ${source.y} L ${target.x} ${target.y}`,
      midX: source.x,
      midY: source.y,
    };
  }

  const ux = dx / dist;
  const uy = dy / dist;
  const startPad = Math.min(sourceRadius + 3, dist * 0.4);
  const endPad = Math.min(targetRadius + 6, dist * 0.4);

  const x1 = source.x + ux * startPad;
  const y1 = source.y + uy * startPad;
  const x2 = target.x - ux * endPad;
  const y2 = target.y - uy * endPad;

  if (pairCount <= 1) {
    return {
      path: `M ${x1.toFixed(1)} ${y1.toFixed(1)} L ${x2.toFixed(1)} ${y2.toFixed(1)}`,
      midX: (x1 + x2) / 2,
      midY: (y1 + y2) / 2,
    };
  }

  // Canonical normal orientation ensures opposite-direction edges between the
  // same two nodes bow apart in opposite directions rather than colliding.
  const flip = sourceId > targetId ? -1 : 1;
  const nx = -uy * flip;
  const ny = ux * flip;
  const curveOffset = (pairIndex - (pairCount - 1) / 2) * 34;

  const cx = (x1 + x2) / 2 + nx * curveOffset;
  const cy = (y1 + y2) / 2 + ny * curveOffset;

  // Quadratic Bezier midpoint at t = 0.5
  const midX = 0.25 * x1 + 0.5 * cx + 0.25 * x2;
  const midY = 0.25 * y1 + 0.5 * cy + 0.25 * y2;

  return {
    path: `M ${x1.toFixed(1)} ${y1.toFixed(1)} Q ${cx.toFixed(1)} ${cy.toFixed(1)} ${x2.toFixed(1)} ${y2.toFixed(1)}`,
    midX,
    midY,
  };
}

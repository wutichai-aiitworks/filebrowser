// Commit-graph lane layout for a topo-ordered commit list.
//
// lanes[i] holds the sha that lane i is waiting for. Each commit takes the
// lane waiting for it, collapses any other lane waiting for the same sha (a
// branch joining back), hands its lane to its first parent and opens/joins
// lanes for further parents. A row is drawn from the lane array before and
// after its commit.

export interface GraphSegment {
  x1: number;
  y1: number;
  x2: number;
  y2: number;
  color: number;
}

export interface GraphRow {
  col: number;
  lanes: number; // drawn width in lanes
  segments: GraphSegment[];
  merge: boolean;
}

export const LANE_W = 14;
export const ROW_H = 46;
export const LANE_COLORS = 8;

export function layoutGraph(commits: ScmCommit[]): GraphRow[] {
  let lanes: (string | null)[] = [];
  const colorOf: number[] = [];
  let nextColor = 0;
  const rows: GraphRow[] = [];
  const mid = ROW_H / 2;
  const x = (i: number) => i * LANE_W + LANE_W / 2;

  const freeLane = () => {
    const i = lanes.indexOf(null);
    if (i >= 0) return i;
    lanes.push(null);
    return lanes.length - 1;
  };

  for (const c of commits) {
    let col = lanes.indexOf(c.sha);
    if (col < 0) {
      col = freeLane();
      colorOf[col] = nextColor++ % LANE_COLORS;
    }
    const before = lanes.slice();
    const segments: GraphSegment[] = [];

    // Incoming lines from the previous row.
    before.forEach((sha, i) => {
      if (sha === null) return;
      if (sha === c.sha) {
        segments.push({
          x1: x(i),
          y1: 0,
          x2: x(col),
          y2: mid,
          color: colorOf[i],
        });
        if (i !== col) lanes[i] = null; // joined into this commit
      }
    });

    // Hand the lane to the parents.
    const [first, ...rest] = c.parents;
    lanes[col] = first ?? null;
    const outgoing: number[] = [];
    if (first) outgoing.push(col);
    for (const p of rest) {
      let j = lanes.indexOf(p);
      if (j < 0) {
        j = freeLane();
        lanes[j] = p;
        colorOf[j] = nextColor++ % LANE_COLORS;
      }
      outgoing.push(j);
    }
    for (const j of outgoing) {
      segments.push({
        x1: x(col),
        y1: mid,
        x2: x(j),
        y2: ROW_H,
        color: colorOf[j],
      });
    }

    // Pass-through lanes.
    before.forEach((sha, i) => {
      if (sha === null || sha === c.sha) return;
      const j = lanes.indexOf(sha);
      if (j >= 0) {
        segments.push({
          x1: x(i),
          y1: 0,
          x2: x(j),
          y2: ROW_H,
          color: colorOf[j] ?? colorOf[i],
        });
      }
    });

    while (lanes.length && lanes[lanes.length - 1] === null) lanes.pop();
    rows.push({
      col,
      lanes: Math.max(before.length, lanes.length, col + 1),
      segments,
      merge: c.parents.length > 1,
    });
    lanes = lanes.slice();
  }
  return rows;
}

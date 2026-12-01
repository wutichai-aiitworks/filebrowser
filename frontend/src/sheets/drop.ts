// Drag-and-drop into the spreadsheet editor: pure helpers (no Univer runtime,
// testable in Node). The editor wires them to DOM/Univer events.
//
//   • files (.xlsx/.csv/.tsv/.fbsheet) → each source sheet becomes a new sheet
//   • Alt/⌥ + a single CSV/TSV       → its grid is inserted at the drop cell
//   • HTML table / text from other apps → grid inserted at the drop cell
import type {
  ICellData,
  IStyleData,
  IWorkbookData,
  IWorksheetData,
} from "@univerjs/presets";
import { inferCell } from "./io/csv";
import { sheetFormatOf, type SheetFormat } from "./model";

export type DropPlan =
  | { kind: "files"; files: File[] }
  | { kind: "html"; html: string; text: string }
  | { kind: "text"; text: string }
  | { kind: "none" };

/** Decide what a drop carries. Files win over text (a file drag also has text). */
export function planDrop(dt: DataTransfer | null): DropPlan {
  if (!dt) return { kind: "none" };
  const files = Array.from(dt.files ?? []);
  if (files.length) return { kind: "files", files };
  const html = dt.getData("text/html");
  const text = dt.getData("text/plain");
  if (html && /<table[\s>]/i.test(html)) return { kind: "html", html, text };
  if (text) return { kind: "text", text };
  return { kind: "none" };
}

/** True while dragging something we could accept (used to show the hint). */
export function isAcceptableDrag(dt: DataTransfer | null): boolean {
  if (!dt) return false;
  const types = Array.from(dt.types ?? []);
  return (
    types.includes("Files") ||
    types.includes("text/plain") ||
    types.includes("text/html")
  );
}

export interface ClassifiedFiles {
  sheets: { file: File; format: SheetFormat }[];
  unsupported: File[];
  tooLarge: File[];
}

export function classifyFiles(
  files: File[],
  maxBytes: number
): ClassifiedFiles {
  const out: ClassifiedFiles = { sheets: [], unsupported: [], tooLarge: [] };
  for (const file of files) {
    const format = sheetFormatOf(file.name);
    if (!format) out.unsupported.push(file);
    else if (file.size > maxBytes) out.tooLarge.push(file);
    else out.sheets.push({ file, format });
  }
  return out;
}

/** Text from other apps: tabs → grid; otherwise one value per line. */
export function parseDroppedText(text: string): string[][] {
  const lines = text.replace(/\r\n?/g, "\n").replace(/\n+$/, "").split("\n");
  if (lines.length === 1 && !lines[0].includes("\t")) return [[lines[0]]];
  return lines.map((line) => line.split("\t"));
}

/**
 * First <table> of an HTML fragment → text grid (colspan/rowspan expanded as
 * empty cells). DOMParser never executes scripts; only textContent is read.
 */
export function parseHtmlTable(
  html: string,
  parser: DOMParser = new DOMParser()
): string[][] | null {
  const doc = parser.parseFromString(html, "text/html");
  const table = doc.querySelector("table");
  if (!table) return null;
  const grid: string[][] = [];
  const occupied: boolean[][] = []; // cells covered by an earlier col/rowspan
  Array.from(table.querySelectorAll("tr")).forEach((tr, r) => {
    grid[r] ??= [];
    let c = 0;
    for (const cell of Array.from(tr.children)) {
      if (!/^(TD|TH)$/i.test(cell.tagName)) continue;
      while (occupied[r]?.[c]) c++;
      const td = cell as HTMLTableCellElement;
      const colspan = Math.max(1, Math.min(100, td.colSpan || 1));
      const rowspan = Math.max(1, Math.min(1000, td.rowSpan || 1));
      for (let dr = 0; dr < rowspan; dr++) {
        for (let dc = 0; dc < colspan; dc++) {
          (occupied[r + dr] ??= [])[c + dc] = true;
          (grid[r + dr] ??= [])[c + dc] ??= "";
        }
      }
      grid[r][c] = (td.textContent ?? "").replace(/\s+/g, " ").trim();
      c += colspan;
    }
  });
  return grid.length
    ? grid.map((row) => Array.from(row, (v) => v ?? ""))
    : null;
}

/** Rectangular ICellData grid; numbers are inferred, "=..." stays literal text. */
export function gridToCells(grid: string[][]): ICellData[][] {
  const width = Math.max(0, ...grid.map((r) => r.length));
  return grid.map((row) => {
    const out: ICellData[] = [];
    for (let c = 0; c < width; c++) out.push(inferCell(row[c] ?? "") ?? {});
    return out;
  });
}

/** Grid of a CSV/TSV-like single-sheet workbook (for Alt+drop insertion). */
export function sheetToCells(
  wb: IWorkbookData,
  sheetId = wb.sheetOrder[0]
): ICellData[][] {
  const sheet = wb.sheets[sheetId];
  const matrix = (sheet?.cellData ?? {}) as Record<
    number,
    Record<number, ICellData>
  >;
  const rows = Object.keys(matrix).map(Number);
  if (!rows.length) return [];
  const maxRow = Math.max(...rows);
  const maxCol = Math.max(
    ...rows.flatMap((r) => Object.keys(matrix[r]).map(Number))
  );
  const out: ICellData[][] = [];
  for (let r = 0; r <= maxRow; r++) {
    const line: ICellData[] = [];
    for (let c = 0; c <= maxCol; c++) line.push(matrix[r]?.[c] ?? {});
    out.push(line);
  }
  return out;
}

/**
 * Copy a sheet out of its source workbook so it can be inserted into another:
 * style ids are replaced by the style objects (ids are per-workbook).
 */
export function detachSheet(
  wb: IWorkbookData,
  sheetId: string
): Partial<IWorksheetData> {
  const src = wb.sheets[sheetId] ?? {};
  const resolve = (s: ICellData["s"]): IStyleData | null | undefined =>
    typeof s === "string" ? (wb.styles[s] ?? undefined) : (s ?? undefined);

  const cellData: Record<number, Record<number, ICellData>> = {};
  for (const [r, row] of Object.entries(
    (src.cellData ?? {}) as Record<number, Record<number, ICellData>>
  )) {
    for (const [c, cell] of Object.entries(row ?? {})) {
      if (!cell) continue;
      const copy: ICellData = { ...cell };
      if (cell.s) {
        const st = resolve(cell.s);
        if (st) copy.s = { ...st };
        else delete copy.s;
      }
      (cellData[+r] ??= {})[+c] = copy;
    }
  }
  const mapStyles = <T extends { s?: ICellData["s"] }>(
    data: Record<number, T> | undefined
  ) => {
    const out: Record<number, T> = {};
    for (const [k, v] of Object.entries(data ?? {})) {
      if (!v) continue;
      const st = v.s ? resolve(v.s) : undefined;
      out[+k] = st ? { ...v, s: { ...st } } : { ...v, s: undefined };
    }
    return out;
  };

  return {
    ...src,
    cellData,
    rowData: mapStyles(src.rowData as Record<number, { s?: ICellData["s"] }>),
    columnData: mapStyles(
      src.columnData as Record<number, { s?: ICellData["s"] }>
    ),
    defaultStyle:
      typeof src.defaultStyle === "string"
        ? resolve(src.defaultStyle)
        : src.defaultStyle,
  };
}

/** "Sales" → "Sales (2)" if taken (case-insensitive, Excel's 31-char limit). */
export function uniqueSheetName(name: string, existing: string[]): string {
  const taken = new Set(existing.map((n) => n.toLowerCase()));
  const clean = (name.replace(/[\\/?*[\]:]/g, " ").trim() || "Sheet").slice(
    0,
    31
  );
  if (!taken.has(clean.toLowerCase())) return clean;
  for (let n = 2; n < 1000; n++) {
    const suffix = ` (${n})`;
    const candidate = clean.slice(0, 31 - suffix.length) + suffix;
    if (!taken.has(candidate.toLowerCase())) return candidate;
  }
  return `${clean.slice(0, 20)} ${Date.now().toString(36)}`;
}

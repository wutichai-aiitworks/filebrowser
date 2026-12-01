// Format-neutral helpers around Univer's IWorkbookData snapshot.
//
// Only `import type` from Univer here: the IO adapters must stay importable in
// Node (vitest) and must not pull the multi-MB engine into their chunk. Enum
// values are mirrored as plain constants instead.
import type {
  ICellData,
  IStyleData,
  IWorkbookData,
  IWorksheetData,
} from "@univerjs/presets";

export type SheetFormat = "xlsx" | "csv" | "tsv" | "fbsheet";

const FORMAT_BY_EXT: Record<string, SheetFormat> = {
  ".xlsx": "xlsx",
  ".csv": "csv",
  ".tsv": "tsv",
  ".fbsheet": "fbsheet",
};

/** Spreadsheet format for a file name/extension, or null if not a sheet. */
export function sheetFormatOf(nameOrExt: string): SheetFormat | null {
  const i = nameOrExt.lastIndexOf(".");
  if (i < 0) return null;
  return FORMAT_BY_EXT[nameOrExt.slice(i).toLowerCase()] ?? null;
}

// Mirrors of Univer enums (values are part of Univer's persisted format).
export const CellValueType = {
  STRING: 1,
  NUMBER: 2,
  BOOLEAN: 3,
  FORCE_STRING: 4,
} as const;
export const BooleanNumber = { FALSE: 0, TRUE: 1 } as const;
export const HorizontalAlign = {
  LEFT: 1,
  CENTER: 2,
  RIGHT: 3,
  JUSTIFIED: 4,
  DISTRIBUTED: 6,
} as const;
export const VerticalAlign = { TOP: 1, MIDDLE: 2, BOTTOM: 3 } as const;
export const WrapStrategy = { OVERFLOW: 1, CLIP: 2, WRAP: 3 } as const;
export const SheetHidden = { VISIBLE: 0, HIDDEN: 1, VERY_HIDDEN: 2 } as const;
/** LocaleType.EN_US */
export const DEFAULT_LOCALE = "enUS";

// Excel-like geometry so imported files look the way they do in Excel.
export const DEFAULT_COL_WIDTH_PX = 64;
export const DEFAULT_ROW_HEIGHT_PX = 20;
export const MIN_ROWS = 1000;
export const MIN_COLS = 26;

export type CellMatrix = Record<number, Record<number, ICellData>>;

let idCounter = 0;
/** Short unique id for workbooks/sheets/styles (not security relevant). */
export function newId(prefix = ""): string {
  idCounter = (idCounter + 1) % 1e6;
  return `${prefix}${Date.now().toString(36)}${idCounter.toString(36)}${Math.random().toString(36).slice(2, 6)}`;
}

export function emptySheet(
  name: string,
  id = newId("s"),
  rows = MIN_ROWS,
  cols = MIN_COLS
): Partial<IWorksheetData> & { id: string } {
  return {
    id,
    name,
    rowCount: rows,
    columnCount: cols,
    defaultColumnWidth: DEFAULT_COL_WIDTH_PX,
    defaultRowHeight: DEFAULT_ROW_HEIGHT_PX,
    freeze: { xSplit: 0, ySplit: 0, startRow: -1, startColumn: -1 },
    mergeData: [],
    cellData: {},
    rowData: {},
    columnData: {},
    showGridlines: BooleanNumber.TRUE,
  };
}

export function emptyWorkbook(name: string): IWorkbookData {
  const sheet = emptySheet("Sheet1");
  return {
    id: newId("wb"),
    name,
    appVersion: "fb-sheets-1",
    locale: DEFAULT_LOCALE as IWorkbookData["locale"],
    styles: {},
    sheetOrder: [sheet.id],
    sheets: { [sheet.id]: sheet },
  };
}

/** Deduplicating style registry used by importers. */
export class StyleRegistry {
  readonly styles: Record<string, IStyleData> = {};
  private byKey = new Map<string, string>();

  /** Returns a style id, or undefined for an empty style. */
  intern(style: IStyleData): string | undefined {
    const keys = Object.keys(style);
    if (keys.length === 0) return undefined;
    const key = JSON.stringify(style, keys.sort());
    let id = this.byKey.get(key);
    if (!id) {
      id = `st${this.byKey.size}`;
      this.byKey.set(key, id);
      this.styles[id] = style;
    }
    return id;
  }
}

/** Resolve a cell/row/column style reference against the workbook style table. */
export function resolveStyle(
  wb: IWorkbookData,
  s: ICellData["s"] | undefined
): IStyleData | null {
  if (!s) return null;
  if (typeof s === "string") return wb.styles[s] ?? null;
  return s;
}

/** Plain text of a rich-text cell body (Univer docs stream ends in "\r\n"). */
export function richTextToPlain(cell: ICellData): string | null {
  const stream = cell.p?.body?.dataStream;
  if (typeof stream !== "string") return null;
  return stream.replace(/\r\n$/, "").replace(/\r/g, "\n");
}

export function isBooleanTrue(v: unknown): boolean {
  return v === true || v === 1 || String(v).toUpperCase() === "TRUE";
}

/** Iterate the populated cells of a sheet in row-major order. */
export function* eachCell(
  sheet: Partial<IWorksheetData>
): Generator<[number, number, ICellData]> {
  const matrix = (sheet.cellData ?? {}) as CellMatrix;
  const rows = Object.keys(matrix)
    .map(Number)
    .sort((a, b) => a - b);
  for (const r of rows) {
    const row = matrix[r];
    if (!row) continue;
    const cols = Object.keys(row)
      .map(Number)
      .sort((a, b) => a - b);
    for (const c of cols) {
      const cell = row[c];
      if (cell) yield [r, c, cell];
    }
  }
}

/** Bounding box of populated cells, or null for an empty sheet. */
export function usedExtent(
  sheet: Partial<IWorksheetData>
): { rows: number; cols: number } | null {
  let rows = -1;
  let cols = -1;
  for (const [r, c, cell] of eachCell(sheet)) {
    const empty = cell.v === undefined || cell.v === null || cell.v === "";
    if (empty && !cell.f && !cell.p) continue;
    rows = Math.max(rows, r);
    cols = Math.max(cols, c);
  }
  return rows < 0 ? null : { rows: rows + 1, cols: cols + 1 };
}

/** Display value used for value-only formats (CSV): computed value or text. */
export function cellText(cell: ICellData): string {
  if (cell.v !== undefined && cell.v !== null) {
    if (cell.t === CellValueType.BOOLEAN)
      return isBooleanTrue(cell.v) ? "TRUE" : "FALSE";
    return String(cell.v);
  }
  return richTextToPlain(cell) ?? "";
}

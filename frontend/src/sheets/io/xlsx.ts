// .xlsx ⇄ Univer workbook via ExcelJS (MIT).
//
// Univer's own xlsx exchange is a Pro feature, so this adapter owns fidelity.
// Covered: values, formulas (incl. shared), dates, number formats, fonts,
// fills, borders, alignment/wrap/rotation, merges, freeze panes, column widths,
// row heights, hidden rows/cols/sheets, tab colours. Anything else is reported
// by ../fidelity.ts so the UI can stop a lossy overwrite.
import ExcelJS from "exceljs";
import type {
  IBorderData,
  IBorderStyleData,
  ICellData,
  IStyleData,
  IWorkbookData,
  IWorksheetData,
} from "@univerjs/presets";
import {
  BooleanNumber,
  CellValueType,
  DEFAULT_COL_WIDTH_PX,
  DEFAULT_ROW_HEIGHT_PX,
  HorizontalAlign,
  MIN_COLS,
  MIN_ROWS,
  SheetHidden,
  StyleRegistry,
  VerticalAlign,
  WrapStrategy,
  eachCell,
  emptySheet,
  emptyWorkbook,
  isBooleanTrue,
  newId,
  resolveStyle,
  richTextToPlain,
  type CellMatrix,
} from "../model";
import { packageIssues, type FidelityIssue } from "../fidelity";
import { prepareXlsx } from "./ooxml";

/** Excel's column limit (XFD). */
const EXCEL_MAX_COLS = 16384;

// ── Units ───────────────────────────────────────────────────────────────────
// Excel column width is in "characters" of the default font (Calibri 11 ≈ 7px
// per char + 5px padding); row height is in points.
export const colWidthToPx = (w: number) => Math.round(w * 7 + 5);
export const pxToColWidth = (px: number) =>
  Math.max(0, Math.round(((px - 5) / 7) * 100) / 100);
export const ptToPx = (pt: number) => Math.round((pt * 4) / 3);
export const pxToPt = (px: number) => Math.round(px * 0.75 * 100) / 100;

// Excel serial dates (1900 system). ExcelJS materialises date cells as UTC Dates.
const EXCEL_EPOCH_MS = Date.UTC(1899, 11, 30);
export const dateToSerial = (d: Date) =>
  (d.getTime() - EXCEL_EPOCH_MS) / 86_400_000;

// ── Colours ─────────────────────────────────────────────────────────────────
// Default Office (2013+) theme, in Excel's theme-index order (lt1/dk1 swapped).
const OFFICE_THEME = [
  "FFFFFF",
  "000000",
  "E7E6E6",
  "44546A",
  "4472C4",
  "ED7D31",
  "A5A5A5",
  "FFC000",
  "5B9BD5",
  "70AD47",
  "0563C1",
  "954F72",
];

function applyTint(hex: string, tint: number): string {
  const ch = [0, 2, 4].map((i) => parseInt(hex.slice(i, i + 2), 16));
  const out = ch.map((c) =>
    Math.round(tint < 0 ? c * (1 + tint) : c + (255 - c) * tint)
  );
  return out
    .map((c) => c.toString(16).padStart(2, "0"))
    .join("")
    .toUpperCase();
}

/** ExcelJS colour → "#RRGGBB" (null when unresolvable / "auto"). */
export function excelColorToHex(
  c: (Partial<ExcelJS.Color> & { tint?: number; indexed?: number }) | undefined
): string | null {
  if (!c) return null;
  let hex: string | undefined;
  if (typeof c.argb === "string" && /^[0-9a-f]{6,8}$/i.test(c.argb)) {
    hex = c.argb.slice(-6);
  } else if (typeof c.theme === "number" && OFFICE_THEME[c.theme]) {
    hex = OFFICE_THEME[c.theme];
  }
  if (!hex) return null;
  if (typeof c.tint === "number" && c.tint !== 0) hex = applyTint(hex, c.tint);
  return `#${hex.toUpperCase()}`;
}

/** Univer colour string ("#RGB", "#RRGGBB", "rgb(r,g,b)") → ExcelJS ARGB. */
export function cssColorToArgb(
  css: string | null | undefined | void
): string | null {
  if (!css) return null;
  const s = css.trim();
  let m = /^#([0-9a-f]{3})$/i.exec(s);
  if (m)
    return `FF${m[1]
      .split("")
      .map((x) => x + x)
      .join("")
      .toUpperCase()}`;
  m = /^#([0-9a-f]{6})$/i.exec(s);
  if (m) return `FF${m[1].toUpperCase()}`;
  m = /^rgba?\(\s*(\d+)\s*,\s*(\d+)\s*,\s*(\d+)/i.exec(s);
  if (m) {
    return `FF${[m[1], m[2], m[3]]
      .map((n) => Math.min(255, +n).toString(16).padStart(2, "0"))
      .join("")
      .toUpperCase()}`;
  }
  return null;
}

// ── Borders ─────────────────────────────────────────────────────────────────
// Index = Univer BorderStyleTypes value.
const BORDER_STYLES: (ExcelJS.BorderStyle | null)[] = [
  null,
  "thin",
  "hair",
  "dotted",
  "dashed",
  "dashDot",
  "dashDotDot",
  "double",
  "medium",
  "mediumDashed",
  "mediumDashDot",
  "mediumDashDotDot",
  "slantDashDot",
  "thick",
];

function borderIn(
  b: Partial<ExcelJS.Border> | undefined
): IBorderStyleData | null {
  if (!b?.style) return null;
  const s = BORDER_STYLES.indexOf(b.style);
  if (s <= 0) return null;
  return {
    s,
    cl: { rgb: excelColorToHex(b.color) ?? "#000000" },
  } as IBorderStyleData;
}

function borderOut(
  b: IBorderStyleData | null | undefined | void
): Partial<ExcelJS.Border> | undefined {
  if (!b) return undefined;
  const style = BORDER_STYLES[b.s as number];
  if (!style) return undefined;
  const argb = cssColorToArgb(b.cl?.rgb);
  return argb ? { style, color: { argb } } : { style };
}

// ── Styles ──────────────────────────────────────────────────────────────────
const H_IN: Record<string, number> = {
  left: HorizontalAlign.LEFT,
  center: HorizontalAlign.CENTER,
  centerContinuous: HorizontalAlign.CENTER,
  right: HorizontalAlign.RIGHT,
  justify: HorizontalAlign.JUSTIFIED,
  distributed: HorizontalAlign.DISTRIBUTED,
};
const H_OUT: Record<number, ExcelJS.Alignment["horizontal"]> = {
  [HorizontalAlign.LEFT]: "left",
  [HorizontalAlign.CENTER]: "center",
  [HorizontalAlign.RIGHT]: "right",
  [HorizontalAlign.JUSTIFIED]: "justify",
  [HorizontalAlign.DISTRIBUTED]: "distributed",
};
const V_IN: Record<string, number> = {
  top: VerticalAlign.TOP,
  middle: VerticalAlign.MIDDLE,
  bottom: VerticalAlign.BOTTOM,
};
const V_OUT: Record<number, ExcelJS.Alignment["vertical"]> = {
  [VerticalAlign.TOP]: "top",
  [VerticalAlign.MIDDLE]: "middle",
  [VerticalAlign.BOTTOM]: "bottom",
};

export function styleIn(cell: ExcelJS.Cell): IStyleData {
  const st: IStyleData = {};
  const f = cell.font;
  if (f) {
    if (f.name) st.ff = f.name;
    if (f.size) st.fs = f.size;
    if (f.bold) st.bl = BooleanNumber.TRUE;
    if (f.italic) st.it = BooleanNumber.TRUE;
    if (f.underline && f.underline !== "none")
      st.ul = { s: BooleanNumber.TRUE };
    if (f.strike) st.st = { s: BooleanNumber.TRUE };
    const cl = excelColorToHex(f.color);
    if (cl && cl !== "#000000") st.cl = { rgb: cl };
  }
  const fill = cell.fill as ExcelJS.FillPattern | undefined;
  if (fill?.type === "pattern" && fill.pattern === "solid") {
    const bg = excelColorToHex(fill.fgColor);
    if (bg) st.bg = { rgb: bg };
  }
  const b = cell.border;
  if (b) {
    const bd: IBorderData = {};
    const t = borderIn(b.top),
      r = borderIn(b.right),
      bo = borderIn(b.bottom),
      l = borderIn(b.left);
    if (t) bd.t = t;
    if (r) bd.r = r;
    if (bo) bd.b = bo;
    if (l) bd.l = l;
    if (Object.keys(bd).length) st.bd = bd;
  }
  const a = cell.alignment;
  if (a) {
    if (a.horizontal && H_IN[a.horizontal])
      st.ht = H_IN[a.horizontal] as IStyleData["ht"];
    if (a.vertical && V_IN[a.vertical])
      st.vt = V_IN[a.vertical] as IStyleData["vt"];
    if (a.wrapText) st.tb = WrapStrategy.WRAP as IStyleData["tb"];
    if (a.textRotation === "vertical") st.tr = { a: 0, v: BooleanNumber.TRUE };
    else if (typeof a.textRotation === "number" && a.textRotation !== 0) {
      // Excel: 1..90 counter-clockwise, 91..180 → -1..-90 clockwise.
      const deg = a.textRotation > 90 ? 90 - a.textRotation : a.textRotation;
      st.tr = { a: deg };
    }
  }
  if (cell.numFmt && cell.numFmt !== "General") st.n = { pattern: cell.numFmt };
  return st;
}

export function styleOut(st: IStyleData, cell: ExcelJS.Cell): void {
  const font: Partial<ExcelJS.Font> = {};
  if (st.ff) font.name = st.ff;
  if (st.fs) font.size = st.fs;
  if (st.bl) font.bold = true;
  if (st.it) font.italic = true;
  if (st.ul?.s) font.underline = true;
  if (st.st?.s) font.strike = true;
  const cl = cssColorToArgb(st.cl?.rgb);
  if (cl) font.color = { argb: cl };
  if (Object.keys(font).length) cell.font = font as ExcelJS.Font;

  const bg = cssColorToArgb(st.bg?.rgb);
  if (bg)
    cell.fill = { type: "pattern", pattern: "solid", fgColor: { argb: bg } };

  if (st.bd) {
    const border: Partial<ExcelJS.Borders> = {};
    const t = borderOut(st.bd.t),
      r = borderOut(st.bd.r),
      b = borderOut(st.bd.b),
      l = borderOut(st.bd.l);
    if (t) border.top = t;
    if (r) border.right = r;
    if (b) border.bottom = b;
    if (l) border.left = l;
    if (Object.keys(border).length) cell.border = border as ExcelJS.Borders;
  }

  const align: Partial<ExcelJS.Alignment> = {};
  if (st.ht && H_OUT[st.ht]) align.horizontal = H_OUT[st.ht];
  if (st.vt && V_OUT[st.vt]) align.vertical = V_OUT[st.vt];
  if (st.tb === WrapStrategy.WRAP) align.wrapText = true;
  if (st.tr?.v) align.textRotation = "vertical";
  else if (st.tr?.a) align.textRotation = st.tr.a < 0 ? 90 - st.tr.a : st.tr.a;
  if (Object.keys(align).length) cell.alignment = align;

  if (st.n?.pattern) cell.numFmt = st.n.pattern;
}

// ── Values ──────────────────────────────────────────────────────────────────
type Scalar =
  | string
  | number
  | boolean
  | Date
  | ExcelJS.CellErrorValue
  | null
  | undefined;

function scalarIn(v: Scalar): Pick<ICellData, "v" | "t"> {
  if (v === null || v === undefined) return {};
  if (typeof v === "number") return { v, t: CellValueType.NUMBER };
  if (typeof v === "boolean") return { v, t: CellValueType.BOOLEAN };
  if (v instanceof Date) return { v: dateToSerial(v), t: CellValueType.NUMBER };
  if (typeof v === "object" && "error" in v) return { v: v.error };
  return { v: String(v), t: CellValueType.STRING };
}

/** ExcelJS cell → Univer cell (without style). Returns null for empty cells. */
export function valueIn(cell: ExcelJS.Cell): ICellData | null {
  const v = cell.value as ExcelJS.CellValue;
  if (v === null || v === undefined) return null;
  if (typeof v !== "object" || v instanceof Date) {
    const out = scalarIn(v as Scalar);
    // A date without an explicit date format would otherwise render as a serial.
    if (v instanceof Date && (!cell.numFmt || cell.numFmt === "General")) {
      cell.numFmt = "yyyy-mm-dd";
    }
    return out;
  }
  if ("formula" in v || "sharedFormula" in v) {
    // For shared-formula followers ExcelJS translates the master's formula.
    const formula = cell.formula;
    const res = scalarIn((v as ExcelJS.CellFormulaValue).result as Scalar);
    return formula ? { f: `=${formula}`, ...res } : res;
  }
  if ("richText" in v) {
    return {
      v: v.richText.map((r) => r.text).join(""),
      t: CellValueType.STRING,
    };
  }
  if ("hyperlink" in v) {
    return {
      v: String((v as ExcelJS.CellHyperlinkValue).text ?? ""),
      t: CellValueType.STRING,
    };
  }
  if ("error" in v) return { v: (v as ExcelJS.CellErrorValue).error };
  return null;
}

// ── Read ────────────────────────────────────────────────────────────────────
export interface XlsxImport {
  workbook: IWorkbookData;
  /** Features present in the file that a save would drop. */
  issues: Set<FidelityIssue>;
}

export async function xlsxToWorkbook(
  buf: ArrayBuffer,
  name: string
): Promise<XlsxImport> {
  if (buf.byteLength === 0)
    return { workbook: emptyWorkbook(name), issues: new Set() };

  const issues = packageIssues(buf);
  // Normalises what ExcelJS cannot read (namespace prefixes) and removes
  // defined names, whose ExcelJS model costs minutes on some files. See
  // ooxml.ts.
  const prepared = prepareXlsx(buf);
  if (prepared.definedNames) issues.add("definedNames");
  const xl = new ExcelJS.Workbook();
  await xl.xlsx.load(prepared.buf);
  if ((xl.properties as { date1904?: boolean }).date1904)
    issues.add("date1904");

  const registry = new StyleRegistry();
  const wb = emptyWorkbook(name);
  wb.sheetOrder = [];
  wb.sheets = {};

  xl.eachSheet((ws) => {
    const id = newId("s");
    const cellData: CellMatrix = {};
    let maxRow = 0;
    let maxCol = 0;

    ws.eachRow({ includeEmpty: false }, (row, rowNumber) => {
      row.eachCell({ includeEmpty: false }, (cell, colNumber) => {
        // Merge followers carry the master's value in ExcelJS; skip them.
        if (cell.isMerged && cell.master !== cell) {
          const s = registry.intern(styleIn(cell));
          if (s) (cellData[rowNumber - 1] ??= {})[colNumber - 1] = { s };
          return;
        }
        const raw = cell.value as ExcelJS.CellValue;
        if (raw && typeof raw === "object" && !(raw instanceof Date)) {
          if ("richText" in raw) issues.add("richText");
          if ("hyperlink" in raw) issues.add("hyperlinks");
        }
        if (cell.note) issues.add("comments");
        const out = valueIn(cell) ?? {};
        const s = registry.intern(styleIn(cell));
        if (s) out.s = s;
        if (Object.keys(out).length === 0) return;
        (cellData[rowNumber - 1] ??= {})[colNumber - 1] = out;
        maxRow = Math.max(maxRow, rowNumber);
        maxCol = Math.max(maxCol, colNumber);
      });
    });

    const wsAny = ws as unknown as {
      dataValidations?: { model?: Record<string, unknown> };
      conditionalFormattings?: unknown[];
      autoFilter?: unknown;
    };
    if (Object.keys(wsAny.dataValidations?.model ?? {}).length)
      issues.add("dataValidation");
    if (wsAny.conditionalFormattings?.length)
      issues.add("conditionalFormatting");
    if (wsAny.autoFilter) issues.add("autoFilter");

    const sheet = emptySheet(
      ws.name,
      id,
      Math.max(MIN_ROWS, maxRow + 100, ws.rowCount),
      Math.max(MIN_COLS, maxCol + 10, ws.columnCount)
    );
    sheet.cellData = cellData;

    const defaultColW = ws.properties.defaultColWidth;
    if (defaultColW) sheet.defaultColumnWidth = colWidthToPx(defaultColW);
    const defaultRowH = ws.properties.defaultRowHeight;
    if (defaultRowH) sheet.defaultRowHeight = ptToPx(defaultRowH);

    const columnData: NonNullable<IWorksheetData["columnData"]> = {};
    // columnCount only counts columns with values; formatted-only columns
    // (e.g. a hidden empty column) live in ws.columns.
    //
    // A <col> range often runs to the last column (XFD, 16384) to style
    // "everything to the right"; ExcelJS expands it into one column per
    // index. Only columns the sheet actually has matter, and the open-ended
    // range's width becomes the sheet's default width.
    const colDefs = Math.max(ws.columnCount, ws.columns?.length ?? 0);
    const lastCol =
      colDefs >= EXCEL_MAX_COLS ? ws.getColumn(EXCEL_MAX_COLS) : null;
    if (lastCol?.width && !lastCol.hidden && !defaultColW)
      sheet.defaultColumnWidth = colWidthToPx(lastCol.width);
    const usedCols = Math.min(colDefs, sheet.columnCount ?? colDefs);
    for (let c = 1; c <= usedCols; c++) {
      const col = ws.getColumn(c);
      const entry: { w?: number; hd?: 0 | 1 } = {};
      if (col.width) entry.w = colWidthToPx(col.width);
      if (col.hidden) entry.hd = BooleanNumber.TRUE;
      if (Object.keys(entry).length) columnData[c - 1] = entry;
    }
    sheet.columnData = columnData;

    const rowData: NonNullable<IWorksheetData["rowData"]> = {};
    ws.eachRow({ includeEmpty: true }, (row, r) => {
      const entry: { h?: number; hd?: 0 | 1; ia?: 0 | 1 } = {};
      if (row.height) {
        entry.h = ptToPx(row.height);
        entry.ia = BooleanNumber.FALSE; // explicit height: don't auto-fit
      }
      if (row.hidden) entry.hd = BooleanNumber.TRUE;
      if (Object.keys(entry).length) rowData[r - 1] = entry;
    });
    sheet.rowData = rowData;

    const merges: string[] = (ws.model as { merges?: string[] }).merges ?? [];
    sheet.mergeData = merges.map((ref) => {
      const [a, b] = ref.split(":");
      const tl = ws.getCell(a);
      const br = ws.getCell(b ?? a);
      return {
        startRow: Number(tl.row) - 1,
        startColumn: Number(tl.col) - 1,
        endRow: Number(br.row) - 1,
        endColumn: Number(br.col) - 1,
      };
    });

    const view = ws.views?.[0] as
      | Partial<ExcelJS.WorksheetViewFrozen>
      | undefined;
    if (view?.state === "frozen") {
      const x = view.xSplit ?? 0;
      const y = view.ySplit ?? 0;
      sheet.freeze = {
        xSplit: x,
        ySplit: y,
        startRow: y || -1,
        startColumn: x || -1,
      };
    }
    if (view && (view as { showGridLines?: boolean }).showGridLines === false) {
      sheet.showGridlines = BooleanNumber.FALSE;
    }

    const tab = excelColorToHex(
      ws.properties.tabColor as Partial<ExcelJS.Color>
    );
    if (tab) sheet.tabColor = tab;
    if (ws.state === "hidden") sheet.hidden = SheetHidden.HIDDEN;
    if (ws.state === "veryHidden") sheet.hidden = SheetHidden.VERY_HIDDEN;

    wb.sheetOrder.push(id);
    wb.sheets[id] = sheet;
  });

  if (wb.sheetOrder.length === 0)
    return { workbook: emptyWorkbook(name), issues };
  wb.styles = registry.styles;
  return { workbook: wb, issues };
}

// ── Write ───────────────────────────────────────────────────────────────────
/**
 * Resolves the effective formula of a cell. Univer stores autofilled/copied
 * formulas as `si` references to a master cell; only the live engine can
 * translate them, so the editor passes a resolver backed by the facade API.
 */
export type FormulaResolver = (
  sheetId: string,
  row: number,
  col: number
) => string | null;

export async function workbookToXlsx(
  wb: IWorkbookData,
  resolveFormula?: FormulaResolver
): Promise<Uint8Array> {
  const xl = new ExcelJS.Workbook();
  xl.creator = "File Browser";
  xl.modified = new Date();
  // Our cached results may be stale or absent: make Excel recalculate on open.
  xl.calcProperties = { fullCalcOnLoad: true };

  for (const sheetId of wb.sheetOrder) {
    const sheet = wb.sheets[sheetId];
    if (!sheet) continue;
    const freeze = sheet.freeze;
    const frozen = freeze && (freeze.xSplit > 0 || freeze.ySplit > 0);
    const ws = xl.addWorksheet(sheet.name ?? "Sheet", {
      state:
        sheet.hidden === SheetHidden.VERY_HIDDEN
          ? "veryHidden"
          : sheet.hidden
            ? "hidden"
            : "visible",
      properties: {
        tabColor: cssColorToArgb(sheet.tabColor)
          ? { argb: cssColorToArgb(sheet.tabColor)! }
          : undefined,
        defaultRowHeight: pxToPt(
          sheet.defaultRowHeight ?? DEFAULT_ROW_HEIGHT_PX
        ),
        defaultColWidth: pxToColWidth(
          sheet.defaultColumnWidth ?? DEFAULT_COL_WIDTH_PX
        ),
      } as Partial<ExcelJS.WorksheetProperties>,
      views: [
        {
          ...(frozen
            ? { state: "frozen", xSplit: freeze.xSplit, ySplit: freeze.ySplit }
            : { state: "normal" }),
          showGridLines: sheet.showGridlines !== BooleanNumber.FALSE,
        } as ExcelJS.WorksheetView,
      ],
    });

    for (const [c, col] of Object.entries(sheet.columnData ?? {})) {
      if (!col) continue;
      const xc = ws.getColumn(Number(c) + 1);
      if (col.w) xc.width = pxToColWidth(col.w);
      if (col.hd) xc.hidden = true;
    }
    for (const [r, row] of Object.entries(sheet.rowData ?? {})) {
      if (!row) continue;
      const xr = ws.getRow(Number(r) + 1);
      if (row.h && row.ia === BooleanNumber.FALSE) xr.height = pxToPt(row.h);
      if (row.hd) xr.hidden = true;
    }

    for (const [r, c, cell] of eachCell(sheet)) {
      const xc = ws.getCell(r + 1, c + 1);
      const formula =
        cell.f ?? (cell.si ? (resolveFormula?.(sheetId, r, c) ?? null) : null);
      const text = cell.p ? richTextToPlain(cell) : null;

      if (formula && formula.startsWith("=")) {
        const result =
          cell.v === null || cell.v === undefined
            ? undefined
            : cell.t === CellValueType.BOOLEAN
              ? isBooleanTrue(cell.v)
              : cell.v;
        xc.value = {
          formula: formula.slice(1),
          result,
        } as ExcelJS.CellFormulaValue;
      } else if (cell.v !== null && cell.v !== undefined && cell.v !== "") {
        if (cell.t === CellValueType.BOOLEAN) xc.value = isBooleanTrue(cell.v);
        else if (
          typeof cell.v === "string" &&
          /^#(N\/A|REF!|NAME\?|DIV\/0!|NULL!|VALUE!|NUM!)$/.test(cell.v)
        )
          xc.value = { error: cell.v } as ExcelJS.CellErrorValue;
        else if (
          cell.t === CellValueType.NUMBER &&
          typeof cell.v === "string" &&
          cell.v.trim() !== "" &&
          !isNaN(Number(cell.v))
        )
          xc.value = Number(cell.v);
        else xc.value = cell.v as string | number;
      } else if (text) {
        xc.value = text;
      }

      const st = resolveStyle(wb, cell.s);
      if (st) styleOut(st, xc);
    }

    for (const m of sheet.mergeData ?? []) {
      if (m.endRow === m.startRow && m.endColumn === m.startColumn) continue;
      ws.mergeCells(
        m.startRow + 1,
        m.startColumn + 1,
        m.endRow + 1,
        m.endColumn + 1
      );
    }
  }

  if (xl.worksheets.length === 0) xl.addWorksheet("Sheet1");
  const out = await xl.xlsx.writeBuffer();
  return out instanceof Uint8Array ? out : new Uint8Array(out as ArrayBuffer);
}

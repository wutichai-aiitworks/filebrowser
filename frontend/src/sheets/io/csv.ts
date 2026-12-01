// CSV/TSV ⇄ Univer workbook.
//
// Design goal: open → edit one cell → save must not rewrite unrelated cells.
// So number inference is deliberately conservative (only canonical decimals
// that print back identically) and the original delimiter, line ending, BOM
// are remembered and reused on save.
import { parse } from "csv-parse/browser/esm/sync";
import type { ICellData, IWorkbookData } from "@univerjs/presets";
import {
  CellValueType,
  MIN_COLS,
  MIN_ROWS,
  cellText,
  emptySheet,
  emptyWorkbook,
  eachCell,
  usedExtent,
  type CellMatrix,
} from "../model";

export interface CsvMeta {
  delimiter: string;
  eol: "\n" | "\r\n";
  /** Encoding the bytes were decoded with. Saves are always UTF-8. */
  encoding: string;
  bom: boolean;
}

/** Fallback when bytes are not valid UTF-8 (Thai Excel exports are TIS-620). */
const LEGACY_FALLBACK = "windows-874";

export function decodeText(buf: ArrayBuffer): {
  text: string;
  encoding: string;
  bom: boolean;
} {
  const b = new Uint8Array(buf);
  if (b[0] === 0xef && b[1] === 0xbb && b[2] === 0xbf) {
    return {
      text: new TextDecoder("utf-8").decode(b.subarray(3)),
      encoding: "utf-8",
      bom: true,
    };
  }
  if (b[0] === 0xff && b[1] === 0xfe) {
    return {
      text: new TextDecoder("utf-16le").decode(b.subarray(2)),
      encoding: "utf-16le",
      bom: true,
    };
  }
  if (b[0] === 0xfe && b[1] === 0xff) {
    return {
      text: new TextDecoder("utf-16be").decode(b.subarray(2)),
      encoding: "utf-16be",
      bom: true,
    };
  }
  try {
    return {
      text: new TextDecoder("utf-8", { fatal: true }).decode(b),
      encoding: "utf-8",
      bom: false,
    };
  } catch {
    return {
      text: new TextDecoder(LEGACY_FALLBACK).decode(b),
      encoding: LEGACY_FALLBACK,
      bom: false,
    };
  }
}

/** Pick ',' or ';' (European Excel) by counting unquoted hits in line 1. */
export function sniffDelimiter(text: string): string {
  const counts: Record<string, number> = { ",": 0, ";": 0, "\t": 0 };
  let quoted = false;
  for (const ch of text) {
    if (ch === '"') quoted = !quoted;
    else if (!quoted && (ch === "\n" || ch === "\r")) break;
    else if (!quoted && ch in counts) counts[ch]++;
  }
  const best = Object.entries(counts).sort((a, b) => b[1] - a[1])[0];
  return best[1] > 0 ? best[0] : ",";
}

// Canonical decimals only: "1.50", "007", "1e3", "+1" stay text, and so do
// numbers past 15 significant digits (IDs, card numbers) to avoid precision loss.
const CANONICAL_NUMBER = /^-?(0|[1-9]\d*)(\.\d*[1-9])?$/;

export function inferCell(raw: string): ICellData | null {
  if (raw === "") return null;
  if (
    CANONICAL_NUMBER.test(raw) &&
    raw.replace(/[-.]/g, "").replace(/^0+/, "").length <= 15
  ) {
    const n = Number(raw);
    if (String(n) === raw) return { v: n, t: CellValueType.NUMBER };
  }
  // Text that looks like a formula stays literal text: CSV carries values, and
  // evaluating imported "=..." would be a formula-injection vector.
  return { v: raw, t: CellValueType.STRING };
}

export function csvToWorkbook(
  buf: ArrayBuffer,
  name: string,
  format: "csv" | "tsv"
): { workbook: IWorkbookData; meta: CsvMeta } {
  const { text, encoding, bom } = decodeText(buf);
  const delimiter = format === "tsv" ? "\t" : sniffDelimiter(text);
  const eol: CsvMeta["eol"] = /\r\n/.test(text) ? "\r\n" : "\n";

  const workbook = emptyWorkbook(name);
  const sheetId = workbook.sheetOrder[0];
  const rows: string[][] = text.trim()
    ? parse(text, {
        delimiter,
        relax_column_count: true,
        relax_quotes: true,
        skip_empty_lines: false,
      })
    : [];

  const cellData: CellMatrix = {};
  let maxCols = 0;
  rows.forEach((row, r) => {
    maxCols = Math.max(maxCols, row.length);
    row.forEach((raw, c) => {
      const cell = inferCell(raw);
      if (cell) (cellData[r] ??= {})[c] = cell;
    });
  });

  const sheet = emptySheet(
    name.replace(/\.[^.]+$/, "") || "Sheet1",
    sheetId,
    Math.max(MIN_ROWS, rows.length + 100),
    Math.max(MIN_COLS, maxCols + 5)
  );
  sheet.cellData = cellData;
  workbook.sheets = { [sheetId]: sheet };
  return { workbook, meta: { delimiter, eol, encoding, bom } };
}

function quoteField(s: string, delimiter: string): string {
  return /["\r\n]/.test(s) || s.includes(delimiter)
    ? `"${s.replace(/"/g, '""')}"`
    : s;
}

export interface CsvWriteOptions {
  /** Prefix cells starting with = + - @ with ' (OWASP CSV injection). */
  escapeFormulas?: boolean;
}

/**
 * Serialise the first (active) sheet. CSV holds values only: formula cells
 * are written as their last computed value.
 */
export function workbookToCsv(
  workbook: IWorkbookData,
  meta: CsvMeta,
  sheetId = workbook.sheetOrder[0],
  opts: CsvWriteOptions = {}
): Uint8Array {
  const sheet = workbook.sheets[sheetId] ?? {};
  const extent = usedExtent(sheet);
  const grid: string[][] = [];
  if (extent) {
    for (let r = 0; r < extent.rows; r++) grid.push([]);
    for (const [r, c, cell] of eachCell(sheet)) {
      if (r >= extent.rows || c >= extent.cols) continue;
      let text = cellText(cell);
      if (opts.escapeFormulas && /^[=+\-@\t\r]/.test(text)) text = `'${text}`;
      grid[r][c] = text;
    }
  }
  const lines = grid.map((row) => {
    // Pad sparse rows so every line has the same column count as the extent.
    const out: string[] = [];
    for (let c = 0; c < (extent?.cols ?? 0); c++)
      out.push(quoteField(row[c] ?? "", meta.delimiter));
    return out.join(meta.delimiter);
  });
  const body = lines.length ? lines.join(meta.eol) + meta.eol : "";
  const bytes = new TextEncoder().encode(body);
  if (!meta.bom) return bytes;
  const out = new Uint8Array(bytes.length + 3);
  out.set([0xef, 0xbb, 0xbf]);
  out.set(bytes, 3);
  return out;
}

/** True if any cell holds a formula (CSV save would flatten it to a value). */
export function hasFormulas(workbook: IWorkbookData): boolean {
  for (const id of workbook.sheetOrder) {
    for (const [, , cell] of eachCell(workbook.sheets[id] ?? {})) {
      if (cell.f || cell.si) return true;
    }
  }
  return false;
}

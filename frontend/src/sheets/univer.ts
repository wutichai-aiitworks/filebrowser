// Univer bootstrap for the spreadsheet editor. Imported only from
// SpreadsheetEditor.vue (itself lazy-loaded), so none of this — Univer, its
// React runtime, CSS — reaches the main bundle.
//
// Only Apache-2.0 presets are used; nothing here talks to Univer's Pro or
// collaboration servers.
import {
  createUniver,
  defaultTheme,
  LocaleType,
  mergeLocales,
} from "@univerjs/presets";
import type {
  FUniver,
  ICellData,
  IWorkbookData,
  IWorksheetData,
} from "@univerjs/presets";
import { newId } from "./model";
import { UniverSheetsCorePreset } from "@univerjs/preset-sheets-core";
import { UniverSheetsSortPreset } from "@univerjs/preset-sheets-sort";
import { UniverSheetsFilterPreset } from "@univerjs/preset-sheets-filter";
import { UniverSheetsFindReplacePreset } from "@univerjs/preset-sheets-find-replace";
import { UniverSheetsConditionalFormattingPreset } from "@univerjs/preset-sheets-conditional-formatting";
import { UniverSheetsDataValidationPreset } from "@univerjs/preset-sheets-data-validation";
import { UniverSheetsHyperLinkPreset } from "@univerjs/preset-sheets-hyper-link";
import { UniverSheetsNotePreset } from "@univerjs/preset-sheets-note";

import coreEnUS from "@univerjs/preset-sheets-core/locales/en-US";
import sortEnUS from "@univerjs/preset-sheets-sort/locales/en-US";
import filterEnUS from "@univerjs/preset-sheets-filter/locales/en-US";
import findReplaceEnUS from "@univerjs/preset-sheets-find-replace/locales/en-US";
import cfEnUS from "@univerjs/preset-sheets-conditional-formatting/locales/en-US";
import dvEnUS from "@univerjs/preset-sheets-data-validation/locales/en-US";
import linkEnUS from "@univerjs/preset-sheets-hyper-link/locales/en-US";
import noteEnUS from "@univerjs/preset-sheets-note/locales/en-US";

import "@univerjs/preset-sheets-core/lib/index.css";
import "@univerjs/preset-sheets-sort/lib/index.css";
import "@univerjs/preset-sheets-filter/lib/index.css";
import "@univerjs/preset-sheets-find-replace/lib/index.css";
import "@univerjs/preset-sheets-conditional-formatting/lib/index.css";
import "@univerjs/preset-sheets-data-validation/lib/index.css";
import "@univerjs/preset-sheets-hyper-link/lib/index.css";
import "@univerjs/preset-sheets-note/lib/index.css";

/** Only these schemes may be opened from a cell hyperlink. */
const SAFE_LINK = /^(https?:|mailto:)/i;

export function openSafeLink(url: string): void {
  const u = url.trim();
  if (!SAFE_LINK.test(u)) {
    console.warn(
      "[sheets] blocked hyperlink with unsafe scheme:",
      u.slice(0, 40)
    );
    return;
  }
  window.open(u, "_blank", "noopener,noreferrer");
}

export interface SheetsInstance {
  univerAPI: FUniver;
  dispose: () => void;
}

export interface CreateOptions {
  container: HTMLElement;
  workbook: IWorkbookData;
  readOnly: boolean;
  dark: boolean;
}

export function createSheets(opts: CreateOptions): SheetsInstance {
  const { univer, univerAPI } = createUniver({
    locale: LocaleType.EN_US,
    locales: {
      [LocaleType.EN_US]: mergeLocales(
        coreEnUS,
        sortEnUS,
        filterEnUS,
        findReplaceEnUS,
        cfEnUS,
        dvEnUS,
        linkEnUS,
        noteEnUS
      ),
    },
    theme: defaultTheme,
    darkMode: opts.dark,
    presets: [
      UniverSheetsCorePreset({
        container: opts.container,
        // Formula engine runs on the main thread for now. Moving it to a worker
        // (workerURL) is a Phase 2 performance item.
      }),
      UniverSheetsSortPreset(),
      UniverSheetsFilterPreset(),
      UniverSheetsFindReplacePreset(),
      UniverSheetsConditionalFormattingPreset(),
      UniverSheetsDataValidationPreset(),
      UniverSheetsHyperLinkPreset({
        urlHandler: { navigateToOtherWebsite: openSafeLink },
      }),
      UniverSheetsNotePreset(),
    ],
  });

  const fWorkbook = univerAPI.createWorkbook(opts.workbook);
  if (opts.readOnly) fWorkbook.setEditable(false);

  return {
    univerAPI,
    dispose: () => {
      univer.dispose();
    },
  };
}

// Mutations that never change persisted content (formula engine bookkeeping).
const NON_CONTENT_MUTATION =
  /^formula\.mutation\.(?!set-defined-name|remove-defined-name)/;
const COMMAND = 0; // CommandType.COMMAND
const MUTATION = 2; // CommandType.MUTATION

/**
 * Subscribe to user-made content changes (drives the dirty flag).
 *
 * Only mutations executed *inside* a COMMAND count: user actions (typing,
 * paste, format, insert row, undo/redo…) are commands that emit mutations,
 * whereas the formula engine writes computed results with bare mutations.
 * Counting every mutation would mark a workbook dirty just by opening it.
 *
 * Mutations must also target the workbook itself: Univer's cell editor and
 * formula bar are internal document units whose refreshes are commands too.
 */
export function onContentChange(
  univerAPI: FUniver,
  cb: () => void
): () => void {
  const unitId = univerAPI.getActiveWorkbook()?.getId();
  let depth = 0;
  const before = univerAPI.addEvent(
    univerAPI.Event.BeforeCommandExecute,
    (ev) => {
      if (ev.type !== COMMAND) return;
      depth++;
      if ((window as { __FB_SHEETS_DEBUG__?: boolean }).__FB_SHEETS_DEBUG__) {
        console.debug("[sheets] command", ev.id);
      }
    }
  );
  const after = univerAPI.addEvent(univerAPI.Event.CommandExecuted, (ev) => {
    if (ev.type === COMMAND) {
      depth = Math.max(0, depth - 1);
      return;
    }
    if (ev.type !== MUTATION || depth === 0) return;
    if (ev.options?.onlyLocal) return;
    if (NON_CONTENT_MUTATION.test(ev.id)) return;
    const target = (ev.params as { unitId?: string } | undefined)?.unitId;
    if (target !== undefined ? target !== unitId : !ev.id.startsWith("sheet."))
      return;
    if ((window as { __FB_SHEETS_DEBUG__?: boolean }).__FB_SHEETS_DEBUG__) {
      console.debug("[sheets] content mutation", ev.id, ev.params);
    }
    cb();
  });
  return () => {
    before.dispose();
    after.dispose();
  };
}

/**
 * Office default fonts are rarely installed outside Windows/macOS-with-Office;
 * the canvas would then fall back to a serif face. Warm up the CSS aliases
 * declared in SpreadsheetEditor.vue (local() sources only, no downloads) so the
 * first paint already uses them. Purely visual: cell data keeps the original
 * font name, so the xlsx still says "Calibri".
 */
export async function warmUpFontAliases(): Promise<void> {
  if (!("fonts" in document)) return;
  const faces = ["Calibri", "Calibri Light", "Cambria", "Aptos", "Consolas"];
  const timeout = new Promise((r) => setTimeout(r, 800));
  await Promise.race([
    Promise.allSettled(faces.map((f) => document.fonts.load(`11pt "${f}"`))),
    timeout,
  ]);
}

/** Current snapshot plus a resolver for `si`-only (shared) formula cells. */
export function snapshot(univerAPI: FUniver): {
  workbook: IWorkbookData;
  resolveFormula: (sheetId: string, row: number, col: number) => string | null;
} {
  const fWorkbook = univerAPI.getActiveWorkbook();
  if (!fWorkbook) throw new Error("no active workbook");
  const workbook = fWorkbook.save();
  return {
    workbook,
    resolveFormula: (sheetId, row, col) => {
      const f = fWorkbook
        .getSheetBySheetId(sheetId)
        ?.getRange(row, col)
        .getFormula();
      return f || null;
    },
  };
}

/** ID of the sheet the user is looking at (used for single-sheet CSV saves). */
export function activeSheetId(univerAPI: FUniver): string | undefined {
  return univerAPI.getActiveWorkbook()?.getActiveSheet()?.getSheetId();
}

// ── Drag & drop ────────────────────────────────────────────────────────────

export interface PointerCell {
  sheetId: string;
  row: number;
  column: number;
  at: number;
}

/**
 * Track the cell under the pointer while something is dragged over the grid
 * (Univer's DragOver/Drop events do the hit-testing, incl. scroll/freeze).
 */
export function trackDragCell(
  univerAPI: FUniver,
  cb: (cell: PointerCell) => void
): () => void {
  const update = (ev: {
    row: number;
    column: number;
    worksheet: { getSheetId(): string };
  }) =>
    cb({
      sheetId: ev.worksheet.getSheetId(),
      row: ev.row,
      column: ev.column,
      at: Date.now(),
    });
  const a = univerAPI.addEvent(univerAPI.Event.DragOver, update);
  const b = univerAPI.addEvent(univerAPI.Event.Drop, update);
  return () => {
    a.dispose();
    b.dispose();
  };
}

/** Active cell (top-left of the selection) as a fallback drop target. */
export function activeCell(
  univerAPI: FUniver
): { sheetId: string; row: number; column: number } | null {
  const wb = univerAPI.getActiveWorkbook();
  const sheet = wb?.getActiveSheet();
  if (!wb || !sheet) return null;
  const range = sheet.getActiveRange();
  return {
    sheetId: sheet.getSheetId(),
    row: range?.getRow() ?? 0,
    column: range?.getColumn() ?? 0,
  };
}

/** Write a rectangular grid at (row, column), growing the sheet if needed. */
export function insertCells(
  univerAPI: FUniver,
  target: { sheetId: string; row: number; column: number },
  cells: ICellData[][]
): { rows: number; cols: number } {
  const rows = cells.length;
  const cols = rows ? cells[0].length : 0;
  if (!rows || !cols) return { rows: 0, cols: 0 };
  const wb = univerAPI.getActiveWorkbook();
  const sheet = wb?.getSheetBySheetId(target.sheetId);
  if (!wb || !sheet) throw new Error("target sheet not found");

  const needRows = target.row + rows - sheet.getMaxRows();
  if (needRows > 0) sheet.insertRowsAfter(sheet.getMaxRows() - 1, needRows);
  const needCols = target.column + cols - sheet.getMaxColumns();
  if (needCols > 0)
    sheet.insertColumnsAfter(sheet.getMaxColumns() - 1, needCols);

  const range = sheet.getRange(target.row, target.column, rows, cols);
  range.setValues(cells);
  wb.setActiveSheet(sheet);
  range.activate();
  return { rows, cols };
}

/**
 * Append detached sheets (see sheets/drop.ts detachSheet) at the end of the
 * workbook, with unique names. Returns the names actually used.
 */
export function insertSheets(
  univerAPI: FUniver,
  sheets: { name: string; data: Partial<IWorksheetData> }[],
  uniqueName: (name: string, existing: string[]) => string
): string[] {
  const wb = univerAPI.getActiveWorkbook();
  if (!wb) throw new Error("no active workbook");
  // Append at the end (like Google Sheets imports): repeated drops stay in
  // drop order instead of interleaving after whichever sheet is active.
  let index = wb.getSheets().length;
  const used: string[] = [];
  let first: ReturnType<typeof wb.insertSheet> | null = null;
  for (const { name, data } of sheets) {
    const existing = wb.getSheets().map((s) => s.getSheetName());
    const finalName = uniqueName(name, existing);
    const created = wb.insertSheet(finalName, {
      index,
      // Fresh id: the facade passes sheet.id straight to InsertSheetCommand.
      sheet: { ...data, id: newId("s"), name: finalName },
    });
    first ??= created;
    used.push(finalName);
    index++;
  }
  if (first) wb.setActiveSheet(first);
  return used;
}

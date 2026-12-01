// Format dispatch for the spreadsheet editor.
import type { IWorkbookData } from "@univerjs/presets";
import type { FidelityIssue } from "../fidelity";
import type { SheetFormat } from "../model";
import { emptyWorkbook } from "../model";
import { csvToWorkbook, hasFormulas, workbookToCsv, type CsvMeta } from "./csv";
import { fbsheetToWorkbook, workbookToFbsheet } from "./fbsheet";
import type { FormulaResolver } from "./xlsx";

export interface LoadedWorkbook {
  workbook: IWorkbookData;
  /** Features in the source file that saving back to the same format drops. */
  issues: Set<FidelityIssue>;
  csv?: CsvMeta;
}

// ExcelJS is ~1 MB: load it only when an .xlsx is actually opened or saved.
const loadXlsx = () => import("./xlsx");

export async function loadWorkbook(
  format: SheetFormat,
  buf: ArrayBuffer,
  name: string
): Promise<LoadedWorkbook> {
  switch (format) {
    case "xlsx": {
      const { xlsxToWorkbook } = await loadXlsx();
      return xlsxToWorkbook(buf, name);
    }
    case "csv":
    case "tsv": {
      if (buf.byteLength === 0) {
        return {
          workbook: emptyWorkbook(name),
          issues: new Set(),
          csv: {
            delimiter: format === "tsv" ? "\t" : ",",
            eol: "\n",
            encoding: "utf-8",
            bom: false,
          },
        };
      }
      const { workbook, meta } = csvToWorkbook(buf, name, format);
      const issues = new Set<FidelityIssue>();
      if (meta.encoding !== "utf-8") issues.add("encoding");
      return { workbook, issues, csv: meta };
    }
    case "fbsheet":
      return { workbook: fbsheetToWorkbook(buf, name), issues: new Set() };
  }
}

export interface SaveOptions {
  csv?: CsvMeta;
  resolveFormula?: FormulaResolver;
  /** CSV only: which sheet to write (defaults to the first). */
  sheetId?: string;
}

export async function saveWorkbook(
  format: SheetFormat,
  workbook: IWorkbookData,
  opts: SaveOptions = {}
): Promise<Uint8Array> {
  switch (format) {
    case "xlsx": {
      const { workbookToXlsx } = await loadXlsx();
      return workbookToXlsx(workbook, opts.resolveFormula);
    }
    case "csv":
    case "tsv":
      return workbookToCsv(
        workbook,
        opts.csv ?? {
          delimiter: format === "tsv" ? "\t" : ",",
          eol: "\n",
          encoding: "utf-8",
          bom: false,
        },
        opts.sheetId
      );
    case "fbsheet":
      return workbookToFbsheet(workbook);
  }
}

/**
 * Losses that saving the *current* workbook to `format` would cause, beyond
 * what was already in the source file (e.g. formulas typed into a CSV).
 */
export function saveIssues(
  format: SheetFormat,
  workbook: IWorkbookData
): Set<FidelityIssue> {
  const issues = new Set<FidelityIssue>();
  if (format === "csv" || format === "tsv") {
    if (hasFormulas(workbook)) issues.add("formulasToValues");
    if (workbook.sheetOrder.length > 1) issues.add("multipleSheets");
  }
  return issues;
}

export const MIME: Record<SheetFormat, string> = {
  xlsx: "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
  csv: "text/csv",
  tsv: "text/tab-separated-values",
  fbsheet: "application/json",
};

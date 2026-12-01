// Native lossless format: a versioned envelope around Univer's own snapshot.
// Everything Univer can represent (conditional formats, validation, notes,
// links, filters — stored in `resources`) survives a save/load round trip.
import type { IWorkbookData } from "@univerjs/presets";
import { emptyWorkbook } from "../model";

export const FBSHEET_VERSION = 1;

interface Envelope {
  format: "fbsheet";
  version: number;
  savedAt: string;
  workbook: IWorkbookData;
}

export class FbsheetError extends Error {}

export function fbsheetToWorkbook(
  buf: ArrayBuffer,
  name: string
): IWorkbookData {
  if (buf.byteLength === 0) return emptyWorkbook(name);
  let doc: Partial<Envelope>;
  try {
    doc = JSON.parse(new TextDecoder("utf-8").decode(buf));
  } catch {
    throw new FbsheetError("not a valid .fbsheet file (invalid JSON)");
  }
  if (doc?.format !== "fbsheet" || typeof doc.workbook !== "object") {
    throw new FbsheetError("not a valid .fbsheet file");
  }
  if ((doc.version ?? 0) > FBSHEET_VERSION) {
    throw new FbsheetError(
      `.fbsheet version ${doc.version} is newer than this editor supports (${FBSHEET_VERSION})`
    );
  }
  const wb = doc.workbook as IWorkbookData;
  if (!Array.isArray(wb.sheetOrder) || typeof wb.sheets !== "object") {
    throw new FbsheetError("corrupt .fbsheet: missing sheets");
  }
  return { ...wb, name };
}

export function workbookToFbsheet(workbook: IWorkbookData): Uint8Array {
  const env: Envelope = {
    format: "fbsheet",
    version: FBSHEET_VERSION,
    savedAt: new Date().toISOString(),
    workbook,
  };
  return new TextEncoder().encode(JSON.stringify(env));
}

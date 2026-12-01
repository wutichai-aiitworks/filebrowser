// Pre-pass over an xlsx package before ExcelJS reads it. ExcelJS has two
// blind spots that make real-world files unreadable or pathologically slow:
//
//   1. Namespace prefixes. Files written by the .NET OpenXML SDK (and tools
//      built on it) prefix every SpreadsheetML element: <x:workbook>,
//      <x:sheets>, … That is valid XML and Excel reads it, but ExcelJS matches
//      bare tag names, finds no <sheets>, and throws "Cannot read properties
//      of undefined (reading 'sheets')".
//   2. Defined names. ExcelJS tracks every cell of every named range in a
//      matrix and rebuilds the ranges cell by cell, which took 55 s for a
//      workbook with 22 stale names. The editor does not keep defined names
//      (it reports them as a fidelity issue instead), so they are removed
//      before parsing.
//
// The workbook part is inspected first; the package is only rewritten when
// one of these applies, so ordinary files go to ExcelJS untouched.

import { strFromU8, strToU8, unzipSync, zipSync, type Zippable } from "fflate";

const SPREADSHEETML =
  "http://schemas.openxmlformats.org/spreadsheetml/2006/main";
const WORKBOOK = "xl/workbook.xml";

export interface PreparedXlsx {
  buf: ArrayBuffer;
  /** The workbook declares named ranges (dropped on save). */
  definedNames: boolean;
}

/** The prefix bound to the SpreadsheetML namespace, if the part uses one. */
function mainPrefix(xml: string): string | null {
  const m = xml.match(/xmlns:([A-Za-z_][\w.-]*)\s*=\s*"([^"]*)"/g);
  for (const decl of m ?? []) {
    const [, prefix, uri] = decl.match(/xmlns:([^=\s]+)\s*=\s*"([^"]*)"/)!;
    if (uri === SPREADSHEETML) return prefix;
  }
  return null;
}

/**
 * Rewrites <p:tag> to <tag> for the SpreadsheetML prefix p. Skipped when the
 * part also declares a default namespace, where dropping the prefix would
 * move elements into that other namespace.
 */
export function stripMainPrefix(xml: string): string {
  const p = mainPrefix(xml);
  if (!p || /\sxmlns\s*=/.test(xml)) return xml;
  const esc = p.replace(/[.]/g, "\\.");
  return xml
    .replace(new RegExp(`<(/?)${esc}:`, "g"), "<$1")
    .replace(
      new RegExp(`xmlns:${esc}(\\s*=\\s*"${SPREADSHEETML}")`, "g"),
      "xmlns$1"
    );
}

/** Removes the <definedNames> block (prefix already stripped). */
export function stripDefinedNames(xml: string): string {
  return xml.replace(
    /<definedNames\b[^>]*?(?:\/>|>[\s\S]*?<\/definedNames>)/,
    ""
  );
}

export function prepareXlsx(buf: ArrayBuffer): PreparedXlsx {
  let workbook: string;
  try {
    const parts = unzipSync(new Uint8Array(buf), {
      filter: (f) => f.name === WORKBOOK,
    });
    if (!parts[WORKBOOK]) return { buf, definedNames: false };
    workbook = strFromU8(parts[WORKBOOK]);
  } catch {
    // Not a zip fflate can read: let ExcelJS report the real error.
    return { buf, definedNames: false };
  }

  const prefixed = mainPrefix(workbook) !== null;
  const definedNames = /<(?:[\w.-]+:)?definedName\b/.test(workbook);
  if (!prefixed && !definedNames) return { buf, definedNames };

  const files = unzipSync(new Uint8Array(buf));
  const out: Zippable = {};
  for (const [name, data] of Object.entries(files)) {
    if (!name.endsWith(".xml")) {
      out[name] = data;
      continue;
    }
    let xml = strFromU8(data);
    const before = xml;
    if (prefixed) xml = stripMainPrefix(xml);
    if (name === WORKBOOK) xml = stripDefinedNames(xml);
    out[name] = xml === before ? data : strToU8(xml);
  }
  // Stored, not deflated: this copy only lives in memory on its way to
  // ExcelJS, so compressing it again would be wasted work.
  const zipped = zipSync(out, { level: 0 });
  return {
    buf: zipped.buffer.slice(
      zipped.byteOffset,
      zipped.byteOffset + zipped.byteLength
    ) as ArrayBuffer,
    definedNames,
  };
}

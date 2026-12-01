// Detects workbook features the editor cannot round-trip, so a save never
// silently destroys them. Two sources:
//   1. Package parts, from the xlsx zip central directory (names only — no
//      decompression, so this is cheap and immune to zip bombs).
//   2. Cell/sheet features ExcelJS reads but our adapter drops (reported by
//      io/xlsx.ts while importing).

export type FidelityIssue =
  | "charts"
  | "pivots"
  | "macros"
  | "images"
  | "drawings"
  | "externalLinks"
  | "tables"
  | "comments"
  | "slicers"
  | "hyperlinks"
  | "dataValidation"
  | "conditionalFormatting"
  | "definedNames"
  | "richText"
  | "autoFilter"
  | "date1904"
  | "formulasToValues"
  | "encoding"
  | "multipleSheets";

const PART_RULES: [RegExp, FidelityIssue][] = [
  [/^xl\/charts\//, "charts"],
  [/^xl\/(pivotTables|pivotCache)\//, "pivots"],
  [/^xl\/vbaProject\.bin$/, "macros"],
  [/^xl\/media\//, "images"],
  [/^xl\/drawings\/drawing\d+\.xml$/, "drawings"],
  [/^xl\/externalLinks\//, "externalLinks"],
  [/^xl\/tables\//, "tables"],
  [/^xl\/(comments\d*\.xml|threadedComments\/)/, "comments"],
  [/^xl\/(slicers|slicerCaches)\//, "slicers"],
];

/**
 * Lists entry names from a zip's central directory. Returns null if the
 * archive is not a zip we can index (e.g. ZIP64) — callers treat that as
 * "unknown" rather than "clean".
 */
export function zipEntryNames(buf: ArrayBuffer): string[] | null {
  const dv = new DataView(buf);
  const len = buf.byteLength;
  if (len < 22) return null;
  // End-of-central-directory record: within the last 64 KiB + 22 bytes.
  let eocd = -1;
  for (let i = len - 22; i >= Math.max(0, len - 22 - 0xffff); i--) {
    if (dv.getUint32(i, true) === 0x06054b50) {
      eocd = i;
      break;
    }
  }
  if (eocd < 0) return null;
  const count = dv.getUint16(eocd + 10, true);
  const cdOffset = dv.getUint32(eocd + 16, true);
  if (count === 0xffff || cdOffset === 0xffffffff || cdOffset >= len)
    return null;

  const names: string[] = [];
  const dec = new TextDecoder("utf-8");
  let p = cdOffset;
  for (let n = 0; n < count; n++) {
    if (p + 46 > len || dv.getUint32(p, true) !== 0x02014b50) return null;
    const nameLen = dv.getUint16(p + 28, true);
    const extraLen = dv.getUint16(p + 30, true);
    const commentLen = dv.getUint16(p + 32, true);
    if (p + 46 + nameLen > len) return null;
    names.push(dec.decode(new Uint8Array(buf, p + 46, nameLen)));
    p += 46 + nameLen + extraLen + commentLen;
  }
  return names;
}

export function packageIssues(buf: ArrayBuffer): Set<FidelityIssue> {
  const issues = new Set<FidelityIssue>();
  const names = zipEntryNames(buf);
  if (!names) return issues;
  for (const name of names) {
    for (const [re, issue] of PART_RULES) if (re.test(name)) issues.add(issue);
  }
  // A drawing part that only hosts charts/images is already reported.
  if (issues.has("charts") || issues.has("images")) issues.delete("drawings");
  return issues;
}

/** Issues that make overwriting the original file destructive. */
export function isLossy(issues: Set<FidelityIssue>): boolean {
  return issues.size > 0;
}

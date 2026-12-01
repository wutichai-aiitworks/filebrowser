import { describe, expect, it } from "vitest";
import { strFromU8, strToU8, unzipSync, zipSync } from "fflate";
import ExcelJS from "exceljs";
import { prepareXlsx, stripMainPrefix } from "@/sheets/io/ooxml";
import { xlsxToWorkbook } from "@/sheets/io/xlsx";

const NS = "http://schemas.openxmlformats.org/spreadsheetml/2006/main";
const REL =
  "http://schemas.openxmlformats.org/officeDocument/2006/relationships";

const toAB = (b: Uint8Array): ArrayBuffer =>
  b.buffer.slice(b.byteOffset, b.byteOffset + b.byteLength) as ArrayBuffer;

/** A minimal two-sheet package, laid out the way the OpenXML SDK writes it. */
function sdkStyleXlsx(opts: { prefix: string; definedNames?: boolean }) {
  const p = opts.prefix ? `${opts.prefix}:` : "";
  const ns = opts.prefix ? `xmlns:${opts.prefix}="${NS}"` : `xmlns="${NS}"`;
  const names = opts.definedNames
    ? `<${p}definedNames><${p}definedName name="Old">Sheet1!$A$1:$A$1048576</${p}definedName></${p}definedNames>`
    : "";
  const sheet = (v: string) =>
    `<?xml version="1.0" encoding="utf-8"?><${p}worksheet ${ns}><${p}sheetData><${p}row r="1"><${p}c r="A1" t="inlineStr"><${p}is><${p}t>${v}</${p}t></${p}is></${p}c></${p}row></${p}sheetData></${p}worksheet>`;
  return zipSync({
    "[Content_Types].xml": strToU8(
      `<?xml version="1.0" encoding="utf-8"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="xml" ContentType="application/xml"/><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/><Override PartName="/xl/worksheets/sheet1.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/><Override PartName="/xl/worksheets/sheet2.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/></Types>`
    ),
    "_rels/.rels": strToU8(
      `<?xml version="1.0" encoding="utf-8"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Type="${REL}/officeDocument" Target="/xl/workbook.xml" Id="R1"/></Relationships>`
    ),
    "xl/_rels/workbook.xml.rels": strToU8(
      `<?xml version="1.0" encoding="utf-8"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Type="${REL}/worksheet" Target="/xl/worksheets/sheet1.xml" Id="Ra"/><Relationship Type="${REL}/worksheet" Target="/xl/worksheets/sheet2.xml" Id="Rb"/></Relationships>`
    ),
    "xl/workbook.xml": strToU8(
      `<?xml version="1.0" encoding="utf-8"?><${p}workbook ${ns}><${p}sheets><${p}sheet name="First" sheetId="1" r:id="Ra" xmlns:r="${REL}"/><${p}sheet name="Second" sheetId="2" r:id="Rb" xmlns:r="${REL}"/></${p}sheets>${names}</${p}workbook>`
    ),
    "xl/worksheets/sheet1.xml": strToU8(sheet("hello")),
    "xl/worksheets/sheet2.xml": strToU8(sheet("world")),
  });
}

describe("prepareXlsx", () => {
  it("reads workbooks whose SpreadsheetML elements carry a prefix", async () => {
    const buf = toAB(sdkStyleXlsx({ prefix: "x" }));

    // ExcelJS alone cannot read this package.
    await expect(new ExcelJS.Workbook().xlsx.load(buf)).rejects.toThrow();

    const { workbook } = await xlsxToWorkbook(buf, "sdk.xlsx");
    const sheets = workbook.sheetOrder.map((id) => workbook.sheets[id]!);
    expect(sheets.map((s) => s.name)).toEqual(["First", "Second"]);
    expect(sheets[0]!.cellData?.[0]?.[0]?.v).toBe("hello");
    expect(sheets[1]!.cellData?.[0]?.[0]?.v).toBe("world");
  });

  it("drops defined names before ExcelJS and still reports them", async () => {
    for (const prefix of ["", "x"]) {
      const buf = toAB(sdkStyleXlsx({ prefix, definedNames: true }));
      const prepared = prepareXlsx(buf);
      expect(prepared.definedNames).toBe(true);
      const wbXml = strFromU8(
        unzipSync(new Uint8Array(prepared.buf))["xl/workbook.xml"]!
      );
      expect(wbXml).not.toMatch(/definedName/);

      const { issues } = await xlsxToWorkbook(buf, "names.xlsx");
      expect(issues.has("definedNames")).toBe(true);
    }
  });

  it("passes ordinary files through untouched", () => {
    const buf = toAB(sdkStyleXlsx({ prefix: "" }));
    const prepared = prepareXlsx(buf);
    expect(prepared.buf).toBe(buf);
    expect(prepared.definedNames).toBe(false);
  });

  it("leaves non-zip input for ExcelJS to reject", () => {
    const junk = new TextEncoder().encode("not a zip").buffer as ArrayBuffer;
    expect(prepareXlsx(junk).buf).toBe(junk);
  });

  it("keeps the prefix when the part also has a default namespace", () => {
    const xml = `<x:a xmlns:x="${NS}" xmlns="urn:other"><x:b/></x:a>`;
    expect(stripMainPrefix(xml)).toBe(xml);
  });
});

describe("column ranges to XFD", () => {
  it("do not expand to 16384 columns", async () => {
    const xl = new ExcelJS.Workbook();
    const ws = xl.addWorksheet("S");
    ws.getCell("A1").value = 1;
    ws.getColumn(1).width = 20;
    // What Excel writes for "format every column to the right".
    ws.getColumn(16384).width = 12;
    const bytes = new Uint8Array(await xl.xlsx.writeBuffer());

    const { workbook } = await xlsxToWorkbook(toAB(bytes), "wide.xlsx");
    const sheet = workbook.sheets[workbook.sheetOrder[0]!]!;
    const cols = Object.keys(sheet.columnData ?? {}).map(Number);
    expect(Math.max(...cols)).toBeLessThan(sheet.columnCount!);
    expect(cols.length).toBeLessThan(100);
    expect(sheet.columnData?.[0]?.w).toBeGreaterThan(100);
  });
});

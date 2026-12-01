import { describe, expect, it } from "vitest";
import ExcelJS from "exceljs";
import {
  csvToWorkbook,
  decodeText,
  inferCell,
  sniffDelimiter,
  workbookToCsv,
} from "@/sheets/io/csv";
import { fbsheetToWorkbook, workbookToFbsheet } from "@/sheets/io/fbsheet";
import {
  cssColorToArgb,
  excelColorToHex,
  workbookToXlsx,
  xlsxToWorkbook,
} from "@/sheets/io/xlsx";
import { packageIssues, zipEntryNames } from "@/sheets/fidelity";
import { saveIssues } from "@/sheets/io";
import { CellValueType, resolveStyle, sheetFormatOf } from "@/sheets/model";
import type { ICellData, IWorkbookData } from "@univerjs/presets";

const enc = (s: string) => new TextEncoder().encode(s).buffer as ArrayBuffer;
const dec = (b: Uint8Array) => new TextDecoder().decode(b);
const toAB = (b: Uint8Array | ArrayBuffer): ArrayBuffer =>
  b instanceof ArrayBuffer
    ? b
    : (b.buffer.slice(
        b.byteOffset,
        b.byteOffset + b.byteLength
      ) as ArrayBuffer);

function firstSheet(wb: IWorkbookData) {
  return wb.sheets[wb.sheetOrder[0]]!;
}
function cell(
  wb: IWorkbookData,
  r: number,
  c: number,
  sheet = 0
): ICellData | undefined {
  const s = wb.sheets[wb.sheetOrder[sheet]]!;
  return (s.cellData as Record<number, Record<number, ICellData>>)[r]?.[c];
}

describe("sheetFormatOf", () => {
  it("maps supported extensions case-insensitively", () => {
    expect(sheetFormatOf("Budget.XLSX")).toBe("xlsx");
    expect(sheetFormatOf("a.b.csv")).toBe("csv");
    expect(sheetFormatOf(".tsv")).toBe("tsv");
    expect(sheetFormatOf("x.fbsheet")).toBe("fbsheet");
    expect(sheetFormatOf("macro.xlsm")).toBeNull();
    expect(sheetFormatOf("README")).toBeNull();
  });
});

describe("csv", () => {
  it("infers only canonical numbers", () => {
    expect(inferCell("42")).toEqual({ v: 42, t: CellValueType.NUMBER });
    expect(inferCell("-3.25")).toEqual({ v: -3.25, t: CellValueType.NUMBER });
    for (const keep of [
      "007",
      "1.50",
      "1e3",
      "+1",
      "4111111111111111",
      "=SUM(A1)",
      " 5",
    ]) {
      expect(inferCell(keep)).toEqual({ v: keep, t: CellValueType.STRING });
    }
    expect(inferCell("")).toBeNull();
  });

  it("sniffs semicolon delimiters but ignores quoted ones", () => {
    expect(sniffDelimiter("a;b;c\n1;2;3")).toBe(";");
    expect(sniffDelimiter('"x;y;z",b\n')).toBe(",");
  });

  it("round-trips byte-for-byte when nothing changes", () => {
    const src =
      'name,qty,note\r\nApple,3,"has, comma"\r\nPear,007,"say ""hi"""\r\n';
    const { workbook, meta } = csvToWorkbook(enc(src), "fruit.csv", "csv");
    expect(meta.eol).toBe("\r\n");
    expect(cell(workbook, 1, 1)).toEqual({ v: 3, t: CellValueType.NUMBER });
    expect(dec(workbookToCsv(workbook, meta))).toBe(src);
  });

  it("keeps a UTF-8 BOM and decodes Thai legacy encodings", () => {
    const bom = new Uint8Array([
      0xef,
      0xbb,
      0xbf,
      ...new TextEncoder().encode("a\n1\n"),
    ]);
    const { workbook, meta } = csvToWorkbook(bom.buffer, "b.csv", "csv");
    expect(meta.bom).toBe(true);
    expect(Array.from(workbookToCsv(workbook, meta).slice(0, 3))).toEqual([
      0xef, 0xbb, 0xbf,
    ]);

    // "ไทย" in TIS-620 / windows-874
    const thai = new Uint8Array([0xe4, 0xb7, 0xc2]).buffer;
    expect(decodeText(thai)).toMatchObject({
      text: "ไทย",
      encoding: "windows-874",
    });
  });

  it("writes formula cells as values and flags the loss", () => {
    const { workbook, meta } = csvToWorkbook(enc("1,2\n"), "f.csv", "csv");
    (firstSheet(workbook).cellData as any)[0][2] = {
      f: "=A1+B1",
      v: 3,
      t: CellValueType.NUMBER,
    };
    expect(dec(workbookToCsv(workbook, meta))).toBe("1,2,3\n");
    expect(saveIssues("csv", workbook).has("formulasToValues")).toBe(true);
  });

  it("can escape formula-like text on export", () => {
    const { workbook, meta } = csvToWorkbook(
      enc("=cmd|' /C calc'!A0\n"),
      "x.csv",
      "csv"
    );
    expect(
      dec(workbookToCsv(workbook, meta, undefined, { escapeFormulas: true }))
    ).toBe("'=cmd|' /C calc'!A0\n");
  });
});

describe("fbsheet", () => {
  it("is lossless and rejects foreign JSON", () => {
    const { workbook } = csvToWorkbook(enc("a,b\n1,2\n"), "t.csv", "csv");
    workbook.resources = [
      { name: "SHEET_CONDITIONAL_FORMATTING_PLUGIN", data: '{"x":1}' },
    ];
    const back = fbsheetToWorkbook(
      toAB(workbookToFbsheet(workbook)),
      "t.fbsheet"
    );
    expect({ ...back, name: workbook.name }).toEqual(workbook);
    expect(() => fbsheetToWorkbook(enc('{"hello":1}'), "x")).toThrow(
      /not a valid/
    );
    expect(
      fbsheetToWorkbook(new ArrayBuffer(0), "new.fbsheet").sheetOrder
    ).toHaveLength(1);
  });
});

describe("colours", () => {
  it("resolves argb, theme+tint and css forms", () => {
    expect(excelColorToHex({ argb: "FF112233" })).toBe("#112233");
    expect(excelColorToHex({ theme: 4 })).toBe("#4472C4");
    expect(excelColorToHex({ theme: 1, tint: 0.5 })).toBe("#808080");
    expect(cssColorToArgb("#abc")).toBe("FFAABBCC");
    expect(cssColorToArgb("rgb(255, 0, 16)")).toBe("FFFF0010");
  });
});

async function buildFixture(): Promise<ArrayBuffer> {
  const xl = new ExcelJS.Workbook();
  const ws = xl.addWorksheet("Data", {
    views: [{ state: "frozen", xSplit: 1, ySplit: 1 }],
    properties: { tabColor: { argb: "FFFF0000" } } as any,
  });
  ws.getCell("A1").value = "Item";
  ws.getCell("A1").font = {
    bold: true,
    color: { theme: 0 } as any,
    name: "Arial",
    size: 12,
  };
  ws.getCell("A1").fill = {
    type: "pattern",
    pattern: "solid",
    fgColor: { theme: 4 } as any,
  };
  ws.getCell("A1").border = {
    bottom: { style: "medium", color: { argb: "FF000000" } },
  };
  ws.getCell("B1").value = "Qty";
  ws.getCell("A2").value = "Apple";
  ws.getCell("B2").value = 3;
  ws.getCell("B3").value = 4;
  ws.getCell("C2").value = { formula: "B2*2", result: 6 };
  ws.getCell("C3").value = { sharedFormula: "C2", result: 8 } as any;
  ws.getCell("D2").value = new Date(Date.UTC(2026, 10, 15));
  ws.getCell("D2").numFmt = "dd/mm/yyyy";
  ws.getCell("E2").value = true;
  ws.getCell("F2").value = { text: "site", hyperlink: "https://example.com" };
  ws.getCell("F3").note = "a note";
  ws.getCell("G2").value = 0.125;
  ws.getCell("G2").numFmt = "0.0%";
  ws.getCell("G2").alignment = {
    horizontal: "center",
    vertical: "middle",
    wrapText: true,
  };
  ws.mergeCells("A5:C6");
  ws.getCell("A5").value = "merged";
  ws.getColumn(1).width = 20;
  ws.getColumn(8).hidden = true;
  ws.getRow(4).height = 30;
  ws.getCell("B2").dataValidation = {
    type: "whole",
    operator: "between",
    formulae: [1, 10],
  } as any;

  const hidden = xl.addWorksheet("Secret", { state: "hidden" });
  hidden.getCell("A1").value = { formula: "Data!B2+1", result: 4 };
  return toAB((await xl.xlsx.writeBuffer()) as any);
}

describe("xlsx", () => {
  it("imports values, formulas, styles and layout", async () => {
    const { workbook: wb, issues } = await xlsxToWorkbook(
      await buildFixture(),
      "f.xlsx"
    );
    expect(wb.sheetOrder).toHaveLength(2);
    const s = firstSheet(wb);
    expect(s.name).toBe("Data");
    expect(s.freeze).toMatchObject({
      xSplit: 1,
      ySplit: 1,
      startRow: 1,
      startColumn: 1,
    });
    expect(s.tabColor).toBe("#FF0000");
    expect(s.columnData?.[0]?.w).toBe(145);
    expect(s.columnData?.[7]?.hd).toBe(1);
    expect(s.rowData?.[3]?.h).toBe(40);
    expect(s.mergeData).toContainEqual({
      startRow: 4,
      startColumn: 0,
      endRow: 5,
      endColumn: 2,
    });

    expect(cell(wb, 1, 1)).toMatchObject({ v: 3, t: CellValueType.NUMBER });
    expect(cell(wb, 1, 2)).toMatchObject({ f: "=B2*2", v: 6 });
    expect(cell(wb, 2, 2)).toMatchObject({ f: "=B3*2", v: 8 }); // shared formula translated
    expect(cell(wb, 1, 3)?.v).toBe(46341); // 2026-11-15 serial
    expect(resolveStyle(wb, cell(wb, 1, 3)?.s)?.n?.pattern).toBe("dd/mm/yyyy");
    expect(cell(wb, 1, 4)).toMatchObject({ v: true, t: CellValueType.BOOLEAN });
    expect(cell(wb, 1, 5)?.v).toBe("site");

    const a1 = resolveStyle(wb, cell(wb, 0, 0)?.s)!;
    expect(a1).toMatchObject({
      bl: 1,
      ff: "Arial",
      fs: 12,
      cl: { rgb: "#FFFFFF" },
      bg: { rgb: "#4472C4" },
    });
    expect(a1.bd?.b).toMatchObject({ s: 8 });
    expect(resolveStyle(wb, cell(wb, 1, 6)?.s)).toMatchObject({
      ht: 2,
      vt: 2,
      tb: 3,
      n: { pattern: "0.0%" },
    });

    expect(wb.sheets[wb.sheetOrder[1]]!.hidden).toBe(1);
    expect(cell(wb, 0, 0, 1)).toMatchObject({ f: "=Data!B2+1" });

    expect([...issues].sort()).toEqual([
      "comments",
      "dataValidation",
      "hyperlinks",
    ]);
  });

  it("round-trips through workbookToXlsx", async () => {
    const { workbook } = await xlsxToWorkbook(await buildFixture(), "f.xlsx");
    const bytes = await workbookToXlsx(workbook);
    const xl = new ExcelJS.Workbook();
    await xl.xlsx.load(toAB(bytes));

    const ws = xl.getWorksheet("Data")!;
    expect(ws.getCell("B2").value).toBe(3);
    expect(ws.getCell("C2").formula).toBe("B2*2");
    expect(ws.getCell("C3").formula).toBe("B3*2");
    expect(ws.getCell("D2").numFmt).toBe("dd/mm/yyyy");
    expect(ws.getCell("E2").value).toBe(true);
    expect(ws.getCell("A1").font).toMatchObject({
      bold: true,
      name: "Arial",
      size: 12,
    });
    expect((ws.getCell("A1").fill as ExcelJS.FillPattern).fgColor?.argb).toBe(
      "FF4472C4"
    );
    expect(ws.getCell("A1").border.bottom?.style).toBe("medium");
    expect(ws.getCell("G2").alignment).toMatchObject({
      horizontal: "center",
      wrapText: true,
    });
    expect((ws.model as any).merges).toContain("A5:C6");
    expect(ws.views[0]).toMatchObject({
      state: "frozen",
      xSplit: 1,
      ySplit: 1,
    });
    expect(ws.getColumn(1).width).toBeCloseTo(20, 0);
    expect(ws.getColumn(8).hidden).toBe(true);
    expect(ws.getRow(4).height).toBeCloseTo(30, 0);
    expect(xl.getWorksheet("Secret")!.state).toBe("hidden");
  });

  it("uses the resolver for si-only formula cells", async () => {
    const { workbook } = await xlsxToWorkbook(await buildFixture(), "f.xlsx");
    const id = workbook.sheetOrder[0];
    (firstSheet(workbook).cellData as any)[2][2] = { si: "x1", v: 8 };
    const bytes = await workbookToXlsx(workbook, (sid, r, c) =>
      sid === id && r === 2 && c === 2 ? "=B3*2" : null
    );
    const xl = new ExcelJS.Workbook();
    await xl.xlsx.load(toAB(bytes));
    expect(xl.getWorksheet("Data")!.getCell("C3").formula).toBe("B3*2");
  });

  it("opens a zero-byte file as a blank workbook", async () => {
    const { workbook } = await xlsxToWorkbook(new ArrayBuffer(0), "new.xlsx");
    expect(workbook.sheetOrder).toHaveLength(1);
  });
});

describe("fidelity", () => {
  it("lists zip parts and flags images", async () => {
    const xl = new ExcelJS.Workbook();
    const ws = xl.addWorksheet("S");
    // 1×1 transparent PNG
    const png = Uint8Array.from(
      atob(
        "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNkYAAAAAYAAjCB0C8AAAAASUVORK5CYII="
      ),
      (ch) => ch.charCodeAt(0)
    );
    const img = xl.addImage({ buffer: png as any, extension: "png" });
    ws.addImage(img, "B2:C3");
    const buf = toAB((await xl.xlsx.writeBuffer()) as any);
    expect(zipEntryNames(buf)).toContain("xl/workbook.xml");
    expect(packageIssues(buf)).toEqual(new Set(["images"]));
    expect(zipEntryNames(enc("not a zip"))).toBeNull();
  });
});

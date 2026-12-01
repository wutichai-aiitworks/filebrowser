import { describe, expect, it } from "vitest";
import ExcelJS from "exceljs";
import {
  classifyFiles,
  detachSheet,
  gridToCells,
  parseDroppedText,
  planDrop,
  sheetToCells,
  uniqueSheetName,
} from "@/sheets/drop";
import { csvToWorkbook } from "@/sheets/io/csv";
import { xlsxToWorkbook } from "@/sheets/io/xlsx";
import { CellValueType } from "@/sheets/model";

const enc = (s: string) => new TextEncoder().encode(s).buffer as ArrayBuffer;

function fakeDT(opts: {
  files?: File[];
  data?: Record<string, string>;
}): DataTransfer {
  const data = opts.data ?? {};
  return {
    files: (opts.files ?? []) as unknown as FileList,
    types: [...(opts.files?.length ? ["Files"] : []), ...Object.keys(data)],
    getData: (t: string) => data[t] ?? "",
  } as unknown as DataTransfer;
}

describe("planDrop", () => {
  it("prefers files, then HTML tables, then text", () => {
    const f = new File(["a"], "a.csv");
    expect(
      planDrop(fakeDT({ files: [f], data: { "text/plain": "x" } }))
    ).toMatchObject({ kind: "files" });
    expect(
      planDrop(
        fakeDT({
          data: {
            "text/html": "<table><tr><td>1</td></tr></table>",
            "text/plain": "1",
          },
        })
      )
    ).toMatchObject({ kind: "html" });
    expect(
      planDrop(
        fakeDT({ data: { "text/html": "<b>hi</b>", "text/plain": "hi" } })
      )
    ).toEqual({ kind: "text", text: "hi" });
    expect(planDrop(fakeDT({}))).toEqual({ kind: "none" });
    expect(planDrop(null)).toEqual({ kind: "none" });
  });
});

describe("classifyFiles", () => {
  it("splits sheets, unsupported and oversized files", () => {
    const ok = new File(["1"], "a.xlsx");
    const big = new File(["12345"], "b.csv");
    const bad = new File(["x"], "pic.png");
    const r = classifyFiles([ok, big, bad], 3);
    expect(r.sheets.map((s) => [s.file.name, s.format])).toEqual([
      ["a.xlsx", "xlsx"],
    ]);
    expect(r.tooLarge.map((f) => f.name)).toEqual(["b.csv"]);
    expect(r.unsupported.map((f) => f.name)).toEqual(["pic.png"]);
  });
});

describe("text → grid", () => {
  it("treats tabs as columns and lines as rows", () => {
    expect(parseDroppedText("a\tb\r\n1\t2\n")).toEqual([
      ["a", "b"],
      ["1", "2"],
    ]);
    expect(parseDroppedText("one\ntwo")).toEqual([["one"], ["two"]]);
    expect(parseDroppedText("just a sentence, with commas")).toEqual([
      ["just a sentence, with commas"],
    ]);
  });

  it("builds a rectangular typed grid and keeps formulas literal", () => {
    expect(gridToCells([["x", "42"], ["=1+1"]])).toEqual([
      [
        { v: "x", t: CellValueType.STRING },
        { v: 42, t: CellValueType.NUMBER },
      ],
      [{ v: "=1+1", t: CellValueType.STRING }, {}],
    ]);
  });
});

describe("sheet transfer", () => {
  it("sheetToCells returns the dense used range", () => {
    const { workbook } = csvToWorkbook(enc("a,b\n1,\n"), "x.csv", "csv");
    expect(sheetToCells(workbook)).toEqual([
      [
        { v: "a", t: 1 },
        { v: "b", t: 1 },
      ],
      [{ v: 1, t: 2 }, {}],
    ]);
  });

  it("detachSheet inlines style ids so the sheet survives a workbook change", async () => {
    const xl = new ExcelJS.Workbook();
    const ws = xl.addWorksheet("S");
    ws.getCell("A1").value = "bold";
    ws.getCell("A1").font = { bold: true };
    ws.mergeCells("A2:B2");
    const b = (await xl.xlsx.writeBuffer()) as unknown as Uint8Array; // Node: Buffer
    const ab = b.buffer.slice(
      b.byteOffset,
      b.byteOffset + b.byteLength
    ) as ArrayBuffer;
    const { workbook } = await xlsxToWorkbook(ab, "s.xlsx");
    const id = workbook.sheetOrder[0];
    const sheet = detachSheet(workbook, id);
    const a1 = (sheet.cellData as any)[0][0];
    expect(typeof a1.s).toBe("object");
    expect(a1.s.bl).toBe(1);
    expect(sheet.mergeData).toHaveLength(1);
    // The source workbook is not mutated.
    expect(typeof (workbook.sheets[id]!.cellData as any)[0][0].s).toBe(
      "string"
    );
  });

  it("uniqueSheetName dedupes case-insensitively and sanitises", () => {
    expect(uniqueSheetName("Sales", ["Sheet1"])).toBe("Sales");
    expect(uniqueSheetName("Sales", ["sales", "Sales (2)"])).toBe("Sales (3)");
    expect(uniqueSheetName("a/b:c*?", [])).toBe("a b c");
    expect(uniqueSheetName("x".repeat(40), ["x".repeat(31)])).toHaveLength(31);
  });
});

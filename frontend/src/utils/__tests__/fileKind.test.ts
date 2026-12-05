import { describe, expect, it } from "vitest";
import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import {
  ALL_KIND_KEYS,
  extensionOf,
  fileKind,
  fileKindLabel,
} from "../fileKind";

const file = (name: string, type = "blob") => ({ name, isDir: false, type });

describe("extensionOf", () => {
  it("returns the last extension in lower case", () => {
    expect(extensionOf("Report.PDF")).toBe("pdf");
    expect(extensionOf("backup.tar.gz")).toBe("gz");
  });

  it("treats dotfiles, trailing dots and bare names as no extension", () => {
    expect(extensionOf(".env")).toBe("");
    expect(extensionOf("notes.")).toBe("");
    expect(extensionOf("Makefile")).toBe("");
  });
});

describe("fileKind", () => {
  it("names folders and symlinks first", () => {
    expect(fileKind({ name: "Photos", isDir: true })).toEqual({
      key: "kind.folder",
    });
    expect(
      fileKind({ name: "link.pdf", isDir: false, isSymlink: true })
    ).toEqual({ key: "kind.alias" });
  });

  it("maps known extensions, sharing a kind between aliases", () => {
    expect(fileKind(file("a.pdf")).key).toBe("kind.pdf");
    expect(fileKind(file("a.XLSX")).key).toBe("kind.excel");
    expect(fileKind(file("a.jpg")).key).toBe(fileKind(file("b.jpeg")).key);
    expect(fileKind(file("a.yml")).key).toBe(fileKind(file("b.yaml")).key);
    expect(fileKind(file("a.7z")).key).toBe("kind.sevenZip");
  });

  it("falls back to the server type, then the extension, then Document", () => {
    expect(fileKind(file("clip.xyzv", "video")).key).toBe("kind.video");
    expect(fileKind(file("data.qwe"))).toEqual({
      key: "kind.generic",
      params: { ext: "QWE" },
    });
    expect(fileKind(file("Makefile"))).toEqual({ key: "kind.document" });
  });

  it("has an English label for every key it can return", () => {
    const en = JSON.parse(
      readFileSync(resolve(__dirname, "../../i18n/en.json"), "utf8")
    );
    const missing = ALL_KIND_KEYS.filter(
      (k) => typeof en.kind?.[k.slice("kind.".length)] !== "string"
    );
    expect(missing).toEqual([]);
    expect(en.kind.generic).toContain("{ext}");
  });
});

describe("fileKindLabel", () => {
  const t = (key: string, params?: Record<string, string>) =>
    params ? `${key}(${JSON.stringify(params)})` : key;

  it("translates a plain kind key without params", () => {
    expect(fileKindLabel({ name: "Photos", isDir: true }, t)).toBe(
      "kind.folder"
    );
  });

  it("passes the extension through for a generic kind", () => {
    expect(fileKindLabel(file("data.qqq"), t)).toBe(
      'kind.generic({"ext":"QQQ"})'
    );
  });
});

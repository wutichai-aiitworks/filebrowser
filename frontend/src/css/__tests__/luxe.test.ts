import { describe, expect, it } from "vitest";
import { readFileSync } from "node:fs";
import { resolve } from "node:path";

const read = (f: string) =>
  readFileSync(resolve(__dirname, "..", f), "utf8").replace(/\s+/g, " ");

describe("quiet-luxury presentation layer", () => {
  it("loads last, after the token and component layers", () => {
    const imports = [...read("styles.css").matchAll(/@import "([^"]+)"/g)].map(
      (m) => m[1]
    );
    expect(imports.at(-1)).toBe("./luxe.css");
    expect(imports.indexOf("./theme.css")).toBeLessThan(
      imports.indexOf("./luxe.css")
    );
  });

  it("uses Roboto throughout and defines the accent for both themes", () => {
    const vars = read("_variables.css");
    expect(vars).toContain("--ds-font-display:");
    const dark = vars.slice(vars.indexOf(":root.dark"));
    for (const token of ["--ds-accent:", "--ds-folder:", "--ds-brand-ring:"]) {
      expect(vars.indexOf(token)).toBeGreaterThan(-1);
      expect(dark).toContain(token);
    }
    expect(vars).toContain('--ds-font: "Roboto Variable", "Roboto"');
    expect(vars).toContain("--ds-font-display: var(--ds-font);");
    const fonts = read("fonts.css");
    expect(fonts).toContain("@fontsource-variable/roboto");
    expect(fonts).not.toMatch(/fraunces|inter/i);
  });

  it("uses pumpkin #ff7518 as the brand, with ink text on it, in both themes", () => {
    const vars = read("_variables.css");
    const dark = vars.slice(vars.indexOf(":root.dark"));
    for (const block of [vars, dark]) {
      expect(block).toContain("--ds-brand: #ff7518;");
      expect(block).toContain("--ds-accent: #ff7518;");
      expect(block).toContain("--ds-on-brand: #131418;");
      expect(block).toContain("--ds-brand-text:");
    }
  });

  it("keeps keyboard focus visible and respects reduced motion", () => {
    const luxe = read("luxe.css");
    expect(luxe).toContain(":focus-visible { outline: 2px solid");
    expect(luxe).toContain("@media (prefers-reduced-motion: reduce)");
  });
});

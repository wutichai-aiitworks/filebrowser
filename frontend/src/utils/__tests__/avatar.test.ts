import { describe, expect, it } from "vitest";
import { avatarInitial } from "../avatar";

describe("avatarInitial", () => {
  it("upper-cases the first letter", () => {
    expect(avatarInitial("woody")).toBe("W");
  });

  it("skips leading punctuation and keeps digits", () => {
    expect(avatarInitial("_svc-backup")).toBe("S");
    expect(avatarInitial("@ops")).toBe("O");
    expect(avatarInitial("42admin")).toBe("4");
  });

  it("handles non-Latin names", () => {
    expect(avatarInitial("ธนา")).toBe("ธ");
    expect(avatarInitial("élodie")).toBe("É");
  });

  it("falls back to ? when there is nothing to show", () => {
    expect(avatarInitial("")).toBe("?");
    expect(avatarInitial(undefined)).toBe("?");
    expect(avatarInitial(null)).toBe("?");
    expect(avatarInitial("---")).toBe("?");
  });
});

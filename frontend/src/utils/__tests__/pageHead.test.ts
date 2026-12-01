import { describe, expect, it } from "vitest";
import { folderTitle } from "../pageHead";

describe("folderTitle", () => {
  it("names the folder being listed, or the root label", () => {
    expect(folderTitle("/files/", "/files", "My files")).toBe("My files");
    expect(folderTitle("/files", "/files", "My files")).toBe("My files");
    expect(folderTitle("/files/Documents/", "/files", "My files")).toBe(
      "Documents"
    );
    expect(folderTitle("/files/a/Board%20deck/", "/files", "x")).toBe(
      "Board deck"
    );
    expect(folderTitle("/files/caf%C3%A9", "/files", "x")).toBe("café");
  });

  it("shows a malformed escape as it is instead of throwing", () => {
    expect(folderTitle("/files/50%", "/files", "x")).toBe("50%");
  });
});

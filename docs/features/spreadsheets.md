# Spreadsheet editor

This feature opens `.xlsx`, `.csv`, `.tsv` and `.fbsheet` files in an in-browser spreadsheet that works much like Google Sheets or Excel. You get formulas, formatting, merges, freeze panes, multiple sheets, sort, filter, find and replace, conditional formatting, data validation, hyperlinks and notes. Files save back to the same file, and the editor guards against saving over someone else's change.

The grid and formula engine come from [Univer](https://github.com/dream-num/univer) (Apache-2.0, OSS presets only). The `.xlsx` reading and writing code is our own, built on [ExcelJS](https://github.com/exceljs/exceljs) (MIT), because Univer's xlsx import/export is a paid "Pro" feature.

## Enabling

```env
FB_SHEETS_ENABLE=true
FB_SHEETS_MAX_BYTES=20971520   # default 20 MiB, hard cap 200 MiB
```

Both values come only from the environment. The server exposes them to the UI through `window.FileBrowser` (`EnableSheets`, `SheetsMaxBytes`). When the editor is disabled, or a file is bigger than the size limit, files open in the existing viewer or text editor exactly as before.

## Using it

- **Opening a file.** Click a `.xlsx`, `.csv`, `.tsv` or `.fbsheet` file. If you need the raw text, add `?edit=true` to the URL, or use **Open in text editor** after a load error.
- **Creating a spreadsheet.** Use **New file** and give it a sheet extension, for example `budget.xlsx`. An empty file opens as a blank workbook.
- **Saving.** **Ctrl/Cmd+S** or the save button. A ● next to the title means there are unsaved changes. If you try to leave with unsaved changes, the editor asks you to save or discard them.
- **Save as copy.** Writes `name (copy).ext` next to the original and opens it.
- **Save as .fbsheet.** Writes a lossless native copy and opens it.
- **Read-only users.** Users without the *Modify* permission get a read-only grid, and the save actions are hidden.

### Drag and drop

You can drag content from the desktop, a file manager, another browser tab or another application into the grid. A dashed outline appears while you drag, and it says what will happen on drop.

| You drop | Result |
|---|---|
| One or more `.xlsx`, `.csv`, `.tsv` or `.fbsheet` files | Each sheet in each file is **added as a new sheet** at the end of the workbook. CSV/TSV sheets are named after the file. A workbook's sheets keep their own names, prefixed with the file name (`sales - Q1`) when the file holds more than one sheet. Names are de-duplicated (`(2)`, `(3)`, …). Values, formulas, styles, merges, sizes and freeze panes are copied. |
| One CSV or TSV file while holding **Alt/⌥** | Its values are **inserted at the cell under the pointer**. |
| A table dragged from a web page (HTML) | The table is inserted at the cell under the pointer, with `colspan`/`rowspan` expanded into empty cells. |
| Plain text | Tab-separated text becomes a grid; otherwise each line goes into its own row. Text is inserted at the cell under the pointer. |

How drops behave:
- **Undo:** each drop is an ordinary edit. It marks the workbook as unsaved and can be undone.
- **Nothing is uploaded:** dropped files are read in the browser and reach the server only when you save, as part of this workbook.
- **Type inference:** dropped text follows the CSV rules. Only canonical numbers become numbers, and `=...` stays literal text, so a dragged snippet can't inject a formula.
- **Unsupported, too large or unimportable:** files with other extensions, and files bigger than `FB_SHEETS_MAX_BYTES`, are rejected with a message. Features a dropped file contains but that can't be imported (for example notes or charts) are listed in a notice. Conditional formatting and validation stored in a dropped `.fbsheet`'s `resources` are not copied.
- **Read-only:** read-only users can't drop.
- **Drop target:** the cell under the pointer comes from Univer's own `DragOver`/`Drop` hit-testing, which accounts for scroll position and frozen panes. If the drop lands outside the grid, the editor uses the active cell instead.

### Formats

| Format | Read | Write | Notes |
|---|---|---|---|
| `.xlsx` | ✅ | ✅ | See the fidelity matrix below. Macro and legacy formats (`.xlsm`, `.xls`, `.xlsb`) are not handled by the editor. |
| `.csv` / `.tsv` | ✅ | ✅ | Values only (first or active sheet). Keeps the original delimiter (`,`, `;` or tab), line endings and UTF-8 BOM. Non-UTF-8 files are decoded as windows-874 (Thai) and saved as UTF-8. |
| `.fbsheet` | ✅ | ✅ | JSON envelope `{format, version, savedAt, workbook}` around Univer's own snapshot. Lossless, including conditional formats, validation, notes, links and filters. |

**CSV is designed to round-trip unchanged.** Only canonical decimals are read as numbers. Text such as `007`, `1.50`, `1e3`, `+1`, and numbers longer than 15 digits stays text. As a result, if you open a file, change one cell and save, no other cell is rewritten. Cells that start with `=` are imported as literal text, never evaluated, which prevents CSV formula injection.

## The fidelity guard

The editor never silently destroys content it cannot represent. When a file is opened, it is checked for unsupported features in two ways:

1. **Package parts.** The editor reads the xlsx zip's central directory, which lists entry names only and decompresses nothing, so the check is cheap and safe against zip bombs. It detects charts, pivot tables, VBA, images, drawings, external links, Excel tables, comments and slicers.
2. **Cell and sheet features.** These are reported while importing: hyperlinks, mixed text formatting within a cell, notes, data validation, conditional formatting, named ranges, auto-filter and the 1904 date system.

If anything is found, a banner lists it. Pressing **Save** then asks for confirmation (*Overwrite anyway*) and offers **Save as copy** or **Save as .fbsheet**. Edits can also cause losses: formulas typed into a CSV (which stores values only) and extra sheets in a CSV both trigger the same confirmation.

### `.xlsx` fidelity matrix (ExcelJS adapter)

| Kept on round-trip | Dropped (triggers the guard) |
|---|---|
| Values (numbers, text, booleans, errors) and dates (serial number plus format) | Charts, pivot tables, slicers |
| Formulas, including shared formulas and autofilled `si` formulas (resolved through the engine) | Macros (VBA), external workbook links |
| Number formats | Images, shapes and drawings |
| Font name, size, bold, italic, underline, strikethrough, colour | Comments and notes, hyperlinks, mixed text formatting within a cell |
| Solid fills, including theme colours with tint (default Office theme) | Data validation and conditional formatting (kept in `.fbsheet`) |
| Borders (all 13 styles plus colour) | Named ranges, Excel tables, auto-filter |
| Horizontal and vertical alignment, wrap, rotation | 1904 date system |
| Merges, freeze panes, column widths, row heights | |
| Hidden rows, columns and sheets; tab colour; gridlines | |

Saved workbooks set `fullCalcOnLoad`, so Excel recalculates every formula on open.

## Concurrency

- `GET /api/raw/*` now returns a strong `ETag` (`"<mtime-ns hex><size hex>"`). It is the same value that `PUT /api/resources/*` already returned.
- `PUT /api/resources/*` accepts an optional `If-Match` header. If it doesn't match the file's current ETag, the server returns **412** with the current ETag and doesn't write. Conditional saves of the same path are serialised by a lock, so the check and the write are atomic with respect to each other.
- Clients that don't send `If-Match`, such as the Ace editor and older API users, keep the historical last-write-wins behaviour.
- The editor shows a conflict banner with three choices: **Reload** (discards your edits), **Save as copy**, or **Overwrite theirs**.

## Security notes

- **No workbook parsing on the server.** The server never parses workbook bytes, so it adds no XML or zip attack surface. Parsing happens in the user's own browser.
- **Hyperlinks.** Cell links can only open `http(s):` or `mailto:` URLs (`openSafeLink` in `frontend/src/sheets/univer.ts`). Links with other schemes, such as `javascript:` or `data:`, are blocked.
- **No new endpoints.** The editor uses the existing raw and resources APIs, so scope checks (`d.Check`), permissions and rules apply unchanged.
- **No Univer servers.** Nothing talks to Univer's Pro or collaboration servers, and no fonts or assets are downloaded. The Office font aliases use `@font-face` with `local()` sources only.

## Architecture

```
frontend/src/
  views/files/SpreadsheetEditor.vue   UI shell: load, dirty tracking, save, conflict and loss banners, guards
  sheets/univer.ts                    Univer bootstrap (OSS presets), change detection, snapshot, link guard
  sheets/model.ts                     format-neutral helpers (type-only Univer imports → testable in Node)
  sheets/fidelity.ts                  zip central-directory scan + FidelityIssue vocabulary
  sheets/drop.ts                      drag & drop: classify drops, HTML-table/text → grid, detach sheets
  sheets/io/{index,xlsx,csv,fbsheet}.ts  adapters; xlsx (ExcelJS) is lazy-loaded
  sheets/io/ooxml.ts                  pre-pass before ExcelJS: strips namespace prefixes and defined names (fflate)
http/sheets.go                        FB_SHEETS_* config, fileETag, If-Match helpers, per-path save lock
```

- **Lazy loading.** `Files.vue` routes sheet files to the editor through `defineAsyncComponent`. The main bundle gains only the router branch.
- **Bundle cost.** The editor chunk (Univer and React) is about 7.4 MB minified, 1.9 MB gzip. The xlsx chunk (ExcelJS) is about 0.9 MB, 0.26 MB gzip. Both are fetched only when a sheet opens.
- **Binary size.** The embedded assets, including the legacy, `.gz` and `.br` copies, grow the binary by about 24 MB.
- **Why there is no manual Vite chunk.** Forcing Univer into a named manual chunk made the bundler hoist shared CommonJS helpers into it. The main entry then imported the whole chunk on every page, so `vite.config.ts` deliberately leaves it out.
- **xlsx pre-pass (`ooxml.ts`).** ExcelJS has two problems with real-world files. The pre-pass works around both, and leaves ordinary files untouched.
  - **Prefixed elements.** The .NET OpenXML SDK writes elements with a namespace prefix (`<x:workbook>`). ExcelJS matches bare tag names, so it fails with "Cannot read properties of undefined (reading 'sheets')". The pre-pass removes the SpreadsheetML prefix.
  - **Defined names.** ExcelJS's `definedNames.model` rebuilds every named range cell by cell. It took 55 s for a price list with 22 stale names. The editor never keeps defined names, so the pre-pass removes them and reports them from the raw XML.
  - **How it runs.** It reads only `xl/workbook.xml` first, and rewrites the package (stored, in memory) only when one of these problems applies.
- **Open-ended column ranges.** A `<col max="16384">` range is expanded by ExcelJS into 16 384 columns. Only the sheet's own columns go into `columnData`, and the open range's width becomes the default column width. This brought 34 sheets down from 557 056 entries to 919.
- **Dirty tracking.** A change counts only if it is a mutation that (a) runs inside a user COMMAND and (b) targets the workbook's unit ID. Formula-engine result writes and Univer's internal editor documents would otherwise mark a file dirty as soon as it opens. For debugging, set `window.__FB_SHEETS_DEBUG__ = true` to log the commands and mutations that count.

## Tests

- `frontend/src/sheets/__tests__/io.test.ts` (vitest, 14 cases):
  - CSV round-trip byte-for-byte, number inference, BOM, Thai encoding, delimiter sniffing, formula-injection escaping.
  - `.fbsheet` round-trips losslessly and rejects other formats.
  - Colour conversion.
  - xlsx import and round-trip covering values, shared formulas, dates, styles, theme colours, merges, freeze, widths and heights, hidden items, and the `si` resolver.
  - Fidelity detection.
- `frontend/src/sheets/__tests__/ooxml.test.ts` (vitest, 6 cases): an OpenXML-SDK-style prefixed package, which ExcelJS alone rejects; defined names removed but still reported; untouched passthrough; non-zip input; a prefix kept when a default namespace is also present; and a `<col>` range to XFD not expanding.
- `frontend/src/sheets/__tests__/drop.test.ts` (vitest, 7 cases): drop classification, file triage, text-to-grid conversion, literal `=` text, detaching a sheet with inlined styles, and unique sheet names.
- `http/sheets_test.go`:
  - Config parsing.
  - `If-Match` semantics.
  - `PUT` returns 200 when `If-Match` matches, 412 and leaves the file untouched when it is stale, and keeps the old behaviour when the header is absent.
  - The `PUT` ETag equals the ETag from the next raw read.
- A manual end-to-end check was run with a CDP script against a real binary in headless Chrome. It covered: opening files with no false "dirty" marker, editing, Ctrl+S with exact bytes on disk, 412 on an external change, overwrite, the loss confirmation on xlsx, and Save as `.fbsheet`. A second CDP script tested drag and drop with `Input.dispatchDragEvent`: an HTML table and TSV text landing at the cell under the pointer, Alt + CSV, an xlsx file becoming sheets with styles, merges and freeze kept, de-duplicated names, and a rejected `.png`.

## Roadmap

- **Phase 0 (spike): done.** Univer 1.3.1 is pinned (the newest release at least two weeks old). Licences were verified: sort, filter, find and replace, conditional formatting, data validation, hyperlinks and notes are all Apache-2.0.
- **Phase 1 (MVP): done.** Everything above.
- **Phase 2:**
  - Map hyperlinks, notes, data validation and conditional formatting to and from xlsx, so they leave the drop list.
  - Images.
  - Charts (Univer OSS or an ECharts overlay).
  - CSV import dialog (delimiter, encoding, header row).
  - "Download as" between formats.
  - Print stylesheet.
  - Formula engine in a Web Worker (`workerURL`).
  - A shortcut cheat sheet.
- **Phase 3:** real-time co-editing over a gorilla/websocket hub (`/api/sheets/ws`). It would be a server-sequenced mutation log (OT-lite) with presence, plus autosave by a leader.
- **Phase 4:** version history (possibly via the Git feature), read-only share links for sheets, lightweight pivot tables, and a cell read/write API or MCP tool.

## Known limitations

- **ETag granularity.** The ETag relies on mtime precision. On filesystems with coarse timestamps, two saves of the same size within one tick could share an ETag.
- **CSV saves one sheet.** CSV saves write only the active sheet. The loss confirmation appears whenever the workbook has more than one sheet.
- **Theme colours.** Theme colours are resolved against the *default* Office theme, so custom workbook themes will look slightly different.
- **Legacy browser bundle.** The legacy (`plugin-legacy`) build duplicates the Univer chunk, even though Univer itself doesn't support legacy browsers. Excluding it from legacy output would save about 10 MB of embedded assets.

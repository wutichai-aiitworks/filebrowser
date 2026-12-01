// Ace with its modes, themes and snippets bundled as same-origin chunks.
//
// Ace used to load these at runtime from cdn.jsdelivr.net, which the server's
// Content-Security-Policy (default-src 'self') blocks, so syntax highlighting
// and themes silently failed. Each module is registered as a lazy import()
// that Vite emits as a local chunk. Only modes and themes are included:
// snippets and validation workers are left out to keep the embedded build
// small, so editors must set enableSnippets: false and useWorker: false.
import ace from "ace-builds";
import "ace-builds/src-noconflict/ext-language_tools";

type Loader = () => Promise<unknown>;

const groups: Record<string, Record<string, Loader>> = {
  mode: import.meta.glob(
    "../../node_modules/ace-builds/src-noconflict/mode-*.js"
  ),
  theme: import.meta.glob(
    "../../node_modules/ace-builds/src-noconflict/theme-*.js"
  ),
};

for (const [kind, files] of Object.entries(groups)) {
  for (const [file, load] of Object.entries(files)) {
    const name = file
      .split("/")
      .pop()!
      .replace(/\.js$/, "")
      .replace(/^(mode|theme)-/, "");
    ace.config.setModuleLoader(`ace/${kind}/${name}`, load);
  }
}

/** Options every editor must use with this bundle (see header). */
export const bundledEditorOptions = {
  enableSnippets: false,
  useWorker: false,
} as const;

export { default as modelist } from "ace-builds/src-noconflict/ext-modelist";
export type { Ace } from "ace-builds";
export default ace;

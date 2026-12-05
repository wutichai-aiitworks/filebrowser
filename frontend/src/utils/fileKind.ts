/**
 * Finder-style "Kind" for a listing entry, derived only from data the
 * listing already returns (no extra reads). Returns an i18n key under
 * `kind.*` plus the params it needs; the view translates it.
 */
export interface FileKind {
  key: string;
  params?: Record<string, string>;
}

interface KindInput {
  name: string;
  isDir: boolean;
  isSymlink?: boolean;
  type?: string;
}

// Extension (lower case, no dot) → kind key. Aliases share a key so that
// .jpg/.jpeg or .yml/.yaml read the same.
const BY_EXTENSION: Record<string, string> = {
  // Documents
  pdf: "pdf",
  doc: "word",
  docx: "word",
  odt: "odt",
  rtf: "rtf",
  pages: "pages",
  xls: "excel",
  xlsx: "excel",
  xlsm: "excel",
  ods: "ods",
  numbers: "numbersDoc",
  csv: "csv",
  tsv: "tsv",
  ppt: "powerpoint",
  pptx: "powerpoint",
  odp: "odp",
  key: "keynote",
  epub: "epub",
  // Text and code
  txt: "text",
  log: "log",
  md: "markdown",
  markdown: "markdown",
  json: "json",
  yaml: "yaml",
  yml: "yaml",
  toml: "toml",
  xml: "xml",
  ini: "config",
  conf: "config",
  cfg: "config",
  env: "config",
  html: "html",
  htm: "html",
  css: "css",
  js: "javascript",
  mjs: "javascript",
  cjs: "javascript",
  ts: "typescript",
  tsx: "typescript",
  jsx: "javascript",
  vue: "vue",
  go: "go",
  rs: "rust",
  py: "python",
  rb: "ruby",
  php: "php",
  java: "java",
  kt: "kotlin",
  swift: "swift",
  c: "c",
  h: "header",
  cpp: "cpp",
  cc: "cpp",
  hpp: "header",
  cs: "csharp",
  sh: "shell",
  bash: "shell",
  zsh: "shell",
  sql: "sql",
  // Images
  jpg: "jpeg",
  jpeg: "jpeg",
  png: "png",
  gif: "gif",
  webp: "webp",
  svg: "svg",
  heic: "heic",
  tif: "tiff",
  tiff: "tiff",
  bmp: "bmp",
  ico: "icon",
  psd: "photoshop",
  // Audio and video
  mp3: "mp3",
  wav: "wav",
  flac: "flac",
  m4a: "m4a",
  aac: "aac",
  ogg: "ogg",
  mp4: "mp4",
  m4v: "mp4",
  mov: "quicktime",
  mkv: "mkv",
  avi: "avi",
  webm: "webm",
  // Archives and disk images
  zip: "zip",
  tar: "tar",
  gz: "gzip",
  tgz: "gzip",
  bz2: "bzip2",
  xz: "xz",
  "7z": "sevenZip",
  rar: "rar",
  dmg: "diskImage",
  iso: "diskImage",
  // Apps and binaries
  exe: "exe",
  msi: "installer",
  pkg: "installer",
  deb: "debian",
  rpm: "rpm",
  apk: "apk",
  app: "application",
  // Fonts and keys
  ttf: "font",
  otf: "font",
  woff: "font",
  woff2: "font",
  pem: "certificate",
  crt: "certificate",
  cer: "certificate",
};

// Fallback by the server's broad type when the extension is unknown.
const BY_TYPE: Record<string, string> = {
  image: "image",
  video: "video",
  audio: "audio",
  pdf: "pdf",
  text: "text",
  textImmutable: "text",
};

/** Extension without the dot, lower case; "" for none or dotfiles. */
export function extensionOf(name: string): string {
  const dot = name.lastIndexOf(".");
  if (dot <= 0 || dot === name.length - 1) return "";
  return name.slice(dot + 1).toLowerCase();
}

export function fileKind(item: KindInput): FileKind {
  if (item.isSymlink) return { key: "kind.alias" };
  if (item.isDir) return { key: "kind.folder" };

  const ext = extensionOf(item.name);
  const byExt = BY_EXTENSION[ext];
  if (byExt) return { key: `kind.${byExt}` };

  const byType = item.type ? BY_TYPE[item.type] : undefined;
  if (byType) return { key: `kind.${byType}` };

  if (ext) return { key: "kind.generic", params: { ext: ext.toUpperCase() } };
  return { key: "kind.document" };
}

/** A translator such as vue-i18n's `t`, narrowed to what fileKindLabel needs. */
export type KindTranslator = (
  key: string,
  params?: Record<string, string>
) => string;

/** The translated Kind label for a listing entry. */
export function fileKindLabel(item: KindInput, t: KindTranslator): string {
  const kind = fileKind(item);
  return kind.params ? t(kind.key, kind.params) : t(kind.key);
}

/** Every key fileKind can return (for the i18n completeness test). */
export const ALL_KIND_KEYS = [
  ...new Set([
    "alias",
    "folder",
    "generic",
    "document",
    ...Object.values(BY_EXTENSION),
    ...Object.values(BY_TYPE),
  ]),
].map((k) => `kind.${k}`);

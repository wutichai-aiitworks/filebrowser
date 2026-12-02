/**
 * The page heading of a folder view: its own name (decoded), or `rootLabel`
 * at the root. `path` is the route path, `base` the view's prefix.
 */
export function folderTitle(path: string, base: string, rootLabel: string) {
  const rest = path.startsWith(base) ? path.slice(base.length) : path;
  let last = "";
  for (const part of rest.split("/")) if (part) last = part;
  if (!last) return rootLabel;
  try {
    return decodeURIComponent(last);
  } catch {
    return last; // a malformed escape is shown as it is
  }
}

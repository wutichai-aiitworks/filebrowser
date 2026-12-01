import { baseURL } from "@/utils/constants";
import { useAuthStore } from "@/stores/auth";
import { fetchJSON, fetchURL, StatusError } from "./utils";

// Remote file manager API (admin only). Paths are relative to the server's
// base folder; the backend enforces the jail.

const root = (id: number) => `/api/remotes/${id}/fs`;
const q = (p: string) => encodeURIComponent(p);

const json = (method: ApiMethod, body: unknown): ApiOpts => ({
  method,
  headers: { "Content-Type": "application/json" },
  body: JSON.stringify(body),
});

export const list = (id: number, path: string) =>
  fetchJSON<RemoteFsListing>(`${root(id)}?path=${q(path)}`);

export const read = (id: number, path: string) =>
  fetchJSON<RemoteFsContent>(`${root(id)}/content?path=${q(path)}`);

export const write = (
  id: number,
  path: string,
  content: string,
  etag: string,
  force = false
) =>
  fetchJSON<RemoteFsEntry>(
    `${root(id)}/content`,
    json("PUT", { path, content, etag, force })
  );

export const mkdir = (id: number, path: string) =>
  fetchJSON<RemoteFsEntry>(`${root(id)}/mkdir`, json("POST", { path }));

export const createFile = (id: number, path: string) =>
  fetchJSON<RemoteFsEntry>(`${root(id)}/file`, json("POST", { path }));

export const rename = (
  id: number,
  from: string,
  to: string,
  overwrite = false
) =>
  fetchJSON<RemoteFsEntry>(
    `${root(id)}/rename`,
    json("PATCH", { from, to, overwrite })
  );

export async function remove(id: number, path: string) {
  const res = await fetchURL(root(id), json("DELETE", { path, confirm: true }));
  return (await res.json()) as { deleted: number };
}

/** Direct download link; GET requests authenticate with the auth cookie. */
export const downloadURL = (id: number, path: string) =>
  `${baseURL}${root(id)}?path=${q(path)}&raw=1`;

/** Upload one file with progress (fetch has no upload progress events). */
export function upload(
  id: number,
  dir: string,
  file: File,
  overwrite: boolean,
  onProgress?: (fraction: number) => void
): Promise<RemoteFsEntry> {
  const authStore = useAuthStore();
  return new Promise((resolve, reject) => {
    const xhr = new XMLHttpRequest();
    const qs = `dir=${q(dir)}${overwrite ? "&overwrite=1" : ""}`;
    xhr.open("POST", `${baseURL}${root(id)}/upload?${qs}`);
    xhr.setRequestHeader("X-Auth", authStore.jwt);
    xhr.upload.onprogress = (e) => {
      if (e.lengthComputable && onProgress) onProgress(e.loaded / e.total);
    };
    xhr.onload = () => {
      if (xhr.status >= 200 && xhr.status < 300) {
        resolve(JSON.parse(xhr.responseText));
      } else {
        reject(
          new StatusError(xhr.responseText || `${xhr.status}`, xhr.status)
        );
      }
    };
    xhr.onerror = () => reject(new StatusError("000 No connection", 0));
    const form = new FormData();
    form.append("file", file, file.name);
    xhr.send(form);
  });
}

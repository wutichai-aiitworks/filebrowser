<template>
  <div class="remotes agents agent-files">
    <div class="remotes-head">
      <div>
        <router-link to="/settings/agents" class="agent-files__back">
          <i class="material-icons" aria-hidden="true">arrow_back</i
          >{{ t("agents.title") }}
        </router-link>
        <h2>{{ t("agents.filesTitle", { name: agent?.name || agentId }) }}</h2>
        <p v-if="agent?.session" class="small muted">
          {{ agent.session.hostname }} · {{ agent.session.os }}/{{
            agent.session.arch
          }}
          <template v-if="rootPolicy">
            ·
            <span class="badge" :class="writable ? 'warn' : 'ok'">{{
              writable ? t("agents.readWrite") : t("agents.readOnly")
            }}</span>
            <template v-if="writable && gatedOps">
              ·
              <span class="badge ok" :title="t('agents.gatedHint')">{{
                t("agents.gated", { ops: gatedOps })
              }}</span>
            </template>
          </template>
        </p>
      </div>
      <button
        class="button button--flat"
        type="button"
        :disabled="loading"
        @click="load"
      >
        <i class="material-icons" aria-hidden="true">refresh</i
        >{{ t("agents.refresh") }}
      </button>
    </div>

    <p v-if="notice" class="remotes-alert remotes-alert--error" role="alert">
      <i class="material-icons" aria-hidden="true">error</i>
      <span>{{ notice }}</span>
    </p>

    <template v-if="agent?.session">
      <nav class="agent-files__crumbs" :aria-label="t('agents.location')">
        <template v-for="(c, i) in crumbs(path)" :key="c.path">
          <span v-if="i > 1" class="muted" aria-hidden="true">/</span>
          <button
            v-if="i < crumbs(path).length - 1"
            type="button"
            class="agent-files__crumb"
            :aria-label="i === 0 ? t('agents.allRoots') : undefined"
            @click="go(c.path)"
          >
            <i v-if="i === 0" class="material-icons" aria-hidden="true">dns</i>
            <span v-else>{{ c.label }}</span>
          </button>
          <span
            v-else
            class="agent-files__crumb agent-files__crumb--here"
            :aria-label="i === 0 ? t('agents.allRoots') : undefined"
          >
            <i v-if="i === 0" class="material-icons" aria-hidden="true">dns</i>
            <span v-else>{{ c.label }}</span>
          </span>
        </template>
      </nav>

      <div v-if="writable" class="agent-files__toolbar">
        <button
          class="button button--flat"
          type="button"
          :disabled="busy"
          @click="pick?.click()"
        >
          <i class="material-icons" aria-hidden="true">upload</i
          >{{ t("agents.upload") }}
        </button>
        <input
          ref="pick"
          class="sr-only"
          type="file"
          multiple
          :aria-label="t('agents.upload')"
          @change="uploadPicked"
        />
        <button
          class="button button--flat"
          type="button"
          :disabled="busy"
          @click="startEdit({ kind: 'mkdir', path, value: '' })"
        >
          <i class="material-icons" aria-hidden="true">create_new_folder</i
          >{{ t("agents.newFolder") }}
        </button>
        <output v-if="progress" class="small muted">{{ progress }}</output>
      </div>

      <form
        v-if="edit"
        class="agent-files__edit card"
        @submit.prevent="commitEdit"
      >
        <label class="small" for="agent-edit">{{ editLabel }}</label>
        <input
          id="agent-edit"
          ref="editInput"
          v-model.trim="edit.value"
          class="input"
          :inputmode="edit.kind === 'chmod' ? 'numeric' : undefined"
          autocomplete="off"
          @keydown.esc="edit = null"
        />
        <button class="button" type="submit" :disabled="busy || !editValid">
          {{ t("buttons.save") }}
        </button>
        <button class="button button--flat" type="button" @click="edit = null">
          {{ t("buttons.cancel") }}
        </button>
        <p v-if="edit.value && !editValid" class="agents-bad small">
          {{
            edit.kind === "chmod" ? t("agents.badMode") : t("agents.badName")
          }}
        </p>
      </form>

      <div class="card">
        <div
          v-if="listing && listing.truncated"
          class="remotes-alert remotes-alert--warn agent-files__note"
        >
          <i class="material-icons" aria-hidden="true">warning</i>
          <span>{{ t("agents.truncated") }}</span>
        </div>
        <div
          v-if="listing && listing.skipped"
          class="remotes-alert remotes-alert--warn agent-files__note"
        >
          <i class="material-icons" aria-hidden="true">visibility_off</i>
          <span>{{ t("agents.skipped", { n: listing.skipped }) }}</span>
        </div>
        <table class="agents-table agent-files__table">
          <thead>
            <tr>
              <th>{{ t("agents.colName") }}</th>
              <th class="num agent-files__wide">{{ t("agents.colSize") }}</th>
              <th class="agent-files__wide">{{ t("agents.colModified") }}</th>
              <th class="agent-files__wide">{{ t("agents.colMode") }}</th>
              <th class="num">
                <span class="sr-only">{{ t("agents.colActions") }}</span>
              </th>
            </tr>
          </thead>
          <tbody>
            <tr v-if="path !== '/'">
              <td colspan="5">
                <button
                  type="button"
                  class="agent-files__name"
                  @click="go(parentPath(path))"
                >
                  <i class="material-icons" aria-hidden="true">arrow_upward</i
                  >..
                </button>
              </td>
            </tr>
            <tr v-for="e in listing?.entries || []" :key="e.path">
              <td>
                <button
                  v-if="e.kind !== 'other'"
                  type="button"
                  class="agent-files__name"
                  :title="e.path"
                  @click="open(e)"
                >
                  <i
                    class="material-icons"
                    aria-hidden="true"
                    :class="'kind-' + e.kind"
                    >{{ icon(e) }}</i
                  >
                  <span>{{ e.name }}</span>
                </button>
                <span
                  v-else
                  class="agent-files__name muted"
                  :title="t('agents.special')"
                >
                  <i class="material-icons" aria-hidden="true">block</i>
                  <span>{{ e.name }}</span>
                </span>
              </td>
              <td class="num agent-files__wide">
                {{ e.kind === "file" ? filesize(e.size) : "—" }}
              </td>
              <td class="agent-files__wide muted">
                {{
                  e.modifiedUnixMs
                    ? new Date(e.modifiedUnixMs).toLocaleString()
                    : "—"
                }}
              </td>
              <td class="agent-files__wide">
                <code>{{ permString(e.mode, e.kind) }}</code>
              </td>
              <td class="num agent-files__actions">
                <button
                  v-if="writable"
                  class="action"
                  type="button"
                  :title="t('buttons.rename')"
                  :aria-label="t('buttons.rename') + ' ' + e.name"
                  @click="
                    startEdit({ kind: 'rename', path: e.path, value: e.name })
                  "
                >
                  <i class="material-icons" aria-hidden="true"
                    >drive_file_rename_outline</i
                  >
                </button>
                <button
                  v-if="writable && rootPolicy?.chmod && e.kind !== 'symlink'"
                  class="action"
                  type="button"
                  :title="t('agents.permissions')"
                  :aria-label="t('agents.permissions') + ' ' + e.name"
                  @click="
                    startEdit({
                      kind: 'chmod',
                      path: e.path,
                      value: (e.mode & 0o777).toString(8).padStart(3, '0'),
                    })
                  "
                >
                  <i class="material-icons" aria-hidden="true">lock</i>
                </button>
                <button
                  v-if="writable && rootPolicy?.delete === 'passkey'"
                  class="action action--danger"
                  type="button"
                  :title="t('agents.deleteHint')"
                  :aria-label="t('buttons.delete') + ' ' + e.name"
                  :disabled="busy"
                  @click="remove(e)"
                >
                  <i class="material-icons" aria-hidden="true">delete</i>
                </button>
                <button
                  v-if="e.kind === 'file'"
                  class="action"
                  type="button"
                  :title="t('buttons.download')"
                  :aria-label="t('buttons.download') + ' ' + e.name"
                  @click="download(e.path)"
                >
                  <i class="material-icons" aria-hidden="true">file_download</i>
                </button>
              </td>
            </tr>
            <tr v-if="listing && !listing.entries.length">
              <td colspan="5" class="muted">
                {{ path === "/" ? t("agents.noRoots") : t("agents.emptyDir") }}
              </td>
            </tr>
          </tbody>
        </table>
      </div>

      <!-- What the agent's own policy allows (display only). -->
      <div v-if="path === '/' && policy" class="card agent-files__policy">
        <div class="card-title">
          <h3>{{ t("agents.policyTitle") }}</h3>
        </div>
        <div class="card-content">
          <p class="small muted">{{ t("agents.policyHint") }}</p>
          <ul class="agent-files__roots">
            <li v-for="r in policy.roots" :key="r.name">
              <b>/{{ r.name }}</b>
              <code>{{ r.path }}</code>
              <span class="badge" :class="r.mode === 'rw' ? 'warn' : 'ok'">{{
                r.mode
              }}</span>
              <span v-if="r.mode === 'rw'" class="small muted">{{
                t("agents.rootLimits", { max: filesize(r.maxFileBytes) }) +
                (r.chmod ? " · chmod" : "")
              }}</span>
            </li>
          </ul>
          <p class="small">
            {{
              t("agents.policyLimits", {
                streams: policy.maxStreams,
                bw: bandwidth(policy.maxBandwidthBps),
                secs: policy.rpcTimeoutSecs,
              })
            }}
          </p>
          <p v-if="policy.denyGlobs.length" class="small">
            {{ t("agents.policyDeny") }}
            <code
              v-for="g in policy.denyGlobs"
              :key="g"
              class="agent-files__glob"
              >{{ g }}</code
            >
          </p>
        </div>
      </div>
    </template>
  </div>
</template>

<script setup lang="ts">
import { computed, inject, nextTick, onMounted, ref, watch } from "vue";
import { useI18n } from "vue-i18n";
import { useRoute, useRouter } from "vue-router";
import * as api from "@/api/agents";
import { errorMessage } from "@/api/remotes";
import { filesize } from "@/utils";
import {
  b64url,
  bandwidth,
  challengeIsFor,
  credentialsFor,
  crumbs,
  fromB64url,
  parentPath,
  permString,
  rootName,
  validAgentPath,
  validEntryName,
  validMode,
} from "@/utils/agents";

const { t } = useI18n();
const route = useRoute();
const router = useRouter();
const $showError = inject<IToastError>("$showError")!;
const $showSuccess = inject<IToastSuccess>("$showSuccess")!;

const agentId = computed(() => String(route.params.id || ""));
const path = computed(() => {
  const p = String(route.query.path || "/");
  return validAgentPath(p) ? p : "/";
});

const agent = ref<AgentRecord | null>(null);
const listing = ref<AgentListing | null>(null);
const notice = ref("");
const loading = ref(false);
const policy = computed(() => agent.value?.session?.policy ?? null);
/** The current root's reported policy; writes are offered only on "rw". */
const rootPolicy = computed(
  () => policy.value?.roots.find((r) => r.name === rootName(path.value)) ?? null
);
const writable = computed(() => rootPolicy.value?.mode === "rw");
/** P5: the root gates replacing files and/or renames behind a passkey. */
const overwriteGated = computed(
  () => rootPolicy.value?.overwrite === "passkey"
);
const renameGated = computed(() => rootPolicy.value?.rename === "passkey");
const gatedOps = computed(() =>
  [
    rootPolicy.value?.delete === "passkey" ? t("agents.opDelete") : "",
    overwriteGated.value ? t("agents.opOverwrite") : "",
    renameGated.value ? t("agents.opRename") : "",
  ]
    .filter(Boolean)
    .join(", ")
);
const busy = ref(false);
const progress = ref("");
const pick = ref<HTMLInputElement | null>(null);

interface Edit {
  kind: "mkdir" | "rename" | "chmod";
  /** The directory (mkdir) or the entry (rename, chmod). */
  path: string;
  value: string;
}
const edit = ref<Edit | null>(null);
const editInput = ref<HTMLInputElement | null>(null);
const editLabel = computed(() => {
  const e = edit.value;
  if (!e) return "";
  if (e.kind === "mkdir") return t("agents.newFolderName");
  if (e.kind === "rename")
    return t("agents.renameTo", { name: e.path.split("/").pop() });
  return t("agents.modeFor", { name: e.path.split("/").pop() });
});
const editValid = computed(() => {
  const e = edit.value;
  if (!e) return false;
  return e.kind === "chmod" ? validMode(e.value) : validEntryName(e.value);
});

const startEdit = async (e: Edit) => {
  edit.value = e;
  await nextTick();
  editInput.value?.focus();
  editInput.value?.select();
};

const icon = (e: AgentEntry) =>
  ({ dir: "folder", symlink: "link", file: "insert_drive_file" })[
    e.kind as "dir" | "symlink" | "file"
  ] ?? "block";

const loadAgent = async () => {
  const l = await api.list();
  agent.value = l.agents.find((a) => a.agentId === agentId.value) ?? null;
  if (!agent.value || agent.value.state !== "active") {
    notice.value = t("agents.notActive");
    return false;
  }
  if (!agent.value.session) {
    notice.value = t("agents.offlineBrowse");
    return false;
  }
  return true;
};

const load = async () => {
  loading.value = true;
  notice.value = "";
  try {
    if (!(await loadAgent())) return;
    listing.value = await api.listDir(agentId.value, path.value);
  } catch (e) {
    listing.value = null;
    notice.value = errorMessage(e);
  } finally {
    loading.value = false;
  }
};

const go = (p: string) => {
  router.push({ query: p === "/" ? {} : { path: p } });
};

/** Checks the file first, so a refusal shows here, not as a broken download. */
const download = async (p: string) => {
  try {
    const st = await api.stat(agentId.value, p);
    if (st.kind !== "file") {
      $showError(t("agents.notAFile"));
      return;
    }
    const a = document.createElement("a");
    a.href = api.downloadURL(agentId.value, p);
    a.rel = "noopener";
    a.download = "";
    document.body.appendChild(a);
    a.click();
    a.remove();
  } catch (e) {
    $showError(errorMessage(e));
  }
};

/** Directories open; files download; links are resolved first. */
const open = async (e: AgentEntry) => {
  if (e.kind === "dir") return go(e.path);
  if (e.kind === "file") return download(e.path);
  try {
    const st = await api.stat(agentId.value, e.path);
    if (st.kind === "dir") go(e.path);
    else if (st.kind === "file") await download(e.path);
    else $showError(t("agents.special"));
  } catch (err) {
    $showError(errorMessage(err));
  }
};

const join = (dir: string, name: string) =>
  dir === "/" ? "/" + name : `${dir}/${name}`;

const commitEdit = async () => {
  const e = edit.value;
  if (!e || !editValid.value) return;
  busy.value = true;
  try {
    if (e.kind === "mkdir") {
      await api.mkdir(agentId.value, join(e.path, e.value));
    } else if (e.kind === "rename") {
      const to = join(parentPath(e.path), e.value);
      if (to !== e.path) {
        const approved = renameGated.value
          ? await approve({ op: "rename", from: e.path, to, replace: false })
          : undefined;
        await api.rename(agentId.value, e.path, to, false, approved);
      }
    } else {
      await api.chmod(agentId.value, e.path, Number.parseInt(e.value, 8));
    }
    edit.value = null;
    await load();
  } catch (err) {
    $showError(errorMessage(err));
  } finally {
    busy.value = false;
  }
};

/**
 * Uploads one file into the current directory; false if it was skipped.
 * An existing file is replaced only after the admin confirms (and, on a
 * root with overwrite = "passkey", a passkey approves it); the agent
 * refuses otherwise.
 */
const uploadOne = async (f: File): Promise<boolean> => {
  if (!validEntryName(f.name)) {
    $showError(t("agents.badName") + `: ${f.name}`);
    return false;
  }
  const target = join(path.value, f.name);
  const onProgress = (pct: number) => {
    progress.value = t("agents.uploading", { name: f.name, pct });
  };
  try {
    await api.upload(agentId.value, target, f, false, onProgress);
    return true;
  } catch (err) {
    if (api.statusOf(err) !== 409) throw err;
  }
  const gated = overwriteGated.value;
  const ask = gated
    ? t("agents.replacePasskeyConfirm", { name: f.name })
    : t("agents.replaceConfirm", { name: f.name });
  if (!window.confirm(ask)) return false;
  const approved = gated
    ? await approve({ op: "overwrite", path: target })
    : undefined;
  await api.upload(agentId.value, target, f, true, onProgress, approved);
  return true;
};

/** Uploads each picked file (see uploadOne); stops at the first error. */
const uploadPicked = async (ev: Event) => {
  const input = ev.target as HTMLInputElement;
  const picked = Array.from(input.files ?? []);
  input.value = "";
  if (!picked.length) return;
  busy.value = true;
  let done = 0;
  try {
    for (const f of picked) {
      if (await uploadOne(f)) done++;
    }
    if (done) $showSuccess(t("agents.uploaded", { n: done }));
  } catch (err) {
    $showError(errorMessage(err));
  } finally {
    progress.value = "";
    busy.value = false;
    await load();
  }
};

/**
 * P5: a passkey approval for exactly `op`. The agent issues a one-time
 * challenge (SHA-256 of an intent naming the operation and the object
 * found there); the browser checks it is for `op` (B1), then signs it with
 * a passkey the agent lists as an approver; the operation then carries
 * the assertion, and the agent verifies it, and that the object is
 * unchanged, before doing anything.
 */
const approve = async (op: AgentApprovalOp): Promise<AgentApproved> => {
  const ch = await api.approveBegin(agentId.value, op);
  // B1: never sign a challenge that is not for exactly this operation.
  if (!(await challengeIsFor(ch, op, agentId.value))) {
    throw new Error(t("agents.challengeSwapped"));
  }
  const mine = credentialsFor(ch.allow, location.hostname);
  if (!mine.length) throw new Error(t("agents.noApproverHere"));
  // A cancelled, timed-out or unanswerable ceremony is NotAllowedError.
  const cancelled = (e: unknown) => {
    throw e instanceof DOMException && e.name === "NotAllowedError"
      ? new Error(t("agents.approvalCancelled"))
      : e;
  };
  const cred = (await navigator.credentials
    .get({
      publicKey: {
        challenge: fromB64url(ch.challenge),
        rpId: mine[0].rpId,
        allowCredentials: mine.map((m) => ({
          type: "public-key" as const,
          id: fromB64url(m.credentialId),
        })),
        userVerification: "required",
        timeout: 60000,
      },
    })
    .catch(cancelled)) as PublicKeyCredential | null;
  const r = cred?.response as AuthenticatorAssertionResponse | undefined;
  if (!cred || !r) throw new Error(t("agents.approvalCancelled"));
  return {
    nonce: ch.nonce,
    approval: {
      credentialId: b64url(cred.rawId),
      authenticatorData: b64url(r.authenticatorData),
      clientDataJSON: b64url(r.clientDataJSON),
      signature: b64url(r.signature),
    },
  };
};

/** P5: deletes with a passkey approval (see approve). */
const remove = async (e: AgentEntry) => {
  const recursive = e.kind === "dir";
  const ask = recursive
    ? t("agents.deleteDirConfirm", { name: e.name })
    : t("agents.deleteConfirm", { name: e.name });
  if (!window.confirm(ask)) return;
  busy.value = true;
  try {
    const approved = await approve({ op: "delete", path: e.path, recursive });
    const res = await api.deleteApproved(
      agentId.value,
      e.path,
      recursive,
      approved
    );
    $showSuccess(t("agents.deleted", { name: e.name, by: res.approvedBy }));
  } catch (err) {
    $showError(errorMessage(err));
  } finally {
    busy.value = false;
    await load();
  }
};

watch(path, () => {
  listing.value = null;
  load();
});
onMounted(load);
</script>

<style scoped>
.agent-files__back {
  display: inline-flex;
  align-items: center;
  gap: 0.3rem;
  font-size: 0.85rem;
  margin-bottom: 0.25rem;
}
.agent-files__back i {
  font-size: 1rem;
}
/* filebrowser styles every <nav> as its fixed sidebar; undo that here. */
nav.agent-files__crumbs {
  all: unset;
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 0.3rem;
  margin: 0 0 0.75rem;
}
.agent-files__crumb {
  display: inline-flex;
  align-items: center;
  background: none;
  border: 0;
  padding: 0.2rem 0.35rem;
  border-radius: 4px;
  color: var(--ds-link, var(--blue));
  cursor: pointer;
  font: inherit;
  overflow-wrap: anywhere;
}
.agent-files__crumb i {
  font-size: 1.1rem;
}
.agent-files__crumb--here {
  color: inherit;
  font-weight: 600;
  cursor: default;
}
.agent-files__name {
  display: inline-flex;
  align-items: center;
  gap: 0.5rem;
  background: none;
  border: 0;
  padding: 0;
  font: inherit;
  color: inherit;
  cursor: pointer;
  text-align: left;
  overflow-wrap: anywhere;
}
button.agent-files__name:hover span {
  text-decoration: underline;
}
.agent-files__name i {
  font-size: 1.2rem;
  flex: none;
}
.kind-dir {
  color: var(--ds-warn, #e0a000);
}
.kind-symlink {
  color: var(--ds-subtle, inherit);
}
.agent-files__note {
  margin: 0.75rem 1.25rem 0;
}
.agent-files__toolbar {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 0.5rem;
  margin: 0 0 0.75rem;
}
.agent-files__edit {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 0.5rem;
  padding: 0.75rem 1rem;
  margin: 0 0 0.75rem;
}
.agent-files__edit .input {
  flex: 1 1 14rem;
  min-width: 0;
}
.agent-files__edit p {
  flex-basis: 100%;
}
.agent-files__actions {
  white-space: nowrap;
}
.agent-files__policy {
  margin-top: 1rem;
}
.agent-files__roots {
  list-style: none;
  padding: 0;
  margin: 0.5rem 0;
}
.agent-files__roots li {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 0.5rem;
  padding: 0.25rem 0;
}
.agent-files__roots code,
.agent-files__glob {
  overflow-wrap: anywhere;
}
.agent-files__glob {
  margin-right: 0.4rem;
}
/* Same compact table as the Agents page. */
.agents-table {
  width: 100%;
  border-collapse: collapse;
}
.agents-table th {
  padding: 0.4rem 1.25rem;
  text-align: left;
  font-size: 0.72rem;
  font-weight: 600;
  text-transform: uppercase;
  letter-spacing: 0.03em;
  color: var(--ds-subtle, inherit);
}
.agents-table td {
  padding: 0.5rem 1.25rem;
  border-top: 1px solid var(--ds-border, rgba(127, 127, 127, 0.2));
  overflow-wrap: anywhere;
}
.agents-table .num {
  text-align: right;
  white-space: nowrap;
}
.sr-only {
  position: absolute;
  width: 1px;
  height: 1px;
  overflow: hidden;
  clip: rect(0 0 0 0);
  white-space: nowrap;
}
@media (max-width: 640px) {
  .agent-files__wide {
    display: none;
  }
  .agents-table th,
  .agents-table td {
    padding: 0.45rem 0.75rem;
  }
}
</style>

<template>
  <div class="remotes">
    <!-- Feature disabled on the server -->
    <div v-if="status && !status.enabled" class="card remotes-disabled">
      <div class="card-title">
        <h2>{{ t("remotes.title") }}</h2>
      </div>
      <div class="card-content">
        <p>{{ t("remotes.disabledIntro") }}</p>
        <p v-if="status.configError" class="remotes-alert remotes-alert--error">
          <i class="material-icons">error</i>
          <span>{{ status.configError }}</span>
        </p>
        <pre class="remotes-code">
FB_REMOTES_ENABLE=true
FB_REMOTES_ALLOW=10.10.102.0/24,app01.internal:22
FB_REMOTES_SECRET_KEY_FILE=/run/secrets/fb_remotes_key
FB_REMOTES_GDRIVE=true   # optional: Google Drive targets</pre
        >
        <p class="small">{{ t("remotes.disabledHint") }}</p>
      </div>
    </div>

    <template v-else-if="status">
      <!-- Header -->
      <div class="remotes-head">
        <div>
          <h2>{{ t("remotes.title") }}</h2>
          <p class="remotes-sub remotes-sub--row">
            <span>{{
              status.drive ? t("remotes.subtitleDrive") : t("remotes.subtitle")
            }}</span>
            <span
              v-if="form?.kind !== 'gdrive'"
              class="remotes-allow"
              :title="t('remotes.allowlistHint')"
            >
              <i class="material-icons">shield</i>
              {{ t("remotes.allowlistSsh") }}:
              <code v-for="a in status.allow" :key="a">{{ a }}</code>
              <code v-if="!status.allow.length">{{
                t("remotes.allowlistNone")
              }}</code>
            </span>
            <span
              v-if="status.drive && form?.kind !== 'sftp'"
              class="remotes-allow"
              :title="t('remotes.drive.egressHint')"
            >
              <i class="material-icons">add_to_drive</i>
              {{ t("remotes.drive.egress") }}
            </span>
          </p>
        </div>
        <button class="button" @click="openCreate" v-if="!form">
          <i class="material-icons">add</i>{{ t("remotes.add") }}
        </button>
      </div>

      <!-- Create / edit form -->
      <form v-if="form" class="card remotes-form" @submit.prevent="saveForm">
        <div class="card-title">
          <h2>
            {{ form.id ? t("remotes.editServer") : t("remotes.addServer") }}
          </h2>
        </div>
        <div class="card-content">
          <div
            v-if="!form.id && status.drive"
            class="segmented"
            role="radiogroup"
            :aria-label="t('remotes.drive.kind')"
          >
            <button
              v-for="k in kindOptions"
              :key="k.value"
              type="button"
              role="radio"
              :aria-checked="form.kind === k.value"
              :class="{ active: form.kind === k.value }"
              @click="form.kind = k.value"
            >
              <i class="material-icons">{{ k.icon }}</i>
              {{ k.label }}
            </button>
          </div>

          <!-- Google Drive -->
          <template v-if="form.kind === 'gdrive'">
            <div class="remotes-grid">
              <label class="field field--wide">
                <span>{{ t("remotes.name") }}</span>
                <input
                  v-model.trim="form.name"
                  class="input input--block"
                  required
                  maxlength="64"
                  placeholder="Team Drive"
                />
              </label>
              <label class="field field--wide">
                <span>{{ t("remotes.drive.root") }}</span>
                <input
                  v-model.trim="form.driveRoot"
                  class="input input--block"
                  required
                  placeholder="https://drive.google.com/drive/folders/…"
                  autocapitalize="off"
                  spellcheck="false"
                  @blur="form.driveRoot = driveIdFromInput(form.driveRoot)"
                />
                <small>{{ t("remotes.drive.rootHint") }}</small>
              </label>
              <label class="field">
                <span>{{ t("remotes.basePath") }}</span>
                <input
                  v-model.trim="form.basePath"
                  class="input input--block"
                  placeholder="/"
                  spellcheck="false"
                />
                <small>{{ t("remotes.drive.basePathHint") }}</small>
              </label>
              <label class="field">
                <span>{{ t("remotes.drive.subject") }}</span>
                <input
                  v-model.trim="form.subject"
                  class="input input--block"
                  type="email"
                  placeholder="user@yourcompany.com"
                  autocapitalize="off"
                  spellcheck="false"
                />
                <small>{{ t("remotes.drive.subjectHint") }}</small>
              </label>
            </div>

            <h3>{{ t("remotes.drive.serviceAccount") }}</h3>
            <p v-if="form.id" class="small">
              {{ t("remotes.drive.keepKeyHint") }}
            </p>
            <div class="sa-json-row">
              <label class="button button--flat">
                <i class="material-icons">upload_file</i>
                {{ t("remotes.drive.chooseJson") }}
                <input
                  type="file"
                  accept="application/json,.json"
                  hidden
                  @change="loadKeyFile"
                />
              </label>
              <span v-if="saInfo" class="badge ok">
                <i class="material-icons">badge</i>{{ saInfo }}
              </span>
            </div>
            <textarea
              v-model="form.serviceAccount"
              class="input sa-json"
              spellcheck="false"
              autocomplete="off"
              :placeholder="t('remotes.drive.pasteJson')"
            ></textarea>
            <small class="muted">{{
              t("remotes.drive.serviceAccountHint")
            }}</small>
          </template>

          <template v-else>
            <div class="remotes-grid">
              <label class="field field--wide">
                <span>{{ t("remotes.name") }}</span>
                <input
                  v-model.trim="form.name"
                  class="input input--block"
                  required
                  maxlength="64"
                  placeholder="Backup server"
                />
              </label>
              <label class="field">
                <span>{{ t("remotes.host") }}</span>
                <input
                  v-model.trim="form.host"
                  class="input input--block"
                  required
                  placeholder="10.10.102.20"
                  autocapitalize="off"
                  spellcheck="false"
                />
              </label>
              <label class="field field--narrow">
                <span>{{ t("remotes.port") }}</span>
                <input
                  v-model.number="form.port"
                  class="input input--block"
                  type="number"
                  min="1"
                  max="65535"
                />
              </label>
              <label class="field">
                <span>{{ t("remotes.username") }}</span>
                <input
                  v-model.trim="form.username"
                  class="input input--block"
                  required
                  autocapitalize="off"
                  spellcheck="false"
                />
              </label>
              <label class="field">
                <span>{{ t("remotes.basePath") }}</span>
                <input
                  v-model.trim="form.basePath"
                  class="input input--block"
                  placeholder="/"
                  spellcheck="false"
                />
                <small>{{ t("remotes.basePathHint") }}</small>
              </label>
            </div>

            <h3>{{ t("remotes.authentication") }}</h3>
            <div class="segmented" role="radiogroup">
              <button
                v-for="opt in authOptions"
                :key="opt.value"
                type="button"
                role="radio"
                :aria-checked="form.mode === opt.value"
                :class="{ active: form.mode === opt.value }"
                @click="form.mode = opt.value"
              >
                <i class="material-icons">{{ opt.icon }}</i>
                {{ opt.label }}
              </button>
            </div>

            <p v-if="form.id && form.mode === 'keep'" class="small">
              {{ t("remotes.keepCredentialHint") }}
            </p>

            <template v-if="form.mode === 'profile'">
              <label class="field">
                <span>{{ t("remotes.keyProfile") }}</span>
                <select
                  v-model.number="form.keyProfileId"
                  class="input input--block"
                >
                  <option :value="0" disabled>
                    {{ t("remotes.chooseKey") }}
                  </option>
                  <option v-for="k in keyProfiles" :key="k.id" :value="k.id">
                    {{ k.name }} · {{ k.algorithm }} ·
                    {{ k.fingerprint.slice(0, 19) }}…
                  </option>
                </select>
              </label>
              <p class="small muted">
                <template v-if="!keyProfiles.length">{{
                  t("remotes.noKeysYet")
                }}</template>
                <router-link to="/settings/ssh-keys" class="link">{{
                  t("remotes.manageKeys")
                }}</router-link>
              </p>
            </template>

            <label v-if="form.mode === 'password'" class="field">
              <span>{{ t("remotes.password") }}</span>
              <input
                v-model="form.password"
                class="input input--block"
                type="password"
                autocomplete="new-password"
              />
              <small>{{ t("remotes.passwordHint") }}</small>
            </label>
          </template>

          <p v-if="formError" class="remotes-alert remotes-alert--error">
            <i class="material-icons">error</i><span>{{ formError }}</span>
          </p>
        </div>
        <div class="card-action">
          <button
            type="button"
            class="button button--flat button--grey"
            @click="form = null"
          >
            {{ t("buttons.cancel") }}
          </button>
          <button type="submit" class="button" :disabled="busy">
            {{ form.id ? t("buttons.save") : t("remotes.add") }}
          </button>
        </div>
      </form>

      <!-- Empty state -->
      <div v-if="!targets.length && !form" class="card remotes-empty">
        <i class="material-icons">dns</i>
        <h3>{{ t("remotes.emptyTitle") }}</h3>
        <p>{{ t("remotes.emptyBody") }}</p>
      </div>

      <!-- Server cards -->
      <div class="remotes-list">
        <article v-for="tg in targets" :key="tg.id" class="card remote-card">
          <div class="remote-card__head">
            <div class="remote-card__icon" :class="healthClass(tg)">
              <i class="material-icons">{{ targetIcon(tg) }}</i>
            </div>
            <div class="remote-card__title">
              <h3>{{ tg.name }}</h3>
              <span class="remote-card__addr"
                >{{ targetAddress(tg)
                }}<span class="muted"> · {{ tg.basePath }}</span></span
              >
            </div>
            <div v-if="tg.kind === 'gdrive'" class="remote-card__badges">
              <span class="badge ok">
                <i class="material-icons">badge</i>
                {{ t("remotes.drive.serviceAccount") }}
              </span>
              <span v-if="tg.subject" class="badge">
                <i class="material-icons">person</i>
                {{ t("remotes.drive.impersonating") }}
              </span>
            </div>
            <div v-else class="remote-card__badges">
              <span class="badge" :class="tg.pinned ? 'ok' : 'warn'">
                <i class="material-icons">{{
                  tg.pinned ? "verified_user" : "gpp_maybe"
                }}</i>
                {{ tg.pinned ? t("remotes.pinned") : t("remotes.unverified") }}
              </span>
              <span class="badge" :class="{ warn: credentialMissing(tg) }">
                <i class="material-icons">{{
                  tg.authType === "password" ? "password" : "key"
                }}</i>
                {{ credentialLabel(tg) }}
              </span>
            </div>
          </div>

          <!-- Drive: who to share the folder with -->
          <div v-if="tg.kind === 'gdrive' && tg.clientEmail" class="pubkey">
            <div class="pubkey__label">
              {{ t("remotes.drive.shareWith") }}
              <code>{{ tg.driveRoot }}</code>
            </div>
            <div class="pubkey__box">
              <code>{{ tg.clientEmail }}</code>
              <button
                class="action"
                type="button"
                :title="t('buttons.copyToClipboard')"
                :aria-label="t('buttons.copyToClipboard')"
                @click="copy(tg.clientEmail!)"
              >
                <i class="material-icons">content_copy</i>
              </button>
            </div>
          </div>

          <!-- Public key to install -->
          <div v-if="publicKeyFor(tg)" class="pubkey">
            <div class="pubkey__label">
              {{ t("remotes.installKey") }}
              <code>~/.ssh/authorized_keys</code>
            </div>
            <div class="pubkey__box">
              <code>{{ publicKeyFor(tg) }}</code>
              <button
                class="action"
                type="button"
                :title="t('buttons.copyToClipboard')"
                :aria-label="t('buttons.copyToClipboard')"
                @click="copy(publicKeyFor(tg))"
              >
                <i class="material-icons">content_copy</i>
              </button>
            </div>
          </div>

          <!-- Host key verification -->
          <div v-if="scans[tg.id]" class="hostkey">
            <div class="hostkey__row">
              <span class="hostkey__label">{{ t("remotes.presented") }}</span>
              <code class="hostkey__fp">{{ scans[tg.id].fingerprint }}</code>
              <span class="muted small"
                >{{ scans[tg.id].algorithm }} · {{ scans[tg.id].address }}</span
              >
            </div>
            <div v-if="tg.pinned" class="hostkey__row">
              <span class="hostkey__label">{{ t("remotes.pinnedKey") }}</span>
              <code class="hostkey__fp">{{ tg.hostKey }}</code>
              <span
                class="badge"
                :class="scans[tg.id].matches ? 'ok' : 'danger'"
                >{{
                  scans[tg.id].matches
                    ? t("remotes.matches")
                    : t("remotes.mismatch")
                }}</span
              >
            </div>
            <p class="small muted">
              {{ t("remotes.compareHint") }}
              <code class="cmd">{{
                `ssh-keyscan -p ${tg.port} ${tg.host} | ssh-keygen -lf -`
              }}</code>
            </p>
            <div class="hostkey__actions" v-if="!scans[tg.id].matches">
              <button class="button" type="button" @click="pinKey(tg)">
                <i class="material-icons">verified_user</i>
                {{ tg.pinned ? t("remotes.repin") : t("remotes.trustPin") }}
              </button>
            </div>
          </div>

          <!-- Live status + step-by-step connectivity check -->
          <div class="health-line" :class="healthClass(tg)">
            <span class="dot" :class="healthState(tg)"></span>
            <span>{{ t("connectivity.state." + healthState(tg)) }}</span>
            <span v-if="healthByTarget[tg.id]?.latencyMs" class="muted"
              >· {{ healthByTarget[tg.id].latencyMs }} ms</span
            >
            <span v-if="healthByTarget[tg.id]?.checkedAt" class="muted"
              >·
              {{
                t("remotes.checkedAgo", {
                  when: ago(healthByTarget[tg.id].checkedAt!),
                })
              }}</span
            >
          </div>
          <div v-if="diags[tg.id]" class="diag-panel">
            <div class="diag-panel__head">
              <span>{{ t("remotes.diag.title") }}</span>
              <button
                class="action"
                type="button"
                :title="t('buttons.close')"
                :aria-label="t('buttons.close')"
                @click="delete diags[tg.id]"
              >
                <i class="material-icons">close</i>
              </button>
            </div>
            <diagnostic-steps :steps="diags[tg.id].steps" />
          </div>

          <div class="remote-card__actions">
            <button
              v-if="tg.kind !== 'gdrive'"
              class="button button--flat"
              type="button"
              :disabled="!!pending[tg.id]"
              @click="scanKey(tg)"
            >
              <i class="material-icons">fingerprint</i>
              {{ t("remotes.verifyHostKey") }}
            </button>
            <button
              class="button button--flat"
              type="button"
              :disabled="!!pending[tg.id]"
              @click="checkConn(tg)"
            >
              <i
                class="material-icons"
                :class="{ spin: pending[tg.id] === t('remotes.checking') }"
                >network_check</i
              >
              {{ t("remotes.checkConnectivity") }}
            </button>
            <span class="spacer"></span>
            <span v-if="pending[tg.id]" class="muted small">{{
              pending[tg.id]
            }}</span>
            <button
              class="action"
              type="button"
              :title="t('remotes.edit')"
              :aria-label="t('remotes.edit')"
              @click="openEdit(tg)"
            >
              <i class="material-icons">edit</i>
            </button>
            <button
              class="action action--danger"
              type="button"
              :title="t('buttons.delete')"
              :aria-label="t('buttons.delete')"
              @click="removeTarget(tg)"
            >
              <i class="material-icons">delete</i>
            </button>
          </div>
        </article>
      </div>

      <!-- Transfers -->
      <div class="card remotes-jobs">
        <div class="card-title">
          <h2>{{ t("remotes.transfers") }}</h2>
          <span class="muted small">{{ t("remotes.transfersHint") }}</span>
        </div>
        <div class="card-content full">
          <p v-if="!jobs.length" class="remotes-jobs__empty muted">
            {{ t("remotes.noTransfers") }}
          </p>
          <table v-else>
            <tr>
              <th>{{ t("remotes.direction") }}</th>
              <th>{{ t("remotes.server") }}</th>
              <th>{{ t("remotes.files") }}</th>
              <th>{{ t("remotes.size") }}</th>
              <th>{{ t("remotes.state") }}</th>
              <th></th>
            </tr>
            <tr v-for="j in jobs" :key="j.id">
              <td>
                <span class="dir" :class="j.direction">
                  <i class="material-icons">{{
                    j.direction === "push" ? "north_east" : "south_west"
                  }}</i>
                  {{
                    j.direction === "push"
                      ? t("remotes.push")
                      : t("remotes.pull")
                  }}
                </span>
                <div class="small muted job-path" :title="jobSummary(j)">
                  {{ jobSummary(j) }}
                </div>
              </td>
              <td>{{ j.targetName }}</td>
              <td class="num">
                {{ j.filesDone }}
                <span v-if="j.filesSkipped" class="muted"
                  >· {{ j.filesSkipped }} {{ t("remotes.skipped") }}</span
                >
                <span v-if="j.filesFailed" class="text-danger"
                  >· {{ j.filesFailed }} {{ t("remotes.failed") }}</span
                >
              </td>
              <td class="num">{{ formatBytes(j.bytes) }}</td>
              <td>
                <span class="pill" :class="j.status">{{
                  t(`remotes.status.${j.status}`)
                }}</span>
                <div
                  v-if="j.status === 'running' && j.currentPath"
                  class="small muted job-path"
                >
                  {{ j.currentPath }}
                </div>
                <details v-if="j.issues.length" class="issues">
                  <summary class="small">
                    {{ t("remotes.issues", { n: j.issues.length }) }}
                  </summary>
                  <ul>
                    <li
                      v-for="(is, i) in j.issues"
                      :key="i"
                      :class="{ 'text-danger': is.failed }"
                    >
                      <code>{{ is.path }}</code> — {{ is.reason }}
                    </li>
                  </ul>
                </details>
              </td>
              <td class="small">
                <button
                  v-if="j.status === 'running' || j.status === 'queued'"
                  class="action action--danger"
                  :title="t('buttons.cancel')"
                  :aria-label="t('buttons.cancel')"
                  @click="cancel(j)"
                >
                  <i class="material-icons">stop_circle</i>
                </button>
              </td>
            </tr>
          </table>
        </div>
      </div>
    </template>

    <h2 v-else class="message delayed">
      <div class="spinner">
        <div class="bounce1"></div>
        <div class="bounce2"></div>
        <div class="bounce3"></div>
      </div>
    </h2>
  </div>
</template>

<script setup lang="ts">
import {
  computed,
  inject,
  onBeforeUnmount,
  onMounted,
  reactive,
  ref,
} from "vue";
import { useI18n } from "vue-i18n";
import { remotes as api } from "@/api";
import { errorMessage } from "@/api/remotes";
import { useLayoutStore } from "@/stores/layout";
import { useAuthStore } from "@/stores/auth";
import { copy as clipboardCopy } from "@/utils/clipboard";
import {
  driveIdFromInput,
  formatBytes,
  targetAddress,
  targetIcon,
  useRemotesStatus,
} from "@/utils/remotes";
import DiagnosticSteps from "@/components/remotes/DiagnosticSteps.vue";

const { t } = useI18n();
const layoutStore = useLayoutStore();
const authStore = useAuthStore();
const $showSuccess = inject<IToastSuccess>("$showSuccess")!;
const $showError = inject<IToastError>("$showError")!;

const { status, load: loadStatus } = useRemotesStatus();
const targets = ref<RemoteTarget[]>([]);
const jobs = ref<RemoteJob[]>([]);
const scans = reactive<Record<number, RemoteScan>>({});
const diags = reactive<Record<number, RemoteDiagnosis>>({});
const pending = reactive<Record<number, string>>({});
const busy = ref(false);
const formError = ref("");

type AuthMode = "profile" | "password" | "keep";
interface FormState {
  id?: number;
  kind: RemoteKind;
  name: string;
  driveRoot: string;
  subject: string;
  serviceAccount: string;
  host: string;
  port: number;
  username: string;
  basePath: string;
  mode: AuthMode;
  keyProfileId: number;
  password: string;
  originalAuth?: RemoteAuthType;
}
const form = ref<FormState | null>(null);

const kindOptions = computed(() => [
  {
    value: "sftp" as RemoteKind,
    label: t("remotes.drive.kindSftp"),
    icon: "dns",
  },
  {
    value: "gdrive" as RemoteKind,
    label: t("remotes.drive.kindDrive"),
    icon: "add_to_drive",
  },
]);

/** client_email of the pasted key, as a quick sanity check before saving. */
const saInfo = computed(() => {
  const raw = form.value?.serviceAccount.trim();
  if (!raw) return "";
  try {
    const j = JSON.parse(raw);
    return j.type === "service_account" && typeof j.client_email === "string"
      ? j.client_email
      : t("remotes.drive.notServiceAccount");
  } catch {
    return t("remotes.drive.notJson");
  }
});

const loadKeyFile = async (ev: Event) => {
  const input = ev.target as HTMLInputElement;
  const file = input.files?.[0];
  input.value = "";
  if (!file || !form.value) return;
  if (file.size > 16 * 1024) {
    formError.value = t("remotes.drive.keyTooLarge");
    return;
  }
  form.value.serviceAccount = await file.text();
};
const keyProfiles = ref<RemoteKeyProfile[]>([]);

const authOptions = computed(() => {
  const opts: { value: AuthMode; label: string; icon: string }[] = [];
  if (form.value?.id) {
    opts.push({ value: "keep", label: t("remotes.keepCurrent"), icon: "lock" });
  }
  opts.push(
    { value: "profile", label: t("remotes.keyProfile"), icon: "key" },
    { value: "password", label: t("remotes.authPassword"), icon: "password" }
  );
  return opts;
});

const profileById = (id: number) => keyProfiles.value.find((k) => k.id === id);

const credentialLabel = (tg: RemoteTarget) => {
  if (tg.authType === "password") return t("remotes.authPassword");
  if (tg.authType === "key") return t("remotes.embeddedKey");
  return profileById(tg.keyProfileId)?.name ?? t("remotes.keyMissing");
};

const credentialMissing = (tg: RemoteTarget) =>
  tg.authType === "profile" && !profileById(tg.keyProfileId);

const publicKeyFor = (tg: RemoteTarget) => {
  if (tg.authType === "profile")
    return profileById(tg.keyProfileId)?.publicKey ?? "";
  if (tg.authType === "key") return tg.publicKey;
  return "";
};

// ───── data loading ─────

const refreshTargets = async () => {
  const [list, ks] = await Promise.all([api.list(), api.keys()]);
  targets.value = list;
  keyProfiles.value = ks;
};

let jobTimer: number | undefined;
const refreshJobs = async () => {
  try {
    jobs.value = await api.jobs();
  } catch {
    /* transient */
  }
  const active = jobs.value.some(
    (j) => j.status === "running" || j.status === "queued"
  );
  jobTimer = window.setTimeout(refreshJobs, active ? 1500 : 8000);
};

onMounted(async () => {
  try {
    const s = await loadStatus(true);
    if (s?.enabled) {
      await refreshTargets();
      refreshJobs();
      refreshHealth();
      tickTimer = window.setInterval(() => (nowTick.value = Date.now()), 15000);
    }
  } catch (e) {
    $showError(e as Error);
  }
});

onBeforeUnmount(() => {
  window.clearTimeout(jobTimer);
  window.clearTimeout(healthTimer);
  window.clearInterval(tickTimer);
});

// ───── re-auth helper ─────

const withPassword = (fn: (password: string) => Promise<void>) => {
  layoutStore.showHover({
    prompt: "current-password",
    props: {
      title: t("remotes.reauthTitle"),
      message: t("remotes.reauthMessage", {
        user: authStore.user?.username ?? "",
      }),
    },
    confirm: async (_event: Event, password: string) => {
      layoutStore.closeHovers();
      try {
        busy.value = true;
        await fn(password);
      } catch (e) {
        const msg = errorMessage(e);
        if (form.value) formError.value = msg;
        else $showError(new Error(msg));
      } finally {
        busy.value = false;
      }
    },
  });
};

// ───── form ─────

const openCreate = () => {
  formError.value = "";
  form.value = {
    kind: "sftp",
    name: "",
    driveRoot: "",
    subject: "",
    serviceAccount: "",
    host: "",
    port: 22,
    username: "",
    basePath: "/",
    mode: "profile",
    keyProfileId: keyProfiles.value[0]?.id ?? 0,
    password: "",
  };
};

const openEdit = (tg: RemoteTarget) => {
  formError.value = "";
  form.value = {
    id: tg.id,
    kind: tg.kind ?? "sftp",
    name: tg.name,
    driveRoot: tg.driveRoot ?? "",
    subject: tg.subject ?? "",
    serviceAccount: "",
    host: tg.host,
    port: tg.port,
    username: tg.username,
    basePath: tg.basePath,
    mode: "keep",
    keyProfileId: tg.keyProfileId || keyProfiles.value[0]?.id || 0,
    password: "",
    originalAuth: tg.authType,
  };
  window.scrollTo({ top: 0, behavior: "smooth" });
};

const buildInput = (f: FormState): RemoteTargetInput => {
  if (f.kind === "gdrive") {
    const input: RemoteTargetInput = {
      kind: "gdrive",
      name: f.name,
      host: "",
      port: 0,
      username: "",
      authType: "serviceAccount",
      basePath: f.basePath || "/",
      driveRoot: driveIdFromInput(f.driveRoot),
      subject: f.subject,
    };
    if (f.serviceAccount.trim()) input.serviceAccount = f.serviceAccount.trim();
    return input;
  }
  const input: RemoteTargetInput = {
    name: f.name,
    host: f.host,
    port: f.port || 22,
    username: f.username,
    basePath: f.basePath || "/",
    authType:
      f.mode === "keep"
        ? (f.originalAuth ?? "profile")
        : f.mode === "password"
          ? "password"
          : "profile",
  };
  if (input.authType === "profile") input.keyProfileId = f.keyProfileId;
  if (f.mode === "password") input.password = f.password;
  return input;
};

const saveForm = () => {
  const f = form.value;
  if (!f) return;
  formError.value = "";
  if (f.kind === "gdrive") {
    if (!f.id && !f.serviceAccount.trim()) {
      formError.value = t("remotes.drive.keyRequired");
      return;
    }
  } else if (f.mode === "profile" && !f.keyProfileId) {
    formError.value = t("remotes.chooseKey");
    return;
  }
  if (f.kind !== "gdrive" && f.mode === "password" && !f.password) {
    formError.value = t("remotes.passwordRequired");
    return;
  }
  withPassword(async (currentPassword) => {
    const input = { ...buildInput(f), currentPassword };
    const saved = f.id
      ? await api.update(f.id, input)
      : await api.create(input);
    form.value = null;
    await refreshTargets();
    delete scans[saved.id];
    delete diags[saved.id];
    $showSuccess(t("remotes.saved", { name: saved.name }));
  });
};

// ───── host key, test, delete ─────

const scanKey = async (tg: RemoteTarget) => {
  pending[tg.id] = t("remotes.scanning");
  try {
    scans[tg.id] = await api.scan(tg.id);
  } catch (e) {
    $showError(new Error(errorMessage(e)));
  } finally {
    delete pending[tg.id];
  }
};

const pinKey = (tg: RemoteTarget) => {
  const fp = scans[tg.id]?.fingerprint;
  if (!fp) return;
  withPassword(async (currentPassword) => {
    await api.pin(tg.id, fp, currentPassword);
    await refreshTargets();
    scans[tg.id] = { ...scans[tg.id], pinned: fp, matches: true };
    $showSuccess(t("remotes.pinnedOk"));
  });
};

const checkConn = async (tg: RemoteTarget) => {
  pending[tg.id] = t("remotes.checking");
  try {
    const d = await api.diagnose(tg.id);
    diags[tg.id] = d;
    healthByTarget[tg.id] = d.health;
  } catch (e) {
    $showError(new Error(errorMessage(e)));
  } finally {
    delete pending[tg.id];
  }
};

const nowTick = ref(Date.now());
let tickTimer: number | undefined;
const ago = (iso: string) => {
  const sec = Math.max(
    0,
    Math.round((nowTick.value - new Date(iso).getTime()) / 1000)
  );
  if (sec < 10) return t("connectivity.justNow");
  if (sec < 60) return t("connectivity.secondsAgo", { n: sec });
  return t("connectivity.minutesAgo", { n: Math.round(sec / 60) });
};

const removeTarget = (tg: RemoteTarget) => {
  if (!window.confirm(t("remotes.confirmDelete", { name: tg.name }))) return;
  withPassword(async (currentPassword) => {
    await api.remove(tg.id, currentPassword);
    await refreshTargets();
    $showSuccess(t("remotes.deleted", { name: tg.name }));
  });
};

const healthByTarget = reactive<Record<number, RemoteHealth>>({});
let healthTimer: number | undefined;
const refreshHealth = async () => {
  try {
    const res = await api.health();
    for (const h of res.items) healthByTarget[h.targetId] = h;
  } catch {
    /* transient */
  }
  healthTimer = window.setTimeout(refreshHealth, 15000);
};

const unreachable = (s?: RemoteHealthState) => s === "down" || s === "blocked";

const healthState = (tg: RemoteTarget): RemoteHealthState => {
  const s = healthByTarget[tg.id]?.state;
  if (!tg.pinned) return unreachable(s) ? s! : "unverified";
  return s ?? "pending";
};

const healthClass = (tg: RemoteTarget) => {
  const h = healthByTarget[tg.id];
  if (h?.state === "ok") return "ok";
  if (h?.state === "slow" || h?.state === "unverified") return "warn";
  if (h && h.state !== "pending") return "danger";
  return tg.pinned ? "idle" : "warn";
};

// ───── jobs ─────

const cancel = async (j: RemoteJob) => {
  try {
    await api.cancelJob(j.id);
    window.clearTimeout(jobTimer);
    refreshJobs();
  } catch (e) {
    $showError(new Error(errorMessage(e)));
  }
};

const jobSummary = (j: RemoteJob) => {
  const first = j.sources[0] ?? "";
  const more = j.sources.length > 1 ? ` +${j.sources.length - 1}` : "";
  return `${first}${more} → ${j.destination}`;
};

const copy = async (text: string) => {
  try {
    await clipboardCopy({ text });
    $showSuccess(t("success.linkCopied"));
  } catch {
    /* ignore */
  }
};
</script>

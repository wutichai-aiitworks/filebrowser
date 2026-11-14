<template>
  <div class="remotes sshkeys">
    <div v-if="status && !status.enabled" class="card">
      <div class="card-content">
        <p>{{ t("remotes.disabledIntro") }}</p>
        <router-link to="/settings/remotes" class="link">{{
          t("remotes.title")
        }}</router-link>
      </div>
    </div>

    <template v-else-if="status">
      <div class="remotes-head">
        <div>
          <h2>{{ t("sshKeys.title") }}</h2>
          <p class="remotes-sub">{{ t("sshKeys.subtitle") }}</p>
        </div>
        <button v-if="!form" class="button" @click="openCreate">
          <i class="material-icons">add</i>{{ t("sshKeys.add") }}
        </button>
      </div>

      <!-- Create / rename / rotate -->
      <form v-if="form" class="card remotes-form" @submit.prevent="save">
        <div class="card-title">
          <h2>
            {{
              form.id
                ? form.rotate
                  ? t("sshKeys.rotateTitle", { name: form.originalName })
                  : t("sshKeys.editTitle")
                : t("sshKeys.addTitle")
            }}
          </h2>
        </div>
        <div class="card-content">
          <label class="field">
            <span>{{ t("sshKeys.name") }}</span>
            <input
              v-model.trim="form.name"
              class="input input--block"
              required
              maxlength="64"
              placeholder="backup-2026"
            />
          </label>

          <template v-if="!form.id || form.rotate">
            <p
              v-if="form.rotate && form.usedBy > 0"
              class="remotes-alert remotes-alert--warn"
            >
              <i class="material-icons">warning</i>
              <span>{{ t("sshKeys.rotateWarning", { n: form.usedBy }) }}</span>
            </p>
            <h3>{{ t("sshKeys.keyMaterial") }}</h3>
            <div class="segmented" role="radiogroup">
              <button
                v-for="opt in modes"
                :key="opt.value"
                type="button"
                role="radio"
                :aria-checked="form.mode === opt.value"
                :class="{ active: form.mode === opt.value }"
                @click="form.mode = opt.value"
              >
                <i class="material-icons">{{ opt.icon }}</i
                >{{ opt.label }}
              </button>
            </div>
            <p v-if="form.mode === 'generate'" class="small muted">
              {{ t("sshKeys.generateHint") }}
            </p>
            <template v-else>
              <label class="field">
                <span>{{ t("remotes.privateKey") }}</span>
                <textarea
                  v-model="form.privateKey"
                  class="input input--block input--textarea"
                  rows="6"
                  spellcheck="false"
                  autocomplete="off"
                  placeholder="-----BEGIN OPENSSH PRIVATE KEY-----"
                ></textarea>
              </label>
              <div class="remotes-file">
                <label class="button button--flat">
                  <i class="material-icons">upload_file</i>
                  {{ t("remotes.uploadPem") }}
                  <input
                    type="file"
                    accept=".pem,.key,.txt,application/x-pem-file,*/*"
                    hidden
                    @change="readPem"
                  />
                </label>
                <span class="small">{{ t("remotes.keyNeverShown") }}</span>
              </div>
              <label class="field">
                <span>{{ t("remotes.passphrase") }}</span>
                <input
                  v-model="form.passphrase"
                  class="input input--block"
                  type="password"
                  autocomplete="off"
                />
              </label>
            </template>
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
            {{
              form.rotate
                ? t("sshKeys.rotate")
                : form.id
                  ? t("buttons.save")
                  : t("sshKeys.add")
            }}
          </button>
        </div>
      </form>

      <div v-if="!keys.length && !form" class="card remotes-empty">
        <i class="material-icons">key</i>
        <h3>{{ t("sshKeys.emptyTitle") }}</h3>
        <p>{{ t("sshKeys.emptyBody") }}</p>
      </div>

      <div class="remotes-list">
        <article v-for="k in keys" :key="k.id" class="card remote-card">
          <div class="remote-card__head">
            <div class="remote-card__icon key-icon" :class="keyHealth(k)">
              <i class="material-icons">key</i>
            </div>
            <div class="remote-card__title">
              <h3>{{ k.name }}</h3>
              <span class="remote-card__addr">{{ k.fingerprint }}</span>
            </div>
            <div class="remote-card__badges">
              <span class="badge">{{ k.algorithm }}</span>
              <span class="badge">{{
                k.generated ? t("sshKeys.generated") : t("sshKeys.imported")
              }}</span>
            </div>
          </div>

          <div class="pubkey">
            <div class="pubkey__label">{{ t("sshKeys.publicKey") }}</div>
            <div class="pubkey__box">
              <code>{{ k.publicKey }}</code>
              <button
                class="action"
                type="button"
                :title="t('buttons.copyToClipboard')"
                :aria-label="t('buttons.copyToClipboard')"
                @click="copy(k.publicKey)"
              >
                <i class="material-icons">content_copy</i>
              </button>
            </div>
          </div>

          <div class="usedby">
            <span class="pubkey__label">{{
              t("sshKeys.usedBy", { n: k.usedBy.length })
            }}</span>
            <div class="usedby__chips">
              <router-link
                v-for="id in k.usedBy"
                :key="id"
                to="/settings/connectivity"
                class="chip"
              >
                <span class="dot" :class="stateOf(id)"></span>
                {{ targetName(id) }}
              </router-link>
              <span v-if="!k.usedBy.length" class="muted small">{{
                t("sshKeys.unused")
              }}</span>
            </div>
          </div>

          <p class="small muted meta-line">
            {{ t("sshKeys.rotated", { when: formatDate(k.rotatedAt) }) }}
          </p>

          <div class="remote-card__actions">
            <button
              class="button button--flat"
              type="button"
              @click="openRotate(k)"
            >
              <i class="material-icons">autorenew</i>{{ t("sshKeys.rotate") }}
            </button>
            <span class="spacer"></span>
            <button
              class="action"
              type="button"
              :title="t('remotes.edit')"
              :aria-label="t('remotes.edit')"
              @click="openRename(k)"
            >
              <i class="material-icons">edit</i>
            </button>
            <button
              class="action action--danger"
              type="button"
              :disabled="k.usedBy.length > 0"
              :title="
                k.usedBy.length ? t('sshKeys.inUse') : t('buttons.delete')
              "
              :aria-label="t('buttons.delete')"
              @click="remove(k)"
            >
              <i class="material-icons">delete</i>
            </button>
          </div>
        </article>
      </div>
    </template>
  </div>
</template>

<script setup lang="ts">
import { inject, onMounted, ref } from "vue";
import { useI18n } from "vue-i18n";
import { remotes as api } from "@/api";
import { errorMessage } from "@/api/remotes";
import { useLayoutStore } from "@/stores/layout";
import { useAuthStore } from "@/stores/auth";
import { copy as clipboardCopy } from "@/utils/clipboard";
import { useRemotesStatus } from "@/utils/remotes";

const { t } = useI18n();
const layoutStore = useLayoutStore();
const authStore = useAuthStore();
const $showSuccess = inject<IToastSuccess>("$showSuccess")!;
const $showError = inject<IToastError>("$showError")!;

const { status, load: loadStatus } = useRemotesStatus();
const keys = ref<RemoteKeyProfile[]>([]);
const targets = ref<RemoteTarget[]>([]);
const health = ref<Record<number, RemoteHealthState>>({});
const busy = ref(false);
const formError = ref("");

type Mode = "generate" | "upload";
interface KeyForm {
  id?: number;
  name: string;
  originalName?: string;
  rotate: boolean;
  usedBy: number;
  mode: Mode;
  privateKey: string;
  passphrase: string;
}
const form = ref<KeyForm | null>(null);

const modes: { value: Mode; label: string; icon: string }[] = [
  { value: "generate", label: t("sshKeys.generateNew"), icon: "auto_awesome" },
  { value: "upload", label: t("sshKeys.import"), icon: "upload_file" },
];

const refresh = async () => {
  const [ks, ts, h] = await Promise.all([api.keys(), api.list(), api.health()]);
  keys.value = ks;
  targets.value = ts;
  health.value = Object.fromEntries(h.items.map((x) => [x.targetId, x.state]));
};

onMounted(async () => {
  try {
    const s = await loadStatus(true);
    if (s?.enabled) await refresh();
  } catch (e) {
    $showError(new Error(errorMessage(e)));
  }
});

const targetName = (id: number) =>
  targets.value.find((x) => x.id === id)?.name ?? `#${id}`;
const stateOf = (id: number) => health.value[id] ?? "pending";

/** Worst state among the servers using the key, for the card's status dot. */
const keyHealth = (k: RemoteKeyProfile) => {
  const states = k.usedBy.map(stateOf);
  if (!states.length) return "idle";
  if (states.some((s) => ["down", "auth", "hostkey", "blocked"].includes(s)))
    return "danger";
  if (states.some((s) => s === "slow" || s === "unverified")) return "warn";
  if (states.every((s) => s === "ok")) return "ok";
  return "idle";
};

const formatDate = (iso: string) =>
  iso && !iso.startsWith("0001")
    ? new Date(iso).toLocaleString(undefined, {
        dateStyle: "medium",
        timeStyle: "short",
      })
    : "—";

const blank = (): KeyForm => ({
  name: "",
  rotate: false,
  usedBy: 0,
  mode: "generate",
  privateKey: "",
  passphrase: "",
});

const openCreate = () => {
  formError.value = "";
  form.value = blank();
};
const openRename = (k: RemoteKeyProfile) => {
  formError.value = "";
  form.value = { ...blank(), id: k.id, name: k.name, originalName: k.name };
};
const openRotate = (k: RemoteKeyProfile) => {
  formError.value = "";
  form.value = {
    ...blank(),
    id: k.id,
    name: k.name,
    originalName: k.name,
    rotate: true,
    usedBy: k.usedBy.length,
  };
  window.scrollTo({ top: 0, behavior: "smooth" });
};

const readPem = (e: Event) => {
  const file = (e.target as HTMLInputElement).files?.[0];
  if (!file || !form.value) return;
  if (file.size > 16 * 1024) {
    formError.value = t("remotes.keyTooLarge");
    return;
  }
  const reader = new FileReader();
  reader.onload = () => {
    if (form.value) form.value.privateKey = String(reader.result ?? "");
  };
  reader.readAsText(file);
};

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
      busy.value = true;
      try {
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

const save = () => {
  const f = form.value;
  if (!f) return;
  formError.value = "";
  const needsKey = !f.id || f.rotate;
  if (needsKey && f.mode === "upload" && !f.privateKey.trim()) {
    formError.value = t("remotes.keyRequired");
    return;
  }
  withPassword(async (currentPassword) => {
    const input: RemoteKeyInput = { name: f.name, currentPassword };
    if (needsKey) {
      if (f.mode === "generate") input.generate = true;
      else {
        input.privateKey = f.privateKey;
        input.passphrase = f.passphrase;
      }
    }
    const saved = f.id
      ? await api.updateKey(f.id, input)
      : await api.createKey(input);
    form.value = null;
    await refresh();
    $showSuccess(
      f.rotate
        ? t("sshKeys.rotatedOk", { name: saved.name })
        : t("remotes.saved", { name: saved.name })
    );
  });
};

const remove = (k: RemoteKeyProfile) => {
  if (k.usedBy.length) return;
  if (!window.confirm(t("sshKeys.confirmDelete", { name: k.name }))) return;
  withPassword(async (currentPassword) => {
    await api.removeKey(k.id, currentPassword);
    await refresh();
    $showSuccess(t("remotes.deleted", { name: k.name }));
  });
};

const copy = async (text: string) => {
  try {
    await clipboardCopy({ text });
    $showSuccess(t("sshKeys.copied"));
  } catch {
    /* ignore */
  }
};
</script>

<template>
  <div class="remotes scm-settings">
    <div v-if="status && !status.enabled" class="card">
      <div class="card-title">
        <h2>{{ t("scm.repositories") }}</h2>
      </div>
      <div class="card-content">
        <p>{{ t("scm.disabledIntro") }}</p>
        <pre class="scm-env">
FB_GIT_ENABLE=true
FB_GIT_ALLOW=github.com
FB_GIT_SECRET_KEY_FILE=/config/remotes.key</pre
        >
        <p v-if="status.configError" class="remotes-alert remotes-alert--error">
          <i class="material-icons">error</i
          ><span>{{ status.configError }}</span>
        </p>
      </div>
    </div>

    <template v-else-if="status">
      <!-- ───────── Repositories ───────── -->
      <div class="remotes-head">
        <div>
          <h2>{{ t("scm.repositories") }}</h2>
          <p class="remotes-sub remotes-sub--row">
            <span>{{ t("scm.repositoriesSub") }}</span>
            <span class="remotes-allow">
              <i class="material-icons">public</i>
              <code v-for="h in status.allow" :key="h">{{ h }}</code>
              <span class="muted small">git {{ status.gitVersion }}</span>
            </span>
          </p>
        </div>
        <button v-if="!form" class="button" @click="openCreate">
          <i class="material-icons">add</i>{{ t("scm.addRepo") }}
        </button>
      </div>

      <form v-if="form" class="card remotes-form" @submit.prevent="saveRepo">
        <div class="card-title">
          <h2>{{ form.id ? t("scm.editRepo") : t("scm.addRepo") }}</h2>
        </div>
        <div class="card-content">
          <div v-if="!form.id" class="segmented" role="radiogroup">
            <button
              v-for="m in modes"
              :key="m.value"
              type="button"
              role="radio"
              :aria-checked="form.mode === m.value"
              :class="{ active: form.mode === m.value }"
              @click="form.mode = m.value"
            >
              <i class="material-icons">{{ m.icon }}</i
              >{{ m.label }}
            </button>
          </div>
          <p v-if="!form.id" class="small muted">{{ modeHint }}</p>

          <div class="remotes-grid">
            <label v-if="!form.id" class="field field--wide">
              <span>{{
                form.mode === "clone" ? t("scm.cloneInto") : t("scm.folder")
              }}</span>
              <input
                v-model.trim="form.path"
                class="input input--block mono"
                required
                placeholder="/projects/my-app"
              />
            </label>
            <label class="field">
              <span>{{ t("scm.displayName") }}</span>
              <input
                v-model.trim="form.name"
                class="input input--block"
                maxlength="80"
                :placeholder="defaultName"
              />
            </label>
            <label class="field">
              <span>{{ t("scm.pullMode") }}</span>
              <select v-model="form.pullMode" class="input input--block">
                <option value="merge">{{ t("scm.pullModes.merge") }}</option>
                <option value="rebase">{{ t("scm.pullModes.rebase") }}</option>
                <option value="ff-only">
                  {{ t("scm.pullModes.ff-only") }}
                </option>
              </select>
            </label>
            <label class="field field--wide">
              <span>{{ t("scm.remoteUrl") }}</span>
              <input
                v-model.trim="form.remoteUrl"
                class="input input--block mono"
                :required="form.mode === 'clone' && !form.id"
                :placeholder="`https://${status.allow[0] ?? 'github.com'}/owner/repo.git`"
              />
              <small class="muted">{{
                form.id ? t("scm.remoteUrlEditHint") : t("scm.remoteUrlHint")
              }}</small>
            </label>
            <label class="field">
              <span>{{ t("scm.accessToken") }}</span>
              <select v-model.number="form.tokenId" class="input input--block">
                <option :value="0">{{ t("scm.noToken") }}</option>
                <option v-for="tk in tokens" :key="tk.id" :value="tk.id">
                  {{ tk.name }} ({{ tk.host }})
                </option>
              </select>
            </label>
            <span></span>
            <label class="field">
              <span>{{ t("scm.authorName") }}</span>
              <input
                v-model.trim="form.authorName"
                class="input input--block"
                maxlength="120"
              />
            </label>
            <label class="field">
              <span>{{ t("scm.authorEmail") }}</span>
              <input
                v-model.trim="form.authorEmail"
                class="input input--block"
                type="email"
                maxlength="200"
              />
            </label>
          </div>
          <p class="small muted">{{ t("scm.authorHint") }}</p>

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
              form.id
                ? t("buttons.save")
                : form.mode === "clone"
                  ? t("scm.clone")
                  : t("scm.addRepo")
            }}
          </button>
        </div>
      </form>

      <div v-if="!repos.length && !form" class="card remotes-empty">
        <i class="material-icons">account_tree</i>
        <h3>{{ t("scm.emptyTitle") }}</h3>
        <p>{{ t("scm.emptyBody") }}</p>
      </div>

      <div class="remotes-list">
        <article v-for="r in repos" :key="r.id" class="card remote-card">
          <div class="remote-card__head">
            <div class="remote-card__icon">
              <i class="material-icons">account_tree</i>
            </div>
            <div class="remote-card__title">
              <h3>{{ r.name }}</h3>
              <span class="remote-card__addr">{{ r.scopePath || r.path }}</span>
            </div>
            <div class="remote-card__badges">
              <span v-if="r.busy" class="badge">{{ r.busy }}…</span>
              <span class="badge">{{ t(`scm.pullModes.${r.pullMode}`) }}</span>
              <span v-if="r.tokenId" class="badge">
                <i class="material-icons">key</i>{{ tokenName(r.tokenId) }}
              </span>
            </div>
          </div>
          <div class="remote-card__actions">
            <router-link class="button" :to="`/scm/${r.id}`">
              <i class="material-icons">difference</i>{{ t("scm.open") }}
            </router-link>
            <router-link
              v-if="r.scopePath"
              class="button button--flat"
              :to="`/files${r.scopePath}/`"
            >
              <i class="material-icons">folder_open</i>{{ t("scm.openFolder") }}
            </router-link>
            <span class="spacer"></span>
            <button
              class="action"
              type="button"
              :title="t('remotes.edit')"
              :aria-label="t('remotes.edit')"
              @click="openEdit(r)"
            >
              <i class="material-icons">edit</i>
            </button>
            <button
              class="action action--danger"
              type="button"
              :title="t('scm.unregister')"
              :aria-label="t('scm.unregister')"
              @click="unregister(r)"
            >
              <i class="material-icons">link_off</i>
            </button>
          </div>
        </article>
      </div>

      <!-- ───────── Access tokens ───────── -->
      <div class="remotes-head scm-tokens-head">
        <div>
          <h2>{{ t("scm.tokens") }}</h2>
          <p class="remotes-sub">{{ t("scm.tokensSub") }}</p>
        </div>
        <button
          v-if="!tokenForm && status.tokens"
          class="button"
          @click="openToken()"
        >
          <i class="material-icons">add</i>{{ t("scm.addToken") }}
        </button>
      </div>

      <p v-if="!status.tokens" class="remotes-alert remotes-alert--warn">
        <i class="material-icons">warning</i
        ><span>{{ t("scm.noSecretKey") }}</span>
      </p>

      <form
        v-if="tokenForm"
        class="card remotes-form"
        @submit.prevent="saveToken"
      >
        <div class="card-title">
          <h2>{{ tokenForm.id ? t("scm.editToken") : t("scm.addToken") }}</h2>
        </div>
        <div class="card-content">
          <div class="remotes-grid">
            <label class="field">
              <span>{{ t("sshKeys.name") }}</span>
              <input
                v-model.trim="tokenForm.name"
                class="input input--block"
                required
                maxlength="80"
                placeholder="github-deploy"
              />
            </label>
            <label class="field">
              <span>{{ t("scm.host") }}</span>
              <select v-model="tokenForm.host" class="input input--block">
                <option v-for="h in hostChoices" :key="h" :value="h">
                  {{ h }}
                </option>
              </select>
            </label>
            <label class="field field--wide">
              <span>{{
                tokenForm.id ? t("scm.tokenRotate") : t("scm.token")
              }}</span>
              <input
                v-model="tokenForm.token"
                class="input input--block mono"
                type="password"
                autocomplete="off"
                :required="!tokenForm.id"
                placeholder="github_pat_…"
              />
              <small class="muted">{{ t("scm.tokenHint") }}</small>
            </label>
            <label class="field">
              <span>{{ t("scm.tokenUser") }}</span>
              <input
                v-model.trim="tokenForm.username"
                class="input input--block"
                maxlength="100"
                placeholder="x-access-token"
              />
            </label>
          </div>
          <p v-if="tokenError" class="remotes-alert remotes-alert--error">
            <i class="material-icons">error</i><span>{{ tokenError }}</span>
          </p>
        </div>
        <div class="card-action">
          <button
            type="button"
            class="button button--flat button--grey"
            @click="tokenForm = null"
          >
            {{ t("buttons.cancel") }}
          </button>
          <button type="submit" class="button" :disabled="busy">
            {{ t("buttons.save") }}
          </button>
        </div>
      </form>

      <div v-if="tokens.length" class="card scm-token-table">
        <table>
          <thead>
            <tr>
              <th>{{ t("sshKeys.name") }}</th>
              <th>{{ t("scm.host") }}</th>
              <th>{{ t("scm.token") }}</th>
              <th>{{ t("scm.usedByRepos") }}</th>
              <th></th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="tk in tokens" :key="tk.id">
              <td>
                <strong>{{ tk.name }}</strong>
              </td>
              <td>
                <code>{{ tk.host }}</code>
              </td>
              <td>
                <code>{{ tk.hint }}</code>
              </td>
              <td>
                <span v-if="!tk.usedBy.length" class="muted small">{{
                  t("scm.tokenUnused")
                }}</span>
                <span v-for="rid in tk.usedBy" :key="rid" class="chip">{{
                  repoName(rid)
                }}</span>
              </td>
              <td class="scm-token-table__acts">
                <button
                  class="action"
                  type="button"
                  :title="t('remotes.edit')"
                  @click="openToken(tk)"
                >
                  <i class="material-icons">edit</i>
                </button>
                <button
                  class="action action--danger"
                  type="button"
                  :disabled="tk.usedBy.length > 0"
                  :title="
                    tk.usedBy.length ? t('scm.tokenInUse') : t('buttons.delete')
                  "
                  @click="removeToken(tk)"
                >
                  <i class="material-icons">delete</i>
                </button>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </template>
  </div>
</template>

<script setup lang="ts">
import { computed, inject, onMounted, ref } from "vue";
import { useI18n } from "vue-i18n";
import { useRouter } from "vue-router";
import { scm as api } from "@/api";
import { useAuthStore } from "@/stores/auth";
import { useLayoutStore } from "@/stores/layout";
import { errorMessage, useScmStatus } from "@/utils/scm";

const { t } = useI18n();
const router = useRouter();
const layoutStore = useLayoutStore();
const authStore = useAuthStore();
const $showSuccess = inject<IToastSuccess>("$showSuccess")!;
const $showError = inject<IToastError>("$showError")!;

const { status, load: loadStatus } = useScmStatus();
const repos = ref<ScmRepo[]>([]);
const tokens = ref<ScmToken[]>([]);
const busy = ref(false);

type Mode = "attach" | "init" | "clone";
interface RepoForm {
  id?: number;
  mode: Mode;
  path: string;
  name: string;
  remoteUrl: string;
  tokenId: number;
  authorName: string;
  authorEmail: string;
  pullMode: ScmPullMode;
}
const form = ref<RepoForm | null>(null);
const formError = ref("");

const modes: { value: Mode; label: string; icon: string }[] = [
  { value: "clone", label: t("scm.modes.clone"), icon: "download" },
  { value: "attach", label: t("scm.modes.attach"), icon: "link" },
  { value: "init", label: t("scm.modes.init"), icon: "add_circle" },
];
const modeHint = computed(() =>
  form.value ? t(`scm.modeHints.${form.value.mode}`) : ""
);
const defaultName = computed(
  () => form.value?.path.split("/").filter(Boolean).pop() ?? ""
);

interface TokenForm {
  id?: number;
  name: string;
  host: string;
  username: string;
  token: string;
}
const tokenForm = ref<TokenForm | null>(null);
const tokenError = ref("");
const hostChoices = computed(() => {
  const hosts = (status.value?.allow ?? []).filter((h) => !h.startsWith("*."));
  if (tokenForm.value?.host && !hosts.includes(tokenForm.value.host))
    hosts.push(tokenForm.value.host);
  return hosts.length ? hosts : ["github.com"];
});

const refresh = async () => {
  const [r, tk] = await Promise.all([api.repos(), api.tokens()]);
  repos.value = r;
  tokens.value = tk;
};

onMounted(async () => {
  try {
    const s = await loadStatus(true);
    if (s?.enabled) await refresh();
  } catch (e) {
    $showError(new Error(errorMessage(e)));
  }
});

const tokenName = (tid: number) =>
  tokens.value.find((x) => x.id === tid)?.name ?? `#${tid}`;
const repoName = (rid: number) =>
  repos.value.find((x) => x.id === rid)?.name ?? `#${rid}`;

const openCreate = () => {
  formError.value = "";
  form.value = {
    mode: "clone",
    path: "",
    name: "",
    remoteUrl: "",
    tokenId: tokens.value[0]?.id ?? 0,
    authorName: "",
    authorEmail: "",
    pullMode: "merge",
  };
};

const openEdit = (r: ScmRepo) => {
  formError.value = "";
  form.value = {
    id: r.id,
    mode: "attach",
    path: r.scopePath,
    name: r.name,
    remoteUrl: "",
    tokenId: r.tokenId,
    authorName: r.authorName,
    authorEmail: r.authorEmail,
    pullMode: r.pullMode,
  };
  window.scrollTo({ top: 0, behavior: "smooth" });
};

const saveRepo = async () => {
  const f = form.value;
  if (!f) return;
  formError.value = "";
  busy.value = true;
  try {
    const input: ScmRepoInput = {
      name: f.name || defaultName.value,
      remoteUrl: f.remoteUrl,
      tokenId: f.tokenId,
      authorName: f.authorName,
      authorEmail: f.authorEmail,
      pullMode: f.pullMode,
    };
    if (f.id) {
      const saved = await api.updateRepo(f.id, input);
      $showSuccess(t("remotes.saved", { name: saved.name }));
      form.value = null;
      await refresh();
      return;
    }
    const res = await api.createRepo({ ...input, path: f.path, mode: f.mode });
    form.value = null;
    if (res.job) {
      // Clones run in the background; follow progress on the repository page.
      router.push({ path: `/scm/${res.repo.id}`, query: { job: res.job.id } });
      return;
    }
    $showSuccess(t("remotes.saved", { name: res.repo.name }));
    await refresh();
  } catch (e) {
    formError.value = errorMessage(e);
  } finally {
    busy.value = false;
  }
};

const unregister = async (r: ScmRepo) => {
  if (!window.confirm(t("scm.confirmUnregister", { name: r.name }))) return;
  try {
    await api.removeRepo(r.id);
    $showSuccess(t("scm.unregistered", { name: r.name }));
    await refresh();
  } catch (e) {
    $showError(new Error(errorMessage(e)));
  }
};

// ── tokens ─────────────────────────────────────────────────
const withPassword = (fn: (password: string) => Promise<void>) => {
  layoutStore.showHover({
    prompt: "current-password",
    props: {
      title: t("remotes.reauthTitle"),
      message: t("scm.reauthMessage", { user: authStore.user?.username ?? "" }),
    },
    confirm: async (_event: Event, password: string) => {
      layoutStore.closeHovers();
      busy.value = true;
      try {
        await fn(password);
      } catch (e) {
        const msg = errorMessage(e);
        if (tokenForm.value) tokenError.value = msg;
        else $showError(new Error(msg));
      } finally {
        busy.value = false;
      }
    },
  });
};

const openToken = (tk?: ScmToken) => {
  tokenError.value = "";
  tokenForm.value = tk
    ? {
        id: tk.id,
        name: tk.name,
        host: tk.host,
        username: tk.username,
        token: "",
      }
    : { name: "", host: hostChoices.value[0], username: "", token: "" };
};

const saveToken = () => {
  const f = tokenForm.value;
  if (!f) return;
  tokenError.value = "";
  withPassword(async (currentPassword) => {
    const input: ScmTokenInput = {
      name: f.name,
      host: f.host,
      username: f.username,
      token: f.token,
      currentPassword,
    };
    const saved = f.id
      ? await api.updateToken(f.id, input)
      : await api.createToken(input);
    tokenForm.value = null;
    await refresh();
    $showSuccess(t("remotes.saved", { name: saved.name }));
  });
};

const removeToken = (tk: ScmToken) => {
  if (
    tk.usedBy.length ||
    !window.confirm(t("scm.confirmDeleteToken", { name: tk.name }))
  )
    return;
  withPassword(async (currentPassword) => {
    await api.removeToken(tk.id, currentPassword);
    await refresh();
    $showSuccess(t("remotes.deleted", { name: tk.name }));
  });
};
</script>

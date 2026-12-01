<template>
  <div class="remotes agents">
    <!-- Feature disabled on the server -->
    <div v-if="status && !status.enabled" class="card remotes-disabled">
      <div class="card-title">
        <h2>{{ t("agents.title") }}</h2>
      </div>
      <div class="card-content">
        <p>{{ t("agents.disabledIntro") }}</p>
        <p v-if="status.configError" class="remotes-alert remotes-alert--error">
          <i class="material-icons">error</i>
          <span>{{ status.configError }}</span>
        </p>
        <pre class="remotes-code">
FB_AGENTS_ENABLE=true
FB_AGENTS_SOCKET=/run/fbhub/control.sock   # default</pre
        >
        <p class="small">{{ t("agents.disabledHint") }}</p>
      </div>
    </div>

    <template v-else-if="status">
      <!-- Header -->
      <div class="remotes-head">
        <div>
          <h2>{{ t("agents.title") }}</h2>
          <p class="remotes-sub">{{ t("agents.subtitle") }}</p>
        </div>
        <button
          v-if="!form && !issued && hub"
          class="button"
          type="button"
          @click="openForm"
        >
          <i class="material-icons">add</i>{{ t("agents.add") }}
        </button>
      </div>

      <!-- fbhub unreachable -->
      <div v-if="hubError" class="remotes-alert remotes-alert--error">
        <i class="material-icons">cloud_off</i>
        <span>
          <b>{{ t("agents.hubDown") }}</b> {{ hubError }}
          <span class="muted small">({{ status.socket }})</span>
        </span>
        <button class="button button--flat" type="button" @click="reload(true)">
          {{ t("agents.retry") }}
        </button>
      </div>

      <!-- Hub identity -->
      <div v-if="hub" class="card agents-hub">
        <div class="card-content">
          <div class="agents-hub__row">
            <span class="badge ok">
              <i class="material-icons">hub</i>fbhub {{ hub.version }}
            </span>
            <span class="badge">
              <i class="material-icons">lan</i>
              {{ t("agents.sessions", { n: hub.sessions }) }}
            </span>
            <span class="spacer"></span>
            <span class="muted small">{{ t("agents.hubPinLabel") }}</span>
            <code class="hostkey__fp">{{ hub.hubPin }}</code>
            <button
              class="action"
              type="button"
              :title="t('buttons.copyToClipboard')"
              :aria-label="t('buttons.copyToClipboard')"
              @click="copy(hub.hubPin)"
            >
              <i class="material-icons">content_copy</i>
            </button>
            <button
              v-if="!hub.nextHubPin"
              class="button button--flat"
              type="button"
              :title="t('agents.hubRotateHint')"
              @click="hubRotateBegin"
            >
              <i class="material-icons" aria-hidden="true">key</i
              >{{ t("agents.hubRotate") }}
            </button>
          </div>
          <div v-if="hub.nextHubPin" class="agents-hub__rotation">
            <p class="small">
              <b>{{ t("agents.hubRotating") }}</b>
              <code class="hostkey__fp">{{ hub.nextHubPin }}</code>
            </p>
            <p v-if="hubUnacked.length" class="small">
              {{ t("agents.hubWaiting", { names: hubUnacked.join(", ") }) }}
            </p>
            <p v-else class="small">{{ t("agents.hubReady") }}</p>
            <div class="agents-hub__row">
              <button
                class="button button--flat"
                type="button"
                :disabled="busy || hubUnacked.length > 0"
                @click="hubRotateFinish(false)"
              >
                <i class="material-icons" aria-hidden="true">done_all</i
                >{{ t("agents.hubFinish") }}
              </button>
              <button
                v-if="hubUnacked.length"
                class="button button--flat agents-danger"
                type="button"
                :disabled="busy"
                @click="hubRotateFinish(true)"
              >
                <i class="material-icons" aria-hidden="true">warning</i
                >{{ t("agents.hubForceFinish") }}
              </button>
            </div>
          </div>
        </div>
      </div>

      <!-- New token form -->
      <form v-if="form" class="card remotes-form" @submit.prevent="issue">
        <div class="card-title">
          <h2>{{ t("agents.addTitle") }}</h2>
        </div>
        <div class="card-content">
          <p class="small">{{ t("agents.addIntro") }}</p>
          <div class="remotes-grid">
            <label class="field field--wide">
              <span>{{ t("agents.name") }}</span>
              <input
                v-model.trim="form.name"
                class="input input--block"
                required
                maxlength="64"
                placeholder="web-1"
                autocomplete="off"
              />
            </label>
            <label class="field field--wide">
              <span>{{ t("agents.expectedHost") }}</span>
              <input
                v-model.trim="form.expectedHost"
                class="input input--block"
                maxlength="253"
                placeholder="web-1.example.internal"
                autocomplete="off"
              />
            </label>
            <label class="field field--narrow">
              <span>{{ t("agents.ttl") }}</span>
              <select v-model.number="form.ttl" class="input input--block">
                <option :value="300">5 min</option>
                <option :value="600">10 min</option>
                <option :value="900">15 min</option>
              </select>
            </label>
          </div>
          <small class="muted">{{ t("agents.expectedHostHint") }}</small>
          <p v-if="formError" class="remotes-alert remotes-alert--error">
            <i class="material-icons">error</i><span>{{ formError }}</span>
          </p>
        </div>
        <div class="card-action">
          <button
            class="button button--flat button--grey"
            type="button"
            @click="form = null"
          >
            {{ t("buttons.cancel") }}
          </button>
          <button class="button button--flat" type="submit" :disabled="busy">
            {{ t("agents.issue") }}
          </button>
        </div>
      </form>

      <!-- One-time enrollment command -->
      <div v-if="issued" class="card agents-issued">
        <div class="card-title">
          <h2>{{ t("agents.issuedTitle", { name: issued.name }) }}</h2>
          <span class="badge warn">
            <i class="material-icons">timer</i
            >{{ countdown(issued.expiresUnixMs, now) }}
          </span>
        </div>
        <div class="card-content">
          <p class="remotes-alert remotes-alert--warn">
            <i class="material-icons">visibility</i>
            <span>{{ t("agents.shownOnce") }}</span>
          </p>
          <div class="pubkey">
            <div class="pubkey__label">{{ t("agents.runOnTarget") }}</div>
            <div class="pubkey__box">
              <code class="agents-cmd">{{
                enrollCommand(issued.enrollment)
              }}</code>
              <button
                class="action"
                type="button"
                :title="t('buttons.copyToClipboard')"
                :aria-label="t('buttons.copyToClipboard')"
                @click="copy(enrollCommand(issued.enrollment))"
              >
                <i class="material-icons">content_copy</i>
              </button>
            </div>
          </div>
          <ol class="agents-steps small">
            <li>{{ t("agents.step1") }}</li>
            <li>{{ t("agents.step2") }}</li>
            <li>{{ t("agents.step3") }}</li>
          </ol>
        </div>
        <div class="card-action">
          <button
            class="button button--flat button--grey"
            type="button"
            @click="cancelToken(issued.tokenId)"
          >
            {{ t("agents.cancelToken") }}
          </button>
          <button
            class="button button--flat"
            type="button"
            @click="issued = null"
          >
            {{ t("agents.done") }}
          </button>
        </div>
      </div>

      <!-- Outstanding tokens -->
      <div v-if="tokens.length" class="card">
        <div class="card-title">
          <h2>{{ t("agents.tokensTitle") }}</h2>
          <span class="muted small">{{ t("agents.tokensHint") }}</span>
        </div>
        <div class="card-content full">
          <table class="agents-table">
            <thead>
              <tr>
                <th>{{ t("agents.name") }}</th>
                <th>{{ t("agents.colHost") }}</th>
                <th>{{ t("agents.colToken") }}</th>
                <th>{{ t("agents.colExpires") }}</th>
                <th class="num">
                  <span class="sr-only">{{ t("agents.colActions") }}</span>
                </th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="tk in tokens" :key="tk.tokenId">
                <td>
                  <b>{{ tk.name }}</b>
                </td>
                <td class="muted">{{ tk.expectedHost || "—" }}</td>
                <td>
                  <code>{{ tk.tokenId }}</code>
                </td>
                <td>
                  <span class="badge warn">
                    <i class="material-icons">timer</i
                    >{{
                      countdown(tk.expiresUnixMs, now) || t("agents.expired")
                    }}
                  </span>
                </td>
                <td class="num">
                  <button
                    class="action action--danger"
                    type="button"
                    :title="t('agents.cancelToken')"
                    :aria-label="t('agents.cancelToken')"
                    @click="cancelToken(tk.tokenId)"
                  >
                    <i class="material-icons">block</i>
                  </button>
                </td>
              </tr>
            </tbody>
          </table>
        </div>
      </div>

      <!-- P5: register a passkey that can approve deletes on agents. -->
      <div v-if="hub" class="card agents-passkey">
        <div class="card-title">
          <h3>{{ t("agents.passkeyTitle") }}</h3>
        </div>
        <div class="card-content">
          <p class="small muted">{{ t("agents.passkeyIntro") }}</p>
          <button
            class="button button--flat"
            type="button"
            :disabled="busy"
            @click="registerPasskey"
          >
            <i class="material-icons" aria-hidden="true">fingerprint</i
            >{{ t("agents.passkeyRegister") }}
          </button>
          <template v-if="approverToml">
            <p class="small">{{ t("agents.passkeyPaste") }}</p>
            <div class="pubkey__box">
              <pre class="agents-snippet">{{ approverToml }}</pre>
              <button
                class="action"
                type="button"
                :title="t('buttons.copyToClipboard')"
                :aria-label="t('buttons.copyToClipboard')"
                @click="copy(approverToml)"
              >
                <i class="material-icons" aria-hidden="true">content_copy</i>
              </button>
            </div>
          </template>
        </div>
      </div>

      <!-- Empty -->
      <div
        v-if="hub && !agents.length && !form && !issued"
        class="card remotes-empty"
      >
        <i class="material-icons">developer_board</i>
        <h3>{{ t("agents.emptyTitle") }}</h3>
        <p>{{ t("agents.emptyBody") }}</p>
      </div>

      <!-- Pending approval -->
      <template v-if="groups.pending.length">
        <h3 class="agents-group">{{ t("agents.pendingTitle") }}</h3>
        <div class="remotes-list">
          <article
            v-for="a in groups.pending"
            :key="a.agentId"
            class="card remote-card"
          >
            <div class="remote-card__head">
              <div class="remote-card__icon warn">
                <i class="material-icons">hourglass_top</i>
              </div>
              <div class="remote-card__title">
                <h3>{{ a.name }}</h3>
                <span class="remote-card__addr">
                  {{ a.reportedHost || "?" }}
                  <span class="muted">
                    · {{ t("agents.from", { addr: a.enrolledFrom }) }}</span
                  >
                </span>
              </div>
              <div class="remote-card__badges">
                <span class="badge warn">
                  <i class="material-icons">gpp_maybe</i
                  >{{ t("agents.pending") }}
                </span>
              </div>
            </div>
            <p class="small muted">
              {{ t("agents.agentId") }} <code>{{ a.agentId }}</code> ·
              {{
                t("agents.enrolledAgo", {
                  ago: compactDuration(now - a.createdUnixMs),
                })
              }}
              <template v-if="a.expectedHost">
                · {{ t("agents.expected") }} <code>{{ a.expectedHost }}</code>
              </template>
            </p>
            <div class="hostkey">
              <p class="small">{{ t("agents.approveHint") }}</p>
              <code class="cmd">sudo filebrowser-agent status</code>
              <div class="agents-approve">
                <input
                  v-model="pins[a.agentId]"
                  class="input input--block"
                  :placeholder="t('agents.pastePin')"
                  :aria-label="t('agents.pastePin')"
                  autocomplete="off"
                  spellcheck="false"
                />
                <button
                  class="button"
                  type="button"
                  :disabled="busy || !normalizePin(pins[a.agentId] || '')"
                  @click="approve(a)"
                >
                  <i class="material-icons">verified_user</i
                  >{{ t("agents.approve") }}
                </button>
              </div>
              <p
                v-if="pins[a.agentId] && !normalizePin(pins[a.agentId])"
                class="small agents-bad"
              >
                {{ t("agents.badPin") }}
              </p>
            </div>
            <div class="remote-card__actions">
              <span class="spacer"></span>
              <button
                class="button button--flat"
                type="button"
                @click="revoke(a)"
              >
                <i class="material-icons">block</i>{{ t("agents.reject") }}
              </button>
            </div>
          </article>
        </div>
      </template>

      <!-- Active agents -->
      <template v-if="groups.active.length">
        <h3 class="agents-group">{{ t("agents.activeTitle") }}</h3>
        <div class="remotes-list">
          <article
            v-for="a in groups.active"
            :key="a.agentId"
            class="card remote-card"
          >
            <div class="remote-card__head">
              <div class="remote-card__icon" :class="agentHealth(a, now)">
                <i class="material-icons">developer_board</i>
              </div>
              <div class="remote-card__title">
                <h3>{{ a.name }}</h3>
                <span class="remote-card__addr">
                  {{ a.session?.hostname || a.reportedHost }}
                  <span v-if="a.session" class="muted">
                    · {{ a.session.os }}/{{ a.session.arch }} · v{{
                      a.session.agentVersion
                    }}</span
                  >
                </span>
              </div>
              <div class="remote-card__badges">
                <span class="badge" :class="healthBadge(a).cls">
                  <i class="material-icons">{{ healthBadge(a).icon }}</i
                  >{{ healthBadge(a).label }}
                </span>
                <span
                  v-if="isolationOf(a)"
                  class="badge"
                  :class="isolationOf(a)!.ok ? 'ok' : 'warn'"
                  :title="isolationOf(a)!.detail"
                >
                  <i class="material-icons" aria-hidden="true">{{
                    isolationOf(a)!.ok ? "shield" : "gpp_maybe"
                  }}</i
                  >{{
                    isolationOf(a)!.ok
                      ? t("agents.isolationLandlock")
                      : t("agents.isolationReduced")
                  }}
                </span>
                <span v-if="a.rotationPending" class="badge warn">
                  <i class="material-icons" aria-hidden="true">sync</i
                  >{{ t("agents.rotationPending") }}
                </span>
              </div>
            </div>
            <div class="health-line">
              <span class="dot" :class="dotClass(a)"></span>
              <template v-if="a.session">
                <span>{{ a.session.remoteAddr }}</span>
                <span class="muted">
                  ·
                  {{
                    t("agents.connectedFor", {
                      d: compactDuration(now - a.session.connectedUnixMs),
                    })
                  }}
                </span>
                <span v-if="a.session.lastHeartbeatUnixMs" class="muted">
                  ·
                  {{
                    t("agents.heartbeatAgo", {
                      d: compactDuration(now - a.session.lastHeartbeatUnixMs),
                    })
                  }}
                </span>
              </template>
              <span v-else class="muted">{{ t("agents.offlineHint") }}</span>
            </div>
            <div v-if="a.session?.policy" class="health-line small">
              <i class="material-icons">folder_shared</i>
              <template v-if="a.session.policy.roots.length">
                <span>{{ t("agents.exports") }}</span>
                <code v-for="r in a.session.policy.roots" :key="r.name"
                  >/{{ r.name }} ({{ r.mode }})</code
                >
              </template>
              <span v-else class="muted">{{ t("agents.exportsNone") }}</span>
            </div>
            <div class="pubkey">
              <div class="pubkey__label">{{ t("agents.fingerprint") }}</div>
              <div class="pubkey__box">
                <code>{{ a.pin }}</code>
                <button
                  class="action"
                  type="button"
                  :title="t('buttons.copyToClipboard')"
                  :aria-label="t('buttons.copyToClipboard')"
                  @click="copy(a.pin || '')"
                >
                  <i class="material-icons">content_copy</i>
                </button>
              </div>
            </div>
            <div class="remote-card__actions">
              <span class="muted small"
                ><code>{{ a.agentId }}</code></span
              >
              <span class="spacer"></span>
              <router-link
                v-if="a.connected"
                class="button button--flat"
                :to="`/settings/agents/${a.agentId}/browse`"
              >
                <i class="material-icons">folder_open</i
                >{{ t("agents.browse") }}
              </router-link>
              <button
                v-if="a.connected"
                class="button button--flat"
                type="button"
                :title="t('agents.disconnectHint')"
                @click="disconnect(a)"
              >
                <i class="material-icons">link_off</i
                >{{ t("agents.disconnect") }}
              </button>
              <button
                v-if="a.connected"
                class="button button--flat"
                type="button"
                :title="t('agents.rotateHint')"
                @click="rotate(a)"
              >
                <i class="material-icons" aria-hidden="true">key</i
                >{{ t("agents.rotate") }}
              </button>
              <button
                class="button button--flat agents-danger"
                type="button"
                @click="revoke(a)"
              >
                <i class="material-icons">block</i>{{ t("agents.revoke") }}
              </button>
            </div>
          </article>
        </div>
      </template>

      <!-- Revoked -->
      <details v-if="groups.revoked.length" class="card agents-revoked">
        <summary class="card-title">
          <h2>{{ t("agents.revokedTitle", { n: groups.revoked.length }) }}</h2>
          <i class="material-icons agents-chevron">expand_more</i>
        </summary>
        <div class="card-content full">
          <table class="agents-table">
            <thead>
              <tr>
                <th>{{ t("agents.name") }}</th>
                <th>{{ t("agents.colHost") }}</th>
                <th>{{ t("agents.agentId") }}</th>
                <th class="num">{{ t("agents.colRevoked") }}</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="a in groups.revoked" :key="a.agentId">
                <td>
                  <b>{{ a.name }}</b>
                </td>
                <td class="muted">{{ a.reportedHost }}</td>
                <td>
                  <code>{{ a.agentId }}</code>
                </td>
                <td class="muted num">
                  {{
                    t("agents.revokedAgo", {
                      ago: compactDuration(now - a.revokedUnixMs),
                    })
                  }}
                </td>
              </tr>
            </tbody>
          </table>
          <p class="small muted agents-revoked__note">
            {{ t("agents.revokedNote") }}
          </p>
        </div>
      </details>
    </template>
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
import * as api from "@/api/agents";
import { errorMessage } from "@/api/remotes";
import { useLayoutStore } from "@/stores/layout";
import { useAuthStore } from "@/stores/auth";
import { copy as clipboardCopy } from "@/utils/clipboard";
import {
  agentHealth,
  compactDuration,
  countdown,
  enrollCommand,
  approverSnippet,
  b64std,
  b64url,
  groupAgents,
  isolation,
  normalizePin,
  validAgentName,
  validExpectedHost,
} from "@/utils/agents";

const { t } = useI18n();
const layoutStore = useLayoutStore();
const authStore = useAuthStore();
const $showSuccess = inject<IToastSuccess>("$showSuccess")!;
const $showError = inject<IToastError>("$showError")!;

const status = ref<AgentsStatus | null>(null);
const hub = ref<AgentHubStatus | null>(null);
const hubError = ref("");
const agents = ref<AgentRecord[]>([]);
const tokens = ref<AgentToken[]>([]);
const busy = ref(false);
const now = ref(Date.now());
const pins = reactive<Record<string, string>>({});

interface TokenForm {
  name: string;
  expectedHost: string;
  ttl: number;
}
const form = ref<TokenForm | null>(null);
const formError = ref("");
/** The one-time command; cleared on Done, cancel or expiry. */
const issued = ref<(AgentIssued & { name: string }) | null>(null);

const groups = computed(() => groupAgents(agents.value));

let poll: number | undefined;
let tick: number | undefined;

const reload = async (withStatus = false) => {
  try {
    if (withStatus || !status.value) {
      status.value = await api.status();
      hub.value = status.value.hub ?? null;
      hubError.value = status.value.hubError ?? "";
    }
    if (!status.value.enabled || hubError.value) return;
    const l = await api.list();
    agents.value = l.agents;
    tokens.value = l.tokens;
    hub.value = l.hub;
    hubError.value = "";
  } catch (e) {
    if (status.value?.enabled) {
      hubError.value = errorMessage(e);
      hub.value = null;
    } else {
      $showError(new Error(errorMessage(e)));
    }
  }
};

onMounted(async () => {
  layoutStore.loading = true;
  await reload(true);
  layoutStore.loading = false;
  // Liveness changes on its own; refresh while the page is visible.
  poll = window.setInterval(() => {
    if (!document.hidden && !busy.value) reload(!!hubError.value);
  }, 5000);
  tick = window.setInterval(() => {
    now.value = Date.now();
    if (issued.value && issued.value.expiresUnixMs <= now.value)
      issued.value = null;
  }, 1000);
});

onBeforeUnmount(() => {
  window.clearInterval(poll);
  window.clearInterval(tick);
  issued.value = null;
});

const copy = async (text: string) => {
  try {
    await clipboardCopy({ text });
    $showSuccess(t("success.linkCopied"));
  } catch {
    $showError(new Error(t("agents.copyFailed")));
  }
};

const withPassword = (
  message: string,
  fn: (password: string) => Promise<void>
) => {
  layoutStore.showHover({
    prompt: "current-password",
    props: {
      title: t("remotes.reauthTitle"),
      message: `${message} ${t("agents.reauthMessage", {
        user: authStore.user?.username ?? "",
      })}`,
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
        await reload();
      }
    },
  });
};

const openForm = () => {
  issued.value = null;
  formError.value = "";
  form.value = { name: "", expectedHost: "", ttl: 900 };
};

const issue = () => {
  const f = form.value;
  if (!f) return;
  formError.value = "";
  if (!validAgentName(f.name)) {
    formError.value = t("agents.badName");
    return;
  }
  if (!validExpectedHost(f.expectedHost)) {
    formError.value = t("agents.badHost");
    return;
  }
  withPassword(t("agents.reauthIssue", { name: f.name }), async (pw) => {
    const r = await api.issueToken(f.name, f.expectedHost, f.ttl, pw);
    issued.value = { ...r, name: f.name };
    form.value = null;
  });
};

const cancelToken = async (tokenId: string) => {
  busy.value = true;
  try {
    await api.cancelToken(tokenId);
    if (issued.value?.tokenId === tokenId) issued.value = null;
    $showSuccess(t("agents.tokenCancelled"));
  } catch (e) {
    $showError(new Error(errorMessage(e)));
  } finally {
    busy.value = false;
    await reload();
  }
};

const approve = (a: AgentRecord) => {
  const pin = normalizePin(pins[a.agentId] || "");
  if (!pin) return;
  withPassword(t("agents.reauthApprove", { name: a.name }), async (pw) => {
    await api.approve(a.agentId, pin, pw);
    delete pins[a.agentId];
    $showSuccess(t("agents.approved", { name: a.name }));
  });
};

const revoke = (a: AgentRecord) => {
  withPassword(t("agents.reauthRevoke", { name: a.name }), async (pw) => {
    const r = await api.revoke(a.agentId, pw);
    $showSuccess(
      r.wasConnected
        ? t("agents.revokedLive", { name: a.name })
        : t("agents.revoked", { name: a.name })
    );
  });
};

/** The [[approvers]] snippet for the passkey just registered. */
const approverToml = ref("");

/**
 * P5: creates a passkey on this site (user verification required). Nothing
 * is stored by filebrowser: root pastes the snippet into agent.toml, and
 * the agent checks every approval itself.
 */
const registerPasskey = async () => {
  if (!window.PublicKeyCredential) {
    $showError(new Error(t("agents.passkeyUnsupported")));
    return;
  }
  busy.value = true;
  try {
    const name = authStore.user?.username || "admin";
    const cred = (await navigator.credentials.create({
      publicKey: {
        challenge: crypto.getRandomValues(new Uint8Array(32)),
        rp: { id: location.hostname, name: "filebrowser agents" },
        user: {
          id: crypto.getRandomValues(new Uint8Array(16)),
          name,
          displayName: name,
        },
        pubKeyCredParams: [
          { type: "public-key", alg: -7 },
          { type: "public-key", alg: -8 },
        ],
        authenticatorSelection: {
          userVerification: "required",
          residentKey: "preferred",
        },
        attestation: "none",
        timeout: 60000,
      },
    })) as PublicKeyCredential | null;
    const resp = cred?.response as AuthenticatorAttestationResponse | undefined;
    const spki = resp?.getPublicKey?.();
    if (
      !cred ||
      !resp ||
      !spki ||
      ![-7, -8].includes(resp.getPublicKeyAlgorithm())
    ) {
      throw new Error(t("agents.passkeyUnsupported"));
    }
    approverToml.value = approverSnippet({
      name,
      credentialId: b64url(cred.rawId),
      publicKey: b64std(spki),
      rpId: location.hostname,
      origin: location.origin,
    });
  } catch (e) {
    $showError(new Error(errorMessage(e)));
  } finally {
    busy.value = false;
  }
};

/** P5: agents still to record fbhub's next key. */
const hubUnacked = computed(() => hub.value?.unackedAgents ?? []);

/** P5: fbhub announces its next key; agents accept both until the finish. */
const hubRotateBegin = () => {
  withPassword(t("agents.reauthHubRotate"), async (pw) => {
    const r = await api.hubRotateBegin(pw);
    if (r.authorized === false) {
      $showSuccess(t("agents.hubNeedsAuthorization"));
      return;
    }
    $showSuccess(
      r.unackedAgents.length
        ? t("agents.hubWaiting", { names: r.unackedAgents.join(", ") })
        : t("agents.hubReady")
    );
  });
};

/** P5: switch fbhub to its next key; force strands unacked agents. */
const hubRotateFinish = (force: boolean) => {
  const msg = force
    ? t("agents.reauthHubForce", { names: hubUnacked.value.join(", ") })
    : t("agents.reauthHubFinish");
  withPassword(msg, async (pw) => {
    const r = await api.hubRotateFinish(pw, force);
    $showSuccess(
      r.unackedAgents.length
        ? t("agents.hubFinishedBehind", {
            names: r.unackedAgents.join(", "),
          })
        : t("agents.hubFinished")
    );
  });
};

/** P4: the agent replaces its key; its ID changes with it. */
const rotate = (a: AgentRecord) => {
  withPassword(t("agents.reauthRotate", { name: a.name }), async (pw) => {
    const r = await api.rotateKey(a.agentId, pw);
    $showSuccess(
      r.completed
        ? t("agents.rotated", { name: a.name, id: r.newAgentId })
        : t("agents.rotationStarted", { name: a.name })
    );
  });
};

const isolationOf = (a: AgentRecord) => isolation(a.session?.policy);

const disconnect = async (a: AgentRecord) => {
  busy.value = true;
  try {
    await api.disconnect(a.agentId);
    $showSuccess(t("agents.disconnected", { name: a.name }));
  } catch (e) {
    $showError(new Error(errorMessage(e)));
  } finally {
    busy.value = false;
    await reload();
  }
};

/** remotes.css names the dot colours ok / slow / down. */
const dotClass = (a: AgentRecord) =>
  ({ ok: "ok", warn: "slow", danger: "down", idle: "" })[
    agentHealth(a, now.value)
  ];

const healthBadge = (a: AgentRecord) => {
  switch (agentHealth(a, now.value)) {
    case "ok":
      return { cls: "ok", icon: "check_circle", label: t("agents.online") };
    case "warn":
      return { cls: "warn", icon: "schedule", label: t("agents.stale") };
    default:
      return { cls: "danger", icon: "cloud_off", label: t("agents.offline") };
  }
};
</script>

<style scoped>
.agents-passkey .card-content > * + * {
  margin-top: 0.6rem;
}
.agents-snippet {
  margin: 0;
  flex: 1 1 auto;
  min-width: 0;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  font-size: 0.8rem;
}
.agents-hub .card-content {
  padding: 0.75rem 1.25rem;
}
.agents-hub__row {
  display: flex;
  align-items: center;
  gap: 0.6rem;
  flex-wrap: wrap;
}
.agents-hub__rotation {
  margin-top: 0.6rem;
  padding-top: 0.6rem;
  border-top: 1px solid var(--borderPrimary, rgba(0, 0, 0, 0.1));
}
.agents-hub__rotation p {
  margin: 0 0 0.4rem;
}
.agents-hub__row .hostkey__fp,
.agents-hub__rotation .hostkey__fp {
  overflow-wrap: anywhere;
}
.spacer {
  flex: 1 1 auto;
}
.agents-group {
  margin: 1.25rem 0 0.6rem;
  font-size: 0.95rem;
  color: var(--ds-subtle, inherit);
}
.agents-cmd {
  overflow-wrap: anywhere;
  user-select: all;
}
.agents-steps {
  margin: 0.75rem 0 0 1.1rem;
  padding: 0;
}
.agents-approve {
  display: flex;
  gap: 0.5rem;
  margin-top: 0.6rem;
  flex-wrap: wrap;
}
.agents-approve .input {
  flex: 1 1 18rem;
  font-family: ui-monospace, SFMono-Regular, Menlo, monospace;
}
.agents-bad {
  color: var(--ds-danger);
  margin: 0.35rem 0 0;
}
.agents-danger {
  color: var(--ds-danger) !important;
}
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
.sr-only {
  position: absolute;
  width: 1px;
  height: 1px;
  overflow: hidden;
  clip: rect(0 0 0 0);
  white-space: nowrap;
}
.agents-table td {
  padding: 0.55rem 1.25rem;
  border-top: 1px solid var(--ds-border, rgba(127, 127, 127, 0.2));
  overflow-wrap: anywhere;
}
.agents-table .num {
  text-align: right;
  white-space: nowrap;
}
.agents-revoked summary {
  cursor: pointer;
  list-style: none;
  display: flex;
  align-items: center;
  justify-content: space-between;
}
.agents-revoked summary::-webkit-details-marker {
  display: none;
}
.agents-chevron {
  transition: transform 0.15s ease;
}
.agents-revoked[open] .agents-chevron {
  transform: rotate(180deg);
}
.agents-revoked__note {
  padding: 0.5rem 1.25rem 0.9rem;
  margin: 0;
}
@media (max-width: 640px) {
  .agents-table th {
    padding: 0.4rem 1.25rem;
    text-align: left;
    font-size: 0.72rem;
    font-weight: 600;
    text-transform: uppercase;
    letter-spacing: 0.03em;
    color: var(--ds-subtle, inherit);
  }
  .sr-only {
    position: absolute;
    width: 1px;
    height: 1px;
    overflow: hidden;
    clip: rect(0 0 0 0);
    white-space: nowrap;
  }
  .agents-table td {
    display: block;
    border-top: none;
    padding: 0.25rem 1rem;
  }
  .agents-table tr {
    display: block;
    border-top: 1px solid var(--ds-border, rgba(127, 127, 127, 0.2));
    padding: 0.4rem 0;
  }
  .agents-table .num {
    text-align: left;
  }
}
</style>

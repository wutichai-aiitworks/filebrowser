<template>
  <div id="login" :class="{ recaptcha: recaptcha }">
    <aside class="login__brand" aria-hidden="true">
      <div class="login__brand-top">
        <img :src="logoURL" alt="" class="login__brand-logo" />
        <span class="login__brand-name">{{ name }}</span>
      </div>

      <div class="login__brand-body">
        <span class="login__eyebrow">{{ t("login.tagline") }}</span>
        <p class="login__headline">{{ t("login.headline") }}</p>
      </div>

      <div class="login__brand-foot">
        <span>{{ name }}</span>
        <span v-if="version" class="login__dot">·</span>
        <span v-if="version">{{ version }}</span>
      </div>
    </aside>

    <section class="login__panel">
      <form class="login__form" novalidate @submit="submit">
        <img :src="logoURL" alt="" class="login__mobile-logo" />

        <h1>
          {{ createMode ? t("login.titleSignup") : t("login.title") }}
        </h1>
        <p class="login__subtitle">
          {{
            createMode
              ? t("login.subtitleSignup", { name })
              : t("login.subtitle", { name })
          }}
        </p>

        <div
          v-if="reason != null"
          class="login__alert login__alert--info"
          role="status"
        >
          <i class="material-icons" aria-hidden="true">info</i>
          <span>{{ t(`login.logout_reasons.${reason}`) }}</span>
        </div>

        <div
          v-if="error !== ''"
          class="login__alert login__alert--error"
          role="alert"
        >
          <i class="material-icons" aria-hidden="true">error</i>
          <span>{{ error }}</span>
        </div>

        <div class="login__field">
          <label for="login-username">{{ t("login.username") }}</label>
          <div class="login__control">
            <i class="material-icons" aria-hidden="true">person</i>
            <input
              id="login-username"
              autofocus
              class="input input--block"
              type="text"
              name="username"
              autocomplete="username"
              autocapitalize="off"
              spellcheck="false"
              v-model="username"
              :placeholder="t('login.username')"
            />
          </div>
        </div>

        <div class="login__field">
          <label for="login-password">{{ t("login.password") }}</label>
          <div class="login__control">
            <i class="material-icons" aria-hidden="true">lock</i>
            <input
              id="login-password"
              class="input input--block"
              :type="showPassword ? 'text' : 'password'"
              name="password"
              :autocomplete="createMode ? 'new-password' : 'current-password'"
              v-model="password"
              :placeholder="t('login.password')"
              @keyup="detectCapsLock"
              @keydown="detectCapsLock"
            />
            <button
              type="button"
              class="login__reveal"
              :aria-label="
                showPassword ? t('login.hidePassword') : t('login.showPassword')
              "
              :title="
                showPassword ? t('login.hidePassword') : t('login.showPassword')
              "
              :aria-pressed="showPassword"
              @click="showPassword = !showPassword"
            >
              <i class="material-icons">{{
                showPassword ? "visibility_off" : "visibility"
              }}</i>
            </button>
          </div>
        </div>

        <div v-if="createMode" class="login__field">
          <label for="login-password-confirm">{{
            t("login.passwordConfirm")
          }}</label>
          <div class="login__control">
            <i class="material-icons" aria-hidden="true">lock</i>
            <input
              id="login-password-confirm"
              class="input input--block"
              :type="showPassword ? 'text' : 'password'"
              name="password-confirm"
              autocomplete="new-password"
              v-model="passwordConfirm"
              :placeholder="t('login.passwordConfirm')"
              @keyup="detectCapsLock"
              @keydown="detectCapsLock"
            />
          </div>
        </div>

        <p v-if="capsLock" class="login__hint" role="status">
          <i class="material-icons" aria-hidden="true">keyboard_capslock</i>
          {{ t("login.capsLock") }}
        </p>

        <div v-if="recaptcha" id="recaptcha"></div>

        <button
          class="button button--block login__submit"
          type="submit"
          :disabled="loading"
          :aria-busy="loading"
        >
          <span v-if="loading" class="login__spinner" aria-hidden="true"></span>
          <span>{{
            loading
              ? t("login.signingIn")
              : createMode
                ? t("login.signup")
                : t("login.submit")
          }}</span>
          <i v-if="!loading" class="material-icons" aria-hidden="true"
            >arrow_forward</i
          >
        </button>

        <p v-if="signup" class="login__switch">
          {{ createMode ? t("login.haveAccount") : t("login.noAccount") }}
          <button type="button" @click="toggleMode">
            {{
              createMode ? t("login.loginInstead") : t("login.createAnAccount")
            }}
          </button>
        </p>
      </form>
    </section>
  </div>
</template>

<script setup lang="ts">
import { StatusError } from "@/api/utils";
import * as auth from "@/utils/auth";
import {
  name,
  logoURL,
  recaptcha,
  recaptchaKey,
  signup,
  version,
} from "@/utils/constants";
import { inject, onMounted, ref } from "vue";
import { useI18n } from "vue-i18n";
import { useRoute, useRouter } from "vue-router";

// Define refs
const createMode = ref<boolean>(false);
const error = ref<string>("");
const username = ref<string>("");
const password = ref<string>("");
const passwordConfirm = ref<string>("");
const showPassword = ref<boolean>(false);
const capsLock = ref<boolean>(false);
const loading = ref<boolean>(false);

const route = useRoute();
const router = useRouter();
const { t } = useI18n({});
// Define functions
const toggleMode = () => {
  createMode.value = !createMode.value;
  error.value = "";
};

const detectCapsLock = (event: KeyboardEvent) => {
  if (typeof event.getModifierState === "function") {
    capsLock.value = event.getModifierState("CapsLock");
  }
};

const $showError = inject<IToastError>("$showError")!;

const reason = route.query["logout-reason"] ?? null;

const submit = async (event: Event) => {
  event.preventDefault();
  event.stopPropagation();
  if (loading.value) return;

  const redirect = (route.query.redirect || "/files/") as string;

  let captcha = "";
  if (recaptcha) {
    captcha = window.grecaptcha.getResponse();

    if (captcha === "") {
      error.value = t("login.wrongCredentials");
      return;
    }
  }

  if (createMode.value) {
    if (password.value !== passwordConfirm.value) {
      error.value = t("login.passwordsDontMatch");
      return;
    }
  }

  error.value = "";
  loading.value = true;
  try {
    if (createMode.value) {
      await auth.signup(username.value, password.value);
    }

    await auth.login(username.value, password.value, captcha);
    router.push({ path: redirect });
  } catch (e: any) {
    // console.error(e);
    if (e instanceof StatusError) {
      if (e.status === 409) {
        error.value = t("login.usernameTaken");
      } else if (e.status === 403) {
        error.value = t("login.wrongCredentials");
      } else if (e.status === 429) {
        error.value = t("login.tooManyAttempts");
      } else if (e.status === 400) {
        const match = e.message.match(/minimum length is (\d+)/);
        if (match) {
          error.value = t("login.passwordTooShort", { min: match[1] });
        } else {
          error.value = e.message;
        }
      } else {
        $showError(e);
      }
    }
  } finally {
    loading.value = false;
  }
};

// Run hooks
onMounted(() => {
  if (!recaptcha) return;

  window.grecaptcha.ready(function () {
    window.grecaptcha.render("recaptcha", {
      sitekey: recaptchaKey,
    });
  });
});
</script>

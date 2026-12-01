<template>
  <div class="scm">
    <header-bar showMenu showLogo>
      <div class="header-title scm-title">
        <i class="material-icons">account_tree</i>
        <span>{{ repo?.name ?? t("scm.title") }}</span>
        <button
          v-if="st"
          class="scm-branch-chip"
          type="button"
          :title="t('scm.switchBranch')"
          @click="tab = 'branches'"
        >
          <i class="material-icons">{{
            st.detached ? "commit" : "alt_route"
          }}</i>
          {{ st.detached ? shortSha(st.head) : st.branch || "—" }}
        </button>
      </div>
      <template #actions>
        <action
          icon="cloud_sync"
          :label="t('scm.fetch')"
          @action="runNetwork('fetch')"
        />
        <action
          icon="cloud_download"
          :label="pullLabel"
          :counter="st?.behind"
          @action="runNetwork('pull')"
        />
        <action
          icon="cloud_upload"
          :label="pushLabel"
          :counter="st?.ahead"
          @action="runNetwork('push')"
        />
        <action
          v-if="repo?.scopePath"
          icon="folder_open"
          :label="t('scm.openFolder')"
          @action="openFolder()"
        />
        <action
          icon="refresh"
          :label="t('remoteFs.refresh')"
          @action="refresh"
        />
      </template>
    </header-bar>

    <div v-if="loadError" class="card scm-error">
      <div class="card-content">
        <p class="remotes-alert remotes-alert--error">
          <i class="material-icons">error</i><span>{{ loadError }}</span>
        </p>
        <router-link to="/settings/repositories" class="link">{{
          t("scm.repositories")
        }}</router-link>
      </div>
    </div>

    <template v-else-if="st && repo">
      <!-- Running / finished network job -->
      <div v-if="job" class="scm-job" :class="`scm-job--${job.status}`">
        <div class="scm-job__head">
          <span
            v-if="job.status === 'running'"
            class="scm-spinner"
            aria-hidden="true"
          ></span>
          <i v-else class="material-icons">{{
            job.status === "done"
              ? "check_circle"
              : job.status === "conflict"
                ? "call_split"
                : "error"
          }}</i>
          <strong>{{ t(`scm.job.${job.op}`) }}</strong>
          <span class="muted">{{ t(`scm.jobStatus.${job.status}`) }}</span>
          <span class="spacer"></span>
          <button
            v-if="job.status === 'running'"
            class="button button--flat"
            type="button"
            @click="cancelJob"
          >
            {{ t("buttons.cancel") }}
          </button>
          <button
            v-else
            class="action"
            type="button"
            :aria-label="t('buttons.close')"
            @click="job = null"
          >
            <i class="material-icons">close</i>
          </button>
        </div>
        <pre v-if="job.error || job.output" class="scm-job__out">{{
          job.error || job.output
        }}</pre>
      </div>

      <!-- Merge / rebase in progress -->
      <div v-if="st.state" class="scm-banner" role="alert">
        <i class="material-icons">call_split</i>
        <div>
          <strong>{{ t(`scm.state.${st.state}`) }}</strong>
          <span class="muted">{{
            st.conflicted.length
              ? t("scm.conflictsLeft", { n: st.conflicted.length })
              : t("scm.readyToContinue")
          }}</span>
        </div>
        <span class="spacer"></span>
        <button
          class="button button--flat"
          type="button"
          @click="sequence('abort')"
        >
          {{ t("scm.abort") }}
        </button>
        <button
          class="button"
          type="button"
          :disabled="st.conflicted.length > 0"
          @click="sequence('continue')"
        >
          {{ t("scm.continue") }}
        </button>
      </div>

      <div class="scm-layout" :class="{ 'scm-layout--detail': viewer }">
        <aside class="scm-side card">
          <div class="scm-tabs" role="tablist">
            <button
              v-for="tb in tabs"
              :key="tb.id"
              type="button"
              role="tab"
              :aria-selected="tab === tb.id"
              :class="{ active: tab === tb.id }"
              @click="tab = tb.id"
            >
              <i class="material-icons">{{ tb.icon }}</i>
              <span>{{ tb.label }}</span>
              <span v-if="tb.count" class="scm-count">{{ tb.count }}</span>
            </button>
          </div>

          <!-- ───────────── Changes ───────────── -->
          <div v-if="tab === 'changes'" class="scm-pane">
            <div class="scm-commit">
              <textarea
                ref="messageBox"
                v-model="message"
                class="input input--block scm-commit__msg"
                rows="3"
                :placeholder="
                  t('scm.messagePlaceholder', {
                    branch: st.branch || shortSha(st.head),
                  })
                "
                @keydown.ctrl.enter.prevent="doCommit(false)"
                @keydown.meta.enter.prevent="doCommit(false)"
              ></textarea>
              <div class="scm-commit__row">
                <label class="scm-check">
                  <input v-model="amend" type="checkbox" />
                  {{ t("scm.amend") }}
                </label>
                <span class="spacer"></span>
                <button
                  class="button button--flat"
                  type="button"
                  :disabled="busy || !message.trim()"
                  :title="t('scm.commitPushHint')"
                  @click="doCommit(true)"
                >
                  {{ t("scm.commitPush") }}
                </button>
                <button
                  class="button"
                  type="button"
                  :disabled="busy || !message.trim()"
                  @click="doCommit(false)"
                >
                  <i class="material-icons">check</i>{{ t("scm.commit") }}
                </button>
              </div>
            </div>

            <p v-if="st.truncated" class="scm-hint scm-hint--warn">
              <i class="material-icons">warning</i
              >{{ t("scm.statusTruncated") }}
            </p>

            <section v-if="st.conflicted.length" class="scm-group">
              <div class="scm-group__head">
                <span>{{ t("scm.conflicts") }}</span>
                <span class="scm-count scm-count--danger">{{
                  st.conflicted.length
                }}</span>
              </div>
              <div
                v-for="c in st.conflicted"
                :key="'u' + c.path"
                class="scm-file"
                :class="{ active: isSel('conflict', c.path) }"
                @click="openDiff(c, 'conflict')"
              >
                <span class="scm-code code-U">!</span>
                <span class="scm-file__name">{{ split(c.path).name }}</span>
                <span class="scm-file__dir">{{ split(c.path).dir }}</span>
                <span class="scm-file__acts" @click.stop>
                  <button
                    class="action"
                    type="button"
                    :title="oursLabel"
                    @click="resolve(c, 'ours')"
                  >
                    <i class="material-icons">first_page</i>
                  </button>
                  <button
                    class="action"
                    type="button"
                    :title="theirsLabel"
                    @click="resolve(c, 'theirs')"
                  >
                    <i class="material-icons">last_page</i>
                  </button>
                  <button
                    v-if="repo.scopePath"
                    class="action"
                    type="button"
                    :title="t('scm.openFile')"
                    @click="openFile(c.path)"
                  >
                    <i class="material-icons">edit_note</i>
                  </button>
                  <button
                    class="action"
                    type="button"
                    :title="t('scm.markResolved')"
                    @click="resolve(c, 'mark')"
                  >
                    <i class="material-icons">done</i>
                  </button>
                </span>
              </div>
            </section>

            <section v-if="st.staged.length" class="scm-group">
              <div class="scm-group__head">
                <span>{{ t("scm.staged") }}</span>
                <span class="scm-count">{{ st.staged.length }}</span>
                <span class="spacer"></span>
                <button
                  class="action"
                  type="button"
                  :title="t('scm.unstageAll')"
                  @click="unstage([], true)"
                >
                  <i class="material-icons">remove</i>
                </button>
              </div>
              <div
                v-for="c in st.staged"
                :key="'s' + c.path"
                class="scm-file"
                :class="{ active: isSel('staged', c.path) }"
                @click="openDiff(c, 'staged')"
              >
                <span class="scm-code" :class="`code-${c.code}`">{{
                  c.code
                }}</span>
                <span class="scm-file__name">{{ split(c.path).name }}</span>
                <span class="scm-file__dir">{{
                  c.origPath ? `← ${c.origPath}` : split(c.path).dir
                }}</span>
                <span class="scm-file__acts" @click.stop>
                  <button
                    v-if="repo.scopePath && c.code !== 'D'"
                    class="action"
                    type="button"
                    :title="t('scm.openFile')"
                    @click="openFile(c.path)"
                  >
                    <i class="material-icons">open_in_new</i>
                  </button>
                  <button
                    class="action"
                    type="button"
                    :title="t('scm.unstage')"
                    @click="unstage([c.path])"
                  >
                    <i class="material-icons">remove</i>
                  </button>
                </span>
              </div>
            </section>

            <section class="scm-group">
              <div class="scm-group__head">
                <span>{{ t("scm.changes") }}</span>
                <span class="scm-count">{{ changes.length }}</span>
                <span class="spacer"></span>
                <template v-if="changes.length">
                  <button
                    class="action"
                    type="button"
                    :title="t('scm.stashAll')"
                    @click="quickStash"
                  >
                    <i class="material-icons">inventory_2</i>
                  </button>
                  <button
                    class="action action--danger"
                    type="button"
                    :title="t('scm.discardAll')"
                    @click="discard(changes.map((c) => c.path))"
                  >
                    <i class="material-icons">undo</i>
                  </button>
                  <button
                    class="action"
                    type="button"
                    :title="t('scm.stageAll')"
                    @click="stage([], true)"
                  >
                    <i class="material-icons">add</i>
                  </button>
                </template>
              </div>
              <p v-if="!changes.length && !st.staged.length" class="scm-empty">
                <i class="material-icons">check_circle</i>{{ t("scm.clean") }}
              </p>
              <div
                v-for="c in changes"
                :key="'w' + c.path"
                class="scm-file"
                :class="{
                  active: isSel(
                    c.code === '?' ? 'untracked' : 'unstaged',
                    c.path
                  ),
                }"
                @click="openDiff(c, c.code === '?' ? 'untracked' : 'unstaged')"
              >
                <span
                  class="scm-code"
                  :class="`code-${c.code === '?' ? 'N' : c.code}`"
                  >{{ c.code === "?" ? "U" : c.code }}</span
                >
                <span class="scm-file__name">{{ split(c.path).name }}</span>
                <span class="scm-file__dir">{{ split(c.path).dir }}</span>
                <span class="scm-file__acts" @click.stop>
                  <button
                    v-if="repo.scopePath && c.code !== 'D'"
                    class="action"
                    type="button"
                    :title="t('scm.openFile')"
                    @click="openFile(c.path)"
                  >
                    <i class="material-icons">open_in_new</i>
                  </button>
                  <button
                    class="action action--danger"
                    type="button"
                    :title="t('scm.discard')"
                    @click="discard([c.path])"
                  >
                    <i class="material-icons">undo</i>
                  </button>
                  <button
                    class="action"
                    type="button"
                    :title="t('scm.stage')"
                    @click="stage([c.path])"
                  >
                    <i class="material-icons">add</i>
                  </button>
                </span>
              </div>
            </section>
          </div>

          <!-- ───────────── History ───────────── -->
          <div v-else-if="tab === 'history'" class="scm-pane scm-pane--flush">
            <div class="scm-toolbar">
              <label class="scm-check">
                <input
                  v-model="allBranches"
                  type="checkbox"
                  @change="loadLog(true)"
                />
                {{ t("scm.allBranches") }}
              </label>
              <span v-if="historyPath" class="chip">
                <i class="material-icons">description</i>{{ historyPath }}
                <button
                  class="action"
                  type="button"
                  :aria-label="t('buttons.close')"
                  @click="setHistoryPath('')"
                >
                  <i class="material-icons">close</i>
                </button>
              </span>
            </div>
            <p v-if="!commits.length" class="scm-empty">
              <i class="material-icons">history</i>{{ t("scm.noCommits") }}
            </p>
            <div class="scm-history">
              <div
                v-for="(c, i) in commits"
                :key="c.sha"
                class="scm-commit-row"
                :class="{
                  active:
                    viewer?.kind === 'commit' && viewer.detail?.sha === c.sha,
                }"
                @click="openCommit(c.sha)"
              >
                <svg
                  v-if="graph[i]"
                  class="scm-graph"
                  :width="graph[i].lanes * LANE_W"
                  :height="ROW_H"
                  aria-hidden="true"
                >
                  <line
                    v-for="(s, k) in graph[i].segments"
                    :key="k"
                    :x1="s.x1"
                    :y1="s.y1"
                    :x2="s.x2"
                    :y2="s.y2"
                    :class="`lane-${s.color}`"
                  />
                  <circle
                    :cx="graph[i].col * LANE_W + LANE_W / 2"
                    :cy="ROW_H / 2"
                    :r="graph[i].merge ? 3 : 4"
                    class="scm-graph__node"
                    :class="{ head: c.sha === st.head }"
                  />
                </svg>
                <div class="scm-commit-row__body">
                  <div class="scm-commit-row__subject">
                    <span
                      v-for="r in c.refs"
                      :key="r"
                      class="scm-ref"
                      :class="refClass(r)"
                      >{{ r.replace("HEAD -> ", "") }}</span
                    >
                    {{ c.subject }}
                  </div>
                  <div class="scm-commit-row__meta">
                    <span>{{ c.author }}</span>
                    <span :title="fullDate(c.date)">{{ relTime(c.date) }}</span>
                    <code>{{ shortSha(c.sha) }}</code>
                  </div>
                </div>
              </div>
            </div>
            <button
              v-if="moreCommits"
              class="button button--flat scm-more"
              type="button"
              @click="loadLog(false)"
            >
              {{ t("scm.loadMore") }}
            </button>
          </div>

          <!-- ───────────── Branches ───────────── -->
          <div v-else-if="tab === 'branches'" class="scm-pane">
            <form class="scm-newbranch" @submit.prevent="createBranch">
              <input
                v-model.trim="newBranch"
                class="input input--block"
                :placeholder="t('scm.newBranchPlaceholder')"
                maxlength="200"
              />
              <select
                v-model="newBranchFrom"
                class="input"
                :title="t('scm.from')"
              >
                <option value="">{{ t("scm.fromCurrent") }}</option>
                <option v-for="b in branchList" :key="b.name" :value="b.name">
                  {{ b.name }}
                </option>
              </select>
              <button
                class="button"
                type="submit"
                :disabled="!newBranch || busy"
              >
                <i class="material-icons">add</i>{{ t("scm.createSwitch") }}
              </button>
            </form>

            <input
              v-model="branchFilter"
              class="input input--block scm-filter"
              :placeholder="t('scm.filterBranches')"
            />

            <section class="scm-group">
              <div class="scm-group__head">
                <span>{{ t("scm.localBranches") }}</span>
                <span class="scm-count">{{ localBranches.length }}</span>
              </div>
              <div
                v-for="b in localBranches"
                :key="b.name"
                class="scm-branch"
                :class="{ current: b.current }"
              >
                <i class="material-icons">{{
                  b.current ? "check" : "alt_route"
                }}</i>
                <div class="scm-branch__main">
                  <span class="scm-branch__name">{{ b.name }}</span>
                  <span class="scm-branch__meta">
                    <template v-if="b.upstream">
                      {{ b.upstream }}
                      <span v-if="b.gone" class="text-danger"
                        >· {{ t("scm.gone") }}</span
                      >
                      <span v-if="b.ahead">· ↑{{ b.ahead }}</span>
                      <span v-if="b.behind">· ↓{{ b.behind }}</span>
                    </template>
                    <template v-else>{{ t("scm.notPublished") }}</template>
                    · {{ relTime(b.date) }}
                  </span>
                </div>
                <span
                  v-if="!b.current"
                  class="scm-file__acts scm-file__acts--show"
                >
                  <button
                    class="action"
                    type="button"
                    :title="t('scm.switchTo')"
                    @click="switchTo(b.name)"
                  >
                    <i class="material-icons">login</i>
                  </button>
                  <button
                    class="action"
                    type="button"
                    :title="t('scm.mergeInto', { branch: st.branch })"
                    @click="mergeBranch(b.name, false)"
                  >
                    <i class="material-icons">merge</i>
                  </button>
                  <button
                    class="action"
                    type="button"
                    :title="t('scm.rebaseOnto', { branch: b.name })"
                    @click="mergeBranch(b.name, true)"
                  >
                    <i class="material-icons">low_priority</i>
                  </button>
                  <button
                    class="action action--danger"
                    type="button"
                    :title="t('buttons.delete')"
                    @click="deleteBranch(b)"
                  >
                    <i class="material-icons">delete</i>
                  </button>
                </span>
              </div>
            </section>

            <section v-if="remoteBranches.length" class="scm-group">
              <div class="scm-group__head">
                <span>{{ t("scm.remoteBranches") }}</span>
                <span class="scm-count">{{ remoteBranches.length }}</span>
              </div>
              <div v-for="b in remoteBranches" :key="b.name" class="scm-branch">
                <i class="material-icons">cloud</i>
                <div class="scm-branch__main">
                  <span class="scm-branch__name">{{ b.name }}</span>
                  <span class="scm-branch__meta"
                    >{{ b.subject }} · {{ relTime(b.date) }}</span
                  >
                </div>
                <span class="scm-file__acts scm-file__acts--show">
                  <button
                    class="action"
                    type="button"
                    :title="t('scm.checkoutRemote')"
                    @click="switchTo(b.name)"
                  >
                    <i class="material-icons">login</i>
                  </button>
                  <button
                    class="action"
                    type="button"
                    :title="t('scm.mergeInto', { branch: st.branch })"
                    @click="mergeBranch(b.name, false)"
                  >
                    <i class="material-icons">merge</i>
                  </button>
                </span>
              </div>
            </section>
          </div>

          <!-- ───────────── Stash ───────────── -->
          <div v-else class="scm-pane">
            <form class="scm-newbranch" @submit.prevent="stashPush">
              <input
                v-model.trim="stashMessage"
                class="input input--block"
                :placeholder="t('scm.stashMessage')"
                maxlength="200"
              />
              <button class="button" type="submit" :disabled="busy">
                <i class="material-icons">inventory_2</i>{{ t("scm.stash") }}
              </button>
            </form>
            <label class="scm-check scm-check--pad">
              <input v-model="stashUntracked" type="checkbox" />
              {{ t("scm.includeUntracked") }}
            </label>
            <p v-if="!stashList.length" class="scm-empty">
              <i class="material-icons">inventory_2</i>{{ t("scm.noStash") }}
            </p>
            <div
              v-for="s in stashList"
              :key="s.sha"
              class="scm-branch"
              :class="{
                current: viewer?.kind === 'stash' && viewer.stash === s.index,
              }"
              @click="openStash(s.index)"
            >
              <i class="material-icons">inventory_2</i>
              <div class="scm-branch__main">
                <span class="scm-branch__name">{{ s.message }}</span>
                <span class="scm-branch__meta"
                  >stash@{{ "{" + s.index + "}" }} · {{ relTime(s.date) }}</span
                >
              </div>
              <span class="scm-file__acts scm-file__acts--show" @click.stop>
                <button
                  class="action"
                  type="button"
                  :title="t('scm.stashApply')"
                  @click="stashAction(s.index, 'apply')"
                >
                  <i class="material-icons">unarchive</i>
                </button>
                <button
                  class="action"
                  type="button"
                  :title="t('scm.stashPop')"
                  @click="stashAction(s.index, 'pop')"
                >
                  <i class="material-icons">move_up</i>
                </button>
                <button
                  class="action action--danger"
                  type="button"
                  :title="t('scm.stashDrop')"
                  @click="stashAction(s.index, 'drop')"
                >
                  <i class="material-icons">delete</i>
                </button>
              </span>
            </div>
          </div>
        </aside>

        <!-- ───────────── Viewer ───────────── -->
        <section class="scm-main card">
          <div v-if="!viewer" class="scm-placeholder">
            <i class="material-icons">difference</i>
            <p>{{ t("scm.selectSomething") }}</p>
            <p class="small muted">
              <span v-if="st.remoteUrl">{{ st.remoteUrl }}</span>
              <span v-else>{{ t("scm.noRemote") }}</span>
            </p>
          </div>

          <template v-else>
            <div class="scm-main__head">
              <button
                class="action scm-back"
                type="button"
                :aria-label="t('buttons.close')"
                @click="viewer = null"
              >
                <i class="material-icons">arrow_back</i>
              </button>
              <div class="scm-main__title">
                <strong>{{ viewerTitle }}</strong>
                <span class="muted small">{{ viewerSub }}</span>
              </div>
              <span class="spacer"></span>
              <template v-if="viewerFile">
                <button
                  class="button button--flat"
                  type="button"
                  @click="openBlame(viewerFile)"
                >
                  <i class="material-icons">person_search</i
                  >{{ t("scm.blame") }}
                </button>
                <button
                  class="button button--flat"
                  type="button"
                  @click="setHistoryPath(viewerFile)"
                >
                  <i class="material-icons">history</i
                  >{{ t("scm.fileHistory") }}
                </button>
                <button
                  v-if="repo.scopePath"
                  class="button button--flat"
                  type="button"
                  @click="openFile(viewerFile)"
                >
                  <i class="material-icons">open_in_new</i
                  >{{ t("scm.openFile") }}
                </button>
              </template>
            </div>

            <!-- commit detail -->
            <div
              v-if="viewer.kind === 'commit' && viewer.detail"
              class="scm-commit-detail"
            >
              <p class="scm-commit-detail__msg">{{ viewer.detail.subject }}</p>
              <pre v-if="viewer.detail.body" class="scm-commit-detail__body">{{
                viewer.detail.body
              }}</pre>
              <div class="scm-commit-detail__meta">
                <span
                  ><i class="material-icons">person</i
                  >{{ viewer.detail.author }} &lt;{{
                    viewer.detail.email
                  }}&gt;</span
                >
                <span
                  ><i class="material-icons">schedule</i
                  >{{ fullDate(viewer.detail.date) }}</span
                >
                <span
                  ><i class="material-icons">tag</i
                  ><code>{{ viewer.detail.sha }}</code></span
                >
              </div>
              <div class="scm-commit-detail__files">
                <div
                  v-for="f in viewer.detail.files"
                  :key="f.path"
                  class="scm-file"
                  :class="{ active: viewer.file === f.path }"
                  @click="openCommitFile(f.path)"
                >
                  <span class="scm-code" :class="`code-${f.code}`">{{
                    f.code
                  }}</span>
                  <span class="scm-file__name">{{ split(f.path).name }}</span>
                  <span class="scm-file__dir">{{
                    f.origPath ? `← ${f.origPath}` : split(f.path).dir
                  }}</span>
                </div>
              </div>
            </div>

            <!-- blame -->
            <div
              v-if="viewer.kind === 'blame' && viewer.blame"
              class="scm-blame"
            >
              <table>
                <tbody>
                  <tr
                    v-for="l in viewer.blame.lines"
                    :key="l.line"
                    :class="{ first: isBlameStart(l.line) }"
                  >
                    <td class="scm-blame__who" :title="blameTitle(l.sha)">
                      <template v-if="isBlameStart(l.line)">
                        <span class="scm-blame__author">{{
                          blameAuthor(l.sha)
                        }}</span>
                        <span class="muted">{{ blameWhen(l.sha) }}</span>
                      </template>
                    </td>
                    <td class="ln">{{ l.line }}</td>
                    <td class="code">{{ l.text }}</td>
                  </tr>
                </tbody>
              </table>
            </div>

            <div v-if="loadingViewer" class="scm-placeholder">
              <span class="scm-spinner"></span>
            </div>
            <diff-view v-else-if="viewer.diff" :diff="viewer.diff" />
          </template>
        </section>
      </div>
    </template>
  </div>
</template>

<script setup lang="ts">
import {
  computed,
  inject,
  nextTick,
  onBeforeUnmount,
  onMounted,
  ref,
  watch,
} from "vue";
import { useI18n } from "vue-i18n";
import { useRoute, useRouter } from "vue-router";
import { scm as api } from "@/api";
import Action from "@/components/header/Action.vue";
import HeaderBar from "@/components/header/HeaderBar.vue";
import DiffView from "@/components/scm/DiffView.vue";
import { layoutGraph, LANE_W, ROW_H } from "@/utils/gitGraph";
import {
  errorMessage,
  fullDate,
  relTime,
  shortSha,
  splitPath as split,
} from "@/utils/scm";

type Tab = "changes" | "history" | "branches" | "stash";
type DiffKind = "staged" | "unstaged" | "untracked" | "conflict";
interface Viewer {
  kind: "diff" | "commit" | "blame" | "stash";
  diffKind?: DiffKind;
  path?: string;
  detail?: ScmCommitDetail;
  file?: string;
  blame?: ScmBlame;
  stash?: number;
  diff?: ScmDiff;
}

const { t } = useI18n();
const route = useRoute();
const router = useRouter();
const $showError = inject<IToastError>("$showError")!;
const $showSuccess = inject<IToastSuccess>("$showSuccess")!;

const id = computed(() => Number(route.params.id));
const repo = ref<ScmRepo | null>(null);
const st = ref<ScmWorkingStatus | null>(null);
const loadError = ref("");
const busy = ref(false);
const tab = ref<Tab>("changes");
const message = ref("");
const amend = ref(false);
const messageBox = ref<HTMLTextAreaElement | null>(null);
const viewer = ref<Viewer | null>(null);
const loadingViewer = ref(false);
const job = ref<ScmJob | null>(null);

const commits = ref<ScmCommit[]>([]);
const moreCommits = ref(false);
const allBranches = ref(true);
const historyPath = ref("");
const graph = computed(() =>
  historyPath.value ? [] : layoutGraph(commits.value)
);

const branchList = ref<ScmBranch[]>([]);
const branchFilter = ref("");
const newBranch = ref("");
const newBranchFrom = ref("");
const stashList = ref<ScmStash[]>([]);
const stashMessage = ref("");
const stashUntracked = ref(true);

const changes = computed(() =>
  st.value ? [...st.value.unstaged, ...st.value.untracked] : []
);

const tabs = computed(() => [
  {
    id: "changes" as Tab,
    icon: "difference",
    label: t("scm.changes"),
    count:
      changes.value.length +
      (st.value?.staged.length ?? 0) +
      (st.value?.conflicted.length ?? 0),
  },
  { id: "history" as Tab, icon: "history", label: t("scm.history"), count: 0 },
  {
    id: "branches" as Tab,
    icon: "alt_route",
    label: t("scm.branches"),
    count: 0,
  },
  {
    id: "stash" as Tab,
    icon: "inventory_2",
    label: t("scm.stashTab"),
    count: st.value?.stashes ?? 0,
  },
]);

const filtered = (remote: boolean) =>
  branchList.value.filter(
    (b) =>
      b.remote === remote &&
      b.name.toLowerCase().includes(branchFilter.value.toLowerCase())
  );
const localBranches = computed(() => filtered(false));
const remoteBranches = computed(() => filtered(true));

const pullLabel = computed(
  () => t("scm.pull") + (st.value?.behind ? ` ↓${st.value.behind}` : "")
);
const pushLabel = computed(
  () => t("scm.push") + (st.value?.ahead ? ` ↑${st.value.ahead}` : "")
);
// During a rebase git's "ours" is the branch being rebased onto.
const oursLabel = computed(() =>
  st.value?.state === "rebasing" ? t("scm.takeUpstream") : t("scm.takeOurs")
);
const theirsLabel = computed(() =>
  st.value?.state === "rebasing" ? t("scm.takeMine") : t("scm.takeTheirs")
);

// ── loading ─────────────────────────────────────────────────
const fail = (e: unknown) => $showError(new Error(errorMessage(e)));

const loadStatus = async () => {
  const res = await api.workingStatus(id.value);
  repo.value = res.repo;
  st.value = res.status;
};

const loadLog = async (reset: boolean) => {
  const skip = reset ? 0 : commits.value.length;
  const res = await api.log(id.value, {
    skip,
    limit: 150,
    all: allBranches.value && !historyPath.value,
    path: historyPath.value || undefined,
  });
  commits.value = reset ? res.commits : [...commits.value, ...res.commits];
  moreCommits.value = res.more;
};

const loadBranches = async () => {
  branchList.value = await api.branches(id.value);
};
const loadStash = async () => {
  stashList.value = await api.stashes(id.value);
};

const loadTab = async () => {
  if (tab.value === "history") await loadLog(true);
  else if (tab.value === "branches") await loadBranches();
  else if (tab.value === "stash") await loadStash();
};

const refresh = async () => {
  try {
    loadError.value = "";
    await loadStatus();
    await loadTab();
    await refreshViewer();
  } catch (e) {
    loadError.value = errorMessage(e);
  }
};

watch(tab, () => loadTab().catch(fail));
watch(id, () => {
  viewer.value = null;
  job.value = null;
  refresh();
});

const onFocus = () => {
  if (!busy.value && job.value?.status !== "running")
    loadStatus().catch(() => {});
};

onMounted(async () => {
  await refresh();
  window.addEventListener("focus", onFocus);
  // A clone started from settings: follow its job.
  const j = route.query.job;
  if (typeof j === "string" && /^[0-9a-f]{24}$/.test(j)) followJob(j);
});
onBeforeUnmount(() => window.removeEventListener("focus", onFocus));

// ── helpers ─────────────────────────────────────────────────
const run = async (fn: () => Promise<unknown>, ok?: string) => {
  if (busy.value) return false;
  busy.value = true;
  try {
    await fn();
    if (ok) $showSuccess(ok);
    return true;
  } catch (e) {
    fail(e);
    return false;
  } finally {
    busy.value = false;
    await refresh();
  }
};

const isSel = (kind: DiffKind, p: string) =>
  viewer.value?.kind === "diff" &&
  viewer.value.diffKind === kind &&
  viewer.value.path === p;

const viewerFile = computed(() => {
  const v = viewer.value;
  if (!v) return "";
  if (v.kind === "diff") return v.path ?? "";
  if (v.kind === "commit") return v.file ?? "";
  if (v.kind === "blame") return v.path ?? "";
  return "";
});

const viewerTitle = computed(() => {
  const v = viewer.value;
  if (!v) return "";
  if (v.kind === "commit")
    return v.file ? split(v.file).name : shortSha(v.detail?.sha ?? "");
  if (v.kind === "stash") return `stash@{${v.stash}}`;
  return split(v.path ?? "").name;
});

const viewerSub = computed(() => {
  const v = viewer.value;
  if (!v) return "";
  if (v.kind === "diff") return t(`scm.diffKind.${v.diffKind}`);
  if (v.kind === "blame") return t("scm.blame");
  if (v.kind === "commit") return v.detail?.subject ?? "";
  return stashList.value.find((s) => s.index === v.stash)?.message ?? "";
});

const showViewer = async (v: Viewer, load: () => Promise<void>) => {
  viewer.value = v;
  loadingViewer.value = true;
  try {
    await load();
  } catch (e) {
    fail(e);
  } finally {
    loadingViewer.value = false;
  }
};

const openDiff = (c: ScmChange, kind: DiffKind) =>
  showViewer({ kind: "diff", diffKind: kind, path: c.path }, async () => {
    const d = await api.diff(id.value, c.path, {
      staged: kind === "staged",
      untracked: kind === "untracked",
      orig: c.origPath,
    });
    if (viewer.value?.path === c.path) viewer.value.diff = d;
  });

const openCommit = (sha: string) =>
  showViewer({ kind: "commit" }, async () => {
    const detail = await api.show(id.value, sha);
    if (viewer.value?.kind === "commit") viewer.value.detail = detail;
    // Coming from a file history: open that file's change directly.
    if (
      historyPath.value &&
      detail.files.some((f) => f.path === historyPath.value)
    ) {
      await openCommitFile(historyPath.value);
    }
  });

const openCommitFile = async (p: string) => {
  const v = viewer.value;
  if (!v?.detail) return;
  v.file = p;
  loadingViewer.value = true;
  try {
    v.diff = await api.commitDiff(id.value, v.detail.sha, p);
  } catch (e) {
    fail(e);
  } finally {
    loadingViewer.value = false;
  }
};

const openBlame = (p: string) =>
  showViewer({ kind: "blame", path: p }, async () => {
    const b = await api.blame(id.value, p);
    if (viewer.value?.kind === "blame") viewer.value.blame = b;
  });

const openStash = (n: number) =>
  showViewer({ kind: "stash", stash: n }, async () => {
    const d = await api.stashShow(id.value, n);
    if (viewer.value?.kind === "stash") viewer.value.diff = d;
  });

/** Re-fetches the open diff after the working tree changed. */
const refreshViewer = async () => {
  const v = viewer.value;
  if (!v || v.kind !== "diff" || !st.value || !v.path) return;
  const lists: Record<DiffKind, ScmChange[]> = {
    staged: st.value.staged,
    unstaged: st.value.unstaged,
    untracked: st.value.untracked,
    conflict: st.value.conflicted,
  };
  const c = lists[v.diffKind!].find((x) => x.path === v.path);
  if (!c) {
    viewer.value = null;
    return;
  }
  try {
    v.diff = await api.diff(id.value, c.path, {
      staged: v.diffKind === "staged",
      untracked: v.diffKind === "untracked",
      orig: c.origPath,
    });
  } catch {
    /* keep the old diff */
  }
};

const setHistoryPath = (p: string) => {
  historyPath.value = p;
  tab.value = "history";
  loadLog(true).catch(fail);
};

// blame grouping
const blameLines = computed(() =>
  viewer.value?.kind === "blame" ? (viewer.value.blame?.lines ?? []) : []
);
const isBlameStart = (line: number) =>
  line === 1 ||
  blameLines.value[line - 2]?.sha !== blameLines.value[line - 1]?.sha;
const blameInfo = (sha: string) => viewer.value?.blame?.commits[sha];
const blameAuthor = (sha: string) =>
  /^0+$/.test(sha) ? t("scm.uncommitted") : (blameInfo(sha)?.author ?? "");
const blameWhen = (sha: string) => relTime(blameInfo(sha)?.date ?? 0);
const blameTitle = (sha: string) => {
  const c = blameInfo(sha);
  return c ? `${shortSha(sha)} · ${c.summary} · ${fullDate(c.date)}` : "";
};

const refClass = (r: string) =>
  r.startsWith("HEAD")
    ? "head"
    : r.startsWith("tag: ")
      ? "tag"
      : r.includes("/")
        ? "remote"
        : "local";

// ── working tree actions ───────────────────────────────────
const stage = (paths: string[], all = false) =>
  run(() => api.stage(id.value, paths, all));
const unstage = (paths: string[], all = false) =>
  run(() => api.unstage(id.value, paths, all));

const discard = (paths: string[]) => {
  if (!paths.length) return;
  const msg =
    paths.length === 1
      ? t("scm.confirmDiscardOne", { name: paths[0] })
      : t("scm.confirmDiscardMany", { n: paths.length });
  if (!window.confirm(msg)) return;
  run(() => api.discard(id.value, paths), t("scm.discarded"));
};

const doCommit = async (push: boolean) => {
  if (!st.value || !message.value.trim()) return;
  let stageAll = false;
  if (!st.value.staged.length && !amend.value) {
    if (!changes.value.length) {
      $showError(new Error(t("scm.nothingToCommit")));
      return;
    }
    if (!window.confirm(t("scm.confirmStageAll"))) return;
    stageAll = true;
  }
  const ok = await run(
    () => api.commit(id.value, message.value, { amend: amend.value, stageAll }),
    t("scm.committed")
  );
  if (ok) {
    message.value = "";
    amend.value = false;
    if (push) await runNetwork("push");
  }
};

watch(amend, async (on) => {
  // Amending starts from the last commit message, like VS Code.
  if (on && !message.value.trim() && st.value && !st.value.initial) {
    try {
      const d = await api.show(id.value, st.value.head);
      message.value = d.body ? `${d.subject}\n\n${d.body}` : d.subject;
      await nextTick();
      messageBox.value?.focus();
    } catch {
      /* ignore */
    }
  }
});

const resolve = async (c: ScmChange, take: "ours" | "theirs" | "mark") => {
  try {
    await api.resolve(id.value, c.path, take);
    $showSuccess(t("scm.resolved", { name: split(c.path).name }));
  } catch (e) {
    if (take === "mark" && errorMessage(e).includes("conflict markers")) {
      if (window.confirm(t("scm.confirmMarkers"))) {
        await run(() => api.resolve(id.value, c.path, "mark", true));
      }
    } else fail(e);
  }
  await refresh();
};

const sequence = (action: "continue" | "abort") => {
  if (action === "abort" && !window.confirm(t("scm.confirmAbort"))) return;
  run(
    () => api.sequence(id.value, action),
    action === "continue" ? t("scm.continued") : t("scm.aborted")
  );
};

// ── branches ───────────────────────────────────────────────
const createBranch = async () => {
  const name = newBranch.value;
  if (
    await run(
      () => api.createBranch(id.value, name, newBranchFrom.value, true),
      t("scm.switchedTo", { branch: name })
    )
  ) {
    newBranch.value = "";
    newBranchFrom.value = "";
  }
};

const switchTo = async (name: string) => {
  busy.value = true;
  try {
    await api.switchBranch(id.value, name);
    // A remote branch "origin/x" is checked out as the local branch "x".
    const remote = branchList.value.find((b) => b.name === name)?.remote;
    $showSuccess(
      t("scm.switchedTo", {
        branch: remote ? name.split("/").slice(1).join("/") : name,
      })
    );
  } catch (e) {
    const msg = errorMessage(e);
    if (
      /overwritten|commit your changes or stash/i.test(msg) &&
      window.confirm(t("scm.confirmStashSwitch"))
    ) {
      try {
        await api.switchBranch(id.value, name, true);
        $showSuccess(t("scm.stashedSwitched", { branch: name }));
      } catch (e2) {
        fail(e2);
      }
    } else fail(e);
  } finally {
    busy.value = false;
    await refresh();
  }
};

const mergeBranch = async (name: string, rebase: boolean) => {
  const q = rebase
    ? t("scm.confirmRebase", { current: st.value?.branch, onto: name })
    : t("scm.confirmMerge", { branch: name, current: st.value?.branch });
  if (!window.confirm(q)) return;
  busy.value = true;
  try {
    const res = await api.merge(id.value, name, rebase);
    if (res.conflict) {
      $showError(new Error(t("scm.mergeConflicts")));
      tab.value = "changes";
    } else
      $showSuccess(
        rebase ? t("scm.rebased") : t("scm.merged", { branch: name })
      );
  } catch (e) {
    fail(e);
  } finally {
    busy.value = false;
    await refresh();
  }
};

const deleteBranch = async (b: ScmBranch) => {
  if (!window.confirm(t("scm.confirmDeleteBranch", { branch: b.name }))) return;
  try {
    await api.deleteBranch(id.value, b.name, false);
    $showSuccess(t("scm.branchDeleted", { branch: b.name }));
  } catch (e) {
    const msg = errorMessage(e);
    if (
      /not fully merged/i.test(msg) &&
      window.confirm(t("scm.confirmForceDelete", { branch: b.name }))
    ) {
      await run(
        () => api.deleteBranch(id.value, b.name, true),
        t("scm.branchDeleted", { branch: b.name })
      );
      return;
    }
    fail(e);
  }
  await refresh();
};

// ── stash ──────────────────────────────────────────────────
const stashPush = async () => {
  if (
    await run(
      () => api.stashPush(id.value, stashMessage.value, stashUntracked.value),
      t("scm.stashed")
    )
  ) {
    stashMessage.value = "";
  }
};
const quickStash = () =>
  run(() => api.stashPush(id.value, "", true), t("scm.stashed"));
const stashAction = (n: number, action: "apply" | "pop" | "drop") => {
  if (action === "drop" && !window.confirm(t("scm.confirmDropStash", { n })))
    return;
  if (viewer.value?.kind === "stash") viewer.value = null;
  run(() => api.stashAction(id.value, n, action), t(`scm.stashDone.${action}`));
};

// ── network ────────────────────────────────────────────────
const followJob = async (jobId: string) => {
  try {
    const done = await api.waitJob(jobId, (j) => (job.value = j));
    job.value = done;
    if (done.status === "done") {
      $showSuccess(t(`scm.jobOk.${done.op}`));
      if (!done.output)
        setTimeout(() => job.value?.id === done.id && (job.value = null), 4000);
    } else if (done.status === "conflict") {
      tab.value = "changes";
    }
  } catch (e) {
    fail(e);
  } finally {
    await refresh();
  }
};

const runNetwork = async (op: "fetch" | "pull" | "push") => {
  if (job.value?.status === "running") return;
  try {
    const j = await api.network(id.value, op);
    job.value = j;
    await followJob(j.id);
  } catch (e) {
    fail(e);
  }
};

const cancelJob = async () => {
  if (job.value) await api.cancelJob(job.value.id).catch(fail);
};

// ── navigation ─────────────────────────────────────────────
const filesURL = (p: string) =>
  "/files" +
  (repo.value?.scopePath ?? "").replace(/\/$/, "") +
  "/" +
  p.split("/").map(encodeURIComponent).join("/");
const openFile = (p: string) => router.push(filesURL(p));
const openFolder = () => router.push(filesURL("").replace(/\/$/, "") + "/");
</script>

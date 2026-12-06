<script setup lang="ts">
// RemotePolicy is the Remote setting on the settings page (RM-001..RM-003): the
// system default -- remote.access's global value -- and each account's own
// value and what it comes to. Taking Remote away revokes pairings at once
// (RM-002), so a change that can do that asks first and says afterwards how
// many it revoked. The paired devices are on the Remote page.
import { onMounted, ref } from 'vue'
import * as api from '../../api'
import type { Principal, RemoteAccess, RemoteDecision, RemoteUser } from '../../api'
import LoadMore from '../../components/LoadMore.vue'
import Notice from '../../components/Notice.vue'
import { ask } from '../../confirm'
import { msg, t } from '../../i18n'
import type { Deferred } from '../../i18n'
import { usePagedList } from '../../paging'
import { requestError, useRequestState } from '../../requestState'

const policy = ref<RemoteDecision | ''>('')
const users = ref<RemoteUser[]>([])
const busy = ref<string | null>(null)
const notice = ref<Deferred | string>('')
const noticeKind = ref<'ok' | 'error'>('ok')

const policyState = useRequestState()
const usersState = useRequestState()

const usersList = usePagedList(users, usersState.run, async (cursor) => {
  const body = await api.remoteUsers({ cursor })
  policy.value = body.default
  return { items: body.users, next: body.next_cursor }
}, (u) => u.principal.id)

function report(message: Deferred | string, kind: 'ok' | 'error' = 'ok') {
  notice.value = message
  noticeKind.value = kind
}

async function loadPolicy() {
  await policyState.run(async () => {
    policy.value = (await api.remotePolicy()).default
  })
}

const nameOf = (p: Principal) => p.display_name || p.subject || p.id

async function changeDefault(event: Event) {
  const select = event.target as HTMLSelectElement
  const next = select.value as RemoteDecision
  const current = policy.value
  if (busy.value || !current || next === current) {
    select.value = current
    return
  }
  busy.value = 'policy'
  let changed = false
  try {
    const confirmed = await ask({
      message: msg(next === 'deny' ? 'remoteDefaultToDeny' : 'remoteDefaultToAllow'),
      confirmLabel: msg(next === 'deny' ? 'remoteDeny' : 'remoteAllow'),
      danger: next === 'deny',
    })
    if (!confirmed) {
      select.value = current
      return
    }
    const body = await api.setRemotePolicy(next)
    policy.value = body.default
    report(body.default === 'deny' ? msg('remoteDefaultNowDeny', { count: body.revoked_pairings }) : msg('remoteDefaultNowAllow'))
    changed = true
  } catch (e) {
    select.value = current
    report(requestError(e), 'error')
  } finally {
    busy.value = null
  }
  // Every account that follows the default has a new result.
  if (changed) await usersList.load()
}

async function changeAccess(user: RemoteUser, event: Event) {
  const select = event.target as HTMLSelectElement
  const next = select.value as RemoteAccess
  if (busy.value || next === user.access) {
    select.value = user.access
    return
  }
  const name = nameOf(user.principal)
  const nextEffective = next === 'follow' ? policy.value : next
  busy.value = user.principal.id
  try {
    // Only a change that takes Remote away revokes anything (RM-002); that is
    // the one that asks.
    if (user.effective === 'allow' && nextEffective === 'deny' &&
      !(await ask({ message: msg('remoteAccessToDeny', { name }), confirmLabel: msg('remoteDeny'), danger: true }))) {
      select.value = user.access
      return
    }
    const body = await api.setUserRemoteAccess(user.principal.id, next)
    users.value = users.value.map((u) => u.principal.id === user.principal.id
      ? { ...u, access: body.access, effective: body.effective, source: body.access === 'follow' ? 'default' : 'account' }
      : u)
    report(msg('remoteAccessSaved', { name, count: body.revoked_pairings }))
  } catch (e) {
    select.value = user.access
    report(requestError(e), 'error')
  } finally {
    busy.value = null
  }
}

onMounted(() => void Promise.all([loadPolicy(), usersList.load()]))
</script>

<template>
  <Notice :message="notice" :kind="noticeKind" @dismiss="notice = ''" />
  <div class="sections">
    <section aria-labelledby="h-remote-default">
      <h3 id="h-remote-default">{{ t('remoteDefaultTitle') }}</h3>
      <p class="muted">{{ t('remoteDefaultHelp') }}</p>
      <Notice :message="policyState.error.value" kind="error" :retry="policyState.failed.value && !policyState.refreshing.value"
        @dismiss="policyState.error.value = ''" @retry="loadPolicy" />
      <p v-if="policyState.loading.value && !policy" class="empty">{{ t('loading') }}</p>
      <!-- for/id rather than a wrapping label: a select inside its label
           lends the chosen option to its own name. -->
      <div v-else-if="policy" class="field policy">
        <label class="field-label" for="remote-default">{{ t('remoteDefaultTitle') }}</label>
        <select id="remote-default" :value="policy" :disabled="!!busy" @change="changeDefault">
          <option value="allow">{{ t('remoteAllow') }}</option>
          <option value="deny">{{ t('remoteDeny') }}</option>
        </select>
      </div>
    </section>

    <section aria-labelledby="h-remote-users">
      <h3 id="h-remote-users">{{ t('remoteUsersTitle') }}</h3>
      <Notice :message="usersState.error.value" kind="error" :retry="usersState.failed.value && !usersState.refreshing.value"
        @dismiss="usersState.error.value = ''" @retry="usersList.load" />
      <p v-if="usersState.stale.value" class="muted text-sm" role="status">{{ t('uxStale') }}</p>
      <p v-if="usersState.loading.value" class="empty">{{ t('loading') }}</p>
      <template v-else-if="usersState.loaded.value">
        <p v-if="!users.length" class="empty">{{ t('remoteUsersNone') }}</p>
        <div v-else class="table-scroll table-scroll--bounded" tabindex="0" role="region" :aria-label="t('remoteUsersTitle')">
          <table class="table table--middle">
            <caption class="sr-only">{{ t('remoteUsersTitle') }}</caption>
            <thead>
              <tr>
                <th scope="col">{{ t('remoteColAccount') }}</th>
                <th scope="col">{{ t('remoteColSetting') }}</th>
                <th scope="col">{{ t('remoteColEffective') }}</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="u in users" :key="u.principal.id">
                <td>
                  {{ nameOf(u.principal) }}
                  <span class="cell-sub id" :title="api.identityTitleOf(u.principal)">{{ api.identityOf(u.principal) }}</span>
                </td>
                <td>
                  <select
                    :value="u.access"
                    :aria-label="t('remoteSettingFor', { name: nameOf(u.principal) })"
                    :disabled="!!busy"
                    :aria-busy="busy === u.principal.id"
                    @change="changeAccess(u, $event)"
                  >
                    <option value="follow">{{ t('remoteFollow') }}</option>
                    <option value="allow">{{ t('remoteAllow') }}</option>
                    <option value="deny">{{ t('remoteDeny') }}</option>
                  </select>
                </td>
                <td>
                  <span class="tag" :class="u.effective === 'allow' ? 'tag--ok' : 'tag--warn'">
                    {{ u.effective === 'allow' ? t('remoteAllowed') : t('remoteDenied') }}
                  </span>
                  <span class="cell-sub">{{ u.source === 'account' ? t('remoteSourceAccount') : t('remoteSourceDefault') }}</span>
                </td>
              </tr>
            </tbody>
          </table>
        </div>
        <LoadMore :cursor="usersList.cursor.value" :loading="usersList.loadingMore.value" :disabled="!!busy" @more="usersList.loadMore" />
      </template>
    </section>
  </div>
</template>

<style scoped>
.sections {
  display: flex;
  flex-direction: column;
  gap: var(--space-7);
}

.sections h3 {
  margin-bottom: var(--space-1);
}

.sections .muted {
  margin-bottom: var(--space-3);
}

.policy {
  max-width: 22rem;
}
</style>

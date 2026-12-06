<script setup lang="ts">
// 待核准: the OIDC sign-ups waiting for a decision in manual approval mode
// (AUTH-054), oldest first. Approving activates the account; rejecting
// deletes it, so the same person can ask again.
import { onMounted, ref } from 'vue'
import * as api from '../../api'
import type { PendingUser } from '../../api'
import { shortSubject, stamp } from '../../format'
import { msg, t } from '../../i18n'
import type { Deferred } from '../../i18n'
import LoadMore from '../../components/LoadMore.vue'
import Notice from '../../components/Notice.vue'
import { ask } from '../../confirm'
import { useLive } from '../../live'
import { appendPage, readPages } from '../../paging'
import { hasPermission, requestError, useRequestState } from '../../requestState'
import { pendingCount } from './shared'

const pending = ref<PendingUser[]>([])
const decided = new Set<string>()
const busy = ref(new Set<string>())
const notice = ref<Deferred | string>('')
const noticeKind = ref<'ok' | 'error'>('ok')
const { loading, refreshing, loaded, failed, stale, error, run } = useRequestState()

// CN-042: the queue pages, oldest first. A reload after a decision reads as
// many pages as were shown. Every page carries the queue's total, which the
// menu and the tab show.
const cursor = ref('')
const pages = ref(1)
const loadingMore = ref(false)
const key = (item: PendingUser) => item.id
async function readPage(cursor: string) {
  const body = await api.pendingUsers({ cursor })
  pendingCount.value = body.total
  return { items: body.pending.filter((item) => !decided.has(item.id)), next: body.next_cursor }
}

async function load() {
  if (loadingMore.value) return
  await run(async () => {
    const page = await readPages(readPage, pages.value, key)
    pending.value = page.items
    cursor.value = page.next
  })
}

async function loadMore() {
  if (!cursor.value || loadingMore.value || refreshing.value) return
  loadingMore.value = true
  try {
    await run(async () => {
      const page = await readPage(cursor.value)
      pending.value = appendPage(pending.value, page.items, key)
      cursor.value = page.next
      pages.value++
    })
  } finally {
    loadingMore.value = false
  }
}

async function decide(user: PendingUser, approved: boolean) {
  if (refreshing.value || busy.value.has(user.id) || !hasPermission('users:approve')) return
  busy.value.add(user.id)
  try {
    if (!approved && !(await ask({ message: msg('uxRejectUserConfirm', { name: user.display_name }), confirmLabel: msg('reject'), danger: true }))) return
    if (approved) await api.approveUser(user.id)
    else await api.rejectUser(user.id)
    notice.value = msg(approved ? 'userApproved' : 'userRejected', { name: user.display_name })
    noticeKind.value = 'ok'
    decided.add(user.id)
    pending.value = pending.value.filter((item) => !decided.has(item.id))
    await load()
  } catch (e) {
    notice.value = requestError(e)
    noticeKind.value = 'error'
  } finally {
    busy.value.delete(user.id)
  }
}

// A sign-up arriving while the queue is open shows up without a reload (CN-075).
useLive(['pending_users'], () => { if (!busy.value.size) void load() })
onMounted(load)
</script>

<template>
  <Notice :message="notice" :kind="noticeKind" @dismiss="notice = ''" />

  <div class="toolbar">
    <span class="toolbar__count">{{ t('accessPendingCount', { count: pendingCount ?? pending.length }) }}</span>
    <button type="button" :disabled="refreshing || busy.size > 0" @click="load">{{ t('refresh') }}</button>
  </div>

  <Notice :message="error" kind="error" :retry="failed && !refreshing" @dismiss="error = ''" @retry="load" />
  <p v-if="stale" class="muted text-sm" role="status">{{ t('uxStale') }}</p>

  <p v-if="loading" class="empty">{{ t('loading') }}</p>
  <p v-else-if="loaded && !pending.length" class="empty">{{ t('pendingUsersEmpty') }}</p>

  <div v-else-if="loaded" class="table-scroll table-scroll--bounded" tabindex="0" role="region" :aria-label="t('pendingUsersTitle')">
    <table class="table table--compact table--middle">
      <caption class="sr-only">{{ t('pendingUsersTitle') }}</caption>
      <thead>
        <tr>
          <th scope="col">{{ t('name') }}</th>
          <th scope="col">{{ t('signInIdentity') }}</th>
          <th scope="col" class="fold-away">{{ t('requested') }}</th>
          <th scope="col"><span class="sr-only">{{ t('colActionsLabel') }}</span></th>
        </tr>
      </thead>
      <tbody>
        <tr v-for="u in pending" :key="u.id">
          <td>
            {{ u.display_name }}
            <span v-if="u.email" class="cell-sub">{{ u.email }}</span>
            <span class="cell-sub cell-sub--folded">{{ stamp(u.created_at) }}</span>
          </td>
          <td>
            <div v-for="i in u.identities" :key="i.id">
              <code class="id" :title="i.subject">{{ shortSubject(i.subject) }}</code>
              <span class="cell-sub" :title="i.issuer">{{ api.signInSource(i) }}</span>
            </div>
            <span v-if="!u.identities.length" class="muted text-sm">{{ t('signInUnknown') }}</span>
          </td>
          <td class="fold-away muted">{{ stamp(u.created_at) }}</td>
          <td>
            <div v-if="hasPermission('users:approve')" class="actions">
              <button class="primary" :disabled="refreshing || busy.has(u.id)" :aria-busy="busy.has(u.id)" @click="decide(u, true)">{{ busy.has(u.id) ? t('uxWorking') : t('approve') }}</button>
              <button class="danger" :disabled="refreshing || busy.has(u.id)" :aria-busy="busy.has(u.id)" @click="decide(u, false)">{{ t('reject') }}</button>
            </div>
          </td>
        </tr>
      </tbody>
    </table>
  </div>
  <LoadMore v-if="loaded && pending.length" :cursor="cursor" :loading="loadingMore" :disabled="refreshing || busy.size > 0" @more="loadMore" />
</template>

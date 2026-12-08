<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import * as api from '../api'
import type { OidcProvider, OidcRegistration } from '../api'
import { ask } from '../confirm'
import { msg, t } from '../i18n'
import type { Deferred } from '../i18n'
import AppIcon from '../components/AppIcon.vue'
import Notice from '../components/Notice.vue'
import { readAll } from '../paging'
import { hasPermission, requestError, useRequestState } from '../requestState'

interface Form {
  id: string
  display_name: string
  issuer: string
  client_id: string
  client_secret: string
  enabled: boolean
  scopes: string
  ca_pem: string
  insecure_skip_verify: boolean
  groups_claim: string
  // One group per line, as typed; split on save.
  allowed_groups: string
  admin_groups: string
  registration: OidcRegistration
}

const DEFAULT_SCOPES = 'openid profile email'
const lines = (s: string) => s.split('\n').map((l) => l.trim()).filter(Boolean)

const providers = ref<OidcProvider[]>([])
const redirectUrl = ref('')
const localAccounts = ref(true)
// What a provider with no registration of its own does: the server's
// identity.registration.
const defaultRegistration = ref<Exclude<OidcRegistration, ''>>('approval')
const editing = ref<'new' | string | null>(null)
// The optional sections start folded, and open on their own when the provider
// being edited already uses them.
const copied = ref(false)
const copyFailed = ref(false)
const accessOpen = ref(false)
const tlsOpen = ref(false)
const form = ref<Form>(blank())
const busy = ref('')
const notice = ref<Deferred | string>('')
const noticeKind = ref<'ok' | 'error'>('ok')
const { loading, refreshing, loaded, stale, error, run } = useRequestState()

const mayWrite = computed(() => hasPermission('settings:write'))
const activeCount = computed(() => providers.value.filter((p) => p.active).length)
const editingExisting = computed(() => editing.value !== null && editing.value !== 'new')
const current = computed(() => providers.value.find((p) => p.source === 'ui' && p.id === editing.value))

function blank(): Form {
  return { id: '', display_name: '', issuer: '', client_id: '', client_secret: '', enabled: true,
    scopes: DEFAULT_SCOPES, ca_pem: '', insecure_skip_verify: false,
    groups_claim: '', allowed_groups: '', admin_groups: '', registration: '' }
}

// The short label of a mode, as the list shows it. A plain lookup of literal
// keys, so the i18n key check can still see every one of them.
function modeLabel(mode: Exclude<OidcRegistration, ''>): string {
  if (mode === 'auto') return t('oidcTagRegAuto')
  if (mode === 'disabled') return t('oidcTagRegDisabled')
  return t('oidcTagRegApproval')
}

function registrationTag(p: OidcProvider): string {
  if (p.registration) return modeLabel(p.registration)
  return t('oidcTagRegDefault', { label: modeLabel(defaultRegistration.value) })
}

async function load() {
  await run(async () => {
    // The providers are a handful set up by an administrator, and the page
    // counts the active ones to warn before the last sign-in is switched off,
    // so it reads every page (CN-042 pages the endpoint, not this setting).
    const first: { body?: Awaited<ReturnType<typeof api.listOidcProviders>> } = {}
    providers.value = await readAll(async (cursor) => {
      const body = await api.listOidcProviders({ cursor })
      first.body ??= body
      return { items: body.providers, next: body.next_cursor }
    }, (p) => `${p.source}:${p.id}`)
    if (first.body) {
      redirectUrl.value = first.body.redirect_url
      localAccounts.value = first.body.local_accounts
      defaultRegistration.value = first.body.default_registration
    }
  })
}

function report(message: Deferred | string, kind: 'ok' | 'error' = 'ok') {
  notice.value = message
  noticeKind.value = kind
}

async function copyRedirect() {
  copyFailed.value = false
  try {
    await navigator.clipboard.writeText(redirectUrl.value)
    copied.value = true
    setTimeout(() => { copied.value = false }, 2000)
  } catch {
    copied.value = false
    copyFailed.value = true
  }
}

function startNew() {
  form.value = blank()
  accessOpen.value = false
  tlsOpen.value = false
  editing.value = 'new'
}

function startEdit(p: OidcProvider) {
  if (!p.editable) return
  const scopes = p.scopes ?? []
  const allowedGroups = p.allowed_groups ?? []
  const adminGroups = p.admin_groups ?? []
  form.value = {
    id: p.id, display_name: p.display_name, issuer: p.issuer,
    client_id: p.client_id, client_secret: '', enabled: p.enabled,
    scopes: scopes.length ? scopes.join(' ') : DEFAULT_SCOPES, ca_pem: p.ca_pem ?? '',
    insecure_skip_verify: p.insecure_skip_verify, groups_claim: p.groups_claim ?? '',
    allowed_groups: allowedGroups.join('\n'), admin_groups: adminGroups.join('\n'),
    registration: p.registration ?? '',
  }
  accessOpen.value = scopes.length > 0 || !!p.groups_claim || allowedGroups.length > 0 || adminGroups.length > 0
  tlsOpen.value = !!p.ca_pem || p.insecure_skip_verify
  editing.value = p.id
}

function stateOf(p: OidcProvider): string {
  if (p.active) return t('oidcActive')
  return t(p.inactive_reason === 'shadowed_by_config' ? 'oidcShadowed' : 'oidcDisabled')
}

function optional(f: Form) {
  return {
    scopes: f.scopes, ca_pem: f.insecure_skip_verify ? '' : f.ca_pem, insecure_skip_verify: f.insecure_skip_verify,
    groups_claim: f.groups_claim, allowed_groups: lines(f.allowed_groups), admin_groups: lines(f.admin_groups),
    registration: f.registration,
  }
}

async function save() {
  if (busy.value || !mayWrite.value) return
  busy.value = 'save'
  try {
    const f = form.value
    if (editingExisting.value) {
      await api.updateOidcProvider(f.id, {
        display_name: f.display_name, client_id: f.client_id,
        client_secret: f.client_secret || undefined, enabled: f.enabled,
        ...optional(f),
      })
      report(msg('oidcUpdated', { id: f.id }))
    } else {
      await api.createOidcProvider({
        id: f.id, display_name: f.display_name, issuer: f.issuer,
        client_id: f.client_id, client_secret: f.client_secret || undefined, enabled: f.enabled,
        ...optional(f),
      })
      report(msg('oidcCreated', { id: f.id }))
    }
    editing.value = null
    form.value = blank()
    await load()
  } catch (e) {
    report(requestError(e), 'error')
  } finally {
    busy.value = ''
  }
}

async function remove(p: OidcProvider) {
  if (busy.value || !mayWrite.value || !p.editable) return
  if (!(await ask({ message: msg('oidcDeleteConfirm', { id: p.id }), confirmLabel: msg('oidcDelete'), danger: true }))) return
  busy.value = p.id
  try {
    await api.deleteOidcProvider(p.id)
    report(msg('oidcDeleted', { id: p.id }))
    if (editing.value === p.id) editing.value = null
    await load()
  } catch (e) {
    report(requestError(e), 'error')
  } finally {
    busy.value = ''
  }
}

onMounted(load)
</script>

<template>
  <!-- A page of the settings (DESIGN.qalum-settings.md): the settings
       shell gives the heading. -->
  <div class="oidc-head">
    <p class="muted">
      {{ t('oidcIntro') }}
      <span v-if="loaded" class="oidc-status" aria-live="polite">
        <span>{{ t('oidcInUseSummary', { n: activeCount }) }}</span>
        <span aria-hidden="true">/</span>
        <span>{{ localAccounts ? t('oidcLocalOn') : t('oidcLocalOff') }}</span>
      </span>
    </p>
    <div class="actions">
      <button :disabled="refreshing || !!busy" @click="load">{{ t('refresh') }}</button>
      <button v-if="mayWrite" class="primary" :disabled="!!busy || editing === 'new'" @click="startNew">{{ t('oidcAdd') }}</button>
    </div>
  </div>

  <Notice :message="notice" :kind="noticeKind" @dismiss="notice = ''" />
  <Notice :message="error" kind="error" :retry="!refreshing" @dismiss="error = ''" @retry="load" />
  <p v-if="stale" class="muted text-sm" role="status">{{ t('uxStale') }}</p>

  <p v-if="loading" class="empty">{{ t('loading') }}</p>

  <template v-else-if="loaded">
    <form v-if="editing !== null && mayWrite" class="oidc-form panel" @submit.prevent="save">
      <div class="field">
        <label for="oidc-id">{{ t('oidcFieldId') }}</label>
        <input id="oidc-id" v-model="form.id" type="text" :disabled="editingExisting" required pattern="[a-z0-9][a-z0-9_\-]{0,62}" autocomplete="off" placeholder="google" aria-describedby="oidc-id-hint" />
        <small id="oidc-id-hint" class="muted">{{ t('oidcFieldIdHint') }}</small>
      </div>
      <label class="field">
        <span>{{ t('oidcFieldName') }}</span>
        <input v-model="form.display_name" type="text" maxlength="100" autocomplete="off" />
      </label>
      <div class="field">
        <label for="oidc-issuer">{{ t('oidcFieldIssuer') }}</label>
        <input id="oidc-issuer" v-model="form.issuer" type="url" :disabled="editingExisting" required autocomplete="off" placeholder="https://idp.example.com" aria-describedby="oidc-issuer-hint" />
        <small id="oidc-issuer-hint" class="muted">{{ t('oidcFieldIssuerHint') }}</small>
      </div>
      <label class="field">
        <span>{{ t('oidcFieldClientId') }}</span>
        <input v-model="form.client_id" type="text" required autocomplete="off" />
      </label>
      <div class="field">
        <label for="oidc-secret">{{ t('oidcFieldSecret') }}</label>
        <input id="oidc-secret" v-model="form.client_secret" type="password" autocomplete="new-password" aria-describedby="oidc-secret-hint" />
        <small v-if="editingExisting" id="oidc-secret-hint" class="muted">
          {{ current?.has_secret ? t('oidcSecretSet') : t('oidcSecretNone') }} {{ t('oidcFieldSecretKeep') }}
        </small>
      </div>
      <div class="field">
        <label for="oidc-registration">{{ t('oidcFieldRegistration') }}</label>
        <select id="oidc-registration" v-model="form.registration" aria-describedby="oidc-registration-hint">
          <option value="">{{ t('oidcRegDefault', { mode: modeLabel(defaultRegistration) }) }}</option>
          <option value="auto">{{ t('oidcRegAuto') }}</option>
          <option value="approval">{{ t('oidcRegApproval') }}</option>
          <option value="disabled">{{ t('oidcRegDisabled') }}</option>
        </select>
        <small id="oidc-registration-hint" class="muted">{{ t('oidcFieldRegistrationHint') }}</small>
      </div>
      <details class="oidc-more" :open="accessOpen" @toggle="accessOpen = ($event.target as HTMLDetailsElement).open">
        <summary>{{ t('oidcMoreAccess') }} <span class="muted">({{ t('oidcOptional') }})</span></summary>
        <div class="oidc-more__body">
          <div class="field">
            <label for="oidc-scopes">{{ t('oidcFieldScopes') }}</label>
            <input id="oidc-scopes" v-model="form.scopes" type="text" autocomplete="off" spellcheck="false" :placeholder="DEFAULT_SCOPES" aria-describedby="oidc-scopes-hint" />
            <small id="oidc-scopes-hint" class="muted">{{ t('oidcFieldScopesHint') }}</small>
          </div>
          <div class="field">
            <label for="oidc-groups-claim">{{ t('oidcFieldGroupsClaim') }}</label>
            <input id="oidc-groups-claim" v-model="form.groups_claim" type="text" autocomplete="off" spellcheck="false" placeholder="groups" aria-describedby="oidc-groups-claim-hint" />
            <small id="oidc-groups-claim-hint" class="muted">{{ t('oidcFieldGroupsClaimHint') }}</small>
          </div>
          <div class="field">
            <label for="oidc-allowed-groups">{{ t('oidcFieldAllowedGroups') }}</label>
            <textarea id="oidc-allowed-groups" v-model="form.allowed_groups" rows="3" spellcheck="false" aria-describedby="oidc-allowed-groups-hint"></textarea>
            <small id="oidc-allowed-groups-hint" class="muted">{{ t('oidcFieldAllowedGroupsHint') }}</small>
          </div>
          <div class="field">
            <label for="oidc-admin-groups">{{ t('oidcFieldAdminGroups') }}</label>
            <textarea id="oidc-admin-groups" v-model="form.admin_groups" rows="3" spellcheck="false" aria-describedby="oidc-admin-groups-hint"></textarea>
            <small id="oidc-admin-groups-hint" class="muted">{{ t('oidcFieldAdminGroupsHint') }}</small>
          </div>
        </div>
      </details>
      <details class="oidc-more" :open="tlsOpen" @toggle="tlsOpen = ($event.target as HTMLDetailsElement).open">
        <summary>{{ t('oidcMoreTls') }} <span class="muted">({{ t('oidcOptional') }})</span></summary>
        <div class="oidc-more__body">
          <div class="field">
            <label for="oidc-ca">{{ t('oidcFieldCa') }}</label>
            <textarea id="oidc-ca" v-model="form.ca_pem" rows="5" spellcheck="false" :disabled="form.insecure_skip_verify" placeholder="-----BEGIN CERTIFICATE-----" aria-describedby="oidc-ca-hint"></textarea>
            <small id="oidc-ca-hint" class="muted">{{ t('oidcFieldCaHint') }}</small>
          </div>
          <div class="field">
            <label class="check">
              <input v-model="form.insecure_skip_verify" type="checkbox" aria-describedby="oidc-skip-hint" />
              <span>{{ t('oidcFieldSkipVerify') }}</span>
            </label>
            <small id="oidc-skip-hint" class="oidc-warn">{{ t('oidcFieldSkipVerifyHint') }}</small>
          </div>
        </div>
      </details>
      <label class="check">
        <input v-model="form.enabled" type="checkbox" />
        <span>{{ t('oidcFieldEnabled') }}</span>
      </label>
      <div class="oidc-form__actions">
        <button class="primary" type="submit" :disabled="!!busy">{{ t('oidcSave') }}</button>
        <button type="button" class="link" :disabled="!!busy" @click="editing = null">{{ t('cancel') }}</button>
      </div>
    </form>

    <p v-if="!providers.length" class="empty">{{ t('oidcEmpty') }}</p>
    <div v-else class="table-scroll" tabindex="0" role="region" :aria-label="t('oidcTitle')">
      <table class="table table--middle">
        <caption class="sr-only">{{ t('oidcTitle') }}</caption>
        <thead>
          <tr>
            <th scope="col">{{ t('oidcColName') }}</th>
            <th scope="col" class="fold-away">{{ t('oidcColIssuer') }}</th>
            <th scope="col">{{ t('oidcColSource') }}</th>
            <th scope="col">{{ t('oidcColState') }}</th>
            <th v-if="mayWrite" scope="col"><span class="sr-only">{{ t('colActionsLabel') }}</span></th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="p in providers" :key="`${p.source}:${p.id}`">
            <th scope="row" class="oidc-name">
              {{ p.display_name || p.id }}
              <span class="cell-sub id">{{ p.id }}</span>
            </th>
            <td class="fold-away"><code>{{ p.issuer }}</code></td>
            <td>
              <span class="tag" :class="p.source === 'config' ? 'tag--code' : 'tag--accent'">
                {{ p.source === 'config' ? t('oidcSourceConfig') : t('oidcSourceUi') }}
              </span>
              <span v-if="!p.editable" class="cell-sub">{{ t('oidcSourceConfigHint') }}</span>
            </td>
            <td>
              <span class="tag" :class="p.active ? 'tag--ok' : 'tag--warn'">{{ stateOf(p) }}</span>
              <span v-if="p.insecure_skip_verify" class="tag tag--warn">{{ t('oidcTagInsecure') }}</span>
              <span class="cell-sub">{{ t('oidcFieldRegistration') }}: {{ registrationTag(p) }}</span>
            </td>
            <td v-if="mayWrite" class="oidc-actions">
              <template v-if="p.editable">
                <button :disabled="!!busy" @click="startEdit(p)">{{ t('oidcEdit') }}</button>
                <button class="danger" :disabled="!!busy" @click="remove(p)">{{ t('oidcDelete') }}</button>
              </template>
            </td>
          </tr>
        </tbody>
      </table>
    </div>

    <section class="oidc-redirect panel" aria-labelledby="oidc-redirect-label">
      <p id="oidc-redirect-label" class="muted text-sm">{{ t('oidcRedirect') }}</p>
      <div class="oidc-redirect__row">
        <code class="oidc-url">{{ redirectUrl }}</code>
        <button type="button" class="oidc-copy" :aria-label="copied ? t('uxCopied') : t('oidcCopyRedirect')" :title="copied ? t('uxCopied') : t('oidcCopyRedirect')" @click="copyRedirect">
          <AppIcon :name="copied ? 'check' : 'copy'" :size="18" />
        </button>
      </div>
      <p v-if="copyFailed" class="muted text-sm" role="status">{{ t('oidcCopyFailed') }}</p>
    </section>
  </template>
</template>

<style scoped>
.oidc-status {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-2);
  margin-top: var(--space-1);
}

.oidc-redirect {
  display: grid;
  gap: var(--space-2);
  margin-top: var(--space-5);
}

.oidc-copy {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  padding: var(--space-2);
}

.oidc-redirect__row {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-3);
}

.oidc-url {
  overflow-wrap: anywhere;
  user-select: all;
}

.oidc-form {
  display: flex;
  flex-direction: column;
  gap: var(--space-5);
  max-inline-size: 36rem;
  margin-bottom: var(--space-4);
}

.oidc-form__actions {
  display: flex;
  gap: var(--space-3);
  align-items: center;
}

.oidc-more {
  border: 1px solid var(--c-line);
  border-radius: var(--radius-2);
}

.oidc-more > summary {
  cursor: pointer;
  padding: var(--space-3) var(--space-4);
  font-weight: 600;
}

.oidc-more__body {
  display: flex;
  flex-direction: column;
  gap: var(--space-5);
  padding: var(--space-2) var(--space-4) var(--space-4);
}

.oidc-warn {
  color: var(--c-danger);
}

.oidc-name {
  font-weight: 600;
}

.oidc-actions {
  display: flex;
  gap: var(--space-2);
  justify-content: flex-end;
}

.oidc-head {
  display: flex;
  flex-wrap: wrap;
  justify-content: space-between;
  align-items: flex-start;
  gap: var(--space-3);
}
</style>

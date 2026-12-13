<script setup lang="ts">
// RemoteDevices is the owner's side of Remote (RM-060..RM-062): every device
// this account paired with `qalum remote on`, whether it is there right
// now, and the connections it allows to be opened and closed from here.
//
// The list is the device's own report (RM-030): the server holds it only
// while the device is online and synced, so an offline or unsynced device
// shows when it was last seen and offers nothing to act on (RM-032).
//
// Opening publishes a service, so it asks first and says what will be
// published where -- the device, the target and the expected public address
// (RM-062). Closing asks too, a connection started on the device itself
// included: somebody may be using it there.
//
// Each action carries a fresh op_id. The server turns one op_id into one
// command (RM-043), and the button stays disabled until the answer is in, so
// a double click can neither send twice nor start a second operation.
//
// Adding, changing and removing a connection of the user config (RM-080..
// RM-082) takes remote:configure here and the device's own switch (`qalum
// remote manage on`) there; without either the buttons are not offered, and
// the page says why. The device decides whether the settings are ones the CLI
// would save, and refuses a service host that is not its own loopback.
import { computed, onMounted, onUnmounted, reactive, ref, watch } from 'vue'
import TabBar from '../components/TabBar.vue'
import * as api from '../api'
import { ApiError } from '../api'
import type { RemoteConnection, RemoteDevice, RemoteDeviceKey, RemoteOp, RemoteSettings } from '../api'
import Notice from '../components/Notice.vue'
import PageHeader from '../components/PageHeader.vue'
import { ask } from '../confirm'
import type { Ask } from '../confirm'
import { stamp } from '../format'
import { msg, t } from '../i18n'
import type { Deferred, Messages } from '../i18n'
import { hasPermission, requestError, useRequestState } from '../requestState'
import { pollSeconds } from '../session'

const devices = ref<RemoteDevice[]>([])
const selectedDevice = ref('')
watch(devices, list => {
  if (selectedDevice.value !== 'all' && !list.some(d => d.id === selectedDevice.value)) selectedDevice.value = list[0]?.id || ''
})
const deviceTabs = computed(() => [...devices.value.map(d => ({ id: d.id, label: deviceName(d) })), ...(devices.value.length > 1 ? [{ id: 'all', label: t('uiRemoteAll') }] : [])])
// What is taken: a device id (revoking its pairing) or device/connection
// (opening or closing it), from the first click until the answer is in.
const busy = ref(new Set<string>())
// The part of that after the question was answered yes: what the buttons
// call "Opening…" and mark aria-busy.
const sending = ref(new Set<string>())
const notice = ref<Deferred | string>('')
const noticeKind = ref<'ok' | 'error'>('ok')
// What became of the last open or close, by device/connection, shown under
// the row whose button was pressed. A banner at the top of the page sat out
// of sight above the device the owner was looking at, so a refusal read as
// nothing having happened. It stays through the list's reloads until the
// owner dismisses it or acts on that connection again.
type Said = { message: Deferred | string; kind: 'ok' | 'error' }
const results = ref(new Map<string, Said>())
const { loading, refreshing, loaded, failed, stale, error, run } = useRequestState()

// An operation the device has not answered within the server's wait (202) is
// asked after a few more times before the page says it is still pending.
const OP_POLLS = 4
const OP_POLL_MS = 1500

let alive = true
let timer: number | undefined

function report(message: Deferred | string, kind: 'ok' | 'error' = 'ok') {
  notice.value = message
  noticeKind.value = kind
}

async function load(afterAction = false) {
  // A poll does not replace the rows under an action in flight; the action
  // reloads when it is done.
  if (busy.value.size && !afterAction) return
  await run(async () => {
    devices.value = (await api.myRemoteDevices()).devices
  })
}

/** newOpId names one operation (RM-043). crypto.randomUUID needs a secure
 * context; getRandomValues does not, so a plain-HTTP deployment still gets a
 * random version-4 id rather than a failure. */
function newOpId(): string {
  if (typeof crypto.randomUUID === 'function') return crypto.randomUUID()
  const b = crypto.getRandomValues(new Uint8Array(16))
  b[6] = (b[6] & 0x0f) | 0x40
  b[8] = (b[8] & 0x3f) | 0x80
  const h = [...b].map((x) => x.toString(16).padStart(2, '0')).join('')
  return `${h.slice(0, 8)}-${h.slice(8, 12)}-${h.slice(12, 16)}-${h.slice(16, 20)}-${h.slice(20)}`
}

const deviceName = (d: RemoteDevice) => d.hostname || t('deviceUnnamed')
const keyName = (k: RemoteDeviceKey) => [k.label, k.hostname].filter(Boolean).join(' · ') || k.id
/** "shop / web" for a local config's connection, "User config / nas" for one
 * of the user config: two local configs may each have a web (RM-050). */
const labelOf = (c: RemoteConnection) =>
  `${c.scope === 'local' ? c.dir || '-' : t('remoteScopeGlobal')} / ${c.name}`
const actionKey = (d: RemoteDevice, c: RemoteConnection) => `${d.id}/${c.id}`
const labelId = (d: RemoteDevice, c: RemoteConnection) => `remote-${d.id}-${c.id}`
/** Only an active pairing on a device that is online and synced takes
 * operations (RM-061). */
// RM-003: opening and closing is remote:use's; an account with remote:enable
// alone sees its devices and can revoke them, but not operate them.
const mayOperate = computed(() => hasPermission('remote:use'))
const deviceReady = (d: RemoteDevice) => d.status === 'active' && d.online && d.synced
const mayAct = (d: RemoteDevice) => mayOperate.value && deviceReady(d)

/** webAddress is a public URL as a link target, or "" when it is not an
 * http(s) URL. The value comes from the device's report, so anything else --
 * a javascript: URL above all -- stays text. */
function webAddress(value?: string): string {
  if (!value) return ''
  try {
    const url = new URL(value)
    return url.protocol === 'https:' || url.protocol === 'http:' ? url.href : ''
  } catch {
    return ''
  }
}

function stateClass(c: RemoteConnection): string {
  if (c.state === 'running') return 'tag--ok'
  if (c.state === 'starting') return 'tag--accent'
  return ''
}
function stateText(c: RemoteConnection): string {
  if (c.state === 'running') return t('remoteStateRunning')
  if (c.state === 'starting') return t('remoteStateStarting')
  return t('remoteStateClosed')
}
function originText(c: RemoteConnection): string {
  if (c.state === 'closed') return '—'
  if (c.origin === 'local') return t('remoteOriginLocal')
  if (c.origin === 'remote') return t('remoteOriginRemote')
  return '—'
}

function question(d: RemoteDevice, c: RemoteConnection, action: 'open' | 'close'): Ask {
  const name = labelOf(c)
  const device = deviceName(d)
  if (action === 'open') {
    return {
      message: msg('remoteOpenConfirm', { name, device }),
      detail: c.expected_url
        ? msg('remoteOpenDetail', { device, target: c.target, url: c.expected_url })
        : msg('remoteOpenDetailNoUrl', { device, target: c.target }),
      confirmLabel: msg('remoteOpenGo'),
    }
  }
  const url = c.public_url || c.target
  return {
    message: msg('remoteCloseConfirm', { name, device }),
    detail: c.origin === 'local' ? msg('remoteCloseDetailLocal', { device, url }) : msg('remoteCloseDetailRemote', { url }),
    confirmLabel: msg('remoteCloseGo'),
    danger: true,
  }
}

const wait = (ms: number) => new Promise<void>((done) => window.setTimeout(done, ms))

/** What a device's refusal says, by its code (RM-041, RM-042), in the
 * reader's language: the device's own message is English. `failed` -- what
 * went wrong past the checks, such as the server refusing the tunnel -- and a
 * code this page does not know show the device's words as they are. */
const refusals: Record<string, keyof Messages> = {
  // A device whose configuration moved on refuses with this and reports its
  // list again (RM-041).
  connection_changed: 'remoteChanged',
  local_port_not_listening: 'remoteNotListening',
  target_changed: 'remoteTargetChanged',
  forbidden_target: 'remoteForbiddenTarget',
  not_allowed: 'remoteNotApproved',
  remote_off: 'remoteTurnedOff',
  already_running: 'remoteAlreadyOpen',
  instance_mismatch: 'remoteRunChanged',
  expired: 'remoteCommandExpired',
  duplicate: 'remoteDuplicate',
  bad_signature: 'remotePairingMismatch',
  wrong_device: 'remotePairingMismatch',
}

function outcome(op: RemoteOp, action: 'open' | 'close', name: string, device: string, target: string): Said {
  const error = (message: Deferred): Said => ({ message, kind: 'error' })
  switch (op.state) {
    case 'done':
      if (action === 'close') return { message: msg('remoteClosed', { name, device }), kind: 'ok' }
      return {
        message: op.public_url ? msg('remoteOpened', { name, device, url: op.public_url }) : msg('remoteOpenedNoUrl', { name, device }),
        kind: 'ok',
      }
    case 'failed': {
      const key = op.code && Object.hasOwn(refusals, op.code) ? refusals[op.code] : undefined
      // Already open is what the owner asked for; the list shows it running.
      if (key) return { message: msg(key, { name, device, target }), kind: op.code === 'already_running' ? 'ok' : 'error' }
      return error(msg(action === 'open' ? 'remoteOpenFailed' : 'remoteCloseFailed', { name, device, reason: op.message || op.code || '-' }))
    }
    case 'unknown':
      return error(msg('remoteUnknown', { device }))
    default:
      return error(msg('remoteStillPending', { device }))
  }
}

function refused(e: unknown, name: string, device: string): Said {
  const error = (message: Deferred | string): Said => ({ message, kind: 'error' })
  if (e instanceof ApiError) {
    switch (e.code) {
      case 'connection_changed': return error(msg('remoteChanged', { name, device }))
      case 'device_offline': return error(msg('remoteDeviceOffline', { device }))
      case 'device_not_synced': return error(msg('remoteDeviceNotSynced', { device }))
      case 'remote_busy': return error(msg('remoteBusy', { device }))
      case 'remote_not_allowed': return error(msg('remoteNotAllowed'))
    }
  }
  return error(requestError(e))
}

function dismissResult(key: string) {
  const next = new Map(results.value)
  next.delete(key)
  results.value = next
}

async function act(d: RemoteDevice, c: RemoteConnection, action: 'open' | 'close') {
  const key = actionKey(d, c)
  // Taken before the question, so a second click while it is open -- or
  // while the answer is on its way -- finds the action already running.
  if (busy.value.has(key) || busy.value.has(d.id) || !mayAct(d)) return
  if (action === 'close' && !c.instance_id) return
  busy.value.add(key)
  const name = labelOf(c)
  const device = deviceName(d)
  let said: Said | undefined
  try {
    if (!(await ask(question(d, c, action)))) return
    // What the last attempt said is not the answer to this one.
    dismissResult(key)
    sending.value.add(key)
    const opId = newOpId()
    let { op } = action === 'open'
      ? await api.openRemoteConnection(d.id, c.id, { op_id: opId, config_version: c.version })
      : await api.closeRemoteConnection(d.id, c.id, { op_id: opId, instance_id: c.instance_id ?? '' })
    for (let i = 0; op.state === 'pending' && i < OP_POLLS; i++) {
      await wait(OP_POLL_MS)
      if (!alive) return
      op = (await api.remoteOp(d.id, opId)).op
    }
    said = outcome(op, action, name, device, c.target)
  } catch (e) {
    said = refused(e, name, device)
  } finally {
    sending.value.delete(key)
    busy.value.delete(key)
  }
  if (said) results.value = new Map(results.value).set(key, said)
  // Whatever the answer, the device's report is what is true now (RM-043).
  if (alive) await load(true)
}

async function revoke(d: RemoteDevice) {
  if (d.status !== 'active' || busy.value.has(d.id)) return
  busy.value.add(d.id)
  const device = deviceName(d)
  let revoked = false
  try {
    if (!(await ask({ message: msg('remoteRevokeConfirm', { device }), confirmLabel: msg('remoteRevokePairing'), danger: true }))) return
    sending.value.add(d.id)
    await api.revokeRemoteDevice(d.id)
    report(msg('remoteRevokedDone', { device }))
    revoked = true
  } catch (e) {
    report(requestError(e), 'error')
  } finally {
    sending.value.delete(d.id)
    busy.value.delete(d.id)
  }
  if (revoked && alive) await load(true)
}

/** Whether anything on this device is in flight. */
const deviceBusy = (d: RemoteDevice) => [...busy.value].some((k) => k === d.id || k.startsWith(`${d.id}/`))

// --- adding, changing and removing connections (RM-080..RM-082) ---

const mayConfigure = computed(() => hasPermission('remote:configure'))
/** The device takes a create, update or delete from here: the account holds
 * remote:configure, and the device is there and has its switch on. */
const mayChange = (d: RemoteDevice) => mayConfigure.value && deviceReady(d) && !!d.manage_connections
/** Only a connection of the user config, which carries its settings, is
 * changed from here. */
const editable = (c: RemoteConnection) => c.scope === 'global' && !!c.settings
/** Some device lets this server change its connections, so an account
 * without remote:configure is told why it is not offered. */
const anyManaged = computed(() => devices.value.some((d) => d.manage_connections))

/** What the last create, update or delete said, by device: the row it was
 * about may be gone, so it is said under the device's heading. */
const deviceResults = ref(new Map<string, Said>())
function dismissDeviceResult(id: string) {
  const next = new Map(deviceResults.value)
  next.delete(id)
  deviceResults.value = next
}

/** The form being filled: a new connection on a device, or one being edited. */
const editing = ref<{ device: string; connection?: RemoteConnection } | null>(null)
const blankForm = (): RemoteSettings => ({
  name: '', app: '', service_host: '', service_port: 0, service_protocol: 'http', service_sni: '',
  service_tls_verify: false, detach: false, inspect: false, inspect_max_entries: 0, inspect_max_mb: 0, restart: '',
})
const form = reactive<RemoteSettings>(blankForm())
const formKey = (d: RemoteDevice) => `${d.id}/form`

function startNew(d: RemoteDevice) {
  if (!mayChange(d) || deviceBusy(d)) return
  Object.assign(form, blankForm())
  editing.value = { device: d.id }
}

function startEdit(d: RemoteDevice, c: RemoteConnection) {
  if (!mayChange(d) || !editable(c) || deviceBusy(d)) return
  // The form is the connection as saved, so a field left alone is saved as
  // it was. `no` and an empty policy mean the same.
  Object.assign(form, blankForm(), c.settings, { restart: c.settings!.restart === 'no' ? '' : c.settings!.restart })
  editing.value = { device: d.id, connection: c }
}

/** What a device's refusal of a create, update or delete says (RM-081). A
 * setting the CLI would refuse too (invalid) names which, in the device's
 * words: they quote the value. */
const configureRefusals: Record<string, keyof Messages> = {
  manage_disabled: 'remoteManageDisabled',
  connection_exists: 'remoteConnectionExists',
  invalid: 'remoteInvalidSettings',
  not_loopback: 'remoteNotLoopback',
  connection_changed: 'remoteChanged',
  not_allowed: 'remoteNotEditable',
  remote_off: 'remoteTurnedOff',
  expired: 'remoteCommandExpired',
  duplicate: 'remoteDuplicate',
  bad_signature: 'remotePairingMismatch',
  wrong_device: 'remotePairingMismatch',
}

function configureOutcome(op: RemoteOp, action: 'create' | 'update' | 'delete', name: string, device: string): Said {
  switch (op.state) {
    case 'done': {
      const key = action === 'create' ? 'remoteCreatedConn' : action === 'update' ? 'remoteUpdatedConn' : 'remoteDeletedConn'
      return { message: msg(key, { name, device }), kind: 'ok' }
    }
    case 'failed': {
      const key = op.code && Object.hasOwn(configureRefusals, op.code) ? configureRefusals[op.code] : undefined
      if (key) return { message: msg(key, { name, device, target: '', reason: op.message || '-' }), kind: 'error' }
      return { message: msg('remoteConfigureFailed', { name, device, reason: op.message || op.code || '-' }), kind: 'error' }
    }
    case 'unknown':
      return { message: msg('remoteUnknown', { device }), kind: 'error' }
    default:
      return { message: msg('remoteStillPending', { device }), kind: 'error' }
  }
}

function configureRefused(e: unknown, name: string, device: string): Said {
  if (e instanceof ApiError) {
    switch (e.code) {
      case 'manage_disabled': return { message: msg('remoteManageDisabled', { device }), kind: 'error' }
      case 'connection_exists': return { message: msg('remoteConnectionExists', { name, device }), kind: 'error' }
    }
  }
  return refused(e, name, device)
}

/** configure sends one create, update or delete and waits for the device's
 * answer as an open does. It reports whether the device took it. */
async function configure(d: RemoteDevice, action: 'create' | 'update' | 'delete', name: string,
  send: (opId: string) => Promise<{ op: RemoteOp }>, key: string): Promise<boolean> {
  const device = deviceName(d)
  let said: Said
  let ok = false
  sending.value.add(key)
  try {
    dismissDeviceResult(d.id)
    const opId = newOpId()
    let { op } = await send(opId)
    for (let i = 0; op.state === 'pending' && i < OP_POLLS; i++) {
      await wait(OP_POLL_MS)
      if (!alive) return false
      op = (await api.remoteOp(d.id, opId)).op
    }
    said = configureOutcome(op, action, name, device)
    ok = op.state === 'done'
  } catch (e) {
    said = configureRefused(e, name, device)
  } finally {
    sending.value.delete(key)
  }
  deviceResults.value = new Map(deviceResults.value).set(d.id, said)
  return ok
}

async function save(d: RemoteDevice) {
  const key = formKey(d)
  if (!editing.value || busy.value.has(key) || !mayChange(d)) return
  busy.value.add(key)
  const settings: RemoteSettings = {
    ...form,
    name: form.name.trim(),
    app: form.app.trim(),
    service_host: form.service_host.trim(),
    service_sni: form.service_sni.trim(),
    service_port: Number(form.service_port) || 0,
    inspect_max_entries: Number(form.inspect_max_entries) || 0,
    inspect_max_mb: Number(form.inspect_max_mb) || 0,
  }
  const c = editing.value.connection
  try {
    const ok = c
      ? await configure(d, 'update', c.name, (opId) =>
        api.updateRemoteConnection(d.id, c.id, { op_id: opId, config_version: c.version, settings: { ...settings, name: c.name } }), key)
      : await configure(d, 'create', settings.name, (opId) => api.createRemoteConnection(d.id, { op_id: opId, settings }), key)
    if (ok) editing.value = null
  } finally {
    busy.value.delete(key)
  }
  if (alive) await load(true)
}

async function removeConnection(d: RemoteDevice, c: RemoteConnection) {
  const key = actionKey(d, c)
  if (busy.value.has(key) || deviceBusy(d) || !mayChange(d) || !editable(c)) return
  busy.value.add(key)
  const device = deviceName(d)
  try {
    const yes = await ask({
      message: msg('remoteDeleteConnConfirm', { name: c.name, device }),
      detail: msg('remoteDeleteConnDetail', { device }),
      confirmLabel: msg('remoteDeleteConnGo'),
      danger: true,
    })
    if (!yes) return
    dismissResult(key)
    if (editing.value?.connection?.id === c.id) editing.value = null
    await configure(d, 'delete', c.name, (opId) => api.deleteRemoteConnection(d.id, c.id, { op_id: opId, config_version: c.version }), key)
  } finally {
    busy.value.delete(key)
  }
  if (alive) await load(true)
}

onMounted(() => {
  void load()
  timer = window.setInterval(() => void load(), Math.max(5, pollSeconds.value) * 1000)
})
onUnmounted(() => {
  alive = false
  window.clearInterval(timer)
})
</script>

<template>
  <PageHeader :title="t('remoteTitle')" :sub="t('remoteIntro')">
    <template #actions><button :disabled="refreshing || busy.size > 0" @click="load()">{{ t('refresh') }}</button></template>
  </PageHeader>

  <Notice :message="notice" :kind="noticeKind" @dismiss="notice = ''" />
  <Notice :message="error" kind="error" :retry="failed && !refreshing" @dismiss="error = ''" @retry="load()" />
  <p v-if="stale" class="muted text-sm" role="status">{{ t('uxStale') }}</p>
  <p v-if="!mayOperate" class="muted text-sm">{{ t('remoteNoUsePermission') }}</p>
  <p v-else-if="!mayConfigure && anyManaged" class="muted text-sm">{{ t('remoteNoConfigurePermission') }}</p>

  <p v-if="loading" class="empty">{{ t('loading') }}</p>
  <!-- Nothing below renders when the load failed: an empty list beside an
       error reads as an answer, and there is none. -->
  <template v-else-if="loaded">
    <div v-if="!devices.length" class="qalum-frame qalum-frame--quiet">
      <div class="qalum-frame__inner nothing__glass">
        <p class="muted">{{ t('remoteNone') }}</p>
      </div>
    </div>

    <template v-else>
    <TabBar :tabs="deviceTabs" :active="selectedDevice" :label="t('uiRemoteTabs')" id-prefix="remote-tab" panel="remote-panel" @select="id => selectedDevice = id" />
    <section id="remote-panel" role="tabpanel" :aria-labelledby="'remote-tab-' + selectedDevice">
    <ul class="devices" :aria-label="t('remoteDevicesLabel')">
      <li v-for="d in devices" v-show="selectedDevice === 'all' || selectedDevice === d.id" :key="d.id" class="qalum-frame qalum-frame--quiet" :data-testid="`remote-device-${d.id}`">
        <div class="qalum-frame__inner device">
          <div class="device__head">
            <h2 :id="`h-remote-${d.id}`" class="device__name">{{ deviceName(d) }}</h2>
            <span class="device__tags">
              <span v-if="d.status !== 'active'" class="tag tag--warn">{{ t('remoteRevokedTag') }}</span>
              <template v-else-if="d.online">
                <span class="tag tag--ok">{{ t('remoteOnline') }}</span>
                <span class="tag">{{ t('remoteOn') }}</span>
                <span class="tag" :class="d.synced ? 'tag--ok' : 'tag--warn'">{{ d.synced ? t('remoteSynced') : t('remoteNotSynced') }}</span>
              </template>
              <span v-else class="tag">{{ t('remoteOffline') }}</span>
            </span>
            <!-- Revoking is the owner's way out for a lost machine, so it is
                 offered whether or not the device is there. -->
            <button
              v-if="d.status === 'active'"
              class="danger device__revoke"
              :disabled="deviceBusy(d)"
              :aria-busy="sending.has(d.id)"
              :aria-describedby="`h-remote-${d.id}`"
              @click="revoke(d)"
            >{{ sending.has(d.id) ? t('remoteRevoking') : t('remoteRevokePairing') }}</button>
          </div>
          <p class="device__meta muted text-sm">
            {{ t('remoteLastSeen', { at: d.last_seen_at ? stamp(d.last_seen_at) : t('never') }) }}
            · {{ t('remotePairedAt', { at: stamp(d.created_at) }) }}<template v-if="d.node"> · {{ t('remoteNode', { node: d.node }) }}</template>
          </p>
          <p class="device__meta muted text-sm">
            {{ t('remoteDeviceKey') }}: {{ keyName(d.device_key) }} · <code class="fp">{{ d.device_key.fingerprint }}</code>
          </p>

          <!-- What the last create, update or delete said: the row it was
               about may be gone, so it is said here. -->
          <Notice
            v-if="deviceResults.has(d.id)"
            class="device__result"
            :data-testid="`remote-device-result-${d.id}`"
            :message="deviceResults.get(d.id)!.message"
            :kind="deviceResults.get(d.id)!.kind"
            dismissible
            @dismiss="dismissDeviceResult(d.id)"
          />
          <template v-if="mayConfigure && deviceReady(d)">
            <div v-if="d.manage_connections" class="device__manage">
              <button
                :disabled="deviceBusy(d) || (editing?.device === d.id && !editing?.connection)"
                :aria-describedby="`h-remote-${d.id}`"
                @click="startNew(d)"
              >{{ t('remoteAddConnection') }}</button>
            </div>
            <p v-else class="device__state muted text-sm">{{ t('remoteManageOffHelp', { device: deviceName(d) }) }}</p>
          </template>

          <form
            v-if="editing?.device === d.id && mayChange(d)"
            class="panel device__form"
            :aria-labelledby="`h-remote-form-${d.id}`"
            @submit.prevent="save(d)"
          >
            <h3 :id="`h-remote-form-${d.id}`">
              {{ editing.connection ? t('remoteFormEdit', { name: editing.connection.name, device: deviceName(d) }) : t('remoteFormNew', { device: deviceName(d) }) }}
            </h3>
            <div class="field">
              <label :for="`rf-name-${d.id}`">{{ t('remoteFieldName') }}</label>
              <input :id="`rf-name-${d.id}`" v-model="form.name" type="text" required maxlength="128" autocomplete="off" spellcheck="false"
                :disabled="!!editing.connection" :aria-describedby="`rf-name-hint-${d.id}`" />
              <small :id="`rf-name-hint-${d.id}`" class="muted">{{ t('remoteFieldNameHelp', { device: deviceName(d) }) }}</small>
            </div>
            <div class="field">
              <label :for="`rf-app-${d.id}`">{{ t('remoteFieldApp') }}</label>
              <input :id="`rf-app-${d.id}`" v-model="form.app" type="text" maxlength="128" autocomplete="off" spellcheck="false" :aria-describedby="`rf-app-hint-${d.id}`" />
              <small :id="`rf-app-hint-${d.id}`" class="muted">{{ t('remoteFieldAppHelp') }}</small>
            </div>
            <div class="field">
              <label :for="`rf-host-${d.id}`">{{ t('remoteFieldHost') }}</label>
              <input :id="`rf-host-${d.id}`" v-model="form.service_host" type="text" maxlength="512" autocomplete="off" spellcheck="false"
                placeholder="127.0.0.1" :aria-describedby="`rf-host-hint-${d.id}`" />
              <small :id="`rf-host-hint-${d.id}`" class="muted">{{ t('remoteFieldHostHelp') }}</small>
            </div>
            <div class="field">
              <label :for="`rf-port-${d.id}`">{{ t('remoteFieldPort') }}</label>
              <input :id="`rf-port-${d.id}`" v-model.number="form.service_port" type="number" required min="1" max="65535" inputmode="numeric" />
            </div>
            <div class="field">
              <label :for="`rf-protocol-${d.id}`">{{ t('remoteFieldProtocol') }}</label>
              <select :id="`rf-protocol-${d.id}`" v-model="form.service_protocol">
                <option value="http">http</option>
                <option value="https">https</option>
              </select>
            </div>
            <template v-if="form.service_protocol === 'https'">
              <div class="field">
                <label :for="`rf-sni-${d.id}`">{{ t('remoteFieldSni') }}</label>
                <input :id="`rf-sni-${d.id}`" v-model="form.service_sni" type="text" maxlength="512" autocomplete="off" spellcheck="false"
                  placeholder="localhost" :aria-describedby="`rf-sni-hint-${d.id}`" />
                <small :id="`rf-sni-hint-${d.id}`" class="muted">{{ t('remoteFieldSniHelp') }}</small>
              </div>
              <label class="check">
                <input v-model="form.service_tls_verify" type="checkbox" />
                <span>{{ t('remoteFieldTlsVerify') }}</span>
              </label>
            </template>
            <div class="field">
              <label :for="`rf-restart-${d.id}`">{{ t('remoteFieldRestart') }}</label>
              <select :id="`rf-restart-${d.id}`" v-model="form.restart">
                <option value="">{{ t('remoteRestartNo') }}</option>
                <option value="always">{{ t('remoteRestartAlways') }}</option>
                <option value="unless-stopped">{{ t('remoteRestartUnlessStopped') }}</option>
              </select>
            </div>
            <label class="check">
              <input v-model="form.detach" type="checkbox" />
              <span>{{ t('remoteFieldDetach') }}</span>
            </label>
            <label class="check">
              <input v-model="form.inspect" type="checkbox" />
              <span>{{ t('remoteFieldInspect') }}</span>
            </label>
            <template v-if="form.inspect">
              <div class="field">
                <label :for="`rf-entries-${d.id}`">{{ t('remoteFieldInspectEntries') }}</label>
                <input :id="`rf-entries-${d.id}`" v-model.number="form.inspect_max_entries" type="number" min="0" inputmode="numeric" :aria-describedby="`rf-limit-hint-${d.id}`" />
              </div>
              <div class="field">
                <label :for="`rf-mb-${d.id}`">{{ t('remoteFieldInspectMb') }}</label>
                <input :id="`rf-mb-${d.id}`" v-model.number="form.inspect_max_mb" type="number" min="0" inputmode="numeric" :aria-describedby="`rf-limit-hint-${d.id}`" />
                <small :id="`rf-limit-hint-${d.id}`" class="muted">{{ t('remoteFieldInspectLimitHelp') }}</small>
              </div>
            </template>
            <div class="device__form-actions">
              <button class="primary" type="submit" :disabled="busy.has(formKey(d))" :aria-busy="sending.has(formKey(d))">
                {{ sending.has(formKey(d)) ? t('remoteSaving') : t('remoteSave') }}
              </button>
              <button type="button" class="link" :disabled="busy.has(formKey(d))" @click="editing = null">{{ t('cancel') }}</button>
            </div>
          </form>

          <p v-if="d.status !== 'active'" class="device__state">{{ t('remoteRevokedHelp') }}</p>
          <p v-else-if="!d.online" class="device__state">{{ t('remoteOfflineHelp') }}</p>
          <p v-else-if="!d.synced" class="device__state">{{ t('remoteNotSyncedHelp') }}</p>
          <p v-else-if="!d.connections?.length" class="device__state muted">{{ t('remoteNoConnections') }}</p>
          <div
            v-else
            class="table-scroll device__table"
            tabindex="0"
            role="region"
            :aria-label="t('remoteConnectionsOf', { device: deviceName(d) })"
          >
            <table class="table table--middle">
              <caption class="sr-only">{{ t('remoteConnectionsOf', { device: deviceName(d) }) }}</caption>
              <thead>
                <tr>
                  <th scope="col">{{ t('remoteColConnection') }}</th>
                  <th scope="col">{{ t('remoteColState') }}</th>
                  <th scope="col">{{ t('remoteColOrigin') }}</th>
                  <th scope="col">{{ t('remoteColAddress') }}</th>
                  <th scope="col"><span class="sr-only">{{ t('colActionsLabel') }}</span></th>
                </tr>
              </thead>
              <tbody>
                <template v-for="c in d.connections" :key="c.id">
                <tr :class="{ 'has-result': results.has(actionKey(d, c)) }">
                  <td>
                    <strong :id="labelId(d, c)">{{ labelOf(c) }}</strong>
                    <code class="cell-sub id">{{ c.target }}</code>
                  </td>
                  <td><span class="tag" :class="stateClass(c)">{{ stateText(c) }}</span></td>
                  <td>{{ originText(c) }}</td>
                  <td class="address">
                    <template v-if="c.state !== 'closed' && c.public_url">
                      <a v-if="webAddress(c.public_url)" :href="webAddress(c.public_url)" target="_blank" rel="noopener noreferrer">
                        <code class="id">{{ c.public_url }}</code><span class="sr-only">{{ t('opensInNewTab') }}</span>
                      </a>
                      <code v-else class="id">{{ c.public_url }}</code>
                    </template>
                    <span v-else-if="c.expected_url" class="muted text-sm">{{ t('remoteExpected', { url: c.expected_url }) }}</span>
                    <span v-else class="muted text-sm">{{ t('remoteAssignedOnOpen') }}</span>
                  </td>
                  <td>
                    <div class="actions">
                      <button
                        v-if="c.state === 'closed'"
                        class="primary"
                        :disabled="deviceBusy(d) || !mayAct(d)"
                        :aria-busy="sending.has(actionKey(d, c))"
                        :aria-describedby="labelId(d, c)"
                        @click="act(d, c, 'open')"
                      >{{ sending.has(actionKey(d, c)) ? t('remoteOpening') : t('remoteOpen') }}</button>
                      <button
                        v-else-if="c.instance_id"
                        class="danger"
                        :disabled="deviceBusy(d) || !mayAct(d)"
                        :aria-busy="sending.has(actionKey(d, c))"
                        :aria-describedby="labelId(d, c)"
                        @click="act(d, c, 'close')"
                      >{{ sending.has(actionKey(d, c)) ? t('remoteClosing') : t('remoteClose') }}</button>
                      <template v-if="mayChange(d) && editable(c)">
                        <button
                          :disabled="deviceBusy(d)"
                          :aria-describedby="labelId(d, c)"
                          @click="startEdit(d, c)"
                        >{{ t('remoteEditConnection') }}</button>
                        <button
                          class="danger"
                          :disabled="deviceBusy(d)"
                          :aria-busy="sending.has(actionKey(d, c))"
                          :aria-describedby="labelId(d, c)"
                          @click="removeConnection(d, c)"
                        >{{ t('remoteDeleteConnection') }}</button>
                      </template>
                    </div>
                  </td>
                </tr>
                <!-- The answer to the button on the row above, right under it. -->
                <tr v-if="results.has(actionKey(d, c))" class="result-row" :data-testid="`remote-result-${d.id}-${c.id}`">
                  <td colspan="5">
                    <Notice
                      class="result"
                      :message="results.get(actionKey(d, c))!.message"
                      :kind="results.get(actionKey(d, c))!.kind"
                      dismissible
                      @dismiss="dismissResult(actionKey(d, c))"
                    />
                  </td>
                </tr>
                </template>
              </tbody>
            </table>
          </div>
        </div>
      </li>
    </ul>
    </section>
    </template>
  </template>
</template>

<style scoped>
.nothing__glass {
  padding: var(--space-7) var(--space-5);
  text-align: center;
}

/* minmax(0, 1fr): a grid item is otherwise as wide as its widest content,
   and a connections table would widen the page instead of scrolling. */
.devices {
  display: grid;
  grid-template-columns: minmax(0, 1fr);
  gap: var(--space-4);
}

.device {
  padding: var(--space-4);
}

.device__head {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-2) var(--space-3);
}

.device__name {
  overflow-wrap: anywhere;
}

.device__tags {
  display: inline-flex;
  flex-wrap: wrap;
  gap: var(--space-1);
}

.device__revoke {
  margin-left: auto;
}

.device__meta {
  margin-top: var(--space-1);
  overflow-wrap: anywhere;
}

.device__state {
  margin-top: var(--space-3);
}

.device__table {
  margin-top: var(--space-3);
}

/* A public address breaks anywhere rather than pushing the buttons out. The
   "opens in a new tab" text is .sr-only, absolutely positioned: the link is
   its positioned ancestor so it cannot escape the scroller (see
   TunnelAddress). */
.address {
  overflow-wrap: anywhere;
  min-width: 10rem;
}

.address a {
  position: relative;
}

.actions {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-2);
}

.actions button {
  white-space: nowrap;
}

.device__result {
  margin-top: var(--space-3);
  margin-bottom: 0;
  overflow-wrap: anywhere;
}

.device__manage {
  margin-top: var(--space-3);
}

.device__form {
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
  max-inline-size: 36rem;
  margin-top: var(--space-3);
}

.device__form-actions {
  display: flex;
  gap: var(--space-3);
  align-items: center;
}

/* The result belongs to the row above it: no rule between them. */
.has-result td {
  border-bottom: 0;
}

.result-row td {
  padding-top: 0;
}

.result {
  margin-bottom: 0;
  overflow-wrap: anywhere;
}
</style>

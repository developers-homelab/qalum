<script setup lang="ts">
// DomainList is the tunnel domains (DESIGN.qalum-settings.md): the
// deployment configuration's, which cannot be changed here, and the ones an
// administrator added, stored as domains.<n>.* items. Adding or removing one is
// saved at once and asks first; the server refuses removing one while tunnels
// are open, and refuses a host that overlaps another or the control host.
import { computed, ref } from 'vue'
import * as api from '../../api'
import type { SettingList } from '../../api'
import { ask } from '../../confirm'
import { msg, t } from '../../i18n'
import type { Deferred } from '../../i18n'
import InfoNote from '../../components/InfoNote.vue'
import { requestError } from '../../requestState'
import { providerLabel } from '../../settingText'

const props = defineProps<{ list: SettingList; nextIndex: number }>()
const emit = defineEmits<{ saved: [body: api.SettingsBody]; notice: [message: Deferred | string, kind: 'ok' | 'error'] }>()

const busy = ref(false)
const form = ref({ id: '', host: '', default: false, reserved: '' })
const canAdd = computed(() => props.list.writable && form.value.id.trim() !== '' && form.value.host.trim() !== '')

async function add() {
  if (!canAdd.value || busy.value) return
  const n = props.nextIndex
  const values: Record<string, string> = {
    [`domains.${n}.id`]: form.value.id.trim(),
    [`domains.${n}.host`]: form.value.host.trim(),
  }
  if (form.value.default) values[`domains.${n}.default`] = 'true'
  if (form.value.reserved.trim()) values[`domains.${n}.reservedLabels`] = form.value.reserved.trim()
  busy.value = true
  try {
    const body = await api.setSettings('global', values)
    emit('notice', msg('domainsAdded', { host: form.value.host.trim() }), 'ok')
    form.value = { id: '', host: '', default: false, reserved: '' }
    emit('saved', body)
  } catch (e) {
    emit('notice', requestError(e), 'error')
  } finally {
    busy.value = false
  }
}

async function remove(item: api.SettingItem) {
  if (busy.value) return
  const host = item.fields.host || item.fields.id
  if (!(await ask({ message: msg('domainsRemoveConfirm', { host }), confirmLabel: msg('domainsRemove'), danger: true }))) return
  const values: Record<string, null> = {}
  for (const f of props.list.fields) {
    const field = f.name.slice(f.name.lastIndexOf('.') + 1)
    if (f.providers.includes('global')) values[`domains.${item.index}.${field}`] = null
  }
  busy.value = true
  try {
    const body = await api.setSettings('global', values)
    emit('notice', msg('domainsRemoved', { host }), 'ok')
    emit('saved', body)
  } catch (e) {
    emit('notice', requestError(e), 'error')
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <section class="domains" aria-labelledby="h-domains">
    <h3 id="h-domains">{{ t('domainsTitle') }}</h3>
    <p class="muted text-sm">{{ t('domainsIntro') }}</p>
    <p v-if="!list.items.length" class="empty">{{ t('domainsNone') }}</p>
    <div v-else class="table-scroll" tabindex="0" role="region" :aria-label="t('domainsTitle')">
      <table class="table table--middle">
        <caption class="sr-only">{{ t('domainsTitle') }}</caption>
        <thead>
          <tr>
            <th scope="col">{{ t('domainsColId') }}</th>
            <th scope="col">{{ t('domainsColHost') }}</th>
            <th scope="col">{{ t('domainsColDefault') }}</th>
            <th scope="col">{{ t('domainsColReserved') }}</th>
            <th scope="col">{{ t('domainsColSource') }}</th>
            <th scope="col"><span class="sr-only">{{ t('colActionsLabel') }}</span></th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="item in list.items" :key="item.index">
            <td><code>{{ item.fields.id }}</code></td>
            <td :id="`domain-${item.index}`">{{ item.fields.host }}</td>
            <td><span v-if="item.fields.default === 'true'" class="tag tag--ok">{{ t('domainsDefaultYes') }}</span></td>
            <td class="text-sm">{{ item.fields.reservedLabels || '' }}</td>
            <td><span class="tag" :class="item.provider === 'global' ? 'tag--accent' : 'tag--code'">{{ providerLabel(item.provider) }}</span></td>
            <td>
              <button v-if="item.writable" class="danger" :disabled="busy" :aria-describedby="`domain-${item.index}`"
                @click="remove(item)">{{ t('domainsRemove') }}</button>
            </td>
          </tr>
        </tbody>
      </table>
    </div>
    <form v-if="list.writable" class="add panel" :aria-label="t('domainsAdd')" @submit.prevent="add">
      <div class="field">
        <label class="field-label" for="domain-id">{{ t('domainsColId') }}</label>
        <input id="domain-id" v-model="form.id" type="text" spellcheck="false" />
      </div>
      <div class="field">
        <label class="field-label" for="domain-host">{{ t('domainsColHost') }}</label>
        <input id="domain-host" v-model="form.host" type="text" spellcheck="false" placeholder="tunnel.example.com" />
      </div>
      <div class="field">
        <label class="field-label" for="domain-reserved">{{ t('domainsColReserved') }}</label>
        <input id="domain-reserved" v-model="form.reserved" type="text" spellcheck="false" />
      </div>
      <label class="check"><input v-model="form.default" type="checkbox" /> <span>{{ t('domainsColDefault') }}</span></label>
      <div class="actions"><button class="primary" type="submit" :disabled="!canAdd || busy">{{ t('domainsAdd') }}</button></div>
    </form>
    <InfoNote v-if="list.writable" tone="quiet">{{ t('domainsDnsNote') }}</InfoNote>
  </section>
</template>

<style scoped>
.domains {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  margin-top: var(--space-6);
}

.add {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(10rem, 1fr));
  gap: var(--space-3);
  align-items: end;
}
</style>

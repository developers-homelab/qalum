<script setup lang="ts">
import { computed, ref, useId, watch } from 'vue'
import type { Connection } from '../api'
import { bytes, duration } from '../format'
import { t } from '../i18n'
import { can } from '../session'
import AppIcon from './AppIcon.vue'
import SearchField from './SearchField.vue'
import TunnelAddress from './TunnelAddress.vue'

const props = defineProps<{
  connections: Connection[]
  age?: number
  showOwner?: boolean
  busy?: string | Set<string> | null
  readonly?: boolean
  disabled?: boolean
  hasMore?: boolean
}>()
defineEmits<{ close: [conn: Connection] }>()
const uid = useId()
const query = ref(''), device = ref('')
const sort = ref('elapsed_seconds'), ascending = ref(true)
const isBusy = (id: string) => typeof props.busy === 'string' ? props.busy === id : props.busy?.has(id) === true
const mayClose = computed(() => !props.readonly && can(props.showOwner ? 'tunnels:close.any' : 'tunnels:close'))
const devices = computed(() => [...new Map(props.connections.map(c => [c.credential_id, c.credential_label || c.credential_id])).entries()])
watch(devices, list => { if (device.value && !list.some(([id]) => id === device.value)) device.value = '' })
const rows = computed(() => {
  const needle = query.value.toLocaleLowerCase().trim()
  return props.connections.filter(c => (!device.value || c.credential_id === device.value) &&
    [c.public_host, c.prefix, c.credential_label, c.credential_id, c.client_address, c.principal_name, c.principal_id].join(' ').toLocaleLowerCase().includes(needle))
    .sort((a,b) => {
      const result = sort.value === 'public_host' ? (a.public_host || a.prefix).localeCompare(b.public_host || b.prefix) :
        sort.value === 'requests' ? a.requests-b.requests : sort.value === 'traffic' ? (a.bytes_in+a.bytes_out)-(b.bytes_in+b.bytes_out) : a.elapsed_seconds-b.elapsed_seconds
      return (ascending.value ? result : -result) || a.session_id.localeCompare(b.session_id)
    })
})
function order(key: string) {
  ascending.value = key === sort.value ? !ascending.value : key === 'public_host' || key === 'elapsed_seconds'
  sort.value = key
}
const reset = () => { query.value = ''; device.value = '' }
</script>

<template>
  <section class="connection-sheet">
    <div class="connection-tools">
      <h2><span class="connection-dot" aria-hidden="true" />{{ t('uiOpen') }} <span class="count" aria-live="polite">{{ query || device ? rows.length + ' / ' : '' }}{{ connections.length }}</span></h2>
      <div class="connection-filters">
        <SearchField v-model="query" :label="t(showOwner ? 'uiSearchAllConnections' : 'uiSearchConnections')" />
        <label><span class="sr-only">{{ t('colDevice') }}</span><select v-model="device"><option value="">{{ t('uiAllDevices') }}</option><option v-for="[id,name] in devices" :key="id" :value="id">{{ name }}</option></select></label>
      </div>
    </div>
    <p v-if="hasMore" class="connection-hint">{{ t('uiLoadedFilter') }}</p>
    <div v-if="rows.length" class="table-scroll connection-scroll" tabindex="0" role="region" :aria-label="t('connections')">
      <table class="table table--middle connection-table">
        <caption class="sr-only">{{ t('connections') }}</caption>
        <thead><tr>
          <th v-if="showOwner" scope="col">{{ t('colOwner') }}</th>
          <th scope="col" :aria-sort="sort === 'public_host' ? ascending ? 'ascending' : 'descending' : undefined"><button class="sort-button" @click="order('public_host')">{{ t('colPublicHost') }}<AppIcon name="chevron" :size="12" /></button></th>
          <th scope="col" class="connection-device">{{ t('uiSourceDevice') }}</th>
          <th v-for="[key,label] in [['elapsed_seconds','colUptime'],['requests','colRequests'],['traffic','colTraffic']] as const" :key="key" scope="col" class="num" :aria-sort="sort === key ? ascending ? 'ascending' : 'descending' : undefined"><button class="sort-button" @click="order(key)">{{ t(label) }}<AppIcon name="chevron" :size="12" /></button></th>
          <th v-if="mayClose" scope="col"><span class="sr-only">{{ t('colActionsLabel') }}</span></th>
        </tr></thead>
        <tbody><tr v-for="conn in rows" :key="conn.session_id">
          <td v-if="showOwner" class="connection-owner">{{ conn.principal_name || conn.principal_id }}</td>
          <td class="connection-host"><span class="connection-symbol" aria-hidden="true"><AppIcon name="tunnels" :size="18" /></span><TunnelAddress :host="conn.public_host" :prefix="conn.prefix" /></td>
          <td class="connection-device"><span class="device-label"><AppIcon name="device" :size="16" />{{ conn.credential_label || conn.credential_id }}</span><span class="cell-sub">{{ conn.client_address || '-' }} <span v-if="conn.client_address_trusted" class="tag" :title="t('trustedAddress')">proxy</span></span></td>
          <td class="num connection-duration">{{ duration(conn.elapsed_seconds + (age ?? 0)) }}</td>
          <td class="num connection-requests" :data-label="t('colRequests')">{{ conn.requests.toLocaleString() }}</td>
          <td class="num connection-traffic" :data-label="t('colTraffic')">{{ bytes(conn.bytes_in + conn.bytes_out) }}</td>
          <td v-if="mayClose" class="connection-actions"><button class="danger quiet-close" :disabled="disabled || isBusy(conn.session_id)" :aria-busy="isBusy(conn.session_id)" :aria-describedby="uid + '-' + conn.session_id" @click="$emit('close', conn)">{{ isBusy(conn.session_id) ? t('closing') : t('close') }}</button><span :id="uid + '-' + conn.session_id" class="sr-only">{{ conn.public_host || conn.prefix }} · {{ conn.credential_label || conn.credential_id }}</span></td>
        </tr></tbody>
      </table>
    </div>
    <div v-else class="empty"><p>{{ query || device ? t('uiNoMatchingConnections') : t('noConnections') }}</p><button v-if="query || device" @click="reset">{{ t('uiResetFilters') }}</button></div>
    <footer v-if="$slots.status" class="connection-footer"><slot name="status" /></footer>
  </section>
</template>

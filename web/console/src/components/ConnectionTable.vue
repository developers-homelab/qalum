<script setup lang="ts">
// ConnectionTable is the live view both consoles use (CN-051). The admin one
// adds an owner column; the user one already knows whose these are.
//
// CN-051 names every value this table has to report, so no column is ever
// dropped to make it fit. Below the narrow breakpoint the device and the
// source address fold into the cell for the host they belong to instead --
// still shown, one line further down -- and the table scrolls rather than
// hiding anything.
import type { Connection } from '../api'
import { bytes, duration } from '../format'
import { t } from '../i18n'
import { hasPermission } from '../requestState'
import TunnelAddress from './TunnelAddress.vue'

const props = defineProps<{
  connections: Connection[]
  /** Seconds since the rows were read, added to each uptime: a pushed view
   * re-reads only when something changes, while uptime always does. */
  age?: number
  showOwner?: boolean
  busy?: string | Set<string> | null
  readonly?: boolean
  disabled?: boolean
}>()
defineEmits<{ close: [conn: Connection] }>()

const isBusy = (id: string) => typeof props.busy === 'string' ? props.busy === id : props.busy?.has(id) === true
const mayClose = () => !props.readonly && hasPermission(props.showOwner ? 'tunnels:close.any' : 'tunnels:close')
</script>

<template>
  <!-- Nothing open is a view of empty water, not a blank rectangle. This is
       only reached when the load succeeded -- a failed one renders nothing at
       all, because an empty answer beside an error reads as an answer. -->
  <div v-if="!connections.length" class="qalum-frame qalum-frame--quiet">
    <div class="qalum-frame__inner nothing__glass">
      <p class="muted">{{ t('noConnections') }}</p>
    </div>
  </div>

  <div
    v-else
    class="table-scroll table-scroll--bounded"
    tabindex="0"
    role="region"
    :aria-label="t('connections')"
  >
    <!-- Middle, not top: the copy button and Close make every row 44px
         tall, and top-aligned text sat above the link they centre on. -->
    <table class="table table--middle">
      <caption class="sr-only">{{ t('connections') }}</caption>
      <thead>
        <tr>
          <th v-if="showOwner" scope="col">{{ t('colOwner') }}</th>
          <th scope="col">{{ t('colPublicHost') }}</th>
          <th scope="col" class="fold-away">{{ t('colDevice') }}</th>
          <th scope="col" class="fold-away">{{ t('colAddress') }}</th>
          <th scope="col" class="num">{{ t('colUptime') }}</th>
          <th scope="col" class="num">{{ t('colRequests') }}</th>
          <th scope="col" class="num">{{ t('colTraffic') }}</th>
          <th v-if="mayClose()" scope="col"><span class="sr-only">{{ t('colActionsLabel') }}</span></th>
        </tr>
      </thead>
      <tbody>
        <tr v-for="conn in connections" :key="conn.session_id">
          <td v-if="showOwner">
            {{ conn.principal_name || conn.principal_id }}
          </td>
          <td>
            <TunnelAddress :host="conn.public_host" :prefix="conn.prefix" />
            <span class="cell-sub cell-sub--folded">
              {{ conn.credential_label || conn.credential_id }}
              · {{ conn.client_address || '-' }}
              <span v-if="conn.client_address_trusted" class="tag" :title="t('trustedAddress')">proxy</span>
            </span>
          </td>
          <td class="fold-away">{{ conn.credential_label || conn.credential_id }}</td>
          <td class="fold-away">
            {{ conn.client_address || '-' }}
            <span v-if="conn.client_address_trusted" class="tag" :title="t('trustedAddress')">proxy</span>
          </td>
          <td class="num">{{ duration(conn.elapsed_seconds + (age ?? 0)) }}</td>
          <td class="num">{{ conn.requests }}</td>
          <td class="num">{{ bytes(conn.bytes_in + conn.bytes_out) }}</td>
          <td v-if="mayClose()">
            <div class="actions">
              <button
                class="danger"
                :disabled="disabled || isBusy(conn.session_id)"
                :aria-busy="isBusy(conn.session_id)"
                @click="$emit('close', conn)"
              >
                {{ isBusy(conn.session_id) ? t('closing') : t('close') }}
              </button>
            </div>
          </td>
        </tr>
      </tbody>
    </table>
  </div>
</template>

<style scoped>
.nothing__glass {
  padding: var(--space-7) var(--space-5);
  text-align: center;
}

/* A long public host (web-demo.tunnel.example.developers-homelab...) used to squeeze
   every other column to its narrowest: "1h 0m" and "354 KiB" broke at the
   space and a CJK "關閉" stacked one character per line. Counters and the
   button keep their width, so the host -- which breaks at its hyphens -- is
   the column that gives way, and the region scrolls when even that is not
   enough. */
td.num,
.actions button {
  white-space: nowrap;
}
</style>

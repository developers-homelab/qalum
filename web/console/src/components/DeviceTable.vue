<script setup lang="ts">
// DeviceTable renders device keys, the one credential a device login is
// (AUTH-002), on the owner's page and on an administrator's view of a user.
//
// A key is named by its hostname and its key id (AUTH-015), and the list says
// which key holds a live channel right now (CN-062): without that nobody can
// tell which entry is the machine in front of them.
//
// A revoked key stays listed and says so: CN-061 forbids presenting revocation
// as deletion, because the row survives to keep the audit trail meaningful. It
// stays listed at full contrast, too. The row used to be dimmed, which put it
// near the threshold where the text stops being readable -- and a row nobody
// can read is hidden in every way that matters, which is the thing CN-061 is
// there to prevent. What marks it is a badge and a rule down the side of the
// row, both of which survive being looked at.
import type { DeviceKey } from '../api'
import { stamp } from '../format'
import { t } from '../i18n'

defineProps<{
  keys: DeviceKey[]
  /** What an empty list says: the owner is told how to add one, an
   * administrator only that there is none. */
  empty: string
  busy?: string | null
  readonly?: boolean
  disabled?: boolean
}>()
defineEmits<{ revoke: [key: DeviceKey] }>()
</script>

<template>
  <p v-if="!keys.length" class="empty">{{ empty }}</p>

  <div v-else class="table-scroll" tabindex="0" role="region" :aria-label="t('myDeviceKeys')">
    <table class="table table--compact">
      <caption class="sr-only">{{ t('myDeviceKeys') }}</caption>
      <thead>
        <tr>
          <th scope="col">{{ t('devices') }}</th>
          <th scope="col" class="fold-away">{{ t('fingerprint') }}</th>
          <th scope="col">{{ t('lastUsed') }}</th>
          <th scope="col">{{ t('colState') }}</th>
          <th v-if="!readonly" scope="col"><span class="sr-only">{{ t('colActionsLabel') }}</span></th>
        </tr>
      </thead>
      <tbody>
        <tr v-for="k in keys" :key="k.id" :class="{ 'is-revoked': !!k.revoked_at }">
          <td>
            <strong>{{ k.label || k.hostname || k.id }}</strong>
            <code v-if="k.label || k.hostname" class="cell-sub id">{{ k.label && k.hostname ? `${k.hostname} · ${k.id}` : k.id }}</code>
            <!-- AUTH-027: when and from where, so a key nobody here
                 remembers adding stands out. -->
            <span class="cell-sub">
              {{ t('addedAt') }} {{ stamp(k.created_at) }}<template v-if="k.registered_from"> · {{ t('registeredFrom') }} {{ k.registered_from }}</template>
            </span>
            <code class="cell-sub cell-sub--folded fp">{{ k.fingerprint }}</code>
          </td>
          <td class="fold-away"><code class="fp">{{ k.fingerprint }}</code></td>
          <td>{{ k.last_used_at ? stamp(k.last_used_at) : t('never') }}</td>
          <td>
            <span v-if="k.revoked_at" class="tag tag--warn">{{ t('stateRevoked') }}</span>
            <span v-else-if="k.connected" class="tag tag--ok">{{ t('stateConnected') }}</span>
            <span v-else class="tag">{{ t('stateIdle') }}</span>
          </td>
          <td v-if="!readonly">
            <div class="actions">
              <button
                v-if="!k.revoked_at"
                class="danger"
                :disabled="disabled || busy === k.id"
                :aria-busy="busy === k.id"
                @click="$emit('revoke', k)"
              >
                {{ busy === k.id ? t('revoking') : t('revoke') }}
              </button>
            </div>
          </td>
        </tr>
      </tbody>
    </table>
  </div>
</template>

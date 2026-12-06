<script setup lang="ts">
// ApiKeyTable renders API keys (AUTH-004) on the owner's page and on an
// administrator's view of a user. Like a device key, a revoked one stays
// listed and legible (CN-061), and the list says which key holds a live
// channel right now (CN-062).
import type { ApiKey } from '../api'
import { stamp } from '../format'
import { t } from '../i18n'

defineProps<{
  keys: ApiKey[]
  empty: string
  busy?: string | null
  readonly?: boolean
  disabled?: boolean
}>()
defineEmits<{ revoke: [key: ApiKey] }>()
</script>

<template>
  <p v-if="!keys.length" class="empty">{{ empty }}</p>

  <div v-else class="table-scroll" tabindex="0" role="region" :aria-label="t('myApiKeys')">
    <table class="table table--compact">
      <caption class="sr-only">{{ t('myApiKeys') }}</caption>
      <thead>
        <tr>
          <th scope="col">{{ t('apiKeyLabel') }}</th>
          <th scope="col">{{ t('lastUsed') }}</th>
          <th scope="col">{{ t('colState') }}</th>
          <th v-if="!readonly" scope="col"><span class="sr-only">{{ t('colActionsLabel') }}</span></th>
        </tr>
      </thead>
      <tbody>
        <tr v-for="k in keys" :key="k.id" :class="{ 'is-revoked': !!k.revoked_at }">
          <td>
            <strong>{{ k.label || k.id }}</strong>
            <code v-if="k.label" class="cell-sub id">{{ k.id }}</code>
            <span class="cell-sub">{{ t('addedAt') }} {{ stamp(k.created_at) }}</span>
          </td>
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

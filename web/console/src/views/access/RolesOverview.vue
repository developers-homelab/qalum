<script setup lang="ts">
// 角色總覽: every role in one full-width list -- what it is called, how many
// permissions it includes and how many accounts hold it. Picking one opens its
// page, as picking an account does. A holder of roles:write creates a custom
// role here (the header's action).
//
// This was three boxes side by side -- the roles as cards, the chosen one's
// permissions, its holders -- each squeezed to a third of the page.
import { computed, ref } from 'vue'
import * as api from '../../api'
import type { Role } from '../../api'
import AppIcon from '../../components/AppIcon.vue'
import InfoNote from '../../components/InfoNote.vue'
import Notice from '../../components/Notice.vue'
import SearchField from '../../components/SearchField.vue'
import { t } from '../../i18n'
import type { Deferred } from '../../i18n'
import { roleDescription, roleName } from '../../permissionText'
import { hasPermission, requestError } from '../../requestState'

const props = defineProps<{ roles: Role[]; creating: boolean }>()
const emit = defineEmits<{ created: [role: string]; 'update:creating': [open: boolean] }>()

const search = ref('')
const shown = computed(() => {
  const q = search.value.trim().toLowerCase()
  return props.roles.filter((r) => !q || r.name.toLowerCase().includes(q) || roleName(r.name).toLowerCase().includes(q))
})

const mayWrite = hasPermission('roles:write')
const busy = ref(false)
const notice = ref<Deferred | string>('')
const noticeKind = ref<'ok' | 'error'>('ok')
const form = ref({ name: '', description: '' })

async function create() {
  if (!mayWrite || busy.value || !form.value.name.trim()) return
  busy.value = true
  try {
    const body = await api.createRole({ name: form.value.name.trim(), description: form.value.description.trim() || undefined })
    emit('update:creating', false)
    form.value = { name: '', description: '' }
    emit('created', body.role.name)
  } catch (e) {
    notice.value = requestError(e)
    noticeKind.value = 'error'
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <Notice :message="notice" :kind="noticeKind" @dismiss="notice = ''" />

  <form v-if="props.creating && mayWrite" id="role-create" class="create panel" :aria-label="t('roleCreateTitle')"
    @submit.prevent="create">
    <label class="field">
      <span>{{ t('roleNameLabel') }}</span>
      <input v-model="form.name" type="text" maxlength="64" required />
    </label>
    <label class="field">
      <span>{{ t('roleDescriptionLabel') }}</span>
      <input v-model="form.description" type="text" maxlength="256" />
    </label>
    <div class="create__actions">
      <button class="primary" type="submit" :disabled="busy || !form.name.trim()" :aria-busy="busy">
        {{ busy ? t('creating') : t('create') }}
      </button>
      <button type="button" class="link" :disabled="busy" @click="emit('update:creating', false)">{{ t('cancel') }}</button>
    </div>
  </form>

  <form class="toolbar" role="search" @submit.prevent>
    <SearchField v-model="search" :label="t('rolesSearch')" />
    <span class="toolbar__count">{{ t('accessRolesCount', { count: shown.length }) }}</span>
  </form>

  <p v-if="!shown.length" class="empty">{{ t('rolesNoRolesMatch') }}</p>
  <div v-else class="table-scroll table-scroll--bounded" tabindex="0" role="region" :aria-label="t('rolesList')">
    <table class="table table--compact table--middle">
      <caption class="sr-only">{{ t('rolesList') }}</caption>
      <thead>
        <tr>
          <th scope="col">{{ t('accessColRole') }}</th>
          <th scope="col" class="fold-away">{{ t('roleDescriptionLabel') }}</th>
          <th scope="col" class="num">{{ t('accessColPermissions') }}</th>
          <th scope="col" class="num">{{ t('accessColHolders') }}</th>
        </tr>
      </thead>
      <tbody>
        <tr v-for="r in shown" :key="r.name">
          <td>
            <span class="role-name">
              <RouterLink :to="{ name: 'access-role', params: { name: r.name } }">{{ roleName(r.name) }}</RouterLink>
              <code class="tag tag--code">{{ r.name }}</code>
              <span v-if="r.builtin" class="tag tag--accent"><AppIcon name="lock" :size="12" />{{ t('roleBuiltin') }}</span>
            </span>
            <span class="cell-sub cell-sub--folded">{{ roleDescription(r.name, r.description) }}</span>
          </td>
          <td class="fold-away muted">{{ roleDescription(r.name, r.description) }}</td>
          <td class="num">{{ r.permissions.length }}</td>
          <td class="num">{{ r.user_count }}</td>
        </tr>
      </tbody>
    </table>
  </div>

  <InfoNote tone="quiet" class="foot">{{ t('rolesBuiltinNote') }} {{ t('rolesMergeBody') }}</InfoNote>
</template>

<style scoped>
.create {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(14rem, 1fr));
  gap: var(--space-3);
  align-items: end;
  margin-bottom: var(--space-4);
}

.create__actions {
  display: flex;
  gap: var(--space-2);
  align-items: center;
}

.role-name {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-2);
}

.role-name a {
  font-weight: 600;
}

.foot {
  margin-top: var(--space-4);
}
</style>

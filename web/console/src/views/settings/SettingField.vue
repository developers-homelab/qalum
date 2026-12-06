<script setup lang="ts">
// SettingField is one setting on a settings page: its value and the control
// that changes it, the place the value comes from, when a change takes effect,
// and -- folded away -- every provider in order with what each holds.
//
// A setting the page's scope does not hold a value for inherits: its control
// shows the inherited value, disabled, until "Customize this setting" gives
// the scope a value of its own. "Inherit again" takes that value away (ABP's
// set-to-null), so the next provider down decides once more.
import { computed, ref } from 'vue'
import type { SettingProvider, SettingView } from '../../api'
import { t } from '../../i18n'
import { applyLabel, enumLabel, providerLabel, settingHelp, settingLabel, sourceLabel } from '../../settingText'

const props = defineProps<{
  setting: SettingView
  /** The provider this page writes: user or global. */
  scope: SettingProvider
  /** The pending change: a value, null for "inherit again", undefined for none. */
  edit?: string | null
}>()
const emit = defineEmits<{ change: [value: string | null | undefined] }>()

const open = ref(false)
const id = computed(() => `setting-${props.setting.name.replace(/[^a-zA-Z0-9]/g, '-')}`)

/** Whether the scope holds a value of its own, counting the pending change. */
const overridden = computed(() => {
  if (props.edit === null) return false
  if (props.edit !== undefined) return true
  return props.setting.provider === props.scope
})

/** The value the control shows: the pending one, else the effective one. */
const shown = computed(() => {
  if (typeof props.edit === 'string') return props.edit
  if (props.edit === null) return inherited.value
  return props.setting.value
})

/** What the providers below the scope give. */
const inherited = computed(() => {
  const below = props.setting.chain.slice(props.setting.chain.findIndex((l) => l.provider === props.scope) + 1)
  return below.find((l) => l.has)?.value ?? ''
})

/** The provider the shown value comes from. */
const from = computed<SettingProvider | ''>(() => {
  if (overridden.value) return props.scope
  if (props.edit === null) {
    const below = props.setting.chain.slice(props.setting.chain.findIndex((l) => l.provider === props.scope) + 1)
    return below.find((l) => l.has)?.provider ?? ''
  }
  return props.setting.provider
})

const configSource = computed(() => props.setting.chain.find((l) => l.provider === 'config')?.source ?? '')
const enabled = computed(() => props.setting.writable && overridden.value)
const deployOnly = computed(() => !props.setting.writable && !props.setting.locked &&
  !props.setting.providers.includes(props.scope))

function customize() {
  emit('change', props.setting.value || inherited.value)
}

function inherit() {
  // Back to no change when the scope never had a value; otherwise clear it.
  emit('change', props.setting.provider === props.scope ? null : undefined)
}

function input(event: Event) {
  const el = event.target as HTMLInputElement | HTMLSelectElement | HTMLTextAreaElement
  const value = el instanceof HTMLInputElement && el.type === 'checkbox' ? String(el.checked) : el.value
  emit('change', value)
}
</script>

<template>
  <div class="setting" :class="{ 'is-dirty': edit !== undefined }">
    <div class="setting-text">
      <label class="setting-label" :for="id">{{ settingLabel(setting.name) }}</label>
      <p v-if="settingHelp(setting.name)" :id="`${id}-help`" class="muted text-sm">{{ settingHelp(setting.name) }}</p>
      <div class="setting-meta text-xs">
        <span v-if="from" class="tag" :class="from === 'user' || from === 'global' ? 'tag--accent' : 'tag--code'">
          {{ providerLabel(from) }}<template v-if="from === 'config' && configSource"> · {{ sourceLabel(configSource) }}</template>
        </span>
        <span class="muted">{{ applyLabel(setting.apply) }}</span>
        <button type="button" class="link" :aria-expanded="open" :aria-controls="`${id}-chain`" @click="open = !open">
          {{ t('settingsSourceToggle') }}
        </button>
      </div>
      <p v-if="setting.locked" class="muted text-xs">{{ t('settingsLockedItem') }}</p>
      <p v-else-if="deployOnly" class="muted text-xs">{{ t('settingsDeployOnly') }}</p>
      <div v-if="open" :id="`${id}-chain`" class="chain text-xs">
        <p><span class="muted">{{ t('settingsKey') }}</span> <code>{{ setting.name }}</code></p>
        <ol>
          <li v-for="layer in setting.chain" :key="layer.provider" :class="{ current: layer.provider === setting.provider }">
            <span>{{ providerLabel(layer.provider) }}</span>
            <span v-if="setting.secret">{{ layer.has ? t('settingsSecretSet') : t('settingsNoValue') }}</span>
            <code v-else-if="layer.has">{{ layer.value === '' ? '""' : layer.value }}</code>
            <span v-else class="muted">{{ t('settingsNoValue') }}</span>
            <span v-if="layer.provider === setting.provider" class="muted"> · {{ t('settingsChainCurrent') }}</span>
          </li>
        </ol>
      </div>
    </div>
    <div class="setting-control">
      <span v-if="setting.secret" :id="id" class="muted">{{ setting.has_value ? t('settingsSecretSet') : t('settingsSecretUnset') }}</span>
      <code v-else-if="setting.kind === 'map'" :id="id" class="map">{{ setting.value || '{}' }}</code>
      <label v-else-if="setting.kind === 'bool'" class="check">
        <input :id="id" type="checkbox" :checked="shown === 'true'" :disabled="!enabled" @change="input" />
        <span>{{ shown === 'true' ? t('settingsOn') : t('settingsOff') }}</span>
      </label>
      <select v-else-if="setting.kind === 'enum'" :id="id" :value="shown" :disabled="!enabled" @change="input">
        <option v-for="v in setting.enum" :key="v" :value="v">{{ enumLabel(setting.name, v) }}</option>
      </select>
      <!-- One item per line: an item may hold a comma (an OIDC group DN). -->
      <textarea v-else-if="setting.kind === 'lines'" :id="id" :value="shown" :disabled="!enabled" rows="3" spellcheck="false"
        :aria-describedby="settingHelp(setting.name) ? `${id}-help` : undefined" @input="input"></textarea>
      <input v-else :id="id" type="text" :value="shown" :disabled="!enabled" spellcheck="false"
        :aria-describedby="settingHelp(setting.name) ? `${id}-help` : undefined" @input="input" />
      <div v-if="setting.writable" class="setting-actions">
        <button v-if="overridden" type="button" class="link" @click="inherit">{{ t('settingsInherit') }}</button>
        <button v-else type="button" class="link" @click="customize">{{ t('settingsCustomize') }}</button>
      </div>
    </div>
  </div>
</template>

<style scoped>
.setting {
  display: grid;
  grid-template-columns: minmax(0, 1fr) minmax(12rem, 18rem);
  gap: var(--space-3) var(--space-5);
  padding: var(--space-4) 0;
  border-bottom: 1px solid var(--c-line);
}

.setting.is-dirty {
  box-shadow: inset 3px 0 0 var(--c-accent);
  padding-left: var(--space-3);
}

.setting-label {
  font-weight: 600;
}

.setting-meta {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-2);
  margin-top: var(--space-2);
}

.setting-control {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  min-width: 0;
}

.setting-control input[type='text'],
.setting-control textarea,
.setting-control select {
  width: 100%;
}

/* An inherited value is shown, not editable: it should not look like a field
   waiting for input. */
.setting-control input[type='text']:disabled,
.setting-control textarea:disabled,
.setting-control select:disabled {
  background: var(--c-surface-sunken);
  color: var(--c-text-muted);
  border-style: dashed;
}

.setting-actions {
  display: flex;
  justify-content: flex-end;
}

.chain {
  margin-top: var(--space-2);
  padding: var(--space-2) var(--space-3);
  background: var(--c-surface-sunken);
  border-radius: var(--radius-2);
  overflow-wrap: anywhere;
}

.chain ol {
  margin: var(--space-1) 0 0;
  padding-left: var(--space-5);
}

.chain li {
  display: flex;
  flex-wrap: wrap;
  gap: 0 var(--space-2);
}

.chain li.current {
  font-weight: 600;
}

.map {
  overflow-wrap: anywhere;
}

@media (max-width: 700px) {
  .setting {
    grid-template-columns: minmax(0, 1fr);
  }
}
</style>

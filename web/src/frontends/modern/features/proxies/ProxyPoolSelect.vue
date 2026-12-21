<script setup lang="ts">
import { ExternalLink, X } from '@lucide/vue'
import { ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useApiClient } from '@shared/http/client-context'
import { listProxies, proxyOptionLabel } from '@shared/proxies/api'
import { AppButton, AppIcon, AppIconButton, AppSearchSelect } from '@modern/components/ui'
import ProxyEditor from './ProxyEditor.vue'
const props = defineProps<{ disabled?: boolean; error?: string }>()
const model = defineModel<string[]>({ required: true })
const { t } = useI18n()
const client = useApiClient()
const adding = ref(false)
const selection = ref('')
const labels = ref(new Map<string, string>())
const select = ref<InstanceType<typeof AppSearchSelect>>()
defineExpose({ focus: () => select.value?.focus() })
async function loadLabels(ids: string[]) {
  if (!ids.length) return
  try {
    const result = await listProxies(client, { state: 'all', page_size: 1 }, undefined, true)
    for (const proxy of result.items) {
      const id = String(proxy.id)
      if (ids.includes(id)) labels.value.set(id, proxyOptionLabel(proxy))
    }
  } catch {
    // Keep saved IDs visible if proxy metadata cannot be loaded.
  }
}
async function loadOptions(q: string, signal: AbortSignal) {
  const result = await listProxies(client, { q, state: 'enabled', page_size: 100 }, signal)
  return result.items.filter((proxy) => !model.value.includes(String(proxy.id))).map((proxy) => {
    const label = proxyOptionLabel(proxy)
    labels.value.set(String(proxy.id), label)
    return { value: String(proxy.id), label }
  })
}
function add(id = selection.value) {
  if (!/^[1-9]\d*$/u.test(id) || model.value.includes(id)) return
  model.value = [...model.value, id]
  selection.value = ''
}
watch(model, (ids) => { void loadLabels(ids) }, { immediate: true })
function saved(proxy: import('@shared/proxies/api').ProxyItem) {
  labels.value.set(String(proxy.id), proxyOptionLabel(proxy))
  add(String(proxy.id))
  adding.value = false
}
</script>
<template>
  <div class="modern-proxy-pool">
    <ul v-if="model.length" :aria-label="t('proxies.select')">
      <li v-for="id in model" :key="id">
        <span>{{ labels.get(id) ?? `#${id}` }}</span>
        <AppIconButton :icon="X" :label="t('ui.remove')" size="xs" :disabled="props.disabled" @click="model = model.filter((item) => item !== id)" />
      </li>
    </ul>
    <div class="modern-proxy-pool-actions">
      <AppSearchSelect ref="select" v-model="selection" :label="t('proxies.select')" :placeholder="t('proxies.selectHelp')" :load-options="loadOptions" :disabled="props.disabled" :error="error" />
      <AppButton :disabled="props.disabled || !selection" @click="add()">{{ t('proxies.addToPool') }}</AppButton>
      <AppButton :disabled="props.disabled" @click="adding = true">{{ t('proxies.new') }}</AppButton>
      <AppButton as-child variant="ghost"><a href="/proxies" target="_blank" rel="noopener">{{ t('proxies.manage') }}<AppIcon :icon="ExternalLink" size="sm" /></a></AppButton>
    </div>
    <ProxyEditor v-if="adding" @close="adding = false" @saved="saved" />
  </div>
</template>
<style scoped>
.modern-proxy-pool { display: grid; gap: var(--modern-space-2); min-width: 0; }
.modern-proxy-pool ul { display: grid; gap: var(--modern-space-1); margin: 0; padding: 0; list-style: none; }
.modern-proxy-pool li { display: flex; align-items: center; justify-content: space-between; gap: var(--modern-space-2); min-height: 34px; border-bottom: var(--modern-line-width) solid var(--modern-border); }
.modern-proxy-pool-actions { display: flex; flex-wrap: wrap; align-items: end; gap: var(--modern-space-2); }
.modern-proxy-pool-actions > :first-child { flex: 1 1 220px; min-width: 0; }
</style>

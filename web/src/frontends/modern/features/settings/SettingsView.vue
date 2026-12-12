<script setup lang="ts">
import { useResetCreditPolicy } from '@shared/use-reset-credit-policy'
import ResetCreditDetails from '../settings/ResetCreditDetails.vue'
import { useMobileLayout } from '@modern/app/use-mobile-layout'
import { useRoute, useRouter } from 'vue-router'
import { ArrowLeft, ChevronRight } from '@lucide/vue'
import ProxySelect from '../proxies/ProxySelect.vue'
import { codexLiveModes } from '@shared/codex-live'
import {
  Cable,
  Database,
  FlaskConical,
  ScanText,
  Globe,
  Monitor,
  RotateCcw,
  Route,
  Save,
  Search,
  Server,
  SlidersHorizontal,
  X,
} from '@lucide/vue'
import { useQuery } from '@tanstack/vue-query'
import { computed, nextTick, onScopeDispose, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { routeStrategies, type SettingKey, type SettingNumber } from '@modern/api/settings'
import { autoModelDraft, defaultAutoModel, validAutoDraft } from '@modern/api/auto-model'
import { getSystemInfo, systemInfoKey } from '@modern/api/system'
import { usePageRefresh } from '@modern/app/page-refresh'
import { useURLState } from '@modern/app/url-state'
import {
  AppBadge,
  AppButton,
  AppCollectionState,
  AppConfirmDialog,
  AppIcon,
  AppIconButton,
  AppPanel,
  AppSegmentedControl,
  AppSwitch,
  AppTextArea,
  AppTextField,
} from '@modern/components/ui'
import { useLoadingActivity } from '@modern/components/ui/loading'
import AppDraftGuard from '@modern/components/AppDraftGuard.vue'
import { useApiClient } from '@shared/http/client-context'
import FrontendPicker from './FrontendPicker.vue'
import { validAudit } from '@modern/api/experimental'
import AutoModelEditor from './AutoModelEditor.vue'
import JevSettingsEditor from './JevSettingsEditor.vue'
import RequestAuditEditor from './RequestAuditEditor.vue'
import RequestRedactionEditor from './RequestRedactionEditor.vue'
import SettingItem from './SettingItem.vue'
import SettingsHeadersEditor from './SettingsHeadersEditor.vue'
import SettingsNumberField from './SettingsNumberField.vue'
import SettingsSystemInfo from './SettingsSystemInfo.vue'
import ErrorRulesEditor from '../config/ErrorRulesEditor.vue'
import type { HeaderSetting } from './settings-draft'
import { useSettingsEditor } from './use-settings-editor'

const { t, n } = useI18n()
const isMobile = useMobileLayout()
const route = useRoute()
const router = useRouter()
const { modes: resetModes } = useResetCreditPolicy()
const liveOptions = computed(() =>
  codexLiveModes.map((value) => ({ value, label: t('settingsForm.liveModes.' + value) })),
)
const redactionInvalid = ref(false)
const errorRulesPending = ref(false)
const errorRulesEditor = ref<InstanceType<typeof ErrorRulesEditor>>()
const redactionEditor = ref<InstanceType<typeof RequestRedactionEditor>>()
const autoModelEditor = ref<InstanceType<typeof AutoModelEditor>>()
const auditEditor = ref<InstanceType<typeof RequestAuditEditor>>()
const headerEditors = new Map<HeaderSetting, InstanceType<typeof SettingsHeadersEditor>>()
const client = useApiClient()
const {
  query,
  base,
  draft,
  dirty,
  changed,
  resets,
  saving,
  fieldErrors,
  owned,
  locked,
  restore,
  undoRestore,
  discard,
  save,
} = useSettingsEditor(() => (errorRulesPending.value ? ['error_rules'] : []))
const redactionBlocksSave = computed(
  () =>
    redactionInvalid.value &&
    changed.value.includes('request_redaction') &&
    !resets.value.has('request_redaction'),
)
const info = useQuery({
  queryKey: systemInfoKey,
  queryFn: ({ signal }) => getSystemInfo(client, signal),
})
const sectionIDs = [
  'routing',
  'connection',
  'browser',
  'maintenance',
  'redaction',
  'experimental',
  'interface',
  'system',
] as const
type SectionID = (typeof sectionIDs)[number]
const sectionFields: Record<SectionID, readonly SettingKey[]> = {
  routing: [
    'route_strategy',
    'affinity_enabled',
    'affinity_ttl',
    'affinity_capacity',
    'error_rules',
  ],
  connection: [
    'global_concurrency_limit',
    'default_access_key_concurrency_limit',
    'default_group_concurrency_limit',
    'proxy_config',
    'codex_live_mode',
    'responses_websocket_enabled',
    'first_byte_timeout',
    'request_timeout',
    'stream_idle_timeout',
    'retry_count',
    'blacklist_threshold',
    'empty_response_retry',
    'validation_interval',
    'reset_credit_policy',
  ],
  browser: ['cors', 'header_rules', 'response_header_rules'],
  maintenance: ['request_log_retention_days', 'models_dev_auto_sync_enabled'],
  interface: [],
  redaction: ['request_redaction'],
  experimental: ['jev', 'auto_model', 'request_audit'],
  system: [],
}
const sectionIcons = {
  routing: Route,
  connection: Cable,
  browser: Globe,
  maintenance: Database,
  interface: Monitor,
  redaction: ScanText,
  experimental: FlaskConical,
  system: Server,
}
const concurrencyNumbers: readonly SettingNumber[] = [
  'global_concurrency_limit',
  'default_access_key_concurrency_limit',
  'default_group_concurrency_limit',
]
const timeouts: readonly SettingNumber[] = [
  'first_byte_timeout',
  'request_timeout',
  'stream_idle_timeout',
]
const reliability: readonly SettingNumber[] = [
  'retry_count',
  'blacklist_threshold',
  'validation_interval',
]
const affinityNumbers: readonly SettingNumber[] = ['affinity_ttl', 'affinity_capacity']
const headerKeys = ['header_rules', 'response_header_rules'] as const
const corsLists = ['allowed_methods', 'allowed_headers', 'exposed_headers'] as const
const state = useURLState(
  ['q', 'section'],
  (query) => ({
    q: typeof query.q === 'string' ? query.q : '',
    section:
      query.section === 'autoModels'
        ? ('experimental' as SectionID)
        : sectionIDs.includes(query.section as SectionID)
          ? (query.section as SectionID)
          : ('routing' as SectionID),
  }),
  (value) => ({
    ...(value.q ? { q: value.q } : {}),
    ...(value.section !== 'routing' ? { section: value.section } : {}),
  }),
)
const mobileSection = computed(() =>
  typeof route.query.section === 'string' ? state.value.section : undefined,
)
function backToCategories(): void {
  const query = { ...route.query }
  delete query.section
  void router.replace({ query })
}
const active = ref<SectionID>(state.value.section)
const scroller = ref<HTMLElement>()
const guard = ref<InstanceType<typeof AppDraftGuard>>()
const discardOpen = ref(false)
let scrollFrame: number | undefined
const words = computed(() => state.value.q.toLocaleLowerCase().trim().split(/\s+/u).filter(Boolean))
const sectionText = (id: SectionID) =>
  t('settingsForm.sections.' + id) + ' ' + t('settingsForm.sectionHelp.' + id)
function matches(key: SettingKey): boolean {
  const section = sectionIDs.find((id) => sectionFields[id].includes(key))!
  const text = [
    key,
    key === 'error_rules' ? t('errorRules.title') : t('settingsForm.fields.' + key),
    key === 'error_rules'
      ? [t('errorRules.statuses'), t('errorRules.keywords')].join(' ')
      : t('settingsForm.hints.' + key),
    sectionText(section),
    key === 'cors'
      ? Object.keys(base.value?.values.cors ?? {})
          .map((key) => t('settingsForm.cors.' + key))
          .join(' ')
      : '',
  ]
    .join(' ')
    .toLocaleLowerCase()
  return words.value.every((word) => text.includes(word))
}
const visibleSections = computed(() =>
  sectionIDs.filter((id) => {
    const extra =
      id === 'interface'
        ? [t('settingsForm.frontend'), t('frontend.modern.title'), t('frontend.classic.title')]
        : id === 'system'
          ? [
              'version',
              'database',
              'dataDir',
              'authKeySource',
              'encryptionSource',
              'encryption',
            ].map((key) => t('settingsForm.system.' + key))
          : []
    const text = (sectionText(id) + ' ' + extra.join(' ')).toLocaleLowerCase()
    return sectionFields[id].some(matches) || words.value.every((word) => text.includes(word))
  }),
)
const strategyOptions = computed(() =>
  routeStrategies.map((value) => ({ value, label: t('settingsForm.strategies.' + value) })),
)
const proxyOptions = computed(() => [
  { value: 'inherit', label: t('groupCreate.proxyInherit') },
  { value: 'direct', label: t('groupCreate.proxyDirect') },
  { value: 'custom', label: t('settingsForm.proxy.custom') },
])
const proxyHint = computed(() => {
  const proxy = base.value?.values.proxy_config
  const effective =
    proxy?.display_url ||
    t(
      proxy?.effective_mode === 'environment'
        ? 'settingsForm.proxy.environment'
        : 'settingsForm.proxy.directValue',
    )
  return [
    t('settingsForm.hints.proxy_config'),
    `${t('settingsForm.proxy.effective')}: ${effective}`,
  ].join('\n')
})
function settingState(key: SettingKey) {
  return {
    overridden: owned(key),
    changed: changed.value.includes(key),
    resetting: resets.value.has(key),
    locked: locked(key),
    disabled: saving.value,
  }
}
function settingItem(key: SettingKey) {
  return {
    ...settingState(key),
    label: key === 'error_rules' ? t('errorRules.title') : t('settingsForm.fields.' + key),
    hint: key === 'error_rules' ? t('errorRules.order') : t('settingsForm.hints.' + key),
    controlId: 'settings-' + key,
  }
}
function disabled(key: SettingKey): boolean {
  return saving.value || locked(key)
}
function setAutoModelEnabled(enabled: boolean): void {
  if (!draft.value || !base.value) return
  if (!enabled && !validAutoDraft(draft.value.auto_model))
    draft.value.auto_model = autoModelDraft(base.value.values.auto_model ?? defaultAutoModel())
  draft.value.auto_model.enabled = enabled
}
function setAuditEnabled(enabled: boolean): void {
  if (!draft.value || !base.value) return
  if (!enabled && !validAudit(draft.value.request_audit))
    draft.value.request_audit = JSON.parse(
      JSON.stringify(base.value.values.request_audit),
    ) as typeof draft.value.request_audit
  draft.value.request_audit.enabled = enabled
}
function clearSearch(): void {
  state.value = { ...state.value, q: '' }
}
function scrollToSection(id: SectionID): void {
  if (isMobile.value) return
  const body = scroller.value
  const target = body?.querySelector<HTMLElement>('#settings-section-' + id)
  if (!body || !target) return
  active.value = id
  const inset = Number.parseFloat(getComputedStyle(body).paddingTop) || 0
  body.scrollTo({
    top:
      target.getBoundingClientRect().top -
      body.getBoundingClientRect().top +
      body.scrollTop -
      inset,
  })
}
function selectSection(id: SectionID): void {
  if (isMobile.value) {
    void router.replace({ query: { ...route.query, section: id } })
    return
  }
  if (state.value.section === id) {
    scrollToSection(id)
    return
  }
  state.value = { ...state.value, section: id }
}
function updateActive(): void {
  if (isMobile.value) return
  if (scrollFrame !== undefined) return
  scrollFrame = requestAnimationFrame(() => {
    scrollFrame = undefined
    const body = scroller.value
    if (!body) return
    const top =
      body.getBoundingClientRect().top + (Number.parseFloat(getComputedStyle(body).paddingTop) || 0)
    const ids = visibleSections.value
    const atBottom =
      body.scrollHeight > body.clientHeight &&
      body.scrollTop + body.clientHeight >= body.scrollHeight - 1
    active.value =
      (atBottom
        ? ids.at(-1)
        : [...ids]
            .reverse()
            .find(
              (id) =>
                (body.querySelector('#settings-section-' + id)?.getBoundingClientRect().top ??
                  Infinity) <=
                top + 1,
            )) ??
      ids[0] ??
      'routing'
  })
}
watch(
  () => state.value.section,
  (id) => {
    void nextTick(() => scrollToSection(id))
  },
)
watch(
  () => state.value.q,
  () => {
    void nextTick(() => {
      scroller.value?.scrollTo({ top: 0 })
      updateActive()
    })
  },
)
watch(
  () => Boolean(base.value),
  (ready) => {
    if (ready) void nextTick(() => scrollToSection(state.value.section))
  },
  { immediate: true },
)
async function revealMobileError(section: SectionID): Promise<void> {
  await router.replace({ query: { ...route.query, q: undefined, section } })
  await nextTick()
  const input = scroller.value?.querySelector<HTMLElement>(
    `#settings-section-${section} [aria-invalid="true"]`,
  )
  input?.scrollIntoView({ block: 'center' })
  input?.focus({ preventScroll: true })
}
async function submit(): Promise<void> {
  if (saving.value) return
  if (redactionBlocksSave.value) {
    if (isMobile.value) await revealMobileError('redaction')
    return
  }
  if (errorRulesEditor.value && !(await errorRulesEditor.value.prepareSave())) {
    if (isMobile.value) await revealMobileError('routing')
    return
  }
  const result = await save()
  if (result !== 'invalid') return
  if (isMobile.value) {
    const section = sectionIDs.find((id) =>
      sectionFields[id].some((key) => key in fieldErrors.value),
    )
    await revealMobileError(section ?? mobileSection.value ?? 'routing')
    return
  }
  clearSearch()
  await nextTick()
  const input = scroller.value?.querySelector<HTMLElement>('[aria-invalid="true"]')
  input?.scrollIntoView({ block: 'center' })
  input?.focus({ preventScroll: true })
}
function errorRulesRef(editor: unknown): void {
  errorRulesEditor.value = (editor as InstanceType<typeof ErrorRulesEditor> | null) ?? undefined
}
function redactionRef(editor: unknown): void {
  redactionEditor.value =
    (editor as InstanceType<typeof RequestRedactionEditor> | null) ?? undefined
}
function autoModelRef(editor: unknown): void {
  autoModelEditor.value = (editor as InstanceType<typeof AutoModelEditor> | null) ?? undefined
}
function auditRef(editor: unknown): void {
  auditEditor.value = (editor as InstanceType<typeof RequestAuditEditor> | null) ?? undefined
}
function headerEditorRef(key: HeaderSetting, editor: unknown): void {
  if (editor) headerEditors.set(key, editor as InstanceType<typeof SettingsHeadersEditor>)
  else headerEditors.delete(key)
}
function confirmDiscard(): void {
  discardOpen.value = false
  discard()
}
async function beforeFrontendSwitch(): Promise<boolean> {
  if (!(await guard.value?.confirm())) return false
  discard()
  await nextTick()
  return true
}
async function refresh(): Promise<void> {
  await Promise.all([query.refetch(), info.refetch()])
}
const pending = computed(() => saving.value || query.isFetching.value || info.isFetching.value)
useLoadingActivity(() => info.isFetching.value)
usePageRefresh({
  refresh,
  pending,
  updatedAt: computed(() => query.dataUpdatedAt.value || undefined),
})
onScopeDispose(() => {
  if (scrollFrame !== undefined) cancelAnimationFrame(scrollFrame)
})
</script>

<template>
  <div class="modern-settings-workspace">
    <form
      v-if="!isMobile || !mobileSection"
      class="modern-settings-search"
      role="search"
      @submit.prevent
    >
      <AppTextField
        v-model="state.q"
        :label="t('settingsForm.search')"
        :placeholder="t('settingsForm.searchPlaceholder')"
        :icon="Search"
        type="search"
        label-hidden
      >
        <template v-if="state.q" #suffix>
          <AppIconButton
            :icon="X"
            :label="t('settingsForm.clearSearch')"
            size="xs"
            @click="clearSearch"
          />
        </template>
      </AppTextField>
    </form>
    <AppCollectionState
      v-if="!base"
      :loading="query.isPending.value"
      :error="query.isError.value"
      :title="t(query.isPending.value ? 'settingsForm.loading' : 'settingsForm.failed')"
    >
      <AppButton v-if="query.isError.value" @click="refresh">{{ t('ui.retry') }}</AppButton>
    </AppCollectionState>
    <div v-else-if="draft" class="modern-settings-layout">
      <nav
        v-show="!isMobile || !mobileSection"
        class="modern-settings-navigation"
        :aria-label="t('settingsForm.categories')"
      >
        <p class="modern-settings-nav-caption">{{ t('settingsForm.categories') }}</p>
        <div class="modern-settings-nav-items">
          <AppButton
            v-for="id in visibleSections"
            :key="id"
            :variant="!isMobile && active === id ? 'brand' : 'ghost'"
            :aria-current="active === id ? 'location' : undefined"
            :icon="sectionIcons[id]"
            class="modern-settings-nav-item"
            @click="selectSection(id)"
          >
            <span class="modern-settings-nav-label"
              ><span>{{ t('settingsForm.sections.' + id) }}</span
              ><small v-if="isMobile">{{ t('settingsForm.sectionHelp.' + id) }}</small></span
            ><AppIcon v-if="isMobile" :icon="ChevronRight" size="sm" />
            <AppBadge
              v-if="sectionFields[id].some((key) => changed.includes(key))"
              size="xs"
              tone="brand"
              >{{ n(sectionFields[id].filter((key) => changed.includes(key)).length) }}</AppBadge
            >
          </AppButton>
        </div>
      </nav>
      <form
        v-show="!isMobile || mobileSection || !visibleSections.length"
        id="modern-settings-form"
        ref="scroller"
        class="modern-settings-body"
        novalidate
        @submit.prevent="submit"
        @scroll.passive="updateActive"
      >
        <AppButton
          v-if="isMobile && mobileSection"
          class="modern-settings-back"
          variant="ghost"
          :icon="ArrowLeft"
          :aria-label="t('settingsForm.categories')"
          @click="backToCategories"
          ><span>{{ t('settingsForm.categories') }}</span
          ><span class="modern-settings-back-current">{{
            t('settingsForm.sections.' + mobileSection)
          }}</span></AppButton
        >
        <AppCollectionState
          v-if="!visibleSections.length"
          :icon="Search"
          :title="t('settingsForm.empty')"
        >
          <AppButton @click="clearSearch">{{ t('settingsForm.clearSearch') }}</AppButton>
        </AppCollectionState>
        <AppPanel
          v-for="id in visibleSections"
          v-show="!isMobile || mobileSection === id"
          :id="'settings-section-' + id"
          :key="id"
          :title="t('settingsForm.sections.' + id)"
          compact
          class="modern-settings-section"
        >
          <div class="modern-settings-fields">
            <template v-if="id === 'redaction'">
              <SettingItem
                v-bind="settingItem('request_redaction')"
                :label="t('requestRedaction.rules')"
                :hint="t('requestRedaction.help')"
                :add-label="t('requestRedaction.add')"
                :add-disabled="!redactionEditor?.canAdd"
                stacked
                class="modern-settings-wide"
                @reset="restore('request_redaction')"
                @undo="undoRestore('request_redaction')"
                @add="redactionEditor?.add()"
              >
                <RequestRedactionEditor
                  :ref="redactionRef"
                  v-model="draft.request_redaction"
                  :disabled="disabled('request_redaction')"
                  @invalid="redactionInvalid = $event"
                />
              </SettingItem>
            </template>
            <template v-if="id === 'routing'">
              <SettingItem
                v-if="matches('route_strategy')"
                v-bind="settingItem('route_strategy')"
                wrap-control
                class="modern-settings-block"
                @reset="restore('route_strategy')"
                @undo="undoRestore('route_strategy')"
              >
                <AppSegmentedControl
                  id="settings-route_strategy"
                  :model-value="draft.route_strategy"
                  :label="t('settingsForm.fields.route_strategy')"
                  :options="strategyOptions"
                  appearance="field"
                  :disabled="disabled('route_strategy')"
                  @update:model-value="
                    draft.route_strategy =
                      $event === 'weighted_mix' ? 'weighted_mix' : 'native_first'
                  "
                />
              </SettingItem>
              <div
                v-if="matches('affinity_enabled') || affinityNumbers.some(matches)"
                class="modern-settings-block modern-settings-group"
              >
                <SettingItem
                  v-if="matches('affinity_enabled')"
                  v-bind="settingItem('affinity_enabled')"
                  @reset="restore('affinity_enabled')"
                  @undo="undoRestore('affinity_enabled')"
                >
                  <template #actions>
                    <AppSwitch
                      id="settings-affinity_enabled"
                      v-model="draft.affinity_enabled"
                      :label="t('settingsForm.fields.affinity_enabled')"
                      size="sm"
                      :disabled="disabled('affinity_enabled')"
                    />
                  </template>
                </SettingItem>
                <div v-if="affinityNumbers.some(matches)" class="modern-settings-number-grid">
                  <SettingsNumberField
                    v-for="key in affinityNumbers.filter(matches)"
                    :key="key"
                    v-model="draft[key]"
                    :setting="key"
                    v-bind="settingState(key)"
                    :error="fieldErrors[key]"
                    @reset="restore(key)"
                    @undo="undoRestore(key)"
                  />
                </div>
              </div>
              <SettingItem
                v-if="matches('error_rules')"
                v-bind="settingItem('error_rules')"
                :add-label="t('errorRules.add')"
                :add-disabled="!errorRulesEditor?.canAdd"
                class="modern-settings-block"
                stacked
                @reset="restore('error_rules')"
                @undo="undoRestore('error_rules')"
                @add="errorRulesEditor?.add()"
              >
                <ErrorRulesEditor
                  :ref="errorRulesRef"
                  v-model="draft.error_rules"
                  :disabled="disabled('error_rules') || resets.has('error_rules')"
                  :readonly="locked('error_rules')"
                  @update:pending="errorRulesPending = $event"
                />
              </SettingItem>
            </template>
            <template v-else-if="id === 'connection'">
              <SettingItem
                v-if="matches('codex_live_mode')"
                v-bind="settingItem('codex_live_mode')"
                class="modern-settings-block"
                @reset="restore('codex_live_mode')"
                @undo="undoRestore('codex_live_mode')"
              >
                <template #actions>
                  <AppSegmentedControl
                    id="settings-codex_live_mode"
                    :model-value="draft.codex_live_mode"
                    :label="t('settingsForm.fields.codex_live_mode')"
                    :options="liveOptions"
                    appearance="field"
                    size="xs"
                    :disabled="disabled('codex_live_mode')"
                    @update:model-value="
                      draft.codex_live_mode =
                        $event === 'direct' || $event === 'relay' ? $event : 'off'
                    "
                  />
                </template>
              </SettingItem>
              <SettingItem
                v-if="matches('responses_websocket_enabled')"
                v-bind="settingItem('responses_websocket_enabled')"
                class="modern-settings-block"
                @reset="restore('responses_websocket_enabled')"
                @undo="undoRestore('responses_websocket_enabled')"
              >
                <AppSwitch
                  id="settings-responses_websocket_enabled"
                  v-model="draft.responses_websocket_enabled"
                  :label="t('settingsForm.fields.responses_websocket_enabled')"
                  :disabled="disabled('responses_websocket_enabled')"
                />
              </SettingItem>
              <SettingItem
                v-if="matches('empty_response_retry')"
                v-bind="settingItem('empty_response_retry')"
                class="modern-settings-block"
                @reset="restore('empty_response_retry')"
                @undo="undoRestore('empty_response_retry')"
              >
                <AppSwitch
                  id="settings-empty_response_retry"
                  v-model="draft.empty_response_retry"
                  :label="t('settingsForm.fields.empty_response_retry')"
                  :disabled="disabled('empty_response_retry')"
                />
              </SettingItem>
              <SettingItem
                v-if="matches('proxy_config')"
                v-bind="settingItem('proxy_config')"
                :hint="proxyHint"
                class="modern-settings-block"
                @reset="restore('proxy_config')"
                @undo="undoRestore('proxy_config')"
              >
                <template #actions>
                  <AppSegmentedControl
                    id="settings-proxy_config"
                    :model-value="draft.proxy_config.mode"
                    :label="t('settingsForm.fields.proxy_config')"
                    :options="proxyOptions"
                    appearance="field"
                    size="xs"
                    :disabled="disabled('proxy_config')"
                    @update:model-value="
                      draft.proxy_config.mode =
                        $event === 'custom' || $event === 'direct' ? $event : 'inherit'
                    "
                  />
                </template>
                <template v-if="draft.proxy_config.mode === 'custom'" #details>
                  <ProxySelect
                    v-model="draft.proxy_config.id"
                    label-hidden
                    size="sm"
                    :saved-id="base.values.proxy_config.proxy_id"
                    :saved-name="base.values.proxy_config.proxy_name"
                    :saved-address="base.values.proxy_config.display_url"
                    :reference-state="base.values.proxy_config.reference_state"
                    :disabled="disabled('proxy_config')"
                    :error="fieldErrors.proxy_config"
                  />
                </template>
              </SettingItem>
              <div
                v-if="concurrencyNumbers.some(matches)"
                class="modern-settings-block modern-settings-group"
              >
                <h3 class="modern-settings-group-title">{{ t('concurrency.label') }}</h3>
                <div class="modern-settings-number-grid">
                  <SettingsNumberField
                    v-for="key in concurrencyNumbers.filter(matches)"
                    :key="key"
                    v-model="draft[key]"
                    :setting="key"
                    v-bind="settingState(key)"
                    :error="fieldErrors[key]"
                    @reset="restore(key)"
                    @undo="undoRestore(key)"
                  />
                </div>
              </div>
              <div
                v-if="timeouts.some(matches)"
                class="modern-settings-block modern-settings-group"
              >
                <h3 class="modern-settings-group-title">{{ t('settingsForm.timeouts') }}</h3>
                <div class="modern-settings-number-grid">
                  <SettingsNumberField
                    v-for="key in timeouts.filter(matches)"
                    :key="key"
                    v-model="draft[key]"
                    :setting="key"
                    v-bind="settingState(key)"
                    :error="fieldErrors[key]"
                    @reset="restore(key)"
                    @undo="undoRestore(key)"
                  />
                </div>
              </div>
              <div
                v-if="reliability.some(matches)"
                class="modern-settings-block modern-settings-group"
              >
                <h3 class="modern-settings-group-title">{{ t('settingsForm.reliability') }}</h3>
                <div class="modern-settings-number-grid">
                  <SettingsNumberField
                    v-for="key in reliability.filter(matches)"
                    :key="key"
                    v-model="draft[key]"
                    :setting="key"
                    v-bind="settingState(key)"
                    :error="fieldErrors[key]"
                    @reset="restore(key)"
                    @undo="undoRestore(key)"
                  />
                </div>
              </div>
              <SettingItem
                v-if="matches('reset_credit_policy')"
                v-bind="settingItem('reset_credit_policy')"
                class="modern-settings-block"
                @reset="restore('reset_credit_policy')"
                @undo="undoRestore('reset_credit_policy')"
              >
                <template #actions>
                  <AppSegmentedControl
                    id="settings-reset_credit_policy"
                    :model-value="draft.reset_credit_policy.mode === 'manual' ? 'manual' : 'auto'"
                    :label="t('settingsForm.fields.reset_credit_policy')"
                    :options="resetModes"
                    appearance="field"
                    size="xs"
                    disabled
                  />
                </template>
                <template #details>
                  <div class="modern-settings-number-grid">
                    <ResetCreditDetails
                      v-model="draft.reset_credit_policy"
                      :disabled="disabled('reset_credit_policy')"
                    />
                  </div>
                </template>
              </SettingItem>
            </template>
            <template v-else-if="id === 'browser'">
              <SettingItem
                v-if="matches('cors')"
                v-bind="settingItem('cors')"
                class="modern-settings-block"
                @reset="restore('cors')"
                @undo="undoRestore('cors')"
              >
                <template #actions>
                  <AppSwitch
                    id="settings-cors"
                    v-model="draft.cors.enabled"
                    :label="t('settingsForm.cors.enabled')"
                    size="sm"
                    :disabled="disabled('cors')"
                  />
                </template>
                <template v-if="draft.cors.enabled" #details>
                  <div class="modern-settings-cors">
                    <AppTextArea
                      v-model="draft.cors.allowed_origins"
                      :label="t('settingsForm.cors.allowed_origins')"
                      :placeholder="t('settingsForm.cors.originsPlaceholder')"
                      :hint="t('settingsForm.cors.listHint')"
                      :rows="2"
                      :error="fieldErrors['cors.allowed_origins']"
                      :disabled="disabled('cors')"
                      class="modern-settings-wide"
                    />
                    <AppTextField
                      v-for="key in corsLists"
                      :key="key"
                      v-model="draft.cors[key]"
                      :label="t('settingsForm.cors.' + key)"
                      :placeholder="
                        t(
                          key === 'allowed_methods'
                            ? 'settingsForm.cors.methodsPlaceholder'
                            : key === 'allowed_headers'
                              ? 'settingsForm.cors.headersPlaceholder'
                              : 'settingsForm.cors.exposedPlaceholder',
                        )
                      "
                      :error="fieldErrors['cors.' + key]"
                      :disabled="disabled('cors')"
                    />
                    <AppTextField
                      v-model="draft.cors.max_age"
                      :label="t('settingsForm.cors.max_age')"
                      inputmode="numeric"
                      :error="fieldErrors['cors.max_age']"
                      :disabled="disabled('cors')"
                    >
                      <template #suffix>
                        <span class="modern-settings-unit">{{ t('settingsForm.seconds') }}</span>
                      </template>
                    </AppTextField>
                    <SettingItem
                      :label="t('settingsForm.cors.allow_credentials')"
                      :hint="t('settingsForm.cors.credentialHint')"
                      control-id="settings-cors-credentials"
                      class="modern-settings-wide"
                    >
                      <AppSwitch
                        id="settings-cors-credentials"
                        v-model="draft.cors.allow_credentials"
                        :label="t('settingsForm.cors.allow_credentials')"
                        :disabled="disabled('cors')"
                      />
                    </SettingItem>
                  </div>
                </template>
              </SettingItem>
              <template v-for="key in headerKeys" :key="key">
                <SettingItem
                  v-if="matches(key)"
                  v-bind="settingItem(key)"
                  :add-label="t('settingsForm.headers.add')"
                  stacked
                  class="modern-settings-block"
                  @reset="restore(key)"
                  @undo="undoRestore(key)"
                  @add="headerEditors.get(key)?.addRule()"
                >
                  <SettingsHeadersEditor
                    :ref="(editor) => headerEditorRef(key, editor)"
                    v-model="draft[key]"
                    :setting="key"
                    :errors="fieldErrors"
                    :disabled="disabled(key)"
                  />
                </SettingItem>
              </template>
            </template>
            <template v-else-if="id === 'maintenance'">
              <div
                v-if="matches('request_log_retention_days')"
                class="modern-settings-block modern-settings-retention"
              >
                <SettingsNumberField
                  v-model="draft.request_log_retention_days"
                  setting="request_log_retention_days"
                  v-bind="settingState('request_log_retention_days')"
                  :error="fieldErrors.request_log_retention_days"
                  @reset="restore('request_log_retention_days')"
                  @undo="undoRestore('request_log_retention_days')"
                />
              </div>
              <SettingItem
                v-if="matches('models_dev_auto_sync_enabled')"
                v-bind="settingItem('models_dev_auto_sync_enabled')"
                class="modern-settings-block"
                @reset="restore('models_dev_auto_sync_enabled')"
                @undo="undoRestore('models_dev_auto_sync_enabled')"
              >
                <AppSwitch
                  id="settings-models_dev_auto_sync_enabled"
                  v-model="draft.models_dev_auto_sync_enabled"
                  :label="t('settingsForm.fields.models_dev_auto_sync_enabled')"
                  :disabled="disabled('models_dev_auto_sync_enabled')"
                />
              </SettingItem>
            </template>
            <FrontendPicker
              v-else-if="id === 'interface'"
              :disabled="saving"
              :before-switch="beforeFrontendSwitch"
            />
            <template v-else-if="id === 'experimental'">
              <SettingItem
                v-bind="settingItem('jev')"
                :hint="t('jev.help')"
                stacked
                class="modern-settings-block"
                @reset="restore('jev')"
                @undo="undoRestore('jev')"
              >
                <template #details>
                  <JevSettingsEditor
                    v-model="draft.jev"
                    :routes="base?.decisionRoutes ?? []"
                    :disabled="disabled('jev')"
                    :error="fieldErrors.jev"
                  />
                </template>
              </SettingItem>
              <SettingItem
                v-bind="settingItem('auto_model')"
                :hint="t('autoModel.experimental')"
                :add-label="t('autoModel.addTemplate')"
                :add-disabled="!draft.auto_model.enabled || !autoModelEditor?.canAdd"
                class="modern-settings-block"
                @reset="restore('auto_model')"
                @undo="undoRestore('auto_model')"
                @add="autoModelEditor?.addEntry()"
              >
                <template #actions>
                  <AppSwitch
                    id="settings-auto_model"
                    :model-value="draft.auto_model.enabled"
                    :label="t('autoModel.enabled')"
                    size="sm"
                    :disabled="disabled('auto_model')"
                    @update:model-value="setAutoModelEnabled"
                  />
                </template>
                <template v-if="draft.auto_model.enabled" #details>
                  <AutoModelEditor
                    :ref="autoModelRef"
                    v-model="draft.auto_model"
                    :template="base?.autoModelTemplate"
                    :decision-models="base?.decisionModels ?? []"
                    :disabled="disabled('auto_model')"
                    :error="fieldErrors.auto_model"
                  />
                </template>
              </SettingItem>
              <SettingItem
                v-bind="settingItem('request_audit')"
                :hint="[t('requestAudit.help'), t('requestAudit.rulesHelp')].join('\n')"
                :add-label="t('requestAudit.addRule')"
                :add-disabled="!draft.request_audit.enabled || !auditEditor?.canAdd"
                class="modern-settings-block"
                @reset="restore('request_audit')"
                @undo="undoRestore('request_audit')"
                @add="auditEditor?.addRule()"
              >
                <template #actions>
                  <AppSwitch
                    id="settings-request_audit"
                    :model-value="draft.request_audit.enabled"
                    :label="t('requestAudit.enabled')"
                    size="sm"
                    :disabled="disabled('request_audit')"
                    @update:model-value="setAuditEnabled"
                  />
                </template>
                <template v-if="draft.request_audit.enabled" #details>
                  <RequestAuditEditor
                    :ref="auditRef"
                    v-model="draft.request_audit"
                    :access-keys="base?.auditAccessKeys ?? []"
                    :preset="base?.requestAuditPreset"
                    :disabled="disabled('request_audit')"
                    :error="fieldErrors.request_audit"
                  />
                </template>
              </SettingItem>
            </template>
            <SettingsSystemInfo
              v-else-if="id === 'system'"
              :data="info.data.value"
              :loading="info.isPending.value"
              :failed="info.isError.value"
              class="modern-settings-block"
              @retry="info.refetch()"
            />
          </div>
        </AppPanel>
      </form>
    </div>
    <footer v-if="dirty" class="modern-settings-savebar">
      <span>
        <AppIcon :icon="SlidersHorizontal" size="sm" />
        {{ t('settingsForm.unsaved', { count: n(changed.length) }) }}
      </span>
      <div>
        <AppButton :icon="RotateCcw" :disabled="saving" @click="discardOpen = true">{{
          t('settingsForm.discard')
        }}</AppButton>
        <AppButton
          form="modern-settings-form"
          type="submit"
          variant="primary"
          :icon="Save"
          :loading="saving"
          :disabled="redactionBlocksSave && !isMobile"
          >{{ t('settingsForm.save') }}</AppButton
        >
      </div>
    </footer>
    <AppDraftGuard ref="guard" :dirty="dirty" :pending="saving" />
    <AppConfirmDialog
      :open="discardOpen"
      :title="t('settingsForm.discardTitle')"
      :confirm-label="t('settingsForm.discard')"
      :cancel-label="t('settingsForm.keepEditing')"
      tone="danger"
      @confirm="confirmDiscard"
      @cancel="discardOpen = false"
    />
  </div>
</template>

<style scoped>
.modern-settings-workspace {
  display: flex;
  flex: 1;
  flex-direction: column;
  min-width: 0;
  min-height: 0;
}
/* 设置页没有结果切换栏，搜索栏直接接内容，底部沿用状态栏到内容的间距。 */
.modern-settings-search {
  flex: none;
  padding: var(--modern-page-toolbar-top) 0 var(--modern-page-statusbar-bottom);
}
.modern-settings-layout {
  display: grid;
  grid-template-columns: 184px minmax(0, 1fr);
  flex: 1;
  min-height: 0;
  min-width: 0;
  gap: var(--modern-space-5);
}
.modern-settings-navigation {
  min-width: 0;
  min-height: 0;
  overflow-y: auto;
  scrollbar-gutter: var(--modern-scrollbar-gutter);
  padding: var(--modern-space-1);
}
.modern-settings-nav-caption {
  padding: var(--modern-space-2) var(--modern-space-3) var(--modern-space-3);
  color: var(--modern-muted);
  font-size: var(--modern-font-size-small);
}
.modern-settings-nav-items {
  display: grid;
  gap: var(--modern-space-1);
}
.modern-settings-mobile-nav {
  display: none;
}
.modern-settings-nav-item {
  width: 100%;
  min-width: 0;
  justify-content: flex-start;
  gap: var(--modern-space-2);
}
.modern-settings-nav-label {
  flex: 1;
  text-align: left;
  white-space: normal;
}
.modern-settings-body {
  container: modern-settings-content / inline-size;
  display: flex;
  flex-direction: column;
  align-items: stretch;
  gap: var(--modern-space-4);
  min-width: 0;
  min-height: 0;
  overflow-y: auto;
  scrollbar-gutter: var(--modern-scrollbar-gutter);
  overscroll-behavior: contain;
  padding: var(--modern-space-1) var(--modern-space-1) var(--modern-space-5);
}
.modern-settings-section {
  flex: none;
}
.modern-settings-fields,
.modern-settings-group {
  display: grid;
  min-width: 0;
  gap: var(--modern-space-4);
}
.modern-settings-block + .modern-settings-block {
  border-top: var(--modern-line-width) solid var(--modern-border);
  padding-top: var(--modern-space-4);
}
.modern-settings-group-title {
  color: var(--modern-muted);
  font-size: var(--modern-font-size-secondary);
  font-weight: var(--modern-weight-medium);
}
.modern-settings-number-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(min(100%, 200px), 1fr));
  gap: var(--modern-space-2) var(--modern-space-5);
  min-width: 0;
}
.modern-settings-cors {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  align-items: start;
  gap: var(--modern-space-4) var(--modern-space-5);
}
.modern-settings-wide {
  grid-column: 1 / -1;
}
.modern-settings-unit {
  color: var(--modern-muted);
  font-size: var(--modern-font-size-small);
  white-space: nowrap;
}
.modern-settings-retention {
  display: grid;
  grid-template-columns: minmax(0, 320px);
  gap: var(--modern-space-2);
}
.modern-settings-savebar {
  display: flex;
  flex: none;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: var(--modern-space-3);
  border-top: var(--modern-line-width) solid var(--modern-border);
  background: var(--modern-surface);
  padding: var(--modern-space-3) 0;
}
.modern-settings-savebar > span,
.modern-settings-savebar > div {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--modern-space-2);
}
.modern-settings-savebar > span {
  color: var(--modern-muted);
  font-size: var(--modern-font-size-secondary);
}
.modern-settings-savebar > div {
  margin-left: auto;
}
@container modern-settings-content (max-width: 560px) {
  .modern-settings-cors {
    grid-template-columns: minmax(0, 1fr);
  }
}
@media (max-width: 1150px) {
  .modern-settings-layout {
    grid-template-columns: 160px minmax(0, 1fr);
    gap: var(--modern-space-3);
  }
}
@media (max-width: 760px) {
  .modern-settings-layout {
    display: flex;
    flex-direction: column;
    gap: var(--modern-space-3);
  }
  .modern-settings-navigation {
    flex: none;
    overflow-x: auto;
  }
  .modern-settings-nav-caption {
    display: none;
  }
  .modern-settings-nav-items {
    display: none;
  }
  .modern-settings-mobile-nav {
    display: grid;
  }
  .modern-settings-nav-item {
    width: auto;
    flex: none;
  }
  .modern-settings-nav-label {
    white-space: nowrap;
  }
  .modern-settings-body {
    flex: 1;
  }
}
@media (max-width: 760px) {
  .modern-settings-navigation {
    padding: 0;
    border: 0;
  }
  .modern-settings-nav-items {
    display: grid;
  }
  .modern-settings-nav-caption {
    display: none;
  }
  .modern-settings-nav-item {
    width: 100%;
    height: auto;
    min-height: 76px;
    border-radius: 0;
    border-bottom: var(--modern-line-width) solid var(--modern-border);
    padding: var(--modern-space-3) 0;
    gap: var(--modern-space-3);
  }
  .modern-settings-nav-label {
    display: grid;
    gap: var(--modern-space-1);
    text-align: left;
    white-space: normal;
  }
  .modern-settings-nav-label small {
    font-size: var(--modern-font-size-small);
    font-weight: var(--modern-weight-regular);
    color: var(--modern-muted);
  }
  .modern-settings-back {
    position: sticky;
    top: 0;
    z-index: var(--modern-layer-header);
    flex: none;
    width: 100%;
    justify-content: flex-start;
    background: var(--modern-surface);
    border-bottom: var(--modern-line-width) solid var(--modern-border);
    border-radius: 0;
  }
  .modern-settings-back-current {
    margin-inline-start: auto;
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    font-size: var(--modern-font-size-small);
    color: var(--modern-muted);
  }
  .modern-settings-body {
    padding-top: var(--modern-space-3);
  }
}
</style>

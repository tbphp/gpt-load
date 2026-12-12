<script setup lang="ts">
import type { ResetCreditPolicy } from '@shared/reset-credit-policy'
import { useResetCreditPolicy } from '@shared/use-reset-credit-policy'
import ResetCreditDetails from '../settings/ResetCreditDetails.vue'
import { useMobileLayout } from '@modern/app/use-mobile-layout'
import { codexLiveModes, type CodexLiveMode } from '@shared/codex-live'
import { protocolLabel } from '@modern/i18n/protocols'
import { Trash2 } from '@lucide/vue'
import { useQuery, useQueryClient } from '@tanstack/vue-query'
import { computed, nextTick, onScopeDispose, ref, watch } from 'vue'
import { useMessageSource } from '@modern/app/messages'
import { useI18n } from 'vue-i18n'
import {
  ChannelSwitchConflictError,
  getGroupSettings,
  groupSettingsKey,
  runtimeNumbers,
  runtimeSwitches,
  saveGroupSettings,
  switchGroupChannel,
  type AdvancedSettingsPatch,
  type GroupModel,
  type GroupSettings,
  type ParameterRule,
  type RuntimeNumber,
  type RuntimeSettings,
} from '@modern/api/group-detail'
import { getGroupChannels, type GroupChannel } from '@modern/api/group-create'
import type { GroupRow } from '@modern/api/groups'
import {
  AppProtocolTag,
  AppButton,
  AppCollectionState,
  AppConfirmDialog,
  AppIconButton,
  AppNotice,
  AppFormSection,
  AppSearchSelect,
  AppSegmentedControl,
  AppSegmentedField,
  AppSelect,
  AppTextArea,
  AppTextField,
} from '@modern/components/ui'
import { useApiClient } from '@shared/http/client-context'
import { groupConnectionParams, validBaseURL } from './group-create-rules'
import { validProxySelection } from '@shared/proxies/api'
import ProxySelect from '../proxies/ProxySelect.vue'
import GroupChannelSelect from './GroupChannelSelect.vue'
import GroupBaseURLField from './GroupBaseURLField.vue'
import GroupWorkspacePanel from './GroupWorkspacePanel.vue'
import ParameterRulesEditor from '../config/ParameterRulesEditor.vue'
import ErrorRulesEditor from '../config/ErrorRulesEditor.vue'
import { cloneErrorRules, type ErrorRule } from '@shared/error-rules'
import { groupValidationModelOptions } from './group-model-options'

const isMobile = useMobileLayout()
const mobileSection = ref('connection')
const props = defineProps<{ group: GroupRow; channel?: GroupChannel; models: GroupModel[] }>()
const emit = defineEmits<{ close: []; saved: [] }>()
const { t } = useI18n()
const client = useApiClient()
const cache = useQueryClient()
const query = useQuery({
  queryKey: groupSettingsKey(props.group.id),
  queryFn: ({ signal }) => getGroupSettings(client, props.group.id, signal),
})
const saved = ref<GroupSettings>()
const params = ref<Record<string, string>>({})
const validationModel = ref('')
const validationProtocol = ref('')
const numbers = ref<Partial<Record<RuntimeNumber, string>>>({})
const switches = ref<Record<string, string>>({})
const { modes: resetModes } = useResetCreditPolicy()
const resetPolicy = ref<ResetCreditPolicy>()
const liveMode = ref<CodexLiveMode | ''>('')
const liveOptions = computed(() => [
  { value: '', label: t('groupDetail.inherit') },
  ...codexLiveModes.map((value) => ({ value, label: t('settingsForm.liveModes.' + value) })),
])
const proxyMode = ref('inherit')
const proxyID = ref('')
const headersMode = ref('inherit')
const headers = ref<{ key: number; name: string; value: string; action: 'set' | 'default' }[]>([])
const removeHeaders = ref('')
const rules = ref<ParameterRule[]>([])
const errorRules = ref<ErrorRule[]>([])
const errorRulesMode = ref('inherit')
const errorRulesPending = ref(false)
const rulesValid = ref(true)
const rulesEditor = ref<InstanceType<typeof ParameterRulesEditor>>()
const errorRulesEditor = ref<InstanceType<typeof ErrorRulesEditor>>()
const baseline = ref('')
const attempted = ref(false)
const saving = ref(false)
const error = ref('')
const controller = new AbortController()
let nextHeader = 0
function snapshot(): string {
  return JSON.stringify([
    params.value,
    validationModel.value,
    validationProtocol.value,
    numbers.value,
    switches.value,
    resetPolicy.value,
    liveMode.value,
    proxyMode.value,
    proxyID.value,
    headersMode.value,
    headers.value,
    removeHeaders.value,
    rules.value,
    errorRulesMode.value,
    errorRulesMode.value === 'inherit' ? [] : errorRules.value,
  ])
}
const dirty = computed(
  () =>
    Boolean(saved.value) &&
    (snapshot() !== baseline.value ||
      !rulesValid.value ||
      (errorRulesMode.value === 'override' && errorRulesPending.value)),
)
watch(
  query.data,
  (data) => {
    if (!data || dirty.value || saving.value) return
    saved.value = data
    params.value = { ...data.params }
    validationModel.value = data.validationModel ?? ''
    validationProtocol.value = data.validationProtocol ?? ''
    numbers.value = Object.fromEntries(
      runtimeNumbers.map((key) => [
        key,
        data.overrides[key] === undefined ? '' : String(data.overrides[key]),
      ]),
    )
    switches.value = Object.fromEntries(
      runtimeSwitches.map((key) => [
        key,
        data.overrides[key] === undefined ? '' : String(data.overrides[key]),
      ]),
    )
    resetPolicy.value = data.overrides.reset_credit_policy
    liveMode.value = data.overrides.codex_live_mode ?? ''
    proxyMode.value = data.proxy.mode
    // 未改选时保留原关联，包括暂时停用或已删除的代理引用。
    proxyID.value = ''
    headersMode.value = data.overrides.header_rules === undefined ? 'inherit' : 'override'
    const value = data.overrides.header_rules ?? data.effective.header_rules
    headers.value = [
      ...Object.entries(value.set).map(([name, value]) => ({
        key: nextHeader++,
        name,
        value,
        action: 'set' as const,
      })),
      ...Object.entries(value.default ?? {}).map(([name, value]) => ({
        key: nextHeader++,
        name,
        value,
        action: 'default' as const,
      })),
    ]
    removeHeaders.value = value.remove.join('\n')
    rules.value = JSON.parse(JSON.stringify(data.overrides.parameter_overrides ?? []))
    errorRulesMode.value = data.overrides.error_rules === undefined ? 'inherit' : 'override'
    errorRules.value = cloneErrorRules(data.overrides.error_rules ?? [])
    rulesValid.value = true
    baseline.value = snapshot()
  },
  { immediate: true },
)
const inheritOptions = computed(() => [
  { value: 'inherit', label: t('groupDetail.inherit') },
  { value: 'override', label: t('groupDetail.override') },
])
const switchOptions = computed(() => [
  { value: '', label: t('groupDetail.inherit') },
  { value: 'true', label: t('groupDetail.on') },
  { value: 'false', label: t('groupDetail.off') },
])
const proxyOptions = computed(() => [
  { value: 'inherit', label: t('groupCreate.proxyInherit') },
  { value: 'direct', label: t('groupCreate.proxyDirect') },
  { value: 'custom', label: t('settingsForm.proxy.custom') },
])
const modelOptions = computed(() => [
  { value: '', label: t('groupDetail.automatic') },
  ...groupValidationModelOptions(props.models),
])
const protocolOptions = computed(() =>
  (saved.value?.validationProtocols ?? []).map((value) => ({
    value,
    label: protocolLabel(value, t),
  })),
)
const paramErrors = computed(() =>
  Object.fromEntries(
    (props.channel?.fields ?? []).flatMap((field) => {
      const value = (params.value[field.key] ?? '').trim()
      const invalid =
        (field.required && !value) ||
        (value &&
          field.inputKind === 'url' &&
          (!validBaseURL(value) ||
            (props.group.connectionType === 'subscription' && !value.startsWith('https://'))))
      return invalid ? [[field.key, t('groupDetail.invalidValue')]] : []
    }),
  ),
)
function numberInvalid(key: RuntimeNumber): boolean {
  const value = numbers.value[key] ?? ''
  return (
    Boolean(value) &&
    (!/^\d+$/u.test(value) ||
      !Number.isSafeInteger(Number(value)) ||
      Number(value) < (key === 'blacklist_threshold' || key === 'concurrency_limit' ? 0 : 1))
  )
}
const proxyChanged = computed(
  () =>
    proxyMode.value !== saved.value?.proxy.mode ||
    (Boolean(proxyID.value) && Number(proxyID.value) !== saved.value?.proxy.id),
)
const proxyInvalid = computed(
  () =>
    proxyChanged.value &&
    proxyMode.value === 'custom' &&
    !validProxySelection(proxyID.value.trim()),
)
const headerInvalid = computed(() => {
  if (headersMode.value !== 'override') return false
  const names = headers.value.map((header) => header.name.trim().toLowerCase())
  return (
    new Set(names).size !== names.length ||
    headers.value.some(
      (header) =>
        !/^[!#$%&'*+.^_`|~\w-]+$/u.test(header.name.trim()) || /[\r\n]/u.test(header.value),
    )
  )
})
async function save(): Promise<void> {
  if (!saved.value || !dirty.value || saving.value || switching.value) return
  attempted.value = true
  if (errorRulesMode.value === 'override') {
    if (isMobile.value) {
      mobileSection.value = 'errors'
      await nextTick()
    }
    if (!(await errorRulesEditor.value?.prepareSave())) return
  }
  if (!dirty.value) {
    emit('close')
    return
  }
  if (!rulesValid.value) {
    if (isMobile.value) {
      mobileSection.value = 'parameters'
      await nextTick()
    }
    await rulesEditor.value?.focusFirstInvalid()
    return
  }
  if (
    Object.keys(paramErrors.value).length ||
    runtimeNumbers.some(numberInvalid) ||
    proxyInvalid.value ||
    headerInvalid.value
  ) {
    if (isMobile.value)
      mobileSection.value =
        Object.keys(paramErrors.value).length || proxyInvalid.value
          ? 'connection'
          : runtimeNumbers.some(numberInvalid)
            ? 'runtime'
            : 'headers'
    return
  }
  const base = saved.value
  const overrides: RuntimeSettings = JSON.parse(JSON.stringify(base.overrides))
  for (const key of runtimeNumbers) {
    if (numbers.value[key]) overrides[key] = Number(numbers.value[key])
    else delete overrides[key]
  }
  for (const key of runtimeSwitches) {
    if (switches.value[key]) overrides[key] = switches.value[key] === 'true'
    else delete overrides[key]
  }
  if (resetPolicy.value) overrides.reset_credit_policy = resetPolicy.value
  else delete overrides.reset_credit_policy
  if (liveMode.value) overrides.codex_live_mode = liveMode.value
  else delete overrides.codex_live_mode
  if (headersMode.value === 'inherit') delete overrides.header_rules
  else
    overrides.header_rules = {
      set: Object.fromEntries(
        headers.value
          .filter((header) => header.action === 'set')
          .map((header) => [header.name.trim(), header.value]),
      ),
      ...(headers.value.some((header) => header.action === 'default')
        ? {
            default: Object.fromEntries(
              headers.value
                .filter((header) => header.action === 'default')
                .map((header) => [header.name.trim(), header.value]),
            ),
          }
        : {}),
      remove: removeHeaders.value
        .split(/\r?\n/u)
        .map((value) => value.trim())
        .filter(Boolean),
    }
  if (rules.value.length) overrides.parameter_overrides = rules.value
  else delete overrides.parameter_overrides
  if (errorRulesMode.value === 'inherit') delete overrides.error_rules
  else overrides.error_rules = cloneErrorRules(errorRules.value)
  const patch: AdvancedSettingsPatch = {}
  const nextParams = groupConnectionParams(params.value, props.channel)
  if (JSON.stringify(nextParams) !== JSON.stringify(base.params)) patch.params = nextParams
  if ((validationModel.value || null) !== base.validationModel)
    patch.validation_model = validationModel.value || null
  if (validationProtocol.value && validationProtocol.value !== base.validationProtocol)
    patch.validation_protocol = validationProtocol.value
  if (JSON.stringify(overrides) !== JSON.stringify(base.overrides)) patch.overrides = overrides
  if (proxyChanged.value)
    patch.proxy =
      proxyMode.value === 'inherit'
        ? null
        : proxyMode.value === 'direct'
          ? { mode: 'direct' }
          : { mode: 'custom', proxy_id: Number(proxyID.value) }
  if (!Object.keys(patch).length) {
    emit('close')
    return
  }
  saving.value = true
  error.value = ''
  try {
    await cache.cancelQueries({ queryKey: groupSettingsKey(props.group.id) })
    const result = await saveGroupSettings(client, props.group.id, patch, controller.signal)
    if (controller.signal.aborted) return
    baseline.value = snapshot()
    cache.setQueryData(groupSettingsKey(props.group.id), result)
    emit('saved')
    emit('close')
  } catch {
    if (!controller.signal.aborted) error.value = t('groups.edit.saveFailed')
  } finally {
    saving.value = false
  }
}
// 切换渠道是独立的高危写入：不进入统一草稿，保存后由后端回填参数。
const channelsQuery = useQuery({
  queryKey: ['modern', 'group-channels'],
  queryFn: ({ signal }) => getGroupChannels(client, signal),
  enabled: computed(() => props.group.connectionType === 'api_key'),
})
const switchableChannels = computed(() =>
  (channelsQuery.data.value ?? []).filter((item) => item.connectionType === 'api_key'),
)
const switchable = computed(
  () => props.group.connectionType === 'api_key' && switchableChannels.value.length > 1,
)
const requestedChannel = ref('')
const switchConflict = ref<{ id: number; name: string }[]>()
const switching = ref(false)
const switchError = ref('')
const busy = computed(() => saving.value || switching.value)
// 地址按原样保留，但各渠道对地址格式的要求不同，切换时提醒复核。
const keepsBaseURL = computed(() => Boolean((saved.value?.params.base_url ?? '').trim()))
const pendingChannelName = computed(
  () => switchableChannels.value.find((item) => item.id === requestedChannel.value)?.name ?? '',
)
function requestChannelSwitch(value: string): void {
  if (!value || value === saved.value?.channelID || switching.value || dirty.value) return
  switchConflict.value = undefined
  switchError.value = ''
  requestedChannel.value = value
}
function cancelChannelSwitch(): void {
  if (switching.value) return
  requestedChannel.value = ''
  switchConflict.value = undefined
  switchError.value = ''
}
async function confirmChannelSwitch(): Promise<void> {
  if (!requestedChannel.value || switching.value) return
  switching.value = true
  switchError.value = ''
  try {
    await cache.cancelQueries({ queryKey: groupSettingsKey(props.group.id) })
    const result = await switchGroupChannel(
      client,
      props.group.id,
      requestedChannel.value,
      switchConflict.value !== undefined,
      controller.signal,
    )
    if (controller.signal.aborted) return
    // 草稿此时与切换前一致（dirty 为真时不允许切换），watch 会用新数据重建。
    cache.setQueryData(groupSettingsKey(props.group.id), result)
    requestedChannel.value = ''
    switchConflict.value = undefined
    emit('saved')
  } catch (cause) {
    if (controller.signal.aborted) return
    if (cause instanceof ChannelSwitchConflictError) {
      switchConflict.value = cause.conflict.groups
      return
    }
    switchError.value = t('groupDetail.channelSwitchFailed')
  } finally {
    switching.value = false
  }
}

onScopeDispose(() => controller.abort())
useMessageSource(() => (error.value ? { text: error.value, tone: 'danger' } : undefined))
</script>

<template>
  <GroupWorkspacePanel
    :title="t('groupDetail.advanced')"
    :description="group.name"
    :dirty="dirty"
    :pending="saving || switching"
    :loading="query.isFetching.value"
    :save-disabled="!saved"
    @close="emit('close')"
    @save="save"
  >
    <template v-if="isMobile" #toolbar
      ><div class="modern-advanced-mobile-toolbar">
        <AppSelect
          v-model="mobileSection"
          :label="t('groupDetail.advanced')"
          label-hidden
          :options="[
            { value: 'connection', label: t('groupDetail.channel') },
            { value: 'runtime', label: t('credentialCards.runtime') },
            { value: 'headers', label: t('groupDetail.headers') },
            { value: 'errors', label: t('groupDetail.errorHandling') },
            { value: 'parameters', label: t('groupDetail.parameters') },
          ]"
        /></div
    ></template>
    <AppCollectionState v-if="query.isPending.value" :title="t('collection.loading')" loading />
    <AppCollectionState v-else-if="!saved" :title="t('groups.edit.loadFailed')" error
      ><AppButton @click="query.refetch()">{{ t('ui.retry') }}</AppButton></AppCollectionState
    >
    <template v-else>
      <AppFormSection v-show="!isMobile || mobileSection === 'connection'">
        <GroupChannelSelect
          v-if="switchable"
          :model-value="saved.channelID"
          :channels="switchableChannels"
          :label="t('groupDetail.channel')"
          :hint="dirty ? t('groupDetail.channelSwitchBlocked') : t('groupDetail.channelHelp')"
          size="sm"
          :disabled="busy || dirty"
          @update:model-value="requestChannelSwitch($event)"
        />
        <AppNotice v-if="switchError" tone="danger">{{ switchError }}</AppNotice>
        <template v-for="field in channel?.fields ?? []" :key="field.key">
          <GroupBaseURLField
            v-if="field.key === 'base_url' && channel"
            :model-value="params[field.key] ?? ''"
            :channel="channel"
            size="sm"
            :disabled="busy"
            :error="attempted ? paramErrors[field.key] : undefined"
            @update:model-value="params[field.key] = $event"
          />
          <AppTextField
            v-else
            :model-value="params[field.key] ?? ''"
            :label="field.label"
            :placeholder="field.defaultValue"
            :type="field.sensitive ? 'password' : 'text'"
            size="sm"
            :disabled="busy"
            :error="attempted ? paramErrors[field.key] : undefined"
            autocomplete="off"
            @update:model-value="params[field.key] = $event"
          />
        </template>
        <div v-if="group.connectionType === 'api_key'" class="modern-advanced-columns">
          <AppSearchSelect
            v-model="validationModel"
            :label="t('groupDetail.validationModel')"
            :options="modelOptions"
            allow-custom
            size="sm"
            :disabled="busy"
          />
          <AppSelect
            v-if="protocolOptions.length"
            v-model="validationProtocol"
            :label="t('groupDetail.validationProtocol')"
            :options="protocolOptions"
            size="sm"
            :disabled="busy || protocolOptions.length === 1"
          >
            <template #value="{ value, label }"
              ><AppProtocolTag v-if="value" :protocol="value" /><span v-else>{{
                label
              }}</span></template
            >
            <template #option="{ option }"
              ><AppProtocolTag v-if="option.value" :protocol="option.value" /><span v-else>{{
                option.label
              }}</span></template
            >
          </AppSelect>
        </div>
      </AppFormSection>
      <AppFormSection
        v-if="channel?.proxy"
        v-show="!isMobile || mobileSection === 'connection'"
        compact
        :title="t('groupCreate.proxy')"
      >
        <template #actions>
          <AppSegmentedControl
            v-model="proxyMode"
            :label="t('groupCreate.proxy')"
            :options="proxyOptions"
            appearance="field"
            size="xs"
            :disabled="busy"
          />
        </template>
        <ProxySelect
          v-if="proxyMode === 'custom'"
          v-model="proxyID"
          label-hidden
          size="sm"
          :saved-id="saved?.proxy.id"
          :saved-name="saved?.proxy.name"
          :saved-address="saved?.proxy.display"
          :reference-state="saved?.proxy.referenceState"
          :disabled="busy"
          :error="attempted && proxyInvalid ? t('proxies.selectHelp') : undefined"
        />
      </AppFormSection>
      <AppFormSection
        v-if="channel?.resetCredit"
        v-show="!isMobile || mobileSection === 'runtime'"
        compact
        :title="t('settingsForm.fields.reset_credit_policy')"
        :hint="t('settingsForm.hints.reset_credit_policy')"
      >
        <template #actions>
          <AppSegmentedControl
            :model-value="resetPolicy ? 'override' : 'inherit'"
            :label="t('settingsForm.fields.reset_credit_policy')"
            :options="inheritOptions"
            appearance="field"
            size="xs"
            :disabled="busy"
            @update:model-value="
              resetPolicy = $event === 'inherit' ? undefined : saved.effective.reset_credit_policy
            "
          />
          <AppSegmentedControl
            :model-value="
              (resetPolicy ?? saved.effective.reset_credit_policy).mode === 'manual'
                ? 'manual'
                : 'auto'
            "
            :label="t('settingsForm.fields.reset_credit_policy')"
            :options="resetModes"
            appearance="field"
            size="xs"
            disabled
          />
        </template>
        <div v-if="resetPolicy" class="modern-advanced-columns">
          <ResetCreditDetails v-model="resetPolicy" :disabled="busy" />
        </div>
      </AppFormSection>
      <AppFormSection v-show="!isMobile || mobileSection === 'runtime'">
        <div class="modern-advanced-columns">
          <AppTextField
            v-for="key in runtimeNumbers"
            :key="key"
            :model-value="numbers[key] ?? ''"
            :label="t('groupDetail.runtimeFields.' + key)"
            :placeholder="t('groupDetail.effective', { value: saved.effective[key] })"
            :hint="
              key === 'concurrency_limit'
                ? t('concurrency.overrideHelp')
                : t('groupDetail.runtimeHelp')
            "
            :error="attempted && numberInvalid(key) ? t('groupDetail.invalidNumber') : undefined"
            inputmode="numeric"
            size="sm"
            :disabled="busy"
            @update:model-value="numbers[key] = $event"
          />
          <AppSelect
            v-if="saved.channelID === 'codex'"
            v-model="liveMode"
            :label="t('settingsForm.fields.codex_live_mode')"
            :options="liveOptions"
            size="sm"
            :disabled="busy"
          />
          <AppSegmentedField
            v-for="key in runtimeSwitches"
            :key="key"
            :model-value="switches[key] ?? ''"
            :label="t('groupDetail.runtimeFields.' + key)"
            :options="switchOptions"
            :hint="
              t('groupDetail.effective', {
                value: t(saved.effective[key] ? 'groupDetail.on' : 'groupDetail.off'),
              })
            "
            size="sm"
            :disabled="busy"
            @update:model-value="switches[key] = $event"
          />
        </div>
      </AppFormSection>
      <AppFormSection
        v-show="!isMobile || mobileSection === 'headers'"
        compact
        :title="t('groupDetail.headers')"
        :add-label="t('groupDetail.addHeader')"
        :add-disabled="busy || headersMode === 'inherit'"
        @add="headers.push({ key: nextHeader++, name: '', value: '', action: 'set' })"
      >
        <template #actions>
          <AppSegmentedControl
            v-model="headersMode"
            :label="t('groupDetail.headers')"
            :options="inheritOptions"
            appearance="field"
            size="xs"
            :disabled="busy"
          />
        </template>
        <template v-if="headersMode === 'override'">
          <div v-if="headers.length" class="modern-advanced-header-labels" aria-hidden="true">
            <span>{{ t('settingsForm.headers.action') }}</span>
            <span>{{ t('groupDetail.headerName') }}</span>
            <span>{{ t('groupDetail.headerValue') }}</span>
          </div>
          <div v-for="header in headers" :key="header.key" class="modern-advanced-header-row">
            <AppSelect
              :model-value="header.action"
              :options="[
                { value: 'set', label: t('settingsForm.headers.set') },
                { value: 'default', label: t('settingsForm.headers.default') },
              ]"
              :label="t('settingsForm.headers.action')"
              :label-hidden="!isMobile"
              size="xs"
              :disabled="busy"
              @update:model-value="header.action = $event === 'default' ? 'default' : 'set'"
            />
            <AppTextField
              v-model="header.name"
              :label="t('groupDetail.headerName')"
              :label-hidden="!isMobile"
              :placeholder="t('groupDetail.headerName')"
              size="xs"
              :disabled="busy"
            />
            <AppTextField
              v-model="header.value"
              :label="t('groupDetail.headerValue')"
              :label-hidden="!isMobile"
              :placeholder="t('groupDetail.headerValue')"
              size="xs"
              :disabled="busy"
            />
            <AppIconButton
              :icon="Trash2"
              :label="t('groupDetail.removeHeader')"
              size="xs"
              :disabled="busy"
              @click="headers = headers.filter((row) => row.key !== header.key)"
            />
          </div>
          <AppTextArea
            v-model="removeHeaders"
            :label="t('groupDetail.removeHeaders')"
            :rows="2"
            size="xs"
            :placeholder="t('groupDetail.oneHeaderPerLine')"
            mono
            :disabled="busy"
          />
          <AppNotice v-if="attempted && headerInvalid" tone="danger">{{
            t('groupDetail.invalidHeaders')
          }}</AppNotice>
        </template>
      </AppFormSection>
      <AppFormSection
        v-show="!isMobile || mobileSection === 'errors'"
        compact
        :title="t('groupDetail.errorHandling')"
        :hint="t('errorRules.order')"
        :add-label="t('errorRules.add')"
        :add-disabled="busy || errorRulesMode === 'inherit' || !errorRulesEditor?.canAdd"
        @add="errorRulesEditor?.add()"
      >
        <template #actions>
          <AppSegmentedControl
            v-model="errorRulesMode"
            :label="t('groupDetail.errorHandling')"
            :options="inheritOptions"
            appearance="field"
            size="xs"
            :disabled="busy"
          />
        </template>
        <ErrorRulesEditor
          v-if="errorRulesMode === 'override'"
          ref="errorRulesEditor"
          v-model="errorRules"
          :disabled="busy"
          @update:pending="errorRulesPending = $event"
        />
      </AppFormSection>
      <AppFormSection
        v-show="!isMobile || mobileSection === 'parameters'"
        compact
        :title="t('groupDetail.parameters')"
        :hint="
          [
            t('parameterRules.order'),
            t('parameterRules.modelHelp'),
            t('parameterRules.typeHelp'),
            t('parameterRules.pathHelp'),
            t('parameterRules.mergeHelp'),
            t('parameterRules.jsonHelp'),
          ].join('\n')
        "
        :add-label="t('parameterRules.addRule')"
        :add-disabled="busy || !rulesEditor?.canAdd"
        @add="rulesEditor?.addRule()"
      >
        <ParameterRulesEditor
          ref="rulesEditor"
          v-model="rules"
          :protocols="channel?.parameterProtocols ?? []"
          :models="models"
          :disabled="busy"
          :attempted="attempted"
          @update:valid="rulesValid = $event"
        />
      </AppFormSection>
    </template>
  </GroupWorkspacePanel>
  <AppConfirmDialog
    :open="Boolean(requestedChannel)"
    :title="t('groupDetail.channelSwitch')"
    :subject="pendingChannelName"
    :description="
      switchConflict
        ? t('groupDetail.channelSwitchConflict', {
            groups: switchConflict.map((item) => item.name).join(', '),
          })
        : keepsBaseURL
          ? t('groupDetail.channelSwitchHelp') + ' ' + t('groupDetail.channelSwitchBaseURL')
          : t('groupDetail.channelSwitchHelp')
    "
    :cancel-label="t('ui.cancel')"
    :confirm-label="
      t(switchConflict ? 'groupDetail.channelSwitchAnyway' : 'groupDetail.channelSwitchConfirm')
    "
    tone="danger"
    :pending="switching"
    @cancel="cancelChannelSwitch"
    @confirm="confirmChannelSwitch"
  />
</template>

<style scoped>
.modern-advanced-mobile-toolbar {
  padding: var(--modern-space-3) var(--modern-space-5);
  border-bottom: var(--modern-line-width) solid var(--modern-border);
}

.modern-advanced-columns {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  align-items: start;
  gap: var(--modern-space-3) var(--modern-space-4);
}
.modern-advanced-header-labels,
.modern-advanced-header-row {
  display: grid;
  grid-template-columns: 100px minmax(0, 1fr) minmax(0, 1.5fr) var(--modern-control-xs);
  align-items: start;
  gap: var(--modern-space-2);
}
.modern-advanced-header-labels {
  margin-bottom: calc(-1 * var(--modern-space-1));
  color: var(--modern-muted);
  font-size: var(--modern-font-size-small);
}
@container modern-workspace-panel (max-width: 440px) {
  .modern-advanced-columns {
    grid-template-columns: 1fr;
  }
}
@media (max-width: 760px) {
  .modern-advanced-header-labels {
    display: none;
  }
  .modern-advanced-header-row {
    grid-template-columns: minmax(0, 1fr) var(--modern-touch-target);
  }
  .modern-advanced-header-row > :nth-child(2) {
    grid-column: 1;
    grid-row: 2;
  }
  .modern-advanced-header-row > :last-child {
    grid-column: 2;
    grid-row: 1 / 3;
    align-self: center;
  }
}
</style>

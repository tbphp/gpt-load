<script setup lang="ts">
import { DollarSign, Minus, Plus, RotateCcw, Trash2 } from '@lucide/vue'
import { computed, onScopeDispose, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  adjustAccessQuota,
  type AccessKey,
  type CostRuleAdjustResult,
} from '@modern/api/access-keys'
import {
  AppButton,
  AppFormSection,
  AppIconButton,
  AppSegmentedField,
  AppTextField,
} from '@modern/components/ui'
import { useApiClient } from '@shared/http/client-context'
import { createOperationKey } from '../groups/group-create-operation'
import { accessTime, accessUSD } from './access-key-display'
import { normalizeDecimal, periodUnits, ruleDraft, type RuleDraft } from './access-key-draft'
const props = defineProps<{
  accessKeyId?: number
  runtime?: AccessKey['cost_limit_status']
  disabled: boolean
  resetDisabled: boolean
  error?: string
}>()
const rules = defineModel<RuleDraft[]>({ required: true })
const emit = defineEmits<{ reset: []; adjusted: [result: CostRuleAdjustResult] }>()
const { t, locale } = useI18n()
const client = useApiClient()
const controller = new AbortController()
const adjustAmounts = reactive<Record<string, string>>({})
const adjustErrors = reactive<Record<string, string>>({})
const adjustingRuleKey = ref('')
const quickSteps = [1, 10, 100] as const
const pendingAdjusts = new Map<string, { signature: string; operation: string }>()
onScopeDispose(() => controller.abort())
const units = computed(() =>
  Object.keys(periodUnits).map((value) => ({ value, label: t('accessKeys.units.' + value) })),
)
const byID = computed(() => new Map(props.runtime?.rules.map((rule) => [rule.id, rule])))
function add(kind: 'total' | 'periodic'): void {
  if (
    props.disabled ||
    rules.value.filter((rule) => rule.kind === kind).length >= (kind === 'total' ? 1 : 10)
  )
    return
  rules.value = [
    ...rules.value,
    ruleDraft({ kind, limit_usd: '', ...(kind === 'periodic' ? { period_seconds: 18000 } : {}) }),
  ]
}
function canAdjust(rule: RuleDraft): boolean {
  return rule.id !== undefined && props.accessKeyId !== undefined
}
function adjustDisabled(rule: RuleDraft): boolean {
  return (
    props.disabled || props.resetDisabled || Boolean(adjustingRuleKey.value) || !canAdjust(rule)
  )
}
function setAdjustAmount(rule: RuleDraft, value: string): void {
  adjustAmounts[rule.clientKey] = value
  if (adjustErrors[rule.clientKey]) adjustErrors[rule.clientKey] = ''
}
function normalizeAdjustAmount(raw: string): string | undefined {
  const value = normalizeDecimal(raw)
  if (!/^(?:0|[1-9]\d*)(?:\.\d{1,9})?$/.test(value) || /^0(?:\.0+)?$/.test(value)) return undefined
  return value
}
async function adjust(
  rule: RuleDraft,
  direction: 'increase' | 'decrease',
  rawAmount: string,
): Promise<void> {
  if (adjustDisabled(rule) || rule.id === undefined || props.accessKeyId === undefined) return
  const amount = normalizeAdjustAmount(rawAmount)
  if (!amount) {
    adjustErrors[rule.clientKey] = t('accessKeys.adjustInvalidAmount')
    return
  }
  const signature = `${rule.id}:${direction}:${amount}`
  const pendingKey = String(rule.id)
  const pending = pendingAdjusts.get(pendingKey)
  const operation = pending?.signature === signature ? pending.operation : createOperationKey()
  pendingAdjusts.set(pendingKey, { signature, operation })
  adjustingRuleKey.value = rule.clientKey
  adjustErrors[rule.clientKey] = ''
  try {
    const result = await adjustAccessQuota(
      client,
      props.accessKeyId,
      { rule_id: rule.id, direction, amount_usd: amount },
      operation,
      controller.signal,
    )
    if (controller.signal.aborted) return
    pendingAdjusts.delete(pendingKey)
    adjustAmounts[rule.clientKey] = ''
    emit('adjusted', result)
  } catch {
    if (!controller.signal.aborted) {
      adjustErrors[rule.clientKey] = t('accessKeys.adjustFailed')
    }
  } finally {
    if (adjustingRuleKey.value === rule.clientKey) adjustingRuleKey.value = ''
  }
}
</script>
<template>
  <AppFormSection :title="t('accessKeys.limits')" :hint="t('accessKeys.limitsHint')" compact>
    <template #actions
      ><AppButton
        v-if="runtime?.rules.length"
        :icon="RotateCcw"
        variant="brand"
        size="xs"
        :disabled="disabled || resetDisabled"
        @click="$emit('reset')"
        >{{ t('accessKeys.reset') }}</AppButton
      ></template
    >
    <div v-for="rule in rules" :key="rule.clientKey" class="modern-access-quota-rule">
      <div class="modern-access-quota-fields" :class="{ 'is-total': rule.kind === 'total' }">
        <span class="modern-access-quota-kind">{{
          t(rule.kind === 'total' ? 'accessKeys.totalQuota' : 'accessKeys.periodicQuota')
        }}</span>
        <AppTextField
          v-model="rule.limit_usd"
          class="modern-access-quota-amount"
          :label="t('accessKeys.amount')"
          label-hidden
          :icon="DollarSign"
          inputmode="decimal"
          size="xs"
          :disabled="disabled"
          :invalid="Boolean(error)"
          placeholder="0.00"
        />
        <div v-if="rule.kind === 'periodic'" class="modern-access-quota-period">
          <span>{{ t('accessKeys.period') }}</span>
          <AppTextField
            v-model="rule.period"
            :label="t('accessKeys.period')"
            label-hidden
            inputmode="decimal"
            size="xs"
            :disabled="disabled"
            :invalid="Boolean(error)"
          />
          <AppSegmentedField
            v-model="rule.unit"
            :label="t('accessKeys.unit')"
            label-hidden
            :options="units"
            size="xs"
            :disabled="disabled"
          />
        </div>
        <AppIconButton
          class="modern-access-quota-remove"
          :icon="Trash2"
          :label="t('accessKeys.removeRule')"
          size="xxs"
          :disabled="disabled"
          @click="rules = rules.filter((item) => item.clientKey !== rule.clientKey)"
        />
      </div>
      <div v-if="rule.id && byID.get(rule.id)" class="modern-access-quota-runtime">
        <span
          >{{ t('accessKeys.remaining') }}
          <strong>{{ accessUSD(byID.get(rule.id)!.remaining_usd, locale) }}</strong></span
        >
        <span>{{ t('accessKeys.used') }} {{ accessUSD(byID.get(rule.id)!.used_usd, locale) }}</span>
        <span>{{
          byID.get(rule.id)!.status === 'inactive'
            ? t('accessKeys.inactive')
            : byID.get(rule.id)!.window_ends_at_ms
              ? t('accessKeys.recovers', {
                  time: accessTime(byID.get(rule.id)!.window_ends_at_ms, locale),
                })
              : t('accessKeys.noRecovery')
        }}</span>
      </div>
      <p v-else-if="rule.id" class="modern-access-quota-runtime">
        {{ t('accessKeys.quotaUnavailable') }}
      </p>
      <div
        v-if="canAdjust(rule)"
        class="modern-access-quota-adjust"
        :aria-busy="adjustingRuleKey === rule.clientKey || undefined"
      >
        <div class="modern-access-quota-adjust-head">
          <span>{{ t('accessKeys.adjustQuota') }}</span>
          <span v-if="resetDisabled">{{ t('accessKeys.adjustSaveFirst') }}</span>
        </div>
        <div class="modern-access-quota-adjust-fields">
          <AppTextField
            :model-value="adjustAmounts[rule.clientKey] ?? ''"
            class="modern-access-quota-adjust-amount"
            :label="t('accessKeys.adjustAmount')"
            label-hidden
            :icon="DollarSign"
            inputmode="decimal"
            size="xs"
            :disabled="adjustDisabled(rule)"
            placeholder="0.00"
            @update:model-value="setAdjustAmount(rule, $event)"
          />
          <AppButton
            :icon="Minus"
            variant="ghost"
            size="xs"
            :disabled="adjustDisabled(rule)"
            @click="adjust(rule, 'decrease', adjustAmounts[rule.clientKey] ?? '')"
            >{{ t('accessKeys.adjustDecrease') }}</AppButton
          >
          <AppButton
            :icon="Plus"
            variant="ghost"
            size="xs"
            :disabled="adjustDisabled(rule)"
            @click="adjust(rule, 'increase', adjustAmounts[rule.clientKey] ?? '')"
            >{{ t('accessKeys.adjustIncrease') }}</AppButton
          >
        </div>
        <div class="modern-access-quota-steps">
          <AppButton
            v-for="step in quickSteps"
            :key="`decrease-${step}`"
            variant="ghost"
            size="xs"
            :disabled="adjustDisabled(rule)"
            @click="adjust(rule, 'decrease', String(step))"
            >{{ t('accessKeys.adjustStepDecrease', { amount: `$${step}` }) }}</AppButton
          >
          <AppButton
            v-for="step in quickSteps"
            :key="`increase-${step}`"
            variant="ghost"
            size="xs"
            :disabled="adjustDisabled(rule)"
            @click="adjust(rule, 'increase', String(step))"
            >{{ t('accessKeys.adjustStepIncrease', { amount: `$${step}` }) }}</AppButton
          >
        </div>
        <p v-if="adjustErrors[rule.clientKey]" class="modern-access-quota-error" role="alert">
          {{ adjustErrors[rule.clientKey] }}
        </p>
      </div>
    </div>
    <p v-if="!rules.length" class="modern-access-quota-empty">{{ t('accessKeys.noQuota') }}</p>
    <p v-if="error" class="modern-access-quota-error" role="alert">{{ error }}</p>
    <div class="modern-access-quota-add">
      <AppButton
        v-if="!rules.some((rule) => rule.kind === 'total')"
        :icon="Plus"
        variant="ghost"
        size="xs"
        :disabled="disabled"
        @click="add('total')"
        >{{ t('accessKeys.addTotal') }}</AppButton
      >
      <AppButton
        v-if="rules.filter((rule) => rule.kind === 'periodic').length < 10"
        :icon="Plus"
        variant="ghost"
        size="xs"
        :disabled="disabled"
        @click="add('periodic')"
        >{{ t('accessKeys.addPeriod') }}</AppButton
      >
    </div>
  </AppFormSection>
</template>
<style scoped>
.modern-access-quota-rule {
  container: modern-access-quota / inline-size;
  min-width: 0;
  padding: var(--modern-space-3);
  border: var(--modern-line-width) solid var(--modern-border);
  border-radius: var(--modern-radius-control);
}
.modern-access-quota-fields {
  display: grid;
  grid-template-areas: 'kind amount period remove';
  grid-template-columns: max-content minmax(80px, 1fr) max-content auto;
  align-items: center;
  gap: var(--modern-space-2);
}
.modern-access-quota-fields.is-total {
  grid-template-areas: 'kind amount remove';
  grid-template-columns: max-content minmax(0, 1fr) auto;
}
.modern-access-quota-kind {
  grid-area: kind;
  font-size: var(--modern-font-size-small);
  font-weight: var(--modern-weight-medium);
}
.modern-access-quota-amount {
  grid-area: amount;
}
.modern-access-quota-period {
  grid-area: period;
  display: grid;
  grid-template-columns: max-content 52px max-content;
  align-items: center;
  gap: var(--modern-space-1-5);
  justify-self: start;
  color: var(--modern-muted);
  font-size: var(--modern-font-size-small);
}
.modern-access-quota-remove {
  grid-area: remove;
}
.modern-access-quota-runtime {
  display: flex;
  flex-wrap: wrap;
  gap: var(--modern-space-1) var(--modern-space-3);
  margin-top: var(--modern-space-2);
  color: var(--modern-muted);
  font-size: var(--modern-font-size-small);
}
.modern-access-quota-runtime strong {
  color: var(--modern-text);
  font-weight: var(--modern-weight-medium);
}
.modern-access-quota-adjust {
  display: grid;
  gap: var(--modern-space-2);
  margin-top: var(--modern-space-2);
  padding-top: var(--modern-space-2);
  border-top: var(--modern-line-width) solid var(--modern-border);
}
.modern-access-quota-adjust-head {
  display: flex;
  flex-wrap: wrap;
  justify-content: space-between;
  gap: var(--modern-space-1) var(--modern-space-2);
  color: var(--modern-muted);
  font-size: var(--modern-font-size-small);
}
.modern-access-quota-adjust-fields {
  display: grid;
  grid-template-columns: minmax(80px, 1fr) max-content max-content;
  align-items: center;
  gap: var(--modern-space-2);
}
.modern-access-quota-steps {
  display: flex;
  flex-wrap: wrap;
  gap: var(--modern-space-1-5);
}
.modern-access-quota-add {
  display: flex;
  flex-wrap: wrap;
  gap: var(--modern-space-2);
}
.modern-access-quota-empty {
  color: var(--modern-muted);
  font-size: var(--modern-font-size-small);
}
.modern-access-quota-error {
  color: var(--modern-danger);
  font-size: var(--modern-font-size-small);
}
@container modern-access-quota (max-width: 440px) {
  .modern-access-quota-fields:not(.is-total) {
    grid-template-areas: 'kind amount remove' 'period period period';
    grid-template-columns: max-content minmax(0, 1fr) auto;
  }
}
</style>

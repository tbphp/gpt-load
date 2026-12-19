<script setup lang="ts">
import { Minus, Plus } from '@lucide/vue'
import { computed, onScopeDispose, ref } from 'vue'
import { useI18n } from 'vue-i18n'

import type { AccessKeyCostLimitAdjustResultDto } from '@/api/control/types'
import { adjustAccessKeyCostLimit } from '@/app/resources/access-keys'
import AppButton from '@/components/ui/AppButton.vue'
import AppTextInput from '@/components/ui/AppTextInput.vue'
import { createUUID } from '@/lib/uuid'
import { useApiClient } from '@shared/http/client-context'

const props = defineProps<{
  accessKeyId: number
  ruleId: number
  disabled: boolean
  adjustDisabled?: boolean
}>()
const emit = defineEmits<{
  adjusted: [result: AccessKeyCostLimitAdjustResultDto]
}>()
const { t } = useI18n()
const client = useApiClient()
const controller = new AbortController()
const amount = ref('')
const error = ref('')
const pending = ref(false)
const quickSteps = [1, 10, 100] as const
const blocked = computed(() => props.disabled || Boolean(props.adjustDisabled) || pending.value)
let pendingAdjust: { signature: string; operation: string } | undefined

onScopeDispose(() => controller.abort())

function setAmount(value: string): void {
  amount.value = value
  if (error.value) error.value = ''
}

function normalizeAdjustAmount(raw: string): string | undefined {
  const value = raw.trim()
  if (!/^(?:0|[1-9]\d*)(?:\.\d{1,9})?$/.test(value) || /^0(?:\.0+)?$/.test(value)) {
    return undefined
  }
  return value
}

async function adjust(direction: 'increase' | 'decrease', rawAmount: string): Promise<void> {
  if (blocked.value) return
  const normalized = normalizeAdjustAmount(rawAmount)
  if (!normalized) {
    error.value = t('accessKeys.drawer.costLimits.adjustInvalidAmount')
    return
  }
  const signature = `${props.ruleId}:${direction}:${normalized}`
  const operation = pendingAdjust?.signature === signature ? pendingAdjust.operation : createUUID()
  pendingAdjust = { signature, operation }
  pending.value = true
  error.value = ''
  try {
    const result = await adjustAccessKeyCostLimit(
      client,
      props.accessKeyId,
      {
        rule_id: props.ruleId,
        direction,
        amount_usd: normalized,
      },
      operation,
      controller.signal,
    )
    if (controller.signal.aborted) return
    pendingAdjust = undefined
    amount.value = ''
    emit('adjusted', result)
  } catch {
    if (!controller.signal.aborted) {
      error.value = t('accessKeys.drawer.costLimits.adjustFailed')
    }
  } finally {
    pending.value = false
  }
}
</script>

<template>
  <div class="cost-limit-adjust" :aria-busy="pending || undefined">
    <div class="cost-limit-adjust__head">
      <span>{{ t('accessKeys.drawer.costLimits.adjust') }}</span>
      <span v-if="adjustDisabled && !disabled">{{
        t('accessKeys.drawer.costLimits.adjustSaveFirst')
      }}</span>
    </div>
    <div class="cost-limit-adjust__fields">
      <AppTextInput
        :model-value="amount"
        :label="t('accessKeys.drawer.costLimits.adjustAmount')"
        appearance="surface"
        size="compact"
        monospace
        inputmode="decimal"
        placeholder="0.00"
        :disabled="blocked"
        :invalid="Boolean(error)"
        @update:model-value="setAmount"
      >
        <template #leading>$</template>
      </AppTextInput>
      <AppButton variant="ghost" size="xs" :disabled="blocked" @click="adjust('decrease', amount)">
        <Minus :size="14" aria-hidden="true" />{{
          t('accessKeys.drawer.costLimits.adjustDecrease')
        }}
      </AppButton>
      <AppButton variant="ghost" size="xs" :disabled="blocked" @click="adjust('increase', amount)">
        <Plus :size="14" aria-hidden="true" />{{ t('accessKeys.drawer.costLimits.adjustIncrease') }}
      </AppButton>
    </div>
    <div class="cost-limit-adjust__steps">
      <AppButton
        v-for="step in quickSteps"
        :key="`decrease-${step}`"
        variant="ghost"
        size="xs"
        :disabled="blocked"
        @click="adjust('decrease', String(step))"
      >
        {{ t('accessKeys.drawer.costLimits.adjustStepDecrease', { amount: `$${step}` }) }}
      </AppButton>
      <AppButton
        v-for="step in quickSteps"
        :key="`increase-${step}`"
        variant="ghost"
        size="xs"
        :disabled="blocked"
        @click="adjust('increase', String(step))"
      >
        {{ t('accessKeys.drawer.costLimits.adjustStepIncrease', { amount: `$${step}` }) }}
      </AppButton>
    </div>
    <p v-if="error" class="cost-limit-adjust__error" role="alert">{{ error }}</p>
  </div>
</template>

<style scoped>
.cost-limit-adjust {
  display: grid;
  min-width: 0;
  gap: var(--space-2);
  border-top: 1px solid var(--color-border-subtle);
  padding-top: var(--space-2);
}
.cost-limit-adjust__head {
  display: flex;
  flex-wrap: wrap;
  justify-content: space-between;
  gap: var(--space-1) var(--space-2);
  color: var(--color-text-faint);
  font-size: var(--text-label-xs);
  line-height: 1.45;
}
.cost-limit-adjust__fields {
  display: grid;
  grid-template-columns: minmax(0, 1fr) auto auto;
  min-width: 0;
  align-items: center;
  gap: var(--space-2);
}
.cost-limit-adjust__steps {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-1);
}
.cost-limit-adjust__error {
  margin: 0;
  color: var(--color-danger);
  font-size: var(--text-label-xs);
  line-height: 1.45;
}
</style>

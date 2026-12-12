<script setup lang="ts">
import { AppSegmentedField, AppSwitch, AppTextField } from '@modern/components/ui'
import type { ResetCreditPolicy } from '@shared/reset-credit-policy'
import {
  changeResetThreshold,
  resetConditions,
  setResetCondition,
  useResetCreditPolicy,
} from '@shared/use-reset-credit-policy'

defineProps<{ disabled: boolean }>()
const policy = defineModel<ResetCreditPolicy>({ required: true })
const { windows, t } = useResetCreditPolicy()
</script>

<template>
  <div v-for="{ name, key } in resetConditions" :key="name" class="reset-condition">
    <div class="reset-condition-heading">
      <AppSwitch
        :model-value="policy.mode === name || policy.mode === 'either'"
        :label="t(name)"
        :disabled="disabled"
        size="sm"
        @update:model-value="policy = setResetCondition(policy, name, $event)"
      />
      <span>{{ t(name) }}</span>
    </div>
    <template v-if="policy.mode === name || policy.mode === 'either'">
      <AppSegmentedField
        v-if="name === 'quota'"
        :label="t('window')"
        :options="windows"
        :model-value="policy.window"
        size="sm"
        :disabled="disabled"
        @update:model-value="policy = { ...policy, window: $event as ResetCreditPolicy['window'] }"
      />
      <AppTextField
        :label="t(key)"
        type="number"
        size="sm"
        inputmode="numeric"
        required
        :min="key === 'percent' ? 0 : 1"
        :max="key === 'percent' ? 99 : 153722867"
        :disabled="disabled"
        :model-value="String(policy[key])"
        @change="policy = changeResetThreshold(policy, key, $event)"
      />
    </template>
  </div>
</template>
<style scoped>
.reset-condition {
  display: grid;
  min-width: 0;
  align-content: start;
  gap: var(--modern-space-2);
}
.reset-condition-heading {
  display: flex;
  align-items: center;
  gap: var(--modern-space-2);
  font-size: var(--modern-font-size-secondary);
}
</style>

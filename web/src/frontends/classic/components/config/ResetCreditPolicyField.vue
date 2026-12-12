<script setup lang="ts">
import AppSwitch from '@/components/ui/AppSwitch.vue'
import AppTextInput from '@/components/ui/AppTextInput.vue'
import SegmentedControl from '@/components/ui/SegmentedControl.vue'
import type { ResetCreditPolicy } from '@shared/reset-credit-policy'
import {
  changeResetThreshold,
  resetConditions,
  setResetCondition,
  useResetCreditPolicy,
} from '@shared/use-reset-credit-policy'

const props = defineProps<{
  modelValue?: ResetCreditPolicy
  inherited?: ResetCreditPolicy
  disabled: boolean
  label: string
}>()
const emit = defineEmits<{ 'update:modelValue': [value: ResetCreditPolicy]; inherit: [] }>()
const { modes, sources, windows, t } = useResetCreditPolicy(() => props.disabled)
</script>
<template>
  <div class="reset-policy">
    <template v-if="inherited">
      <span>{{ label }}</span>
      <SegmentedControl
        :model-value="modelValue ? 'override' : 'inherit'"
        :options="sources"
        :label="label"
        size="xs"
        @update:model-value="
          $event === 'inherit' ? emit('inherit') : emit('update:modelValue', inherited)
        "
      />
    </template>
    <SegmentedControl
      :model-value="(modelValue ?? inherited)?.mode === 'manual' ? 'manual' : 'auto'"
      :options="modes"
      :label="label"
      size="xs"
    />
    <template v-if="modelValue">
      <template v-for="{ name, key } in resetConditions" :key="name">
        <div class="reset-condition">
          <AppSwitch
            :model-value="modelValue.mode === name || modelValue.mode === 'either'"
            :label="t(name)"
            :disabled="disabled"
            @update:model-value="
              emit('update:modelValue', setResetCondition(modelValue, name, $event))
            "
          />
          <span>{{ t(name) }}</span>
        </div>
        <template v-if="modelValue.mode === name || modelValue.mode === 'either'">
          <SegmentedControl
            v-if="name === 'quota'"
            :model-value="modelValue.window"
            :options="windows"
            :label="t('window')"
            size="xs"
            scrollable
            @update:model-value="
              emit('update:modelValue', {
                ...modelValue,
                window: $event as ResetCreditPolicy['window'],
              })
            "
          />
          <div class="reset-threshold">
            <span>{{ t(key) }}</span>
            <AppTextInput
              :label="t(key)"
              type="number"
              size="compact"
              :model-value="String(modelValue[key])"
              :min="key === 'percent' ? 0 : 1"
              :max="key === 'percent' ? 99 : 153722867"
              required
              :disabled="disabled"
              @change="emit('update:modelValue', changeResetThreshold(modelValue, key, $event))"
            />
          </div>
        </template>
      </template>
    </template>
  </div>
</template>
<style scoped>
.reset-policy {
  display: grid;
  justify-items: start;
  gap: var(--space-2);
  min-width: 0;
}
.reset-condition {
  display: flex;
  align-items: center;
  gap: var(--space-2);
}
.reset-threshold {
  display: grid;
  grid-template-columns: auto minmax(0, 7rem);
  align-items: center;
  gap: var(--space-2);
}
</style>

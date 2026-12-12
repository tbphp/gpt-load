import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { ResetCreditPolicy } from './reset-credit-policy'

export function useResetCreditPolicy(disabled = () => false) {
  const { t } = useI18n({
    useScope: 'local',
    messages: {
      'zh-CN': {
        inherit: '继承',
        manual: '手动',
        quota: '剩余额度',
        expiry: '到期倒计时',
        auto: '自动',
        override: '自定义',
        percent: '剩余额度阈值（%）',
        minutes: '到期前（分钟）',
        five_hour: '5 小时额度',
        weekly: '周额度',
        both: '任一额度',
        window: '触发额度',
      },
      'en-US': {
        inherit: 'Inherit',
        manual: 'Manual',
        quota: 'Remaining quota',
        expiry: 'Credit expiry',
        auto: 'Automatic',
        override: 'Custom',
        percent: 'Remaining quota ≤ (%)',
        minutes: 'Minutes before expiry',
        five_hour: '5-hour quota',
        weekly: 'Weekly quota',
        both: 'Either',
        window: 'Quota window',
      },
      'ja-JP': {
        inherit: '継承',
        manual: '手動',
        quota: '残り枠',
        expiry: '有効期限',
        auto: '自動',
        override: 'カスタム',
        percent: '残り枠の上限（%）',
        minutes: '期限までの分数',
        five_hour: '5 時間枠',
        weekly: '週間枠',
        both: 'いずれか',
        window: '対象枠',
      },
    },
  })

  function option(value: string) {
    return { value, label: t(value), disabled: disabled() }
  }
  const modes = computed(() =>
    ['manual', 'auto'].map((value) => ({ value, label: t(value), disabled: true })),
  )
  const sources = computed(() => ['inherit', 'override'].map(option))
  const windows = computed(() => ['weekly', 'five_hour', 'both'].map(option))
  return { modes, sources, windows, t }
}

export const resetConditions = [
  { name: 'quota', key: 'percent' },
  { name: 'expiry', key: 'minutes' },
] as const

export function setResetCondition(
  policy: ResetCreditPolicy,
  condition: 'quota' | 'expiry',
  enabled: boolean,
): ResetCreditPolicy {
  const quota =
    condition === 'quota' ? enabled : policy.mode === 'quota' || policy.mode === 'either'
  const expiry =
    condition === 'expiry' ? enabled : policy.mode === 'expiry' || policy.mode === 'either'
  if (quota && expiry) return { ...policy, mode: 'either' }
  return { ...policy, mode: quota ? 'quota' : expiry ? 'expiry' : 'manual' }
}

export function changeResetThreshold(
  policy: ResetCreditPolicy,
  key: 'percent' | 'minutes',
  event: Event,
): ResetCreditPolicy {
  const input = event.target as HTMLInputElement
  if (!input.validity.valid) {
    input.reportValidity()
    input.value = String(policy[key])
    return policy
  }
  return { ...policy, [key]: input.valueAsNumber }
}

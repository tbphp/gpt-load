import { InvalidResponseError } from '@shared/http/errors'

export interface ResetCreditPolicy {
  mode: 'manual' | 'quota' | 'expiry' | 'either'
  percent: number
  window: 'weekly' | 'five_hour' | 'both'
  minutes: number
}

export const defaultResetCreditPolicy: ResetCreditPolicy = {
  mode: 'manual',
  percent: 1,
  window: 'weekly',
  minutes: 10,
}

export function readResetCreditPolicy(value: unknown): ResetCreditPolicy {
  if (!value || typeof value !== 'object' || !('mode' in value)) throw new InvalidResponseError()
  const policy = { ...defaultResetCreditPolicy, ...value }
  if (
    (policy.mode !== 'manual' &&
      policy.mode !== 'quota' &&
      policy.mode !== 'expiry' &&
      policy.mode !== 'either') ||
    !['weekly', 'five_hour', 'both'].includes(policy.window) ||
    !Number.isInteger(policy.percent) ||
    policy.percent < 0 ||
    policy.percent > 99 ||
    !Number.isInteger(policy.minutes) ||
    policy.minutes < 1 ||
    policy.minutes > 153722867
  )
    throw new InvalidResponseError()
  return { ...policy, mode: policy.mode }
}

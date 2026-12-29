import { affinityPromptPrefixRange } from '@shared/affinity'
import { codexLiveModes, type CodexLiveMode } from '@shared/codex-live'
import { readErrorRules, type ErrorRule } from '@shared/error-rules'
import { readRedactionRules, type RedactionRule } from './request-redaction'
import {
  readJev,
  readAudit,
  readDecisionRoutes,
  readAuditAccessKeys,
  type JevConfig,
  type AuditConfig,
  type DecisionRoute,
  type AuditAccessKey,
} from './experimental'
import { queryOptions } from '@tanstack/vue-query'
import { computed, toValue, type MaybeRefOrGetter } from 'vue'

import type { ApiClient } from '@shared/http/client'
import {
  routeStrategies,
  type ProxyMutation,
  type ProxyViewDto,
  type RouteStrategy,
} from '@/api/control/types'
import { InvalidResponseError } from '@shared/http/errors'
import { controlQueryKeys } from '@/app/query-keys'

import type { HeaderRulesDto } from './groups'
import {
  assertNoSecretLikeFields,
  projectArray,
  projectBoolean,
  projectEnum,
  projectRecord,
  projectSafeInteger,
  projectString,
} from './projector'
import { projectProxyView } from './proxy'
import {
  projectAutoModel,
  projectAutoEntry,
  type AutoModelConfigDto,
  type AutoEntryDto,
} from './auto-model'

export const runtimeSettingKeys = [
  'error_rules',
  'global_concurrency_limit',
  'default_access_key_concurrency_limit',
  'default_group_concurrency_limit',
  'codex_live_mode',
  'route_strategy',
  'first_byte_timeout',
  'request_timeout',
  'stream_idle_timeout',
  'retry_count',
  'blacklist_threshold',
  'header_rules',
  'cors',
  'response_header_rules',
  'affinity_enabled',
  'responses_websocket_enabled',
  'empty_response_retry',
  'affinity_ttl',
  'affinity_capacity',
  'affinity_prompt_prefix_bytes',
  'validation_interval',
  'request_log_retention_days',
  'models_dev_auto_sync_enabled',
  'auto_model',
  'jev',
  'request_audit',
  'request_redaction',
] as const

export type RuntimeSettingKey = (typeof runtimeSettingKeys)[number]
export type TimeoutSettingKey = Exclude<
  RuntimeSettingKey,
  | 'error_rules'
  | 'codex_live_mode'
  | 'route_strategy'
  | 'global_concurrency_limit'
  | 'default_access_key_concurrency_limit'
  | 'default_group_concurrency_limit'
  | 'retry_count'
  | 'blacklist_threshold'
  | 'header_rules'
  | 'cors'
  | 'response_header_rules'
  | 'affinity_enabled'
  | 'responses_websocket_enabled'
  | 'empty_response_retry'
  | 'affinity_capacity'
  | 'affinity_prompt_prefix_bytes'
  | 'request_log_retention_days'
  | 'models_dev_auto_sync_enabled'
  | 'auto_model'
  | 'jev'
  | 'request_audit'
  | 'request_redaction'
>
export type PolicyCountSettingKey =
  | 'retry_count'
  | 'blacklist_threshold'
  | 'global_concurrency_limit'
  | 'default_access_key_concurrency_limit'
  | 'default_group_concurrency_limit'
export interface CORSConfigDto {
  enabled: boolean
  allowed_origins: string[]
  allowed_methods: string[]
  allowed_headers: string[]
  exposed_headers: string[]
  allow_credentials: boolean
  max_age: number
}

export interface SettingsValues {
  error_rules: ErrorRule[]
  request_redaction: RedactionRule[]
  jev: JevConfig
  request_audit: AuditConfig
  auto_model?: AutoModelConfigDto
  codex_live_mode: CodexLiveMode
  route_strategy: RouteStrategy
  first_byte_timeout: number
  request_timeout: number
  stream_idle_timeout: number
  global_concurrency_limit: number
  default_access_key_concurrency_limit: number
  default_group_concurrency_limit: number
  retry_count: number
  blacklist_threshold: number
  header_rules: HeaderRulesDto
  cors: CORSConfigDto
  response_header_rules: HeaderRulesDto
  affinity_enabled: boolean
  responses_websocket_enabled: boolean
  empty_response_retry: boolean
  affinity_ttl: number
  affinity_capacity: number
  affinity_prompt_prefix_bytes: number
  validation_interval: number
  request_log_retention_days: number
  models_dev_auto_sync_enabled: boolean
  proxy_config: ProxyViewDto
}

export interface SettingsDto {
  decision_routes: DecisionRoute[]
  audit_access_keys: AuditAccessKey[]
  request_audit_preset: AuditConfig
  auto_model_template?: AutoEntryDto
  decision_models: string[]
  values: SettingsValues
  overrides: RuntimeSettingKey[]
  read_only: RuntimeSettingKey[]
}

export type SettingsPatch = Partial<{
  error_rules: ErrorRule[] | null
  auto_model: AutoModelConfigDto | null
  jev: JevConfig | null
  request_redaction: RedactionRule[] | null
  request_audit: AuditConfig | null
  codex_live_mode: CodexLiveMode | null
  route_strategy: RouteStrategy | null
  first_byte_timeout: number | null
  request_timeout: number | null
  stream_idle_timeout: number | null
  global_concurrency_limit: number | null
  default_access_key_concurrency_limit: number | null
  default_group_concurrency_limit: number | null
  retry_count: number | null
  blacklist_threshold: number | null
  header_rules: HeaderRulesDto | null
  cors: CORSConfigDto | null
  response_header_rules: HeaderRulesDto | null
  affinity_enabled: boolean | null
  responses_websocket_enabled: boolean | null
  empty_response_retry: boolean | null
  affinity_ttl: number | null
  affinity_capacity: number | null
  affinity_prompt_prefix_bytes: number | null
  validation_interval: number | null
  request_log_retention_days: number | null
  models_dev_auto_sync_enabled: boolean | null
  proxy_config: ProxyMutation
}>

export interface SettingsResource {
  settings: SettingsDto
}

const settingsFields = [
  'values',
  'overrides',
  'read_only',
  'auto_model_template',
  'decision_models',
  'decision_routes',
  'audit_access_keys',
  'request_audit_preset',
] as const
const settingsValueFields = [...runtimeSettingKeys, 'proxy_config'] as const

function invalidResponse(): never {
  throw new InvalidResponseError()
}

function projectHeaderRules(value: unknown): HeaderRulesDto {
  const record = projectRecord(value)
  assertNoSecretLikeFields(record, ['set', 'remove', 'default'])
  const setRecord = projectRecord(record.set)
  const set: Record<string, string> = {}
  for (const [name, headerValue] of Object.entries(setRecord)) {
    if (name.trim().length === 0 || name !== name.trim()) invalidResponse()
    set[name] = projectString(headerValue, { allowEmpty: true })
  }
  return {
    set,
    ...(record.default === undefined
      ? {}
      : {
          default: Object.fromEntries(
            Object.entries(projectRecord(record.default)).map(([name, value]) => [
              name,
              projectString(value, { allowEmpty: true }),
            ]),
          ),
        }),
    remove: projectArray(record.remove, (name) => {
      const projected = projectString(name)
      if (projected.trim().length === 0 || projected !== projected.trim()) invalidResponse()
      return projected
    }),
  }
}

function projectCORSConfig(value: unknown): CORSConfigDto {
  const record = projectRecord(value)
  assertNoSecretLikeFields(record, [
    'enabled',
    'allowed_origins',
    'allowed_methods',
    'allowed_headers',
    'exposed_headers',
    'allow_credentials',
    'max_age',
  ])
  const projectList = (input: unknown): string[] =>
    projectArray(input, (item) => {
      const projected = projectString(item)
      if (projected !== projected.trim()) invalidResponse()
      return projected
    })
  return {
    enabled: projectBoolean(record.enabled),
    allowed_origins: projectList(record.allowed_origins),
    allowed_methods: projectList(record.allowed_methods),
    allowed_headers: projectList(record.allowed_headers),
    exposed_headers: projectList(record.exposed_headers),
    allow_credentials: projectBoolean(record.allow_credentials),
    max_age: projectSafeInteger(record.max_age, { minimum: 0 }),
  }
}

export function projectSettings(value: unknown): SettingsDto {
  const record = projectRecord(value)
  assertNoSecretLikeFields(record, settingsFields)
  const values = projectRecord(record.values)
  assertNoSecretLikeFields(values, settingsValueFields)
  const overrides = projectArray(record.overrides, (key) => {
    const projected = projectString(key)
    if (!runtimeSettingKeys.includes(projected as RuntimeSettingKey)) invalidResponse()
    return projected as RuntimeSettingKey
  })
  if (new Set(overrides).size !== overrides.length) invalidResponse()
  const readOnly =
    record.read_only === undefined
      ? []
      : projectArray(record.read_only, (key) => {
          const projected = projectString(key)
          if (!runtimeSettingKeys.includes(projected as RuntimeSettingKey)) invalidResponse()
          return projected as RuntimeSettingKey
        })
  if (new Set(readOnly).size !== readOnly.length) invalidResponse()

  return {
    auto_model_template:
      record.auto_model_template === undefined
        ? undefined
        : projectAutoEntry(record.auto_model_template),
    decision_models: projectArray(record.decision_models, projectString),
    decision_routes: readDecisionRoutes(record.decision_routes),
    audit_access_keys: readAuditAccessKeys(record.audit_access_keys),
    request_audit_preset: readAudit(record.request_audit_preset),
    values: {
      error_rules: readErrorRules(values.error_rules ?? []),
      auto_model: projectAutoModel(values.auto_model),
      jev: readJev(values.jev),
      request_audit: readAudit(values.request_audit),
      request_redaction: readRedactionRules(values.request_redaction),
      codex_live_mode: projectEnum(values.codex_live_mode, codexLiveModes),
      route_strategy: projectEnum(values.route_strategy, routeStrategies),
      first_byte_timeout: projectSafeInteger(values.first_byte_timeout, { minimum: 1 }),
      request_timeout: projectSafeInteger(values.request_timeout, { minimum: 1 }),
      stream_idle_timeout: projectSafeInteger(values.stream_idle_timeout, { minimum: 1 }),
      global_concurrency_limit: projectSafeInteger(values.global_concurrency_limit, { minimum: 0 }),
      default_access_key_concurrency_limit: projectSafeInteger(
        values.default_access_key_concurrency_limit,
        { minimum: 0 },
      ),
      default_group_concurrency_limit: projectSafeInteger(values.default_group_concurrency_limit, {
        minimum: 0,
      }),
      retry_count: projectSafeInteger(values.retry_count, { minimum: 0 }),
      blacklist_threshold: projectSafeInteger(values.blacklist_threshold, { minimum: 0 }),
      header_rules: projectHeaderRules(values.header_rules),
      cors: projectCORSConfig(values.cors),
      response_header_rules: projectHeaderRules(values.response_header_rules),
      affinity_enabled: projectBoolean(values.affinity_enabled),
      responses_websocket_enabled: projectBoolean(values.responses_websocket_enabled),
      empty_response_retry: projectBoolean(values.empty_response_retry),
      affinity_ttl: projectSafeInteger(values.affinity_ttl, { minimum: 1 }),
      affinity_capacity: projectSafeInteger(values.affinity_capacity, {
        minimum: 1,
        maximum: 1_000_000,
      }),
      affinity_prompt_prefix_bytes: projectSafeInteger(values.affinity_prompt_prefix_bytes, {
        minimum: affinityPromptPrefixRange.min,
        maximum: affinityPromptPrefixRange.max,
      }),
      validation_interval: projectSafeInteger(values.validation_interval, { minimum: 1 }),
      request_log_retention_days: projectSafeInteger(values.request_log_retention_days, {
        minimum: 1,
        maximum: 365,
      }),
      models_dev_auto_sync_enabled: projectBoolean(values.models_dev_auto_sync_enabled),
      proxy_config: projectProxyView(values.proxy_config),
    },
    overrides,
    read_only: readOnly,
  }
}

export function settingsQueryIdentity(locale: string) {
  return controlQueryKeys.settings(locale)
}

export async function getSettings(
  client: ApiClient,
  signal?: AbortSignal,
): Promise<SettingsResource> {
  return { settings: projectSettings(await client.request<unknown>('/api/settings', { signal })) }
}

export function settingsQueryOptions(client: ApiClient, locale: MaybeRefOrGetter<string>) {
  return queryOptions({
    queryKey: computed(() => settingsQueryIdentity(toValue(locale))),
    queryFn: ({ signal }) => getSettings(client, signal),
    gcTime: 0,
  })
}

export async function updateSettings(
  client: ApiClient,
  patch: SettingsPatch,
  signal?: AbortSignal,
): Promise<SettingsResource> {
  return {
    settings: projectSettings(
      await client.request<unknown>('/api/settings', {
        method: 'PUT',
        json: { settings: patch },
        signal,
      }),
    ),
  }
}

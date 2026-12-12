import { readResetCreditPolicy, type ResetCreditPolicy } from '@shared/reset-credit-policy'
import { readConcurrency } from '@shared/concurrency'
import { codexLiveModes, type CodexLiveMode } from '@shared/codex-live'
import { readErrorRules, type ErrorRule } from '@shared/error-rules'
import { keepPreviousData, queryOptions, type QueryClient } from '@tanstack/vue-query'
import { computed, toValue, type MaybeRefOrGetter } from 'vue'

import type { ApiClient } from '@shared/http/client'
import type {
  AccessProtocol,
  ChannelParamsDto,
  ConnectionType,
  CredentialCounts,
  GroupCollectionFilters,
  GroupCollectionItemDto,
  GroupCollectionPaginationDto,
  GroupCollectionResponseDto,
  GroupCollectionStatus,
  GroupCollectionSummaryDto,
  GroupUnavailableReason,
  GroupModelItemDto,
  GroupModelsDto,
  GroupOptionDto,
  GroupSettingsDto,
  GroupSummaryDto,
  ParameterJSONValue,
  ParameterOverrideMatchDto,
  ParameterOverrideRuleDto,
  ProxyConfigInput,
  ProxyMutation,
} from '@/api/control/types'
import { enabledDataProtocols } from '@/api/control/protocols'
import { InvalidResponseError } from '@shared/http/errors'
import { controlQueryKeys, normalizeGroupCollectionFilters } from '@/app/query-keys'
import { projectChannelID } from '@/app/resources/channels'
import { projectModelCandidate, type ModelCandidate } from '@/app/resources/providers'
import { isJSONSafeNumber } from '@/lib/json-number'

import {
  assertNoSecretLikeFields,
  projectArray,
  projectBoolean,
  projectEpochMilliseconds,
  projectEnum,
  projectFiniteNumber,
  projectPriceMultiplier,
  projectRecord,
  projectSafeInteger,
  projectString,
} from './projector'
import { projectProxyView } from './proxy'

const groupSummaryFields = [
  'id',
  'name',
  'price_multiplier',
  'channel_id',
  'connection_type',
  'params',
  'service_status',
  'service_status_reason',
  'credential_count',
  'model_count',
] as const
const groupSettingsFields = [
  'default_error_rules',
  'priority',
  'name',
  'price_multiplier',
  'channel_id',
  'connection_type',
  'params',
  'validation_model',
  'validation_protocol',
  'validation_protocols',
  'enabled',
  'weight_manual',
  'overrides',
  'effective',
  'proxy',
] as const
const groupModelsFields = ['items', 'total', 'pending'] as const
const groupModelItemFields = [
  'id',
  'alias',
  'alias_enabled',
  'client_model',
  'pricing_status',
] as const
const groupCollectionFields = ['observed_at_ms', 'summary', 'items', 'pagination'] as const
const groupCollectionSummaryFields = ['total', 'available', 'unavailable', 'disabled'] as const
const groupCollectionItemFields = [
  'priority',
  'concurrency',
  'id',
  'name',
  'price_multiplier',
  'channel_id',
  'connection_type',
  'params',
  'status',
  'model_count',
  'credential_counts',
] as const
const groupCollectionPaginationFields = ['page', 'page_size', 'total_items', 'total_pages'] as const
const groupOptionFields = [
  'auto_models',
  'id',
  'name',
  'channel_id',
  'connection_type',
  'params',
  'enabled',
  'models',
] as const
const credentialCountFields = [
  'model_cooldown',
  'total',
  'available',
  'cooldown',
  'blacklisted',
  'disabled',
] as const
const groupCollectionStatuses = ['available', 'unavailable', 'disabled'] as const
const groupUnavailableReasons = ['no_available_credentials', 'no_models'] as const
const connectionTypes = ['api_key', 'subscription'] as const
const runtimeSettingFields = [
  'error_rules',
  'concurrency_limit',
  'first_byte_timeout',
  'request_timeout',
  'stream_idle_timeout',
  'blacklist_threshold',
  'header_rules',
  'affinity_enabled',
  'reset_credit_policy',
  'codex_live_mode',
  'responses_websocket_enabled',
  'empty_response_retry',
] as const
const groupRuntimeSettingFields = [...runtimeSettingFields, 'parameter_overrides'] as const

export interface HeaderRulesDto {
  set: Record<string, string>
  remove: string[]
  default?: Record<string, string>
}

export interface GroupRuntimeConfigDto {
  error_rules?: ErrorRule[]
  first_byte_timeout?: number
  request_timeout?: number
  stream_idle_timeout?: number
  concurrency_limit?: number
  blacklist_threshold?: number
  header_rules?: HeaderRulesDto
  affinity_enabled?: boolean
  reset_credit_policy?: ResetCreditPolicy
  codex_live_mode?: CodexLiveMode
  responses_websocket_enabled?: boolean
  empty_response_retry?: boolean
  parameter_overrides?: ParameterOverrideRuleDto[]
}

export interface GroupEffectiveConfigDto {
  error_rules: ErrorRule[]
  first_byte_timeout: number
  request_timeout: number
  stream_idle_timeout: number
  concurrency_limit: number
  blacklist_threshold: number
  header_rules: HeaderRulesDto
  affinity_enabled: boolean
  reset_credit_policy: ResetCreditPolicy
  codex_live_mode: CodexLiveMode
  responses_websocket_enabled: boolean
  empty_response_retry: boolean
}

export type {
  GroupModelItemDto,
  GroupModelsDto,
  GroupSettingsDto,
  GroupSummaryDto,
} from '@/api/control/types'

export type GroupSettingsUpdateRequest = Partial<{
  priority: number
  name: string
  price_multiplier: string
  params: ChannelParamsDto
  validation_model: string | null
  validation_protocol: AccessProtocol | null
  enabled: boolean
  weight_manual: number | null
  overrides: GroupRuntimeConfigDto
  proxy: ProxyMutation
}>

export interface AccessKeyReferenceDto {
  id: number
  name: string
}

export interface GroupInUseData {
  access_keys: AccessKeyReferenceDto[]
}

export interface ModelDiscoveryRequest {
  channel_id: string
  connection_type: ConnectionType
  params: ChannelParamsDto
  credentials?: string
  staged_credential_id?: string
  proxy?: ProxyConfigInput
}

export interface ModelDiscoveryResult {
  models: ModelCandidate[]
}

export interface GroupModelUpdateDto {
  id: string
  alias: string
  alias_enabled: boolean
}

export interface GroupModelsReplaceRequest {
  models: GroupModelUpdateDto[]
}

export interface GroupCreateRequest {
  name?: string
  price_multiplier: string
  channel_id: string
  connection_type: ConnectionType
  params: ChannelParamsDto
  models: GroupModelUpdateDto[]
  credentials?: string
  staged_credential_ids?: string[]
  proxy?: ProxyConfigInput
  confirm_same_target: boolean
}

export interface GroupCreateResult {
  group_id: number
  group_name: string
  credentials_added: number
  credentials_duplicated: number
}

export interface CredentialImportRequest {
  credentials: string
}

export interface CredentialImportResult {
  group_id: number
  credentials_added: number
  credentials_duplicated: number
}

const credentialValidationReasonCodes = [
  'unknown_field',
  'required',
  'invalid_type',
  'invalid_json',
  'missing_required_field',
  'conflicting_auth_methods',
  'incomplete_auth_method',
  'invalid_value',
] as const

export interface CredentialValidationData {
  entry: number
  field: string
  reason_code: (typeof credentialValidationReasonCodes)[number]
}

export interface SameTargetConflictData {
  groups: Array<{ id: number; name: string }>
}

export function readCredentialValidationData(value: unknown): CredentialValidationData | null {
  try {
    const record = projectRecord(value)
    assertNoSecretLikeFields(record, ['entry', 'field', 'reason_code'])
    return {
      entry: projectSafeInteger(record.entry, { minimum: 1, maximum: 5_000 }),
      field: projectNonBlankString(record.field),
      reason_code: projectEnum(record.reason_code, credentialValidationReasonCodes),
    }
  } catch {
    return null
  }
}

function projectNonBlankString(value: unknown): string {
  const result = projectString(value)
  if (result.trim().length === 0) throw new InvalidResponseError()
  return result
}

function projectChannelParams(value: unknown): ChannelParamsDto {
  const record = projectRecord(value)
  const params: ChannelParamsDto = {}
  for (const [key, paramValue] of Object.entries(record)) {
    if (key !== key.trim() || !/^[a-z][a-z0-9_]*$/u.test(key)) throw new InvalidResponseError()
    params[key] = projectString(paramValue)
  }
  return params
}

function projectHeaderRules(value: unknown): HeaderRulesDto {
  const record = projectRecord(value)
  assertNoSecretLikeFields(record, ['set', 'remove', 'default'])
  const setRecord = projectRecord(record.set)
  const set: Record<string, string> = {}
  for (const [name, headerValue] of Object.entries(setRecord)) {
    if (name.trim().length === 0) throw new InvalidResponseError()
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
    remove: projectArray(record.remove, projectNonBlankString),
  }
}

function projectParameterJSONValue(value: unknown, depth = 0): ParameterJSONValue {
  if (depth > 64) throw new InvalidResponseError()
  if (value === null || typeof value === 'boolean' || typeof value === 'string') return value
  if (typeof value === 'number') {
    const number = projectFiniteNumber(value)
    if (!isJSONSafeNumber(number)) throw new InvalidResponseError()
    return number
  }
  if (Array.isArray(value)) return value.map((item) => projectParameterJSONValue(item, depth + 1))
  const record = projectRecord(value)
  return Object.fromEntries(
    Object.entries(record).map(([key, nested]) => [
      key,
      projectParameterJSONValue(nested, depth + 1),
    ]),
  )
}

function projectParameterOverrideMatch(value: unknown): ParameterOverrideMatchDto {
  const record = projectRecord(value)
  assertNoSecretLikeFields(record, ['protocol', 'model'])
  const result: ParameterOverrideMatchDto = {}
  if (Object.prototype.hasOwnProperty.call(record, 'protocol'))
    result.protocol = projectEnum(record.protocol, enabledDataProtocols)
  if (Object.prototype.hasOwnProperty.call(record, 'model'))
    result.model = projectString(record.model, { allowEmpty: true })
  return result
}

function projectParameterOverrideRule(value: unknown): ParameterOverrideRuleDto {
  const record = projectRecord(value)
  assertNoSecretLikeFields(record, ['match', 'set', 'remove'])
  const result: ParameterOverrideRuleDto = {
    match: Object.prototype.hasOwnProperty.call(record, 'match')
      ? projectParameterOverrideMatch(record.match)
      : {},
  }
  if (Object.prototype.hasOwnProperty.call(record, 'set')) {
    const set = projectRecord(record.set)
    result.set = Object.fromEntries(
      Object.entries(set).map(([key, nested]) => [key, projectParameterJSONValue(nested, 1)]),
    )
  }
  if (Object.prototype.hasOwnProperty.call(record, 'remove'))
    result.remove = projectArray(record.remove, (path) => projectString(path, { allowEmpty: true }))
  return result
}

function projectParameterOverrides(value: unknown): ParameterOverrideRuleDto[] {
  return projectArray(value, projectParameterOverrideRule)
}

function projectRuntimeConfig(value: unknown, complete: false): GroupRuntimeConfigDto
function projectRuntimeConfig(value: unknown, complete: true): GroupEffectiveConfigDto
function projectRuntimeConfig(
  value: unknown,
  complete: boolean,
): GroupRuntimeConfigDto | GroupEffectiveConfigDto {
  const record = projectRecord(value)
  assertNoSecretLikeFields(record, complete ? runtimeSettingFields : groupRuntimeSettingFields)
  const result: GroupRuntimeConfigDto = {}
  if (complete || Object.prototype.hasOwnProperty.call(record, 'error_rules'))
    result.error_rules = readErrorRules(record.error_rules ?? [])

  for (const field of ['first_byte_timeout', 'request_timeout', 'stream_idle_timeout'] as const) {
    if (complete || Object.prototype.hasOwnProperty.call(record, field)) {
      result[field] = projectSafeInteger(record[field], { minimum: 1 })
    }
  }
  if (complete || Object.prototype.hasOwnProperty.call(record, 'concurrency_limit')) {
    result.concurrency_limit = projectSafeInteger(record.concurrency_limit, { minimum: 0 })
  }
  if (complete || Object.prototype.hasOwnProperty.call(record, 'blacklist_threshold')) {
    result.blacklist_threshold = projectSafeInteger(record.blacklist_threshold, { minimum: 0 })
  }
  if (complete || Object.prototype.hasOwnProperty.call(record, 'header_rules')) {
    result.header_rules = projectHeaderRules(record.header_rules)
  }
  if (complete || Object.prototype.hasOwnProperty.call(record, 'affinity_enabled')) {
    result.affinity_enabled = projectBoolean(record.affinity_enabled)
  }
  if (complete || record.reset_credit_policy !== undefined)
    result.reset_credit_policy = readResetCreditPolicy(record.reset_credit_policy)
  if (complete || Object.prototype.hasOwnProperty.call(record, 'codex_live_mode')) {
    result.codex_live_mode = projectEnum(record.codex_live_mode, codexLiveModes)
  }
  if (complete || Object.prototype.hasOwnProperty.call(record, 'responses_websocket_enabled')) {
    result.responses_websocket_enabled = projectBoolean(record.responses_websocket_enabled)
  }
  if (complete || Object.prototype.hasOwnProperty.call(record, 'empty_response_retry')) {
    result.empty_response_retry = projectBoolean(record.empty_response_retry)
  }
  if (!complete && Object.prototype.hasOwnProperty.call(record, 'parameter_overrides')) {
    result.parameter_overrides = projectParameterOverrides(record.parameter_overrides)
  }
  return result as GroupRuntimeConfigDto | GroupEffectiveConfigDto
}

export function projectGroupSummary(value: unknown): GroupSummaryDto {
  const record = projectRecord(value)
  assertNoSecretLikeFields(record, groupSummaryFields)
  const serviceStatus = projectEnum(record.service_status, groupCollectionStatuses)
  const serviceStatusReason =
    record.service_status_reason === null
      ? null
      : (projectEnum(
          record.service_status_reason,
          groupUnavailableReasons,
        ) as GroupUnavailableReason)
  if ((serviceStatus === 'unavailable') !== (serviceStatusReason !== null)) {
    throw new InvalidResponseError()
  }
  return {
    id: projectSafeInteger(record.id, { minimum: 1 }),
    name: projectNonBlankString(record.name),
    channel_id: projectChannelID(record.channel_id),
    connection_type: projectEnum(record.connection_type, connectionTypes),
    params: projectChannelParams(record.params),
    price_multiplier: projectPriceMultiplier(record.price_multiplier),
    service_status: serviceStatus,
    service_status_reason: serviceStatusReason,
    credential_count: projectSafeInteger(record.credential_count, { minimum: 0 }),
    model_count: projectSafeInteger(record.model_count, { minimum: 0 }),
  }
}

export function projectGroupSettings(value: unknown): GroupSettingsDto {
  const record = projectRecord(value)
  assertNoSecretLikeFields(record, groupSettingsFields)
  return {
    default_error_rules: readErrorRules(record.default_error_rules ?? []),
    priority: projectSafeInteger(record.priority, { minimum: -2147483648, maximum: 2147483647 }),
    name: projectNonBlankString(record.name),
    channel_id: projectChannelID(record.channel_id),
    connection_type: projectEnum(record.connection_type, connectionTypes),
    params: projectChannelParams(record.params),
    price_multiplier: projectPriceMultiplier(record.price_multiplier),
    validation_model:
      record.validation_model === null ? null : projectNonBlankString(record.validation_model),
    validation_protocol:
      record.validation_protocol === null
        ? null
        : projectEnum(record.validation_protocol, enabledDataProtocols),
    validation_protocols: projectArray(record.validation_protocols, (value) =>
      projectEnum(value, enabledDataProtocols),
    ),
    enabled: projectBoolean(record.enabled),
    weight_manual:
      record.weight_manual === null
        ? null
        : projectSafeInteger(record.weight_manual, { minimum: 1, maximum: 100 }),
    overrides: projectRuntimeConfig(record.overrides, false),
    effective: projectRuntimeConfig(record.effective, true),
    proxy: projectProxyView(record.proxy),
  }
}

function projectGroupModelItem(value: unknown): GroupModelItemDto {
  const record = projectRecord(value)
  assertNoSecretLikeFields(record, groupModelItemFields)
  const alias = projectString(record.alias, { allowEmpty: true })
  const aliasEnabled = projectBoolean(record.alias_enabled)
  const id = projectNonBlankString(record.id)
  const clientModel = projectNonBlankString(record.client_model)
  if ((alias !== '') !== aliasEnabled || clientModel !== (aliasEnabled ? alias : id)) {
    throw new InvalidResponseError()
  }
  return {
    id,
    alias,
    alias_enabled: aliasEnabled,
    client_model: clientModel,
    pricing_status: projectEnum(record.pricing_status, ['pending', 'configured'] as const),
  }
}

export function projectGroupModels(value: unknown): GroupModelsDto {
  const record = projectRecord(value)
  assertNoSecretLikeFields(record, groupModelsFields)
  const items = projectArray(record.items, projectGroupModelItem)
  const total = projectSafeInteger(record.total, { minimum: 0 })
  const pending = projectSafeInteger(record.pending, { minimum: 0 })
  if (
    items.length !== total ||
    pending > total ||
    new Set(items.map(({ id, client_model }) => JSON.stringify([id, client_model]))).size !==
      items.length ||
    items.filter(({ pricing_status }) => pricing_status === 'pending').length !== pending
  ) {
    throw new InvalidResponseError()
  }
  return { items, total, pending }
}

function projectCredentialCounts(value: unknown): CredentialCounts {
  const record = projectRecord(value)
  assertNoSecretLikeFields(record, credentialCountFields)
  const result = {
    total: projectSafeInteger(record.total, { minimum: 0 }),
    available: projectSafeInteger(record.available, { minimum: 0 }),
    cooldown: projectSafeInteger(record.cooldown, { minimum: 0 }),
    model_cooldown: projectSafeInteger(record.model_cooldown, { minimum: 0 }),
    blacklisted: projectSafeInteger(record.blacklisted, { minimum: 0 }),
    disabled: projectSafeInteger(record.disabled, { minimum: 0 }),
  }
  if (
    result.total !== result.available + result.cooldown + result.blacklisted + result.disabled ||
    result.model_cooldown > result.total
  ) {
    throw new InvalidResponseError()
  }
  return result
}

function projectGroupCollectionSummary(value: unknown): GroupCollectionSummaryDto {
  const record = projectRecord(value)
  assertNoSecretLikeFields(record, groupCollectionSummaryFields)
  const result = {
    total: projectSafeInteger(record.total, { minimum: 0 }),
    available: projectSafeInteger(record.available, { minimum: 0 }),
    unavailable: projectSafeInteger(record.unavailable, { minimum: 0 }),
    disabled: projectSafeInteger(record.disabled, { minimum: 0 }),
  }
  if (result.total !== result.available + result.unavailable + result.disabled) {
    throw new InvalidResponseError()
  }
  return result
}

function projectGroupCollectionItem(value: unknown): GroupCollectionItemDto {
  const record = projectRecord(value)
  assertNoSecretLikeFields(record, groupCollectionItemFields)
  const status = projectEnum(record.status, groupCollectionStatuses) as GroupCollectionStatus
  const credentialCounts = projectCredentialCounts(record.credential_counts)
  const modelCount = projectSafeInteger(record.model_count, { minimum: 0 })
  if (status === 'disabled' && credentialCounts.disabled !== credentialCounts.total) {
    throw new InvalidResponseError()
  }
  return {
    priority: projectSafeInteger(record.priority, { minimum: -2147483648, maximum: 2147483647 }),
    id: projectSafeInteger(record.id, { minimum: 1 }),
    name: projectNonBlankString(record.name),
    channel_id: projectChannelID(record.channel_id),
    connection_type: projectEnum(record.connection_type, connectionTypes),
    params: projectChannelParams(record.params),
    status,
    price_multiplier: projectPriceMultiplier(record.price_multiplier),
    model_count: modelCount,
    concurrency: readConcurrency(record.concurrency),
    credential_counts: credentialCounts,
  }
}

function projectGroupCollectionPagination(value: unknown): GroupCollectionPaginationDto {
  const record = projectRecord(value)
  assertNoSecretLikeFields(record, groupCollectionPaginationFields)
  return {
    page: projectSafeInteger(record.page, { minimum: 1 }),
    page_size: projectSafeInteger(record.page_size, { minimum: 20, maximum: 20 }) as 20,
    total_items: projectSafeInteger(record.total_items, { minimum: 0 }),
    total_pages: projectSafeInteger(record.total_pages, { minimum: 0 }),
  }
}

function expectedGroupCollectionTotalPages(totalItems: number, pageSize: number): number {
  if (totalItems === 0) return 0
  const completePages = Math.floor(totalItems / pageSize)
  return completePages + (totalItems % pageSize === 0 ? 0 : 1)
}

function expectedGroupCollectionPageItems(pagination: GroupCollectionPaginationDto): number {
  if (pagination.total_items === 0 || pagination.page > pagination.total_pages) return 0
  if (pagination.page < pagination.total_pages) return pagination.page_size
  const finalPageItems = pagination.total_items % pagination.page_size
  return finalPageItems === 0 ? pagination.page_size : finalPageItems
}

export function projectGroupCollection(value: unknown): GroupCollectionResponseDto {
  const record = projectRecord(value)
  assertNoSecretLikeFields(record, groupCollectionFields)
  const items = projectArray(record.items, projectGroupCollectionItem)
  const summary = projectGroupCollectionSummary(record.summary)
  const pagination = projectGroupCollectionPagination(record.pagination)
  if (
    pagination.total_items > summary.total ||
    pagination.total_pages !==
      expectedGroupCollectionTotalPages(pagination.total_items, pagination.page_size) ||
    items.length !== expectedGroupCollectionPageItems(pagination) ||
    new Set(items.map(({ id }) => id)).size !== items.length
  ) {
    throw new InvalidResponseError()
  }
  return {
    observed_at_ms: projectEpochMilliseconds(record.observed_at_ms),
    summary,
    items,
    pagination,
  }
}

function projectGroupOption(value: unknown): GroupOptionDto {
  const record = projectRecord(value)
  assertNoSecretLikeFields(record, groupOptionFields)
  const models = projectArray(record.models, projectNonBlankString)
  if (new Set(models).size !== models.length) throw new InvalidResponseError()
  return {
    auto_models:
      record.auto_models === undefined
        ? []
        : projectArray(record.auto_models, (value) => projectString(value)),
    id: projectSafeInteger(record.id, { minimum: 1 }),
    name: projectNonBlankString(record.name),
    channel_id: projectChannelID(record.channel_id),
    connection_type: projectEnum(record.connection_type, connectionTypes),
    params: projectChannelParams(record.params),
    enabled: projectBoolean(record.enabled),
    models,
  }
}

export function projectGroupOptions(value: unknown): GroupOptionDto[] {
  const options = projectArray(value, projectGroupOption)
  if (new Set(options.map(({ id }) => id)).size !== options.length) {
    throw new InvalidResponseError()
  }
  return options
}

function projectDiscoveryResult(value: unknown): ModelDiscoveryResult {
  const record = projectRecord(value)
  assertNoSecretLikeFields(record, ['models'])
  const models = projectArray(record.models, projectModelCandidate)
  if (new Set(models.map(({ id }) => id)).size !== models.length) throw new InvalidResponseError()
  return { models }
}

function projectGroupCreateResult(value: unknown): GroupCreateResult {
  const record = projectRecord(value)
  assertNoSecretLikeFields(record, [
    'group_id',
    'group_name',
    'credentials_added',
    'credentials_duplicated',
  ])
  return {
    group_id: projectSafeInteger(record.group_id, { minimum: 1 }),
    group_name: projectNonBlankString(record.group_name),
    credentials_added: projectSafeInteger(record.credentials_added, { minimum: 0 }),
    credentials_duplicated: projectSafeInteger(record.credentials_duplicated, { minimum: 0 }),
  }
}

function projectCredentialImportResult(value: unknown): CredentialImportResult {
  const record = projectRecord(value)
  assertNoSecretLikeFields(record, ['group_id', 'credentials_added', 'credentials_duplicated'])
  return {
    group_id: projectSafeInteger(record.group_id, { minimum: 1 }),
    credentials_added: projectSafeInteger(record.credentials_added, { minimum: 0 }),
    credentials_duplicated: projectSafeInteger(record.credentials_duplicated, { minimum: 0 }),
  }
}

function projectIDName(value: unknown): { id: number; name: string } {
  const record = projectRecord(value)
  assertNoSecretLikeFields(record, ['id', 'name'])
  return {
    id: projectSafeInteger(record.id, { minimum: 1 }),
    name: projectNonBlankString(record.name),
  }
}

export function isSameTargetConflictData(value: unknown): value is SameTargetConflictData {
  try {
    const record = projectRecord(value)
    const groups = projectArray(record.groups, projectIDName)
    return groups.length > 0
  } catch {
    return false
  }
}

export function isGroupInUseData(value: unknown): value is GroupInUseData {
  try {
    const record = projectRecord(value)
    const accessKeys = projectArray(record.access_keys, projectIDName)
    return accessKeys.length > 0
  } catch {
    return false
  }
}

export async function listGroupCollection(
  client: ApiClient,
  filters: GroupCollectionFilters,
  signal?: AbortSignal,
): Promise<GroupCollectionResponseDto> {
  const normalized = normalizeGroupCollectionFilters(filters)
  const params = new URLSearchParams()
  params.set('sort', normalized.sort)
  params.set('page', String(normalized.page))
  params.set('page_size', String(normalized.page_size))
  if (normalized.q !== undefined) params.set('q', normalized.q)
  if (normalized.status !== undefined) params.set('status', normalized.status)
  if (normalized.connection_type !== undefined) {
    params.set('connection_type', normalized.connection_type)
  }
  const result = projectGroupCollection(
    await client.request(`/api/groups?${params.toString()}`, { method: 'GET', signal }),
  )
  if (result.pagination.page !== normalized.page) throw new InvalidResponseError()
  return result
}

export async function listGroupOptions(
  client: ApiClient,
  signal?: AbortSignal,
): Promise<GroupOptionDto[]> {
  return projectGroupOptions(await client.request('/api/groups/options', { method: 'GET', signal }))
}

export async function getGroupSummary(
  client: ApiClient,
  groupID: number,
  signal?: AbortSignal,
): Promise<GroupSummaryDto> {
  return projectGroupSummary(
    await client.request(`/api/groups/${groupID}`, { method: 'GET', signal }),
  )
}

export async function getGroupSettings(
  client: ApiClient,
  groupID: number,
  signal?: AbortSignal,
): Promise<GroupSettingsDto> {
  return projectGroupSettings(
    await client.request(`/api/groups/${groupID}/settings`, { method: 'GET', signal }),
  )
}

export async function getGroupModels(
  client: ApiClient,
  groupID: number,
  signal?: AbortSignal,
): Promise<GroupModelsDto> {
  return projectGroupModels(
    await client.request(`/api/groups/${groupID}/models`, { method: 'GET', signal }),
  )
}

const manualGroupQueryOptions = {
  staleTime: Number.POSITIVE_INFINITY,
  refetchOnWindowFocus: false,
  refetchOnReconnect: false,
} as const

export function groupCollectionQueryOptions(
  client: ApiClient,
  filters: MaybeRefOrGetter<GroupCollectionFilters>,
) {
  return queryOptions({
    ...manualGroupQueryOptions,
    queryKey: computed(() => controlQueryKeys.groups.collection(toValue(filters))),
    queryFn: ({ queryKey, signal }) => listGroupCollection(client, queryKey[3], signal),
    placeholderData: keepPreviousData,
  })
}

export function groupOptionsQueryOptions(
  client: ApiClient,
  enabled: MaybeRefOrGetter<boolean> = true,
) {
  return queryOptions({
    ...manualGroupQueryOptions,
    queryKey: controlQueryKeys.groups.options(),
    queryFn: ({ signal }) => listGroupOptions(client, signal),
    enabled: computed(() => toValue(enabled)),
    // Group 选项目录可能由其他页面或标签页修改，进入消费者页面时必须重新校验。
    refetchOnMount: 'always',
  })
}

export function groupSummaryQueryOptions(
  client: ApiClient,
  groupID: MaybeRefOrGetter<number | undefined>,
) {
  return queryOptions({
    ...manualGroupQueryOptions,
    queryKey: computed(() => {
      const id = toValue(groupID)
      return id === undefined
        ? controlQueryKeys.groups.summaries()
        : controlQueryKeys.groups.summary(id)
    }),
    queryFn: ({ signal }) => {
      const id = toValue(groupID)
      if (id === undefined) throw new InvalidResponseError()
      return getGroupSummary(client, id, signal)
    },
    enabled: computed(() => toValue(groupID) !== undefined),
  })
}

export function groupSettingsQueryOptions(
  client: ApiClient,
  groupID: MaybeRefOrGetter<number | undefined>,
) {
  return queryOptions({
    ...manualGroupQueryOptions,
    queryKey: computed(() => {
      const id = toValue(groupID)
      return id === undefined
        ? controlQueryKeys.groups.settingsAll()
        : controlQueryKeys.groups.settings(id)
    }),
    queryFn: ({ signal }) => {
      const id = toValue(groupID)
      if (id === undefined) throw new InvalidResponseError()
      return getGroupSettings(client, id, signal)
    },
    enabled: computed(() => toValue(groupID) !== undefined),
  })
}

export function groupModelsQueryOptions(
  client: ApiClient,
  groupID: MaybeRefOrGetter<number | undefined>,
) {
  return queryOptions({
    ...manualGroupQueryOptions,
    queryKey: computed(() => {
      const id = toValue(groupID)
      return id === undefined
        ? controlQueryKeys.groups.modelsAll()
        : controlQueryKeys.groups.models(id)
    }),
    queryFn: ({ signal }) => {
      const id = toValue(groupID)
      if (id === undefined) throw new InvalidResponseError()
      return getGroupModels(client, id, signal)
    },
    enabled: computed(() => toValue(groupID) !== undefined),
  })
}

export async function updateGroupSettings(
  client: ApiClient,
  groupID: number,
  body: GroupSettingsUpdateRequest,
  signal?: AbortSignal,
): Promise<GroupSettingsDto> {
  return projectGroupSettings(
    await client.request(`/api/groups/${groupID}/settings`, {
      method: 'PUT',
      json: body,
      signal,
    }),
  )
}

// 切换渠道只提交目标渠道；参数由后端按目标渠道字段重新推导。
export async function switchGroupChannel(
  client: ApiClient,
  groupID: number,
  channelID: string,
  confirmSameTarget: boolean,
  signal?: AbortSignal,
): Promise<GroupSettingsDto> {
  return projectGroupSettings(
    await client.request(`/api/groups/${groupID}/channel`, {
      method: 'PUT',
      json: { channel_id: channelID, confirm_same_target: confirmSameTarget },
      signal,
    }),
  )
}

export async function deleteGroup(
  client: ApiClient,
  groupID: number,
  signal?: AbortSignal,
): Promise<void> {
  await client.request(`/api/groups/${groupID}`, { method: 'DELETE', signal })
}

export async function discoverModels(
  client: ApiClient,
  body: ModelDiscoveryRequest,
  signal?: AbortSignal,
): Promise<ModelDiscoveryResult> {
  return projectDiscoveryResult(
    await client.request('/api/models/discover', {
      method: 'POST',
      json: body,
      signal,
    }),
  )
}

export async function discoverGroupModels(
  client: ApiClient,
  groupID: number,
  signal?: AbortSignal,
): Promise<ModelDiscoveryResult> {
  return projectDiscoveryResult(
    await client.request(`/api/groups/${groupID}/models/discover`, {
      method: 'POST',
      signal,
    }),
  )
}

export async function replaceGroupModelsResource(
  client: ApiClient,
  groupID: number,
  body: GroupModelsReplaceRequest,
  signal?: AbortSignal,
): Promise<GroupModelsDto> {
  return projectGroupModels(
    await client.request(`/api/groups/${groupID}/models`, {
      method: 'PUT',
      json: body,
      signal,
    }),
  )
}

/** Cache writes are exact and never cause a background refetch. */
export function cacheGroupSettings(
  queryClient: QueryClient,
  groupID: number,
  settings: GroupSettingsDto,
): void {
  queryClient.setQueryData(controlQueryKeys.groups.settings(groupID), settings)
}

/** Invalidate cached resources whose representations derive from Group models. */
export async function invalidateGroupModelDependents(
  queryClient: QueryClient,
  groupID: number,
): Promise<void> {
  await Promise.all([
    queryClient.invalidateQueries({
      queryKey: controlQueryKeys.groups.summary(groupID),
      exact: true,
      refetchType: 'active',
    }),
    queryClient.invalidateQueries({
      queryKey: controlQueryKeys.groups.collectionAll,
      refetchType: 'active',
    }),
    queryClient.invalidateQueries({
      queryKey: controlQueryKeys.groups.options(),
      exact: true,
      refetchType: 'active',
    }),
    queryClient.invalidateQueries({
      queryKey: controlQueryKeys.home.base(),
      exact: true,
      refetchType: 'active',
    }),
    queryClient.invalidateQueries({
      queryKey: controlQueryKeys.modelPrices(),
      refetchType: 'none',
    }),
    queryClient.invalidateQueries({
      queryKey: controlQueryKeys.models.all,
      refetchType: 'none',
    }),
  ])
}

/** Settings can change every Group representation; refresh active consumers and stale the rest. */
export async function invalidateGroupSettingsDependents(
  queryClient: QueryClient,
  groupID: number,
): Promise<void> {
  await Promise.all([
    queryClient.invalidateQueries({
      queryKey: controlQueryKeys.groups.summary(groupID),
      exact: true,
      refetchType: 'active',
    }),
    queryClient.invalidateQueries({
      queryKey: controlQueryKeys.groups.models(groupID),
      exact: true,
      refetchType: 'active',
    }),
    queryClient.invalidateQueries({
      queryKey: controlQueryKeys.groups.credentialsAll(groupID),
      refetchType: 'active',
    }),
    queryClient.invalidateQueries({
      queryKey: controlQueryKeys.groups.collectionAll,
      refetchType: 'active',
    }),
    queryClient.invalidateQueries({
      queryKey: controlQueryKeys.groups.options(),
      exact: true,
      refetchType: 'active',
    }),
    queryClient.invalidateQueries({
      queryKey: controlQueryKeys.modelPrices(),
      refetchType: 'active',
    }),
    queryClient.invalidateQueries({
      queryKey: controlQueryKeys.models.all,
      refetchType: 'active',
    }),
  ])
}

export function cacheGroupModels(
  queryClient: QueryClient,
  groupID: number,
  models: GroupModelsDto,
): void {
  queryClient.setQueryData(controlQueryKeys.groups.models(groupID), models)
  queryClient.setQueryData<GroupSummaryDto>(controlQueryKeys.groups.summary(groupID), (summary) =>
    summary === undefined ? summary : { ...summary, model_count: models.total },
  )
  const clientModels = [...new Set(models.items.map(({ client_model }) => client_model))]
  queryClient.setQueryData<GroupOptionDto[]>(controlQueryKeys.groups.options(), (options) =>
    options?.map((option) =>
      option.id === groupID ? { ...option, models: clientModels } : option,
    ),
  )
}

/** Remove every cache entry whose identity is the deleted Group, including filtered key pages. */
export function clearGroupResourceCaches(queryClient: QueryClient, groupID: number): void {
  queryClient.removeQueries({ queryKey: controlQueryKeys.groups.summary(groupID), exact: true })
  queryClient.removeQueries({ queryKey: controlQueryKeys.groups.models(groupID), exact: true })
  queryClient.removeQueries({ queryKey: controlQueryKeys.groups.settings(groupID), exact: true })
  queryClient.removeQueries({
    queryKey: controlQueryKeys.groups.credentialsAll(groupID),
    exact: false,
  })
}

export async function createGroup(
  client: ApiClient,
  body: GroupCreateRequest,
  idempotencyKey: string,
  signal?: AbortSignal,
): Promise<GroupCreateResult> {
  return projectGroupCreateResult(
    await client.request('/api/groups', {
      method: 'POST',
      headers: { 'Idempotency-Key': idempotencyKey },
      json: body,
      signal,
    }),
  )
}

export async function importGroupCredentials(
  client: ApiClient,
  groupID: number,
  body: CredentialImportRequest,
  idempotencyKey: string,
  signal?: AbortSignal,
): Promise<CredentialImportResult> {
  return projectCredentialImportResult(
    await client.request(`/api/groups/${groupID}/credentials/import`, {
      method: 'POST',
      headers: { 'Idempotency-Key': idempotencyKey },
      json: body,
      signal,
    }),
  )
}

# 监控、设置与系统 API

本文档覆盖以下控制面只读与系统类路由：

- 登录会话与首页：`/api/auth/session`、`/api/home`、`/api/home/subscription-accounts`、`/api/home/statistics`
- 健康检查、请求日志与用量：`/api/health`、`/api/logs`、`/api/logs/:request_id`、`/api/usage`
- 路由检查、设置与系统：`/api/route/inspect`、`/api/settings*`、`/api/system/info`、`/api/system/update`
- Modern 投影与 RPM：`/api/modern/groups`、`/api/modern/access-keys`、`/api/modern/groups/usage`、`/api/modern/credentials/options`、`/api/modern/groups/:group_id/credentials`、`/api/modern/groups/:group_id/credentials/:credential_id`、`/api/modern/groups/:group_id/credentials/:credential_id/rpm`、`/api/access-keys/:id/rpm`

内容以当前仓库源码中的路由表、DTO、handler、服务实现与契约测试为准。通用约定同时可参考 [common.md](common.md)。

> 示例中的 `$AUTH_KEY`、`$ACCESS_KEY`、`sk-gl-...`、ID、邮箱、模型名、金额与时间戳均为占位符或合成数据，不包含真实凭据。
>
> 响应 `message` 由 `Accept-Language` 本地化；以下 JSON 示例按英文文案展示（如 `"Success"`）。

## 通用约定

### 鉴权与权限

- 所有路由都要求 `Authorization: Bearer <token>`。
- 管理员密钥（`AUTH_KEY` 或 `${DATA_DIR}/auth.key`）可访问本文档全部路由。
- AccessKey 仅允许访问以下控制面路由（`accessKeyControlRoutes` 白名单，且**仅限 GET**）：
  - `/api/auth/session`
  - `/api/home`
  - `/api/home/statistics`
  - `/api/models`（见 [models-pricing-proxies.md](models-pricing-proxies.md)）
  - `/api/usage`
  - `/api/logs`
  - `/api/logs/:request_id`
- 因此本文档中 AccessKey 可用的路由为：`GET /api/auth/session`、`GET /api/home`、`GET /api/home/statistics`、`GET /api/usage`、`GET /api/logs`、`GET /api/logs/:request_id`；其余路由（`/api/home/subscription-accounts`、`/api/health`、`/api/route/inspect`、`/api/settings*`、`/api/system/*`、全部 `/api/modern/*`、`/api/access-keys/:id/rpm`）返回 `403 FORBIDDEN`。
- 缺失/无效密钥返回 `401 UNAUTHORIZED`；连续认证失败可能返回 `429 AUTH_LOCKED`（带 `Retry-After`）。
- AccessKey 认证成功的响应默认带 `Cache-Control: no-store`。

### 响应与错误

成功响应：

```json
{
  "code": 0,
  "message": "Success",
  "data": {}
}
```

错误响应（`code` 为字符串错误码）：

```json
{
  "code": "VALIDATION_FAILED",
  "message": "Input validation failed"
}
```

服务端传入 `nil` 数据时，因 `SuccessResponse.Data` 带 `omitempty`，响应省略 `data` 字段。

常见错误码：`400 BAD_REQUEST`、`400 INVALID_JSON`、`400 VALIDATION_FAILED`、`401 UNAUTHORIZED`、`403 FORBIDDEN`、`404 NOT_FOUND`、`413 REQUEST_TOO_LARGE`、`502 BAD_GATEWAY`、`500 INTERNAL_SERVER_ERROR`/`DATABASE_ERROR`。设置更新校验失败通常返回 `400 VALIDATION_FAILED`；部分错误携带 `data`（例如请求脱敏问题列表）。

### 严格 JSON、查询与时间

- 所有带 body 的 POST/PUT 接口使用 `bindStrictJSON`：上限 `32 MiB`，必须是单个 JSON 对象，递归拒绝重复字段与未知字段；解析错误为 `400 INVALID_JSON`（超限 `413`）。
- `PUT /api/settings` 只接受顶层恰好一个键 `settings`。
- 本文件中的时间戳均为 UTC Unix 毫秒（`int64` / 字符串表示按各字段定义）；查询中的 `*_ms` 参数通常要求快照安全范围内的规范十进制（无前导零/符号）。
- 本文件写接口（`PUT /api/settings`）同样**不要求** `Idempotency-Key`；`PUT /api/settings` 最后由 `auditMutation` 记录 `operation=settings_update`、`resource_type=settings`、`resource_locator=settings:global`。其他路由均只读（`POST /api/route/inspect`、`POST /api/settings/request-redaction/*` 不写审计，除 `PUT /api/settings` 外均不修改持久状态）。

## 公共响应结构

### 用量聚合 `usageAggregateResponse`

`GET /api/usage`、`/api/home/statistics` 的 summary/series、`/api/modern/groups/usage` 复用该聚合结构（首页统计字段略有裁剪，见各路由）：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `request_count` | int64 | 请求总数（`success_count + failure_count`） |
| `success_count` | int64 | 成功请求数 |
| `failure_count` | int64 | 失败请求数 |
| `uncached_input_tokens` | int64 | 未缓存输入 token |
| `cache_read_tokens` | int64 | 缓存读 token |
| `cache_write_5m_tokens` | int64 | 5 分钟缓存写 token |
| `cache_write_1h_tokens` | int64 | 1 小时缓存写 token |
| `cache_write_unknown_tokens` | int64 | 未知缓存写 token |
| `output_tokens` | int64 | 输出 token |
| `total_tokens` | int64 | 全部输入（含各缓存类别）+ 输出 token 之和 |
| `estimated_cost_nano_usd` | string | 预估总成本，nano USD 的十进制字符串 |
| `usage_missing_count` | int64 | 缺失 usage 的请求数 |
| `partial_count` | int64 | usage 不完整（partial）的请求数 |
| `unpriced_request_count` | int64 | 无价格可用的请求数 |
| `pricing_partial_count` | int64 | 定价不完整（partial）计数 |

### 访问密钥集合条目

`AccessKeyMetadata`（出现在 `current_access_key`、集合条目中）：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `concurrency_limit` | int64 / null | 密钥并发上限，未设置为 null |
| `concurrency` | object | `{ "current": int64, "limit": int64 }` 当前并发与生效上限（继承系统默认值） |
| `price_multiplier` | string | 价格倍率，输出为规范十进制字符串（默认 `"1"`） |
| `id` | uint | 密钥 ID |
| `name` | string | 名称 |
| `masked_key` | string | 掩码密钥（`prefix + "****" + suffix`，如 `sk-gl-****abcd`；自定义密钥前缀为空时形如 `****abcd`） |
| `status` | string | `active` 或 `disabled` |
| `filters` | object | `{ "groups": uint[], "protocols": string[], "models": string[], "allowed_cidrs": string[] }` |
| `rpm_limit` | int64 | RPM 限制；`0` 表示未限制 |
| `cost_limit_rules` | array | `AccessKeyCostLimitRule[]`：`{ "id": uint, "kind": "total"\|"periodic", "limit_usd": string, "period_seconds"?: int64 }`；无规则时为 `[]` |
| `cost_limit_status` | object，可选 | 仅存在费用规则时返回 |
| `expires_at_ms` | int64 / null | 过期时间 |
| `created_at_ms` | int64 | 创建时间 |
| `updated_at_ms` | int64 | 更新时间 |
| `record_request_body` | bool | 是否记录该密钥请求的原始请求体 |

`cost_limit_status`（`AccessKeyCostLimitStatus`）：`observed_at_ms`、`allowed`（bool）、`recoverable`（bool）、`next_available_at_ms`（int64/null）、`rules`（`AccessKeyCostLimitRuleStatus[]`：`id`、`kind`、`limit_usd`、`used_usd`、`remaining_usd`、`status`: `available`/`inactive`/`exhausted`、`period_seconds?`、`window_started_at_ms?`、`window_ends_at_ms?`）。

`AccessKeyCollectionItem` = `AccessKeyMetadata` +：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `usage` | object，可选 | `{ "request_count", "total_tokens", "estimated_cost_nano_usd" }`（7 天对齐窗口用量；首页 `current_access_key` 不携带） |
| `last_request_at_ms` | int64 / null | 最近一次请求日志完成时间 |
| `expired` | bool | 在观察时刻是否已过期 |

### 凭据条目与观测

`CredentialItemResponse` 在 [credentials.md](credentials.md) 中有完整字段表；现代凭据投影 `ModernCredentialItem` 在其基础上增加：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `weight_manual` | int / null | 显式手动权重；未设置时 `null`（经典字段 `weight` 在未设置时为默认 50） |
| `rpm_peak_hour` | int64，可选 | 过去 1 小时观测到的峰值 RPM；无观测数据或查询失败时省略。现代列表对订阅凭据查询成功但无记录时为 `0`，API Key 无记录时省略 |

凭据条目主要字段：`credential_id`、`name`、`connection_type`（`api_key`/`subscription`）、`secret_version`、`mask`、`account{email?,email_mask?,expires_at_ms?,last_refresh_at_ms?}`、`auth_state`、`auth_error_code?`、`observation?`、`configured_status`、`effective_status`（`available`/`cooldown`/`blacklisted`/`disabled`）、`weight`、`recent_success_count`、`recent_failure_count`、`consecutive_failure_count`、`last_failure_category`、`last_failure_summary?`、`last_status_code`、`cooldown_until_ms`、`last_used_at_ms?`、`daily_usage?`（`{window_seconds,success_count,failure_count,data_complete}`）、`recovery{mode,automatic,at_ms}`、`proxy`（`outboundproxy.View`）、`model_cooldowns[{model,cooldown_until_ms}]`。

`CredentialObservationResponse`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `state` | string | `fresh`、`stale`、`refreshing`、`error`、`unavailable` |
| `snapshot` | object / null | `CredentialObservationSnapshot`（无观测/不可用时为 null） |
| `observation_version` | uint64 | 观测版本 |
| `observed_at_ms` | int64 / null | 最近观测时间 |
| `last_attempt_at_ms` | int64 / null | 最近尝试刷新时间 |
| `last_error_code` | string，可选 | 安全内部错误码 |

`CredentialObservationSnapshot` 主要字段：`subscription?{state,period_end_ms?,will_renew?}`、`plan_summary{name?,level?}`、`account_summary{display_name?,email?,organization_name?,organization_type?,organization_role?,workspace_role?,organization_rate_limit_tier?,user_rate_limit_tier?,seat_tier?,billing_type?,extra_usage_enabled?,extra_usage_disabled_reason?,account_created_at_ms?,subscription_created_at_ms?}`、`quota_windows[{source_id?,id,label,label_key?,scope,unit,used?,limit?,remaining?,utilization?,reset_at_ms?,window_seconds?,model_ids?,state,is_primary?,observed_usage?{window_start_ms,window_end_ms,source,data_complete,usage_complete,pricing_complete,request_count,input_tokens,output_tokens,total_tokens,estimated_reference_cost_nano_usd}}]`、`credits?{balance?,has_credits?,unlimited?,observed_at_ms?}`、`reset_credits_available?`、`reset_credits?[{expires_at_ms?}]`。

### 请求日志条目

`requestLogItemResponse`（`GET /api/logs` 的 `items[]` 与 `GET /api/logs/:request_id` 的基础字段）：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `request_id` | string | 规范小写 UUID v4 |
| `completed_at_ms` | int64 | 请求完成时间 |
| `access_key` | object | `{ "id": uint, "name": string / null, "deleted": bool }` |
| `protocol` | string | 客户端协议 ID |
| `operation` | string / null | 执行操作 |
| `upstream_protocol` | string / null | 上游协议 |
| `client_ip` | string / null | 客户端 IP（为空时 null） |
| `client_model` | string / null | 客户端模型名（空时 null） |
| `upstream_model` | string / null | 上游模型名（空时 null） |
| `upstream_reported_model` | string / null | 上游响应报告模型（空时 null） |
| `model_consistency` | string | `not_applicable`、`match`、`unknown`、`mismatch` |
| `reasoning` | object / null | `{ "mode": string\|null, "effort": string\|null, "budget_tokens": string\|null }`；无 reasoning 配置时为 null |
| `status` | string | `success`、`error`、`incomplete`、`canceled` |
| `status_code` | int | 最终 HTTP 状态码 |
| `stream` | bool | 是否流式请求 |
| `first_response_ms` | int64 / null | 首响应耗时 |
| `duration_ms` | int64 | 总耗时 |
| `attempt_count` | int | 尝试次数 |
| `error_code` / `error_summary` | string | 最终错误码/安全摘要 |
| `affinity_hit` / `affinity_kind` | bool / string | 会话亲和命中与类型 |
| `group_id` / `channel_id` / `credential_id` | uint/string/uint，可空 | 最终一次执行的归属；缺失为 null |
| `credential_name` | string | 凭据展示标签（API Key 掩码/订阅邮箱；未知为占位或空） |
| `route_mode` | string / null | `native`/`converted` |
| `usage_state` | string | `complete`、`partial`、`missing`、`not_applicable` |
| `cost_state` | string | `priced`、`unpriced`、`not_applicable` |
| `pricing_completeness` | string | `complete`、`partial`、`unavailable`、`not_applicable` |
| `pricing_mode` | string / null | `standard`/`fast`/`ultrafast` 等 |
| `context_threshold_tokens` | string / null | 命中的上下文阶梯阈值（数字字符串） |
| `input_tokens` | string | 总输入 token（所有输入类别之和，数字字符串） |
| `cache_read_tokens` / `cache_write_5m_tokens` / `cache_write_1h_tokens` / `cache_write_unknown_tokens` | string | 各缓存 token（数字字符串） |
| `output_tokens` | string | 输出 token |
| `estimated_cost_nano_usd` | string | 该请求归属成本（nano USD 字符串） |
| `total_estimated_cost_nano_usd` | string | 含 auto decision / request audit 的总成本 |
| `total_cost_state` | string | 汇总成本状态 |
| `total_pricing_completeness` | string | 汇总定价完整度 |
| `credential_alias` / `credential_connection_type` | string，可选 | 凭据别名与连接类型 |
| `request_audit` | object，可选 | `{status,outcome,reason?,findings[],calls[{model,group_name,called,estimated_cost_nano_usd,cost_state,pricing_completeness}]}` |
| `auto_decision` | object，可选 | 自动模型决策投影（含 `selection`、`source`、`status`、`reason?`、`choice?`、`confidence?`、成本/用量字段、`credential_name`、`credential_deleted`、`receipt?` 等） |

### 设置值 `SettingsValuesResponse`

| 字段 | 类型 | 默认 | 说明/校验 |
| --- | --- | --- | --- |
| `error_rules` | array | `[]` | `ErrorRule[]`：`status_codes?`（200..599）、`keywords?`、`retry`（`none`/`next_candidate`）、`effect`（`none`/`cooldown_credential`/`cooldown_model`/`record_credential_failure`/`skip_group`）、`cooldown_seconds?`（仅 cooldown 两效果必填且 >0，其他必须为 0/省略）。最多 100 条，序列化 `<= 65535` 字节，至少一个条件 |
| `global_concurrency_limit` | int64 | `0` | 非负安全整数 |
| `default_access_key_concurrency_limit` | int64 | `0` | 非负安全整数 |
| `default_group_concurrency_limit` | int64 | `0` | 非负安全整数 |
| `request_redaction` | array | `[]` | `Rule[]`：`{pattern, replacement, mode?}`；规则校验见 redaction 路由 |
| `jev` | object | `{"model":"","group_id":0,"timeout_seconds":2}` | `{model ≤255 字节且 trim 后不变, group_id uint, timeout_seconds 1..60}` |
| `request_audit` | object | 内置 `DefaultConfig()`（`enabled=false`、`access_key_ids=[]`、3 条默认规则） | `Config{enabled,access_key_ids[],rules[]}`；最多 16 条规则，规则字段 `{id,name,enabled,instructions,action:"block"\|"warn",threshold:(0,1]}`（省略时默认 enabled=true、action=block、threshold=0.8），`id` 唯一匹配 `^[a-zA-Z][a-zA-Z0-9_-]{0,63}$`、名称 `<=128` 字节、说明 `<=4096` 字节且非空白；enabled=true 时至少一条启用规则，并要求存在可用的共享 Jev 路由/模型（否则配置编译失败、事务回滚） |
| `auto_model` | object | `enabled=false, timeout_seconds=2, models=[]` | `{enabled,model,timeout_seconds,models[{id,name,enabled,fallback,presets[{id,name,description,model,parameter_overrides}]}]}`；拒绝遗留 `provider`/`api_key`/`input_price`/`output_price` 字段 |
| `first_byte_timeout` | int64 | `120` | 正整数秒（<= MaxInt64/1s） |
| `request_timeout` | int64 | `600` | 正整数秒 |
| `stream_idle_timeout` | int64 | `300` | 正整数秒 |
| `header_rules` | object | `{"set":{},"remove":[]}` | `{set?:map[string]string, remove?:string[], default?:map[string]string}`；header 名必须合法 HTTP token，值不得含 CR/LF 等控制字符；禁止请求头/凭据头；键去重（大小写不敏感） |
| `response_header_rules` | object | `{"set":{},"remove":[]}` | `{set?,remove?}`（不允许 `default`）；禁止响应头；其余校验同上 |
| `cors` | object | `enabled=false, allow_credentials=false, max_age=600, allowed_headers=["*"], allowed_methods=[GET..OPTIONS]` | `{enabled,allowed_origins[],allowed_methods[],allowed_headers[],exposed_headers[],allow_credentials,max_age}`；`enabled=true` 时 origins/methods/headers 非空；`allow_credentials=true` 时 origins 与 exposed_headers 不得为 `*`；origins 支持 `*`、`null` 或规范 http(s) origin |
| `retry_count` | int | `2` | 非负安全整数 |
| `route_strategy` | string | `native_first` | `native_first` 或 `weighted_mix` |
| `blacklist_threshold` | int | `3` | 非负安全整数 |
| `affinity_enabled` | bool | `true` | 严格布尔 |
| `codex_live_mode` | string | `direct` | `off`、`direct`、`relay` |
| `responses_websocket_enabled` | bool | `true` | 严格布尔 |
| `empty_response_retry` | bool | `false` | 严格布尔 |
| `affinity_ttl` | int64 | `3600` | 正整数秒 |
| `affinity_capacity` | int | `10000` | 整数 `1..1,000,000` |
| `validation_interval` | int64 | `600` | 正整数秒 |
| `request_log_retention_days` | int | `7` | 整数 `1..365` |
| `models_dev_auto_sync_enabled` | bool | `true` | 严格布尔；若进程被环境变量强制覆盖则为只读 |
| `proxy_config` | object | `configured_mode=inherit` | `outboundproxy.View`：`configured_mode`（`inherit`/`direct`/`custom`）、`effective_mode`（`direct`/`custom`/`environment`）、`effective_source`（`credential`/`group`/`global`/`environment`/`default`）、`display_url?`、`has_auth`、`proxy_id?`、`proxy_name?`、`reference_state?`（`enabled`/`disabled`/`deleted`） |

---

## 1. `GET /api/auth/session`

#### 方法与路径

`GET /api/auth/session`

#### 权限 / 幂等 / 审计

- 管理员与 AccessKey 均可访问；只读，无幂等、无审计。

#### 路径与查询参数

无路径参数；handler 不解析查询串（无查询参数定义）。

#### 请求体解析

无请求体。

#### 响应字段

`authSessionResponse`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `authenticated` | bool | 恒为 `true`（未认证请求在鉴权中间件已被拒绝） |
| `principal_type` | string | `admin` 或 `access_key` |
| `request_body_recording` | object，可选 | 仅当 principal 为 `access_key` 且该密钥开启了 `record_request_body` 时出现：`{ "retention_days": int }`（取当前 `request_log_retention_days`） |

#### 示例请求

```bash
curl -sS "http://127.0.0.1:3001/api/auth/session" \
  -H "Authorization: Bearer $ACCESS_KEY"
```

#### 示例响应

AccessKey（已开启请求体记录）：

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "authenticated": true,
    "principal_type": "access_key",
    "request_body_recording": {
      "retention_days": 7
    }
  }
}
```

管理员：

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "authenticated": true,
    "principal_type": "admin"
  }
}
```

#### 错误与注意事项

- 无有效/有效凭据分别返回 `401 UNAUTHORIZED` / `429 AUTH_LOCKED`。
- 该接口不返回密钥 ID、名称或作用域详情；仅用于前端判断主体类型与请求体记录提示。

## 2. `GET /api/home`

#### 方法与路径

`GET /api/home`

#### 权限 / 幂等 / 审计

- 管理员或 AccessKey 均可访问（AccessKey 返回自身作用域视图）；只读，无幂等、无审计。

#### 路径与查询参数

无路径参数；查询串必须为空（`RawQuery=="" && !ForceQuery`），否则 `400 BAD_REQUEST`。

#### 请求体解析

无请求体。

#### 响应字段

`homeResponse`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `server_now_ms` | int64 | 服务端当前时间 |
| `started_at_ms` | int64 | 进程启动时间 |
| `version` | string | 服务版本 |
| `concurrency` | object，可选 | 仅管理员视图出现：`{ "current": int64, "limit": int64 }`（全局并发当前值与设置上限） |
| `inventory` | object | `{ "group_count", "credential_count", "available_credential_count", "model_count" }` |
| `access_keys` | array | `HomeAccessKey[]`：`{ "id", "name", "masked_key", "protocols": string[], "models": string[] }` |
| `current_access_key` | object / null | 仅 AccessKey 视图出现 `AccessKeyCollectionItem`；管理员为 `null` |

语义：

- **管理员视图**：
  - `inventory.group_count` 为全部分组数；`credential_count` 为全部凭据数；`model_count` 为全部分组外部模型名（alias 优先）去重数；`available_credential_count` 为按健康分桶（启用分组、启用凭据、认证就绪、手动权重非 0、非冷却/非拉黑）可用的凭据数。
  - `access_keys` 返回全部 `active` 密钥（按 ID 升序）；`protocols` 无协议过滤时为全部数据面协议；`models` 为该密钥可访问分组的模型名去重列表（按字典序）。
  - 返回 `concurrency`，不返回 `current_access_key`。
- **AccessKey 视图**：
  - 仅当密钥仍为 `active` 时可读取，否则 `401 UNAUTHORIZED`。
  - `inventory` 仅统计该密钥可访问的分组（按 `filters.groups`/`filters.protocols`/`filters.models` 过滤，不因分组停用而排除）；`credential_count` 仅统计这些分组内凭据；`available_credential_count` 按健康分桶统计（停用分组/停用凭据不会计为可用）；`model_count` 仅统计可见模型名去重数。
  - `access_keys` 仅包含当前这一个密钥。
  - 不返回全局 `concurrency`（字段省略）。
  - `current_access_key` 恒有值：包含 `AccessKeyMetadata` 字段、`last_request_at_ms`、`expired`、`concurrency`（按密钥生效的并发）；若该密钥配置了费用额度规则，还会附加 `cost_limit_status`（`AccessKeyCostLimitStatus`）与 `cost_limit_rules`。`usage` 字段不在首页填充。即使费用额度已耗尽（`allowed=false`）也仍正常返回，便于前端展示限额状态。

#### 示例请求

```bash
curl -sS "http://127.0.0.1:3001/api/home" \
  -H "Authorization: Bearer $AUTH_KEY"
```

管理员示例响应：

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "server_now_ms": 1760000000000,
    "started_at_ms": 1759990000000,
    "version": "2.0.0",
    "concurrency": {
      "current": 2,
      "limit": 100
    },
    "inventory": {
      "group_count": 3,
      "credential_count": 12,
      "available_credential_count": 10,
      "model_count": 5
    },
    "access_keys": [
      {
        "id": 1,
        "name": "ops",
        "masked_key": "sk-gl-****ab12",
        "protocols": [
          "openai-completions",
          "openai-responses",
          "openai-images",
          "openai-embeddings",
          "openai-decisions",
          "codex-live",
          "rerank",
          "decisions",
          "audio-speech",
          "anthropic",
          "gemini",
          "gemini-embeddings",
          "gemini-decisions",
          "mistral"
        ],
        "models": ["gpt-5", "gpt-5-mini"]
      }
    ],
    "current_access_key": null
  }
}
```

AccessKey 示例响应（带费用额度）：

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "server_now_ms": 1760000000000,
    "started_at_ms": 1759990000000,
    "version": "2.0.0",
    "inventory": {
      "group_count": 1,
      "credential_count": 4,
      "available_credential_count": 3,
      "model_count": 2
    },
    "access_keys": [
      {
        "id": 7,
        "name": "team-a",
        "masked_key": "sk-gl-****cd34",
        "protocols": ["openai-completions", "openai-responses"],
        "models": ["gpt-5", "gpt-5-mini"]
      }
    ],
    "current_access_key": {
      "id": 7,
      "name": "team-a",
      "masked_key": "sk-gl-****cd34",
      "status": "active",
      "filters": {
        "groups": [7],
        "protocols": ["openai-completions", "openai-responses"],
        "models": ["gpt-5", "gpt-5-mini"],
        "allowed_cidrs": []
      },
      "concurrency_limit": null,
      "concurrency": {
        "current": 1,
        "limit": 20
      },
      "price_multiplier": "1",
      "rpm_limit": 60,
      "cost_limit_rules": [
        {
          "id": 5,
          "kind": "total",
          "limit_usd": "1"
        }
      ],
      "cost_limit_status": {
        "observed_at_ms": 1760000000000,
        "allowed": true,
        "recoverable": true,
        "next_available_at_ms": null,
        "rules": [
          {
            "id": 5,
            "kind": "total",
            "limit_usd": "1",
            "used_usd": "0.25",
            "remaining_usd": "0.75",
            "status": "available"
          }
        ]
      },
      "expires_at_ms": null,
      "created_at_ms": 1759000000000,
      "updated_at_ms": 1759500000000,
      "record_request_body": true,
      "last_request_at_ms": 1760000000000,
      "expired": false
    }
  }
}
```

#### 错误与注意事项

- 携带任意查询参数（包括裸 `?`）返回 `400 BAD_REQUEST`。
- 首页读取数据库与运行时快照并在不一致时返回 `500 INTERNAL_SERVER_ERROR`（不返回部分数据）。
- `models` 列表按字符串字典序排列；`masked_key` 永不暴露完整密钥。

## 3. `GET /api/home/subscription-accounts`

#### 方法与路径

`GET /api/home/subscription-accounts`

#### 权限 / 幂等 / 审计

- 仅管理员；只读，无幂等、无审计。AccessKey 返回 `403 FORBIDDEN`。

#### 路径与查询参数

无路径参数；查询串必须为空（`RawQuery=="" && !ForceQuery`），否则 `400 BAD_REQUEST`。

#### 请求体解析

无请求体。

#### 响应字段

`HomeSubscriptionAccountsResponse`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `observed_at_ms` | int64 | 观察时间 |
| `items` | array | 最多 4 个订阅账号聚合项（`HomeSubscriptionAccountResponse[]`），按过去 24 小时成功尝试数降序、最近成功时间降序、key 升序；无活动时为 `[]` |

`HomeSubscriptionAccountResponse`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `channel_id` | string | 渠道 ID |
| `channel_name` | string | 渠道名 |
| `channel_mark` | string | 渠道短标识 |
| `channel_icon` | string | 渠道图标 |
| `capabilities` | object | `channel.CapabilityDescriptor`：`model_discovery`、`quota_observation`、`credential_actions`、`outbound_proxy` |
| `group_count` | int | 该账号身份出现的不同分组数 |
| `group_id` | uint / null | 仅当账号只属于一个分组时返回该分组 ID；多分组时为 `null` |
| `credential_key` | string | 64 位小写十六进制当前身份过滤键（与 modern credentials `credential_key` 同源） |
| `available_group_count` | int | 该账号在多少个分组中处于 `available` 健康分桶 |
| `credential` | object | 代表凭据 `CredentialItemResponse`（含 `account`、`observation`、`proxy` 等；代表项按最新观测、available 优先、凭据 ID 最小选择） |

统计窗口为观察时刻前 24 小时的 `credential_attempt_stats` 成功尝试聚合；同一账号跨多个凭据/分组按当前身份键归并后再取 Top 4。

#### 示例请求

```bash
curl -sS "http://127.0.0.1:3001/api/home/subscription-accounts" \
  -H "Authorization: Bearer $AUTH_KEY"
```

#### 示例响应

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "observed_at_ms": 1760000000000,
    "items": [
      {
        "channel_id": "codex",
        "channel_name": "Codex",
        "channel_mark": "CX",
        "channel_icon": "codex",
        "capabilities": {
          "model_discovery": true,
          "quota_observation": true,
          "credential_actions": ["reset_credit"],
          "outbound_proxy": true
        },
        "group_count": 1,
        "group_id": 7,
        "credential_key": "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
        "available_group_count": 1,
        "credential": {
          "name": "ops-account",
          "model_cooldowns": [],
          "credential_id": 42,
          "connection_type": "subscription",
          "secret_version": 1,
          "mask": "o***s@example.com",
          "account": {
            "email": "ops@example.com",
            "email_mask": "o***s@example.com",
            "expires_at_ms": 1830000000000,
            "last_refresh_at_ms": 1760000000000
          },
          "auth_state": "ready",
          "observation": {
            "state": "unavailable",
            "snapshot": null,
            "observation_version": 0,
            "observed_at_ms": null,
            "last_attempt_at_ms": null
          },
          "configured_status": "active",
          "effective_status": "available",
          "weight": 50,
          "recent_success_count": 12,
          "recent_failure_count": 0,
          "consecutive_failure_count": 0,
          "last_failure_category": "ambiguous",
          "last_status_code": null,
          "cooldown_until_ms": null,
          "recovery": {
            "mode": "none",
            "automatic": false,
            "at_ms": null
          },
          "proxy": {
            "configured_mode": "inherit",
            "effective_mode": "direct",
            "effective_source": "default",
            "has_auth": false
          }
        }
      }
    ]
  }
}
```

#### 错误与注意事项

- 无 24 小时成功活动的账号不会出现（即使存在订阅凭据）；不做分页。
- 查询参数或裸 `?` 返回 `400 BAD_REQUEST`；内部快照/身份不一致返回 `500`。

## 4. `GET /api/home/statistics`

#### 方法与路径

`GET /api/home/statistics`

#### 权限 / 幂等 / 审计

- 管理员与 AccessKey 均可访问（AccessKey 自动限定自身请求）；只读，无幂等、无审计。

#### 路径与查询参数

无路径参数。查询参数严格解析，仅允许 `range` 且最多一次：

| 参数 | 类型 | 默认 | 约束 |
| --- | --- | --- | --- |
| `range` | string | `24h` | `24h` 或 `30d` |

- 未知键、重复 `range` 返回 `400 BAD_REQUEST`。
- `range` 值为空或非法（如 `1h`）返回 `400 VALIDATION_FAILED`。

窗口计算：

- `24h`：桶宽 1 小时、24 个桶，粒度 `hour`；窗口结束于服务端当前时间所在小时桶的末尾（`to_ms = floor(now/1h)*1h + 1h`），`from_ms = to_ms - 24h`。
- `30d`：桶宽 1 天、30 个桶，粒度 `day`；结束于当前 UTC 日桶末尾，`from_ms = to_ms - 30d`。
- `series` 始终为完整密集桶序列（长度 24 或 30，空桶计数为 0）。

#### 请求体解析

无请求体。

#### 响应字段

`homeStatisticsResponse`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `range` | string | `24h` 或 `30d` |
| `granularity` | string | `hour`（24h）或 `day`（30d） |
| `from_ms` / `to_ms` | int64 | 统计窗口 `[from_ms, to_ms)` |
| `observed_at_ms` | int64 | 服务端观察时间 |
| `summary` | object | 聚合结果（见下） |
| `series` | array | 桶时间序列：`{ "bucket_start_ms", "bucket_end_ms", "request_count", "failure_count" }` |
| `rankings` | object | `{ "models": [], "groups": [], "access_keys": [] }`，每类最多 5 条 |

`summary`（`homeStatisticsAggregateResponse`）：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `request_count` | int64 | 请求数 |
| `success_count` / `failure_count` | int64 | 成功/失败数 |
| `total_tokens` | int64 | 总 token |
| `input_tokens` | int64 | 总输入 token（未缓存 + 各缓存读/写/未知类别） |
| `cache_read_tokens` | int64 | 缓存读 token |
| `cache_write_unknown_tokens` | int64 | 未知缓存写 token |
| `estimated_cost_nano_usd` | string | 总成本 |
| `usage_missing_count` / `partial_count` | int64 | usage 缺失/部分计数 |
| `unpriced_request_count` / `pricing_partial_count` | int64 | 未定价/部分定价计数 |

`rankings.models[]`：`{ "model": string, "request_count", "total_tokens", "estimated_cost_nano_usd": string }`。
`rankings.groups[]`：`{ "group": { "id": uint, "name": string\|null, "deleted": bool }, "request_count", "total_tokens", "estimated_cost_nano_usd": string }`；已删除分组 `name=null, deleted=true`，未删除则 `name` 为字符串且 `deleted=false`。
`rankings.access_keys[]`：`{ "access_key": { "id", "name", "deleted" }, "request_count", "total_tokens", "estimated_cost_nano_usd": string }`。

AccessKey 作用域：

- 统计仅包含该密钥自身请求；`rankings.groups` 与 `rankings.access_keys` 强制为 `[]`；`rankings.models` 仍返回该密钥的 Top 模型。

#### 示例请求

```bash
curl -sS "http://127.0.0.1:3001/api/home/statistics?range=24h" \
  -H "Authorization: Bearer $AUTH_KEY"
```

#### 示例响应

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "range": "24h",
    "granularity": "hour",
    "from_ms": 1759914000000,
    "to_ms": 1760000400000,
    "observed_at_ms": 1760000000000,
    "summary": {
      "request_count": 8,
      "success_count": 6,
      "failure_count": 2,
      "total_tokens": 81,
      "input_tokens": 66,
      "cache_read_tokens": 12,
      "cache_write_unknown_tokens": 16,
      "estimated_cost_nano_usd": "58200000000",
      "usage_missing_count": 1,
      "partial_count": 2,
      "unpriced_request_count": 3,
      "pricing_partial_count": 4
    },
    "series": [
      {
        "bucket_start_ms": 1759914000000,
        "bucket_end_ms": 1759917600000,
        "request_count": 4,
        "failure_count": 1
      }
    ],
    "rankings": {
      "models": [
        {
          "model": "gpt-5",
          "request_count": 3,
          "total_tokens": 50,
          "estimated_cost_nano_usd": "18400000000"
        }
      ],
      "groups": [
        {
          "group": {
            "id": 7,
            "name": "primary",
            "deleted": false
          },
          "request_count": 4,
          "total_tokens": 90,
          "estimated_cost_nano_usd": "24100000000"
        }
      ],
      "access_keys": [
        {
          "access_key": {
            "id": 1,
            "name": "ops",
            "deleted": false
          },
          "request_count": 5,
          "total_tokens": 130,
          "estimated_cost_nano_usd": "28440000000"
        }
      ]
    }
  }
}
```

> 示例中 `series` 仅展示 1 个桶；实际响应按 `range` 固定返回 24 或 30 个桶。

#### 错误与注意事项

- 窗口使用 `usage_stat` 小时/天聚合，与请求日志明细归属一致；首尾不完整桶在写入侧已按精确窗口处理。
- 非法 `range` 为 `400 VALIDATION_FAILED`，未知/重复查询键为 `400 BAD_REQUEST`。

## 5. `GET /api/health`

#### 方法与路径

`GET /api/health`

#### 权限 / 幂等 / 审计

- 仅管理员；只读，无幂等、无审计。AccessKey 返回 `403 FORBIDDEN`。

#### 路径与查询参数

无路径参数；handler 不解析查询串（无查询参数定义）。

#### 请求体解析

无请求体。

#### 响应字段

`runtimeHealthResponse`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `observed_at_ms` | int64 | 观察时间 |
| `version` | string | 服务版本 |
| `uptime_seconds` | int64 | 运行时长（秒，不小于 0） |
| `snapshot_revision` | uint64 | 运行时快照版本 |
| `stats_window_seconds` | int64 | 近期统计窗口秒数，固定 `300`（5 分钟） |
| `counts` | object | 全局凭据健康计数：`{ "credentials", "available", "cooldown", "blacklisted" }` |
| `groups` | array | 全部分组（按 ID 升序）：`{ "id", "name", "enabled", "counts": { "credentials", "available", "cooldown", "blacklisted", "model_cooldown" } }` |
| `cooldown_credentials` | array | 冷却中的凭据问题列表 |
| `blacklisted_credentials` | array | 拉黑凭据问题列表 |
| `low_quota_credentials` | array | 可用/冷却且观测剩余额度比例 `<= 0.3` 的订阅凭据 |
| `expiring_reset_credits` | array | 48 小时内到期且仍有剩余的重置卡凭据 |
| `blocked_access_keys` | array | 当前因费用额度规则被拦截的 active 访问密钥 |
| `request_log` | object | 请求日志写入/队列统计 |

凭据问题项（`healthProblemCredentialResponse` 基础字段 + 嵌入 `credentialDisplayResponse`）：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `credential_alias` / `credential_connection_type` | string，可选 | 凭据别名与连接类型 |
| `credential_id` / `group_id` | uint | 凭据与分组 ID |
| `group_name` | string | 分组名 |
| `identity` | string | 安全展示身份：API Key 为掩码；订阅账号为完整邮箱（拿不到时为 `Subscription #<id>`）；绝不返回 token |
| `last_failure_category` | string | 最近失败分类（`ok` 规范化为 `ambiguous`） |
| `last_status_code` | int / null | 仅 `100..999` 有效，否则 null |
| `cooldown_until_ms` | int64 / null | 冷却到期时间 |
| `failure_count` | int | 连续失败计数（运行时） |
| `recent_success_count` / `recent_problem_count` / `consecutive_problem_count` | uint64 | 5 分钟窗口统计 |
| `weight` | int | 配置权重（默认 50，可为 0..100） |
| `recovery` | object | `{ "automatic": bool, "mode": string, "at_ms": int64\|null }` |

- 冷却项 `recovery` 为 `{automatic:true, mode:"cooldown_expiry", at_ms:cooldown_until_ms}`。
- 拉黑项 `recovery` 为 `{automatic:false, mode:"configuration_required", at_ms:null}`，若该分组可构建验证探测则改为 `{automatic:true, mode:"validation_probe", at_ms:null}`。

`low_quota_credentials[]` 额外字段：`credential_id`、`group_id`、`group_name`、`identity`、`remaining`（float，0..1 比例）、`reset_at_ms`。仅在凭据桶为 `available` 或 `cooldown` 且观测剩余比例 `<= 0.3` 时出现。

`expiring_reset_credits[]`：`credential_id`、`group_id`、`group_name`、`identity`、`count`、`nearest_expires_at_ms`；仅统计 `fresh` 观测快照中 `expires_at_ms` 位于 `(now, now+48h]` 的重置卡，并按 `reset_credits_available` 截断数量。

`blocked_access_keys[]`：`access_key_id`、`name`、`masked_key`、`recoverable`、`next_available_at_ms`（int64/null）、`blocking_rules`（`AccessKeyCostLimitRuleStatus[]`）。

`request_log`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `enqueued_total` / `persisted_total` | uint64 | 入队/落库总数 |
| `dropped_not_running_total` / `dropped_queue_full_total` / `dropped_stopping_total` / `dropped_persist_failed_total` / `dropped_shutdown_total` / `dropped_total` | uint64 | 各原因丢弃计数 |
| `write_failure_total` | uint64 | 写库失败计数 |
| `access_quota_checkpoint_write_failure_total` | uint64 | 费用额度检查点写失败计数 |
| `access_quota_checkpoint_degraded` | bool | 费用额度检查点是否降级 |
| `retention_delete_failure_total` | uint64 | 保留期清理失败计数 |
| `queue_depth` / `queue_capacity` | int | 当前队列深度/容量 |
| `last_write_failure_at_ms` / `last_access_quota_checkpoint_write_failure_at_ms` / `last_retention_failure_at_ms` | int64 / null | 最近失败时间 |

#### 示例请求

```bash
curl -sS "http://127.0.0.1:3001/api/health" \
  -H "Authorization: Bearer $AUTH_KEY"
```

#### 示例响应

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "observed_at_ms": 1760000000000,
    "version": "2.0.0",
    "uptime_seconds": 3600,
    "snapshot_revision": 42,
    "stats_window_seconds": 300,
    "counts": {
      "credentials": 4,
      "available": 4,
      "cooldown": 0,
      "blacklisted": 0
    },
    "groups": [
      {
        "id": 7,
        "name": "primary",
        "enabled": true,
        "counts": {
          "credentials": 4,
          "available": 4,
          "cooldown": 0,
          "blacklisted": 0,
          "model_cooldown": 0
        }
      }
    ],
    "cooldown_credentials": [],
    "blacklisted_credentials": [],
    "low_quota_credentials": [],
    "expiring_reset_credits": [],
    "blocked_access_keys": [],
    "request_log": {
      "enqueued_total": 100,
      "persisted_total": 98,
      "dropped_not_running_total": 0,
      "dropped_queue_full_total": 1,
      "dropped_stopping_total": 0,
      "dropped_persist_failed_total": 1,
      "dropped_shutdown_total": 0,
      "dropped_total": 2,
      "write_failure_total": 1,
      "access_quota_checkpoint_write_failure_total": 0,
      "access_quota_checkpoint_degraded": false,
      "retention_delete_failure_total": 0,
      "queue_depth": 2,
      "queue_capacity": 4096,
      "last_write_failure_at_ms": 1759999940000,
      "last_access_quota_checkpoint_write_failure_at_ms": null,
      "last_retention_failure_at_ms": null
    }
  }
}
```

#### 错误与注意事项

- 该接口与无鉴权的 `GET /health`（系统存活检查，见 [system-callbacks-web.md](system-callbacks-web.md)）不同：`/api/health` 需要管理员鉴权并返回完整运行时健康投影。
- 健康分桶与调度选择一致：禁用分组、分组/凭据手动权重为 0、非 active 凭据、认证未就绪均归入 disabled，不计入 `counts.credentials`，也不会出现在冷却/拉黑详情中。
- 任何内部快照/凭据密文/时间戳不一致都返回 `500`。

## 6. `GET /api/logs`

#### 方法与路径

`GET /api/logs`

#### 权限 / 幂等 / 审计

- 管理员可查询全部日志；AccessKey 仅查询自身日志且拒绝内部过滤字段；只读，无幂等、无审计。

#### 路径与查询参数

无路径参数。查询参数按 `parseRequestLogQuery` 严格解析：仅允许下表中的键，每键最多一次；未知键或重复键返回 `400 BAD_REQUEST`。

**分页模式**

| 参数 | 类型 | 默认 | 约束/语义 |
| --- | --- | --- | --- |
| `page` | int | `1`（提供 page 或 page_size 时） | 规范十进制、`1..9007199254740991/200`；page 模式 |
| `page_size` | int | `50` | 规范十进制、`1..200`；page 模式 |
| `limit` | int | `50` | 规范十进制、`1..200`；cursor 模式 |
| `cursor` | string | 无 | 上一页返回的 `next_cursor`（不透明 URL-safe base64 字符串，版本 2）；cursor 模式 |

- `page` 或 `page_size` 任一出现即进入 **page 模式**：可省略另一个并取默认；一旦存在分页参数，再传 `limit` 或 `cursor` 返回 `400 BAD_REQUEST`。page 模式响应 `pagination` 有值，`next_cursor=null`。
- 无 `page`/`page_size` 时进入 **cursor 模式**：可无 `cursor`（首页）或携带上一页 `next_cursor`；`limit` 为空默认 50。响应 `pagination` 省略，`next_cursor` 为下一页游标或 `null`。
- 排序固定 `completed_at_ms DESC, id DESC`；游标按 `(completed_at_ms, request_id)` 严格向旧页推进。非法/非规范/版本不支持/尾随字段的游标返回 `400 BAD_REQUEST`。

**时间与范围过滤**

| 参数 | 类型 | 约束/语义 |
| --- | --- | --- |
| `from_ms` | int64 | 规范十进制安全毫秒；过滤 `completed_at_ms >= from_ms` |
| `to_ms` | int64 | 规范十进制安全毫秒；过滤 `completed_at_ms < to_ms`；与 `from_ms` 同时提供时要求 `from_ms < to_ms`，否则 `400 VALIDATION_FAILED` |

**请求级过滤**

| 参数 | 类型 | 约束/语义 |
| --- | --- | --- |
| `request_id` | string | 规范小写 UUID v4，精确匹配请求 ID；非法 `400 BAD_REQUEST` |
| `client_ip` | string | `utils.NormalizeIP` 可规范化的 IP，精确匹配 |
| `client_model` | string | 1..255 字节、trim 后不变、无控制字符，精确匹配 |
| `model_consistency` | string | `not_applicable`/`match`/`unknown`/`mismatch` |
| `access_key_id` | uint | 规范十进制正安全整数；精确匹配密钥 ID |
| `status` | string | `success`/`error`/`incomplete`/`canceled` |
| `protocol` | string | `protocol.Valid()` 的协议 ID（如 `openai-completions`、`anthropic`） |
| `operation` | string | `execution.Operation.Valid()` 的操作名（如 `chat_completion`） |
| `stream` | bool | 严格 `true`/`false` |
| `final_status_code` | int | 规范非负整数，`<= 999` |
| `audit_status` | string | `allowed`/`blocked`/`failed`/`warned`/`incomplete` |
| `audit_rule` | string | 1..255 字节、trim 后不变、无控制字符，匹配审计规则 ID |
| `usage_state` | string | `complete`/`partial`/`missing`/`not_applicable` |
| `cost_state` | string | `priced`/`unpriced`/`not_applicable` |
| `pricing_completeness` | string | `complete`/`partial`/`unavailable`/`not_applicable` |
| `cache_present` | bool | 严格 `true`/`false`；按 `cache_read + cache_write_* > 0` 判断 |
| `retry_state` | string | `retried`（`attempt_count > 1`）/`not_retried`（`attempt_count <= 1`） |
| `retry_count_min` / `retry_count_max` | int | 非负规范整数，`min <= max`；重试数定义为 `max(attempt_count - 1, 0)` |
| `first_response_min_ms` / `first_response_max_ms` | int64 | 非负规范整数，`min <= max`；匹配 `first_response_ms`（空值不匹配） |
| `duration_min_ms` / `duration_max_ms` | int64 | 非负规范整数，`min <= max` |
| `input_tokens_min` / `input_tokens_max` | int64 | 非负规范整数，`min <= max`；按总输入 token（含缓存） |
| `output_tokens_min` / `output_tokens_max` | int64 | 非负规范整数，`min <= max` |
| `cost_min_nano_usd` / `cost_max_nano_usd` | int64 | 非负规范整数，`min <= max`；按总成本（请求 + decision + audit） |

**尝试级过滤（以下字段通过 `EXISTS request_log_attempts` 匹配任意一次尝试）**

| 参数 | 类型 | 约束/语义 |
| --- | --- | --- |
| `group_id` | uint | 规范正安全整数，匹配尝试的 `group_id` |
| `channel_id` | string | 必须是已注册渠道 ID（否则 `400 VALIDATION_FAILED`） |
| `credential_id` | uint | 规范正安全整数 |
| `upstream_model` | string | 1..255 字节、trim 后不变、无控制字符 |
| `attempt_status_code` | int | 规范非负整数 `<= 999` |
| `failure_category` | string | `ok`/`rate_limited`/`model_unavailable`/`invalid_key`/`upstream_host_error`/`client_error`/`conversion_unsupported`/`downstream_cancel`/`authentication_required`/`ambiguous` |
| `error_code` | string | 1..255 字节、trim 后不变、无控制字符 |

**AccessKey 限制与脱敏**

- AccessKey 调用时，以下“内部字段”任一出现即在解析前返回 `400 BAD_REQUEST`：`group_id`、`channel_id`、`credential_id`、`upstream_model`、`model_consistency`、`access_key_id`、`attempt_status_code`、`failure_category`、`error_code`、`retry_state`、`retry_count_min`、`retry_count_max`。
- 服务端强制 `access_key_id` 为当前密钥。
- 返回条目前执行 `sanitizeAccessKeyRequestLog`：清空 `upstream_model`、`upstream_reported_model`（变 null）、`model_consistency="not_applicable"`、`attempt_count=0`、`affinity_hit=false`、`affinity_kind=""`、`group_id/channel_id/credential_id=null`、`route_mode/upstream_protocol=null`、清空 `attempts`；`request_audit` 保留状态/发现/调用摘要但清除内部 provider/group/channel/credential/model/request ID/receipt 字段；`auto_decision` 同样清除内部定位字段。

#### 请求体解析

无请求体。

#### 响应字段

`requestLogListResponse`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `items` | array | `requestLogItemResponse[]`（字段见“公共响应结构”；无结果 `[]`） |
| `next_cursor` | string / null | cursor 模式下一页游标；末页或 page 模式为 `null` |
| `pagination` | object，可选 | 仅 page 模式存在：`{ "page", "page_size", "total_items", "total_pages" }` |

#### 示例请求

Cursor 模式：

```bash
curl -sS "http://127.0.0.1:3001/api/logs?limit=50&status=success&client_model=gpt-5" \
  -H "Authorization: Bearer $AUTH_KEY"
```

Page 模式：

```bash
curl -sS "http://127.0.0.1:3001/api/logs?page=1&page_size=20&from_ms=1759996400000&to_ms=1760000000000" \
  -H "Authorization: Bearer $AUTH_KEY"
```

#### 示例响应

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "items": [
      {
        "request_id": "00000000-0000-4000-8000-000000000001",
        "completed_at_ms": 1760000000000,
        "access_key": {
          "id": 1,
          "name": "ops",
          "deleted": false
        },
        "protocol": "openai-completions",
        "operation": "chat_completion",
        "upstream_protocol": "openai-completions",
        "client_ip": "203.0.113.10",
        "client_model": "gpt-5",
        "upstream_model": "gpt-5",
        "upstream_reported_model": "gpt-5",
        "model_consistency": "match",
        "reasoning": null,
        "status": "success",
        "status_code": 200,
        "stream": false,
        "first_response_ms": 120,
        "duration_ms": 450,
        "attempt_count": 1,
        "error_code": "",
        "error_summary": "",
        "affinity_hit": false,
        "affinity_kind": "",
        "group_id": 7,
        "channel_id": "openai",
        "credential_id": 42,
        "credential_name": "sk-****abcd",
        "route_mode": "native",
        "usage_state": "complete",
        "cost_state": "priced",
        "pricing_completeness": "complete",
        "pricing_mode": "standard",
        "context_threshold_tokens": null,
        "input_tokens": "120",
        "cache_read_tokens": "0",
        "cache_write_5m_tokens": "0",
        "cache_write_1h_tokens": "0",
        "cache_write_unknown_tokens": "0",
        "output_tokens": "30",
        "estimated_cost_nano_usd": "1800000",
        "total_estimated_cost_nano_usd": "1800000",
        "total_cost_state": "priced",
        "total_pricing_completeness": "complete"
      }
    ],
    "next_cursor": "eyJ2IjoyLCJjb21wbGV0ZWRfYXRfbXMiOjE3NjAwMDAwMDAwMDAsInJlcXVlc3RfaWQiOiIwMDAwMDAwMC0wMDAwLTQwMDAtODAwMC0wMDAwMDAwMDAwMDEifQ"
  }
}
```

#### 错误与注意事项

- 仅 `completed_at_ms` 在保留期内的日志可查；清理由 `request_log_retention_days` 控制。
- 同时传 `page`/`page_size` 与 `limit`/`cursor` 属于非法组合（`400 BAD_REQUEST`）。
- `request_id` 过滤与 `cursor` 中的请求 ID 都要求规范小写 UUID v4。
- AccessKey 列表条目中 `attempts` 永远为空，详情路由的 `attempts` 同样被清空；服务端不返回其他密钥的日志。
- 时间窗口参数使用半开区间 `[from_ms, to_ms)`。

## 7. `GET /api/logs/:request_id`

#### 方法与路径

`GET /api/logs/:request_id`

#### 权限 / 幂等 / 审计

- 管理员可读取任意请求；AccessKey 仅能读取自身请求；只读，无幂等、无审计。

#### 路径与查询参数

| 参数 | 位置 | 约束 |
| --- | --- | --- |
| `request_id` | path | 必须匹配规范小写 UUID v4：`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`；否则 `400 BAD_REQUEST` |

handler 不解析查询串。

#### 请求体解析

无请求体。

#### 响应字段

`requestLogDetailResponse` = `requestLogItemResponse`（见“公共响应结构”）+：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `attempts` | array | 按 `sequence` 升序的尝试记录 `requestLogAttemptResponse[]`；无尝试为 `[]` |
| `request_body` | object / null | 记录的客户端原始请求体；未记录时为 `null` |

`requestLogAttemptResponse`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `credential_alias` / `credential_connection_type` | string，可选 | 凭据别名与连接类型 |
| `sequence` | int | 尝试序号 |
| `group_id` / `group_name` | uint / string | 尝试所属分组 |
| `channel_id` | string / null | 渠道 ID |
| `credential_id` | uint / null | 凭据 ID |
| `credential_name` | string | 凭据展示标签 |
| `operation` | string / null | 操作 |
| `route_mode` | string / null | `native`/`converted` |
| `upstream_model` | string / null | 上游模型 |
| `upstream_request_id` | string / null | 上游请求 ID |
| `dispatch_state` | string / null | 分发状态：`not_sent`、`maybe_sent`、`local` |
| `response_started` | bool | 是否已开始响应 |
| `upstream_protocol` | string / null | 上游协议 |
| `reasoning` | object / null | 同请求级 `reasoning` 形状 |
| `status_code` | int | 尝试状态码 |
| `duration_ms` | int64 | 尝试耗时 |
| `failure_category` | string | 失败分类 |
| `failure_origin` / `failure_scope` | string / null | 错误来源/作用域枚举 |
| `retry_directive` | string / null | `none`/`refresh_credential`/`next_candidate` |
| `effect` | string / null | `none`/`cooldown_credential`/`cooldown_model`/`record_credential_failure`/`skip_group` |
| `cooldown_until_ms` | int64 / null | 冷却到期时间 |
| `rule_id` | string / null | 命中的错误规则 ID |
| `action` | string | 动作：`terminate`/`retry`/`cooldown_credential`/`fail_credential`/`skip_group` |
| `will_retry` | bool | 是否计划重试 |
| `error_code` / `error_summary` | string | 尝试错误码/摘要 |
| `committed` | bool | 是否已提交响应 |
| `pricing_receipt` | object / null | 冻结定价回执（字段见下） |

`request_body`（`requestLogBodyResponse`）：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `state` | string | `original`（合法 JSON ≤256 KiB 原样）、`truncated`（超限后逐级截断字符串值）、`non_json`（非 JSON/非 UTF-8）、`too_large`（截断后仍超限）、`queue_full`（待写正文预算耗尽，仅保留大小） |
| `original_bytes` | int64 | 客户端原始请求体字节数 |
| `body` | string / null | 记录到的正文；`non_json`/`too_large`/`queue_full` 时为 `null`；否则为存储 JSON 文本（若缩进后不超过 1 MiB 则做两空格缩进并把 `\uXXXX`/`\/` 解码为可读字符，否则返回存储原文） |

`pricing_receipt`（`requestLogPricingReceiptResponse`）：`schema_version`、`method`、`method_version`、`currency`、`pricing_mode`、`price_multipliers?`（`{group,access_key}` 字符串倍率）、`rule{scope_key?,channel_id?,model_id}`、`context_threshold_tokens`（string/null）、`line_items[{code,model_id?,quantity,rate_nano_usd_per_million,multiplier{numerator,denominator},state,amount_nano_usd}]`、`base_total_nano_usd?`、`total_nano_usd`（数字字符串）。

#### 示例请求

```bash
curl -sS "http://127.0.0.1:3001/api/logs/00000000-0000-4000-8000-000000000001" \
  -H "Authorization: Bearer $AUTH_KEY"
```

#### 示例响应

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "request_id": "00000000-0000-4000-8000-000000000001",
    "completed_at_ms": 1760000000000,
    "access_key": {
      "id": 1,
      "name": "ops",
      "deleted": false
    },
    "protocol": "openai-completions",
    "operation": "chat_completion",
    "upstream_protocol": "openai-completions",
    "client_ip": "203.0.113.10",
    "client_model": "gpt-5",
    "upstream_model": "gpt-5",
    "upstream_reported_model": "gpt-5",
    "model_consistency": "match",
    "reasoning": null,
    "status": "success",
    "status_code": 200,
    "stream": false,
    "first_response_ms": 120,
    "duration_ms": 450,
    "attempt_count": 1,
    "error_code": "",
    "error_summary": "",
    "affinity_hit": false,
    "affinity_kind": "",
    "group_id": 7,
    "channel_id": "openai",
    "credential_id": 42,
    "credential_name": "sk-****abcd",
    "route_mode": "native",
    "usage_state": "complete",
    "cost_state": "priced",
    "pricing_completeness": "complete",
    "pricing_mode": "standard",
    "context_threshold_tokens": null,
    "input_tokens": "120",
    "cache_read_tokens": "0",
    "cache_write_5m_tokens": "0",
    "cache_write_1h_tokens": "0",
    "cache_write_unknown_tokens": "0",
    "output_tokens": "30",
    "estimated_cost_nano_usd": "1800000",
    "total_estimated_cost_nano_usd": "1800000",
    "total_cost_state": "priced",
    "total_pricing_completeness": "complete",
    "attempts": [
      {
        "sequence": 1,
        "group_id": 7,
        "group_name": "primary",
        "channel_id": "openai",
        "credential_id": 42,
        "credential_name": "sk-****abcd",
        "operation": "chat_completion",
        "route_mode": "native",
        "upstream_model": "gpt-5",
        "upstream_request_id": "req_upstream_123",
        "dispatch_state": "maybe_sent",
        "response_started": true,
        "upstream_protocol": "openai-completions",
        "reasoning": null,
        "status_code": 200,
        "duration_ms": 450,
        "failure_category": "ok",
        "failure_origin": null,
        "failure_scope": null,
        "retry_directive": "none",
        "effect": "none",
        "cooldown_until_ms": null,
        "rule_id": null,
        "action": "terminate",
        "will_retry": false,
        "error_code": "",
        "error_summary": "",
        "committed": true,
        "pricing_receipt": null
      }
    ],
    "request_body": {
      "state": "original",
      "original_bytes": 61,
      "body": "{\n  \"model\": \"gpt-5\",\n  \"messages\": [\n    {\n      \"role\": \"user\",\n      \"content\": \"hi\"\n    }\n  ]\n}"
    }
  }
}
```

#### 错误与注意事项

- `request_id` 不符合规范小写 UUID v4 返回 `400 BAD_REQUEST`。
- 记录不存在返回 `404 NOT_FOUND`；AccessKey 查询他人请求同样返回 `404 NOT_FOUND`（不区分不存在与无权）。
- AccessKey 读取自身详情时仍会得到完整 `request_body`（若该密钥开启记录且已保存）；但 `attempts` 与内部归属字段已按自作用域脱敏清空。
- 历史日志可能包含已删除的访问密钥/分组/渠道引用：`access_key.deleted=true` 且 `name=null` 表示密钥已删除；分组排名投影同理。

## 8. `GET /api/usage`

#### 方法与路径

`GET /api/usage`

#### 权限 / 幂等 / 审计

- 管理员可查询任意范围；AccessKey 仅查询自身用量；只读，无幂等、无审计。

#### 路径与查询参数

无路径参数。严格查询解析，仅允许以下键且各最多一次，未知/重复键返回 `400 BAD_REQUEST`：

| 参数 | 类型 | 必填 | 约束/语义 |
| --- | --- | --- | --- |
| `from_ms` | int64 | 是 | 规范十进制安全毫秒；`from_ms`/`to_ms` 任一缺失返回 `400 VALIDATION_FAILED` |
| `to_ms` | int64 | 是 | 规范十进制安全毫秒；必须 `from_ms < to_ms` 且在安全范围内，否则 `400 VALIDATION_FAILED` |
| `group_id` | uint | 否 | 规范十进制正安全整数 |
| `access_key_id` | uint | 否 | 规范十进制正安全整数 |
| `channel_id` | string | 否 | 已注册渠道 ID；非法 `400 VALIDATION_FAILED` |
| `credential_id` | uint | 否 | 规范十进制正安全整数 |
| `upstream_model` | string | 否 | 1..255 字节、trim 后不变、无控制字符 |

时间桶由 `from_ms`/`to_ms` 精确跨度推导（`ResolveUsageTimeBucket`）：

| 跨度 `span = to_ms - from_ms` | `granularity` | `bucket_width_ms` |
| --- | --- | --- |
| `<= 6h` | `minute` | 5 分钟（`300000`） |
| `<= 24h` | `hour` | 1 小时 |
| `<= 3d` | `hour` | 3 小时 |
| `<= 7d` | `hour` | 6 小时 |
| `<= 15d` | `hour` | 12 小时 |
| `> 15d` | `day` | `ceil(span / 30d) * 1d`（最小 1 天） |

AccessKey 限制：

- 查询中若出现 `group_id`、`channel_id`、`credential_id` 或 `access_key_id`（即使值等于自身）返回 `400 BAD_REQUEST`。
- 允许 `upstream_model` 过滤自身用量。
- 服务端自动设置 `access_key_id=自身` 并启用自作用域视图：仅统计该密钥请求；响应 `distributions` 只包含 `model` 维度（`group`/`access_key` 字段省略）；`collection_health` 为 `{ "scope": "access_key", "dropped_total": 0, "write_failure_total": 0, "last_write_failure_at_ms": null }`。

#### 请求体解析

无请求体。

#### 响应字段

`usageResponse`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `granularity` | string | `minute`/`hour`/`day` |
| `bucket_width_ms` | int64 | 桶宽毫秒 |
| `from_ms` / `to_ms` | int64 | 请求的精确时间范围（响应原样回显） |
| `observed_at_ms` | int64 | 服务端当前时间 |
| `summary` | object | `usageAggregateResponse`（完整字段见公共结构） |
| `series` | array | 桶序列：`{ "bucket_start_ms", "bucket_end_ms", ...usageAggregateResponse 字段 }`；仅返回有数据的桶，首尾桶按请求窗口裁剪 |
| `distributions` | object | `{ "group"?: {metric: Distribution}, "model": {metric: Distribution}, "access_key"?: {metric: Distribution} }` |
| `collection_health` | object | `{ "scope": "current_process"\|"access_key", "dropped_total": uint64, "write_failure_total": uint64, "last_write_failure_at_ms": int64\|null }` |

`Distribution`：`{ "dimension": "group"|"model"|"access_key", "metric": "requests"|"tokens"|"cost", "items": DistributionItem[], "other": aggregate|null }`。`DistributionItem`：`request_count`、`total_tokens`、`estimated_cost_nano_usd`（string），以及按维度出现的 `group_id` / `model` / `access_key_id`（指针，其他维度省略）。每个维度按指标返回前 5 项（`usageDistributionLimit=5`），其余聚合到 `other`（无剩余时 `other=null`）。管理员响应中 `group`/`model`/`access_key` 各自都包含 `requests`、`tokens`、`cost` 三个指标。

自作用域响应的 `summary/series` 统计口径与管理员一致，但仅限当前 AccessKey；分布仅 `model`。

#### 示例请求

```bash
curl -sS "http://127.0.0.1:3001/api/usage?from_ms=1759996400000&to_ms=1760000000000" \
  -H "Authorization: Bearer $AUTH_KEY"
```

带过滤：

```bash
curl -sS "http://127.0.0.1:3001/api/usage?from_ms=1759996400000&to_ms=1760000000000&group_id=7&channel_id=openai&credential_id=42&upstream_model=gpt-5" \
  -H "Authorization: Bearer $AUTH_KEY"
```

#### 示例响应

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "granularity": "minute",
    "bucket_width_ms": 300000,
    "from_ms": 1759996400000,
    "to_ms": 1760000000000,
    "observed_at_ms": 1760000000000,
    "summary": {
      "request_count": 13,
      "success_count": 11,
      "failure_count": 2,
      "uncached_input_tokens": 100,
      "cache_read_tokens": 20,
      "cache_write_5m_tokens": 0,
      "cache_write_1h_tokens": 0,
      "cache_write_unknown_tokens": 0,
      "output_tokens": 50,
      "total_tokens": 170,
      "estimated_cost_nano_usd": "2300000000",
      "usage_missing_count": 0,
      "partial_count": 0,
      "unpriced_request_count": 0,
      "pricing_partial_count": 0
    },
    "series": [
      {
        "bucket_start_ms": 1759997400000,
        "bucket_end_ms": 1759997700000,
        "request_count": 6,
        "success_count": 5,
        "failure_count": 1,
        "uncached_input_tokens": 40,
        "cache_read_tokens": 10,
        "cache_write_5m_tokens": 0,
        "cache_write_1h_tokens": 0,
        "cache_write_unknown_tokens": 0,
        "output_tokens": 20,
        "total_tokens": 70,
        "estimated_cost_nano_usd": "800000000",
        "usage_missing_count": 0,
        "partial_count": 0,
        "unpriced_request_count": 0,
        "pricing_partial_count": 0
      }
    ],
    "distributions": {
      "model": {
        "requests": {
          "dimension": "model",
          "metric": "requests",
          "items": [
            {
              "model": "gpt-5",
              "request_count": 10,
              "total_tokens": 120,
              "estimated_cost_nano_usd": "1800000000"
            }
          ],
          "other": {
            "request_count": 3,
            "total_tokens": 50,
            "estimated_cost_nano_usd": "500000000"
          }
        },
        "tokens": {
          "dimension": "model",
          "metric": "tokens",
          "items": [
            {
              "model": "gpt-5",
              "request_count": 10,
              "total_tokens": 120,
              "estimated_cost_nano_usd": "1800000000"
            }
          ],
          "other": {
            "request_count": 3,
            "total_tokens": 50,
            "estimated_cost_nano_usd": "500000000"
          }
        },
        "cost": {
          "dimension": "model",
          "metric": "cost",
          "items": [
            {
              "model": "gpt-5",
              "request_count": 10,
              "total_tokens": 120,
              "estimated_cost_nano_usd": "1800000000"
            }
          ],
          "other": {
            "request_count": 3,
            "total_tokens": 50,
            "estimated_cost_nano_usd": "500000000"
          }
        }
      }
    },
    "collection_health": {
      "scope": "current_process",
      "dropped_total": 0,
      "write_failure_total": 0,
      "last_write_failure_at_ms": null
    }
  }
}
```

> 示例仅展开 `distributions.model` 与部分序列桶；管理员响应还包含同形的 `group`、`access_key` 映射（各含 `requests`/`tokens`/`cost`），`series` 也会返回窗口内所有有数据的桶。

#### 错误与注意事项

- 缺少 `from_ms`/`to_ms` 返回 `400 VALIDATION_FAILED`；格式非规范、未知查询键或重复键返回 `400 BAD_REQUEST`；`from_ms >= to_ms`、超出安全毫秒范围返回 `400 VALIDATION_FAILED`。
- 跨度超过 15 天时按 30 天向上取整桶宽，支持极长范围而不溢出。
- 分布项最多 5 个 + `other`；`group` 维度的成本合计允许小于总成本（auto decision 费用归属到密钥/决策模型而非回答分组）。
- 统计同时读取小时/天聚合与请求日志明细以修正首尾精确边界；超保留期数据可能不完整但不补齐。

## 9. `POST /api/route/inspect`

#### 方法与路径

`POST /api/route/inspect`

#### 权限 / 幂等 / 审计

- 仅管理员；只读检查（不修改路由/状态），无幂等、无审计。AccessKey 返回 `403 FORBIDDEN`。

#### 路径与查询参数

无路径参数；handler 不解析查询串。

#### 请求体解析

严格 JSON，`routeInspectRequest`：

| 字段 | 类型 | 约束 |
| --- | --- | --- |
| `protocol` | string | 必填；必须为 `protocol.Valid()` 且 `DataPlaneEnabled()` 的协议；`openai-chat-completions`、`openai-response` 等已退役/保留名返回 `400 VALIDATION_FAILED` |
| `external_model` | string | `codex-live` 协议允许省略/空并自动补为 `gpt-live-1-codex`；其他协议必填；必须满足 `validUsageModel`：1..255 字节、合法 UTF-8、trim 后不变、无控制字符 |
| `access_key_id` | uint | 必填；JSON 数字（字符串/小数/负数解析失败）；必须 `> 0`，否则 `400 VALIDATION_FAILED` |

严格 JSON 拒绝未知字段（包括历史字段 `operation`、`route_requirement`、`required_features`、`access_key` 明文等）与重复键，映射为 `400 INVALID_JSON`。

请求元数据由协议与模型推导：标准请求通过 `dialect.InspectStandardRequest` 得出操作与路由要求；`codex-live` 固定 `operation=live_call`、`route_requirement=native`。

#### 响应字段

`routeInspectResponse`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `observed_at_ms` | int64 | 检查时间 |
| `snapshot_revision` | uint64 | 使用的快照版本 |
| `route_strategy` | string | `native_first` 或 `weighted_mix` |
| `protocol` | string | 请求协议 |
| `operation` | string | 推导出的操作 |
| `route_requirement` | string | `any` 或 `native` |
| `external_model` | string / null | 推导后的外部模型 |
| `access_key` | object | `{ "id": uint, "name": string, "status": "active"\|"disabled" }` |
| `routable` | bool | 是否存在可用路由 |
| `reason_code` | string / null | 顶层不可路由/过滤原因（`scheduler.ReasonCode`） |
| `groups` | array | 目标分组解释列表 `routeInspectGroupResponse[]` |

`routeInspectGroupResponse`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `priority` | int32 | 分组优先级 |
| `group_id` / `group_name` | uint / string | 分组标识 |
| `channel_id` | string | 渠道 ID |
| `route_mode` | string | 该组对当前请求的 `native`/`converted` 模式 |
| `route_requirement_satisfied` | bool | 路由模式是否满足要求 |
| `upstream_model` | string / null | 映射后的上游模型 |
| `weight_manual` | int / null | 分组手动权重 |
| `included` | bool | 是否纳入候选 |
| `routable` | bool | 该分组是否可路由 |
| `reason_code` | string / null | 分组不可用原因 |
| `credentials` | array | `routeInspectCredentialResponse[]` |

`routeInspectCredentialResponse`：`name?`（管理面附加的凭据别名）、`credential_id`、`available`、`reason_code`（string/null）、`weight`（配置权重）、`effective_weight`（int64）、`cooldown_until_ms`（int64/null）。

常见原因码（`scheduler.ReasonCode`）：`access_key_disabled`、`access_key_expired`、`protocol_filtered`、`model_filtered`、`model_required_by_filter`、`advisor_model_unavailable`、`operation_unsupported`、`native_route_required`、`no_route_target`、`group_disabled`、`codex_live_disabled`、`websocket_disabled`、`group_filtered`、`no_available_group`、`no_credentials`、`group_weight_zero`、`credential_disabled`、`credential_auth_unavailable`、`credential_blacklisted`、`credential_cooldown`、`model_cooldown`、`credential_weight_zero`、`credential_not_allowed`、`no_available_credential`。

特殊行为：若 `access_key_id` 存在但已过期，返回正常 200，`routable=false`、`reason_code="access_key_expired"`、`groups=[]`；若访问密钥不存在则 `404 NOT_FOUND`。

#### 示例请求

```bash
curl -sS -X POST "http://127.0.0.1:3001/api/route/inspect" \
  -H "Authorization: Bearer $AUTH_KEY" \
  -H "Content-Type: application/json" \
  -d '{"protocol":"openai-completions","external_model":"gpt-5","access_key_id":10}'
```

请求体：

```json
{
  "protocol": "openai-completions",
  "external_model": "gpt-5",
  "access_key_id": 10
}
```

#### 示例响应

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "observed_at_ms": 1760000000000,
    "snapshot_revision": 42,
    "route_strategy": "native_first",
    "protocol": "openai-completions",
    "operation": "chat_completion",
    "route_requirement": "any",
    "external_model": "gpt-5",
    "access_key": {
      "id": 10,
      "name": "client",
      "status": "active"
    },
    "routable": true,
    "reason_code": null,
    "groups": [
      {
        "priority": 100,
        "group_id": 7,
        "group_name": "primary",
        "channel_id": "openai",
        "route_mode": "native",
        "route_requirement_satisfied": true,
        "upstream_model": "gpt-5",
        "weight_manual": null,
        "included": true,
        "routable": true,
        "reason_code": null,
        "credentials": [
          {
            "name": "ops-key",
            "credential_id": 42,
            "available": true,
            "reason_code": null,
            "weight": 50,
            "effective_weight": 50,
            "cooldown_until_ms": null
          }
        ]
      }
    ]
  }
}
```

#### 错误与注意事项

- `route/inspect` 的 `credentials[].name` 是管理员展示附加字段（凭据别名），不参与路由判定。
- 缺少/未知/保留协议、非法模型、`access_key_id=0` 返回 `400 VALIDATION_FAILED`；结构/未知字段/类型错误返回 `400 INVALID_JSON`。
- 访问密钥不存在返回 `404 NOT_FOUND`；不存在的分组/模型可能表现为 `routable=false` 与对应 `reason_code`。
- 仅返回解释信息，不执行实际请求或凭据 I/O。

## 10. `GET /api/settings`

#### 方法与路径

`GET /api/settings`

#### 权限 / 幂等 / 审计

- 仅管理员；只读，无幂等、无审计。AccessKey 返回 `403 FORBIDDEN`。

#### 路径与查询参数

无路径参数；handler 不解析查询串。

#### 请求体解析

无请求体。

#### 响应字段

响应头固定：`Cache-Control: no-store`、`Pragma: no-cache`、`Content-Language`（随请求语言）、`Vary: Accept-Language`。

`SettingsResponse`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `decision_routes` | array | 可作为决策调用的分组选项：`{ "group_id": uint, "group_name": string, "models": string[] }` |
| `audit_access_keys` | array | 请求审计可选访问密钥：`{ "id": uint, "name": string }` |
| `request_audit_preset` | object | 内置默认 `requestaudit.Config` 模板（用于界面恢复默认规则） |
| `auto_model_template` | object | 内置自动模型模板 `automodel.Entry`（`id="auto"`、`name="auto"`、`enabled=true`、`fallback="medium"`、`presets` 为 4 个内置等级） |
| `decision_models` | array | 可用作决策模型的模型名列表（来源于 Jev/Decisions 协议候选，去重排序） |
| `values` | object | 当前生效设置 `SettingsValuesResponse`（字段、默认值与校验见公共结构表） |
| `overrides` | string[] | 当前由数据库持久覆盖（存在 system_settings 行）的受支持键列表；包含 `request_redaction`、运行时设置键（含 `error_rules`）、`auto_model`、`jev`、`request_audit`；不包含 `proxy_config` |
| `read_only` | string[]，可选 | 仅当进程环境强制覆盖 `models_dev_auto_sync_enabled` 时存在，值为 `["models_dev_auto_sync_enabled"]` |

`proxy_config` 为 `outboundproxy.View`，其中 `reference_state` 仅在 `proxy_id` 引用托管代理时出现：`enabled`/`disabled`/`deleted`；`display_url` 对自定义代理脱敏密码。

#### 示例请求

```bash
curl -sS "http://127.0.0.1:3001/api/settings" \
  -H "Authorization: Bearer $AUTH_KEY"
```

#### 示例响应

以下为结构示例；`decision_routes`、`request_audit_preset.rules`、`request_audit.rules`、`auto_model_template.presets` 等较大数组在真实响应中会完整返回：

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "decision_routes": [],
    "audit_access_keys": [],
    "request_audit_preset": {
      "enabled": false,
      "access_key_ids": [],
      "rules": []
    },
    "auto_model_template": {
      "id": "auto",
      "name": "auto",
      "enabled": true,
      "fallback": "medium",
      "presets": []
    },
    "decision_models": [],
    "values": {
      "error_rules": [],
      "request_redaction": [],
      "jev": {
        "model": "",
        "group_id": 0,
        "timeout_seconds": 2
      },
      "request_audit": {
        "enabled": false,
        "access_key_ids": [],
        "rules": []
      },
      "auto_model": {
        "enabled": false,
        "model": "",
        "timeout_seconds": 2,
        "models": []
      },
      "first_byte_timeout": 120,
      "request_timeout": 600,
      "stream_idle_timeout": 300,
      "header_rules": {
        "set": {},
        "remove": []
      },
      "cors": {
        "enabled": false,
        "allowed_origins": [],
        "allowed_methods": ["GET", "POST", "PUT", "PATCH", "DELETE", "HEAD", "OPTIONS"],
        "allowed_headers": ["*"],
        "exposed_headers": [],
        "allow_credentials": false,
        "max_age": 600
      },
      "response_header_rules": {
        "set": {},
        "remove": []
      },
      "retry_count": 2,
      "route_strategy": "native_first",
      "blacklist_threshold": 3,
      "affinity_enabled": true,
      "codex_live_mode": "direct",
      "responses_websocket_enabled": true,
      "empty_response_retry": false,
      "global_concurrency_limit": 0,
      "default_access_key_concurrency_limit": 0,
      "default_group_concurrency_limit": 0,
      "affinity_ttl": 3600,
      "affinity_capacity": 10000,
      "validation_interval": 600,
      "request_log_retention_days": 7,
      "models_dev_auto_sync_enabled": true,
      "proxy_config": {
        "configured_mode": "inherit",
        "effective_mode": "direct",
        "effective_source": "default",
        "has_auth": false
      }
    },
    "overrides": []
  }
}
```

#### 错误与注意事项

- `revision` 为内部字段（`json:"-"`），不会出现在响应中。
- `models_dev_auto_sync_enabled` 若被环境变量（如进程配置 `MODELS_DEV_AUTO_SYNC` 覆盖）强制指定，会出现在 `read_only` 中且值为覆盖值。

## 11. `PUT /api/settings`

#### 方法与路径

`PUT /api/settings`

#### 权限 / 幂等 / 审计

- 仅管理员；不要求 `Idempotency-Key`；审计 `operation=settings_update`、`resource_type=settings`、`resource_locator=settings:global`。请求在同一配置事务中应用并发布快照，返回变更后的完整设置。

#### 路径与查询参数

无路径参数；handler 不解析查询串。

#### 请求体解析

严格 JSON，顶层**只允许一个键** `settings`，且其值必须是非 null 的 JSON 对象：

```json
{
  "settings": {
    "route_strategy": "weighted_mix",
    "retry_count": 3
  }
}
```

规则：

- 顶层必须是对象且恰好包含 `settings`；多键/缺键、`settings` 为 null/数组/标量、重复字段均返回 `400 INVALID_JSON`。
- `settings` 不能为空对象（`400 BAD_REQUEST`）。
- 每个子键必须是受支持设置键：
  - 运行时键（见公共结构表）：`error_rules`、`global_concurrency_limit`、`default_access_key_concurrency_limit`、`default_group_concurrency_limit`、`first_byte_timeout`、`request_timeout`、`stream_idle_timeout`、`header_rules`、`cors`、`response_header_rules`、`retry_count`、`route_strategy`、`blacklist_threshold`、`affinity_enabled`、`codex_live_mode`、`responses_websocket_enabled`、`empty_response_retry`、`affinity_ttl`、`affinity_capacity`、`validation_interval`、`request_log_retention_days`、`models_dev_auto_sync_enabled`；以及
  - 特殊键：`request_redaction`、`jev`、`request_audit`、`auto_model`、`proxy_config`。
  - 其他键（包括分组专用 `concurrency_limit`、`parameter_overrides`）返回 `400 VALIDATION_FAILED`。
- 值为 `null` 表示删除该键的持久覆盖（恢复默认值），对 `proxy_config` 等特殊键同样适用；`null` 不需要通过类型校验。
- 类型与校验：
  - 运行时键按公共结构表执行严格校验；数值接受 JSON 数字（不接受数字字符串），要求整数/整秒/范围合法；布尔要求 JSON bool；字符串要求精确枚举。
  - `request_redaction`：数组规则，经 `requestredact.Decode` + `Validate`；存在任何 `error` 时返回 `400 VALIDATION_FAILED`，`data` 为 `{ "request_redaction": [Issue...] }`；`warning`（如 `broad_pattern`）不阻止保存。
  - `jev`：对象，经 `jev.Decode`，未知字段拒绝；`timeout_seconds` 1..60，`model` 长度 <=255 且 trim 后相等。
  - `request_audit`：对象，经 `requestaudit.Decode`，未知字段拒绝；规则/数量/阈值/action 校验见公共结构表；当 `enabled=true` 时要求配置了可用共享 Jev 路由（否则状态编译失败并回滚该次写入；源码未将其映射为 `VALIDATION_FAILED`，HTTP 层会返回服务端错误）。
  - `auto_model`：对象，经 `automodel.Decode`；拒绝遗留 `provider`/`api_key`/`input_price`/`output_price` 字段。
  - `proxy_config`（键名 `proxy_config`，落在 `outboundproxy.SystemSettingKey`）：对象经 `outboundproxy.Decode`；`mode` 只接受 `direct` 或 `custom`（`inherit` 被拒绝；`environment` 无效）；`custom` 必须提供 `url`（满足代理 URL 规则）或 `proxy_id`（>0，且不得同时提供）；基于 `url` 的配置会被规范化并自动转为托管代理引用（密文存储），密码不落明文；保存后 `values.proxy_config` 返回脱敏视图。
- 若进程级 `models_dev_auto_sync_enabled` 覆盖生效，请求中包含该键（无论值或 null）返回 `400 VALIDATION_FAILED`。
- `request_redaction`、`jev`、`request_audit`、`auto_model` 以加密密文持久化；`proxy_config` 也加密存储。
- 更新成功后发布新快照并返回完整 `SettingsResponse`（与 `GET /api/settings` 相同结构）。校验/写入失败不改变配置与快照。

#### 响应字段

完整 `SettingsResponse`，字段同 `GET /api/settings`；响应头同样为 `no-store`/`no-cache`/`Content-Language`/`Vary`。

#### 示例请求

```bash
curl -sS -X PUT "http://127.0.0.1:3001/api/settings" \
  -H "Authorization: Bearer $AUTH_KEY" \
  -H "Content-Type: application/json" \
  -d '{"settings":{"route_strategy":"weighted_mix","request_timeout":900,"retry_count":3}}'
```

请求体：

```json
{
  "settings": {
    "route_strategy": "weighted_mix",
    "request_timeout": 900,
    "retry_count": 3
  }
}
```

#### 示例响应

以下仍为结构示例（数组内容裁剪）；响应为更新后的完整设置：

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "decision_routes": [],
    "audit_access_keys": [],
    "request_audit_preset": {
      "enabled": false,
      "access_key_ids": [],
      "rules": []
    },
    "auto_model_template": {
      "id": "auto",
      "name": "auto",
      "enabled": true,
      "fallback": "medium",
      "presets": []
    },
    "decision_models": [],
    "values": {
      "error_rules": [],
      "request_redaction": [],
      "jev": {
        "model": "",
        "group_id": 0,
        "timeout_seconds": 2
      },
      "request_audit": {
        "enabled": false,
        "access_key_ids": [],
        "rules": []
      },
      "auto_model": {
        "enabled": false,
        "model": "",
        "timeout_seconds": 2,
        "models": []
      },
      "first_byte_timeout": 120,
      "request_timeout": 900,
      "stream_idle_timeout": 300,
      "header_rules": {
        "set": {},
        "remove": []
      },
      "cors": {
        "enabled": false,
        "allowed_origins": [],
        "allowed_methods": ["GET", "POST", "PUT", "PATCH", "DELETE", "HEAD", "OPTIONS"],
        "allowed_headers": ["*"],
        "exposed_headers": [],
        "allow_credentials": false,
        "max_age": 600
      },
      "response_header_rules": {
        "set": {},
        "remove": []
      },
      "retry_count": 3,
      "route_strategy": "weighted_mix",
      "blacklist_threshold": 3,
      "affinity_enabled": true,
      "codex_live_mode": "direct",
      "responses_websocket_enabled": true,
      "empty_response_retry": false,
      "global_concurrency_limit": 0,
      "default_access_key_concurrency_limit": 0,
      "default_group_concurrency_limit": 0,
      "affinity_ttl": 3600,
      "affinity_capacity": 10000,
      "validation_interval": 600,
      "request_log_retention_days": 7,
      "models_dev_auto_sync_enabled": true,
      "proxy_config": {
        "configured_mode": "inherit",
        "effective_mode": "direct",
        "effective_source": "default",
        "has_auth": false
      }
    },
    "overrides": ["request_timeout", "retry_count", "route_strategy"]
  }
}
```

#### 错误与注意事项

- 非法单键/类型/未知字段返回 `400 INVALID_JSON` 或 `400 VALIDATION_FAILED`，不会产生部分更新；事务失败返回 `500`。
- 持久化覆盖为空时 `overrides` 不含该键（发送 `null` 删除覆盖后恢复默认值）。
- `proxy_config` 的 `custom+url` 会自动生成/复用托管代理并由 `proxy_id` 引用；`null` 清除全局代理设置。
- `request_redaction` 的过宽规则仅产生 warning，可保存；真正非法正则会带 `data.request_redaction` 返回验证错误。

## 12. `POST /api/settings/request-redaction/validate`

#### 方法与路径

`POST /api/settings/request-redaction/validate`

#### 权限 / 幂等 / 审计

- 仅管理员；只读校验，无幂等、无审计、不修改设置/快照。

#### 路径与查询参数

无路径参数；不解析查询串。

#### 请求体解析

严格 JSON：

| 字段 | 类型 | 约束 |
| --- | --- | --- |
| `rules` | array | `requestredact.Rule[]`：`{ "pattern": string, "replacement": string, "mode"?: "replace"\|"encrypt" }`；未知字段拒绝；缺失/`null` 等价空数组 |

规则校验（`requestredact.Validate`）：

- 规则总数 `<= 64`；否则返回单项 `{ "index": -1, "error": "too_many_rules" }`。
- 序列化总大小 `<= 32 KiB`；否则 `configuration_too_large`（`index=-1`）。
- 每条规则：
  - `mode` 为空或 `replace`/`encrypt`，否则 `error="invalid_mode"`。
  - `pattern` 非空，否则 `empty_pattern`。
  - `pattern`/`replacement` 为合法 UTF-8 且各自 `<= 4096` 字节，否则 `invalid_length`。
  - Go `regexp.Compile(pattern)` 失败：`error` 为 syntax 错误码（如 `missing closing ]`），能解析为 `syntax.Error` 时用其 Code，否则 `invalid_pattern`。
  - 过宽规则（无错误时）：`pattern` 匹配空串，或对三个示例样本合计覆盖至少 2 个样本的 80% 字符时产生 `warning="broad_pattern"`（仅告警，不阻止保存）。

#### 响应字段

`data` 为 `requestredact.Issue[]`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `index` | int | 规则下标（0 起）；全局错误为 -1 |
| `error` | string，可选 | 阻断保存的错误原因 |
| `warning` | string，可选 | 告警（`broad_pattern`） |

无问题时返回 `[]`。

#### 示例请求

```bash
curl -sS -X POST "http://127.0.0.1:3001/api/settings/request-redaction/validate" \
  -H "Authorization: Bearer $AUTH_KEY" \
  -H "Content-Type: application/json" \
  -d '{"rules":[{"pattern":"[","replacement":""},{"pattern":".*","replacement":"[ALL]"}]}'
```

请求体：

```json
{
  "rules": [
    {
      "pattern": "[",
      "replacement": ""
    },
    {
      "pattern": ".*",
      "replacement": "[ALL]"
    }
  ]
}
```

#### 示例响应

```json
{
  "code": 0,
  "message": "Success",
  "data": [
    {
      "index": 0,
      "error": "missing closing ]"
    },
    {
      "index": 1,
      "warning": "broad_pattern"
    }
  ]
}
```

#### 错误与注意事项

- 该接口只返回校验问题，不返回规则本身；错误不回显可能含秘密的表达式内容。
- 请求结构非法（未知字段、重复字段、类型错误）返回 `400 INVALID_JSON`；超过 32 MiB 返回 `413 REQUEST_TOO_LARGE`。
- 验证使用 Go 正则语法（RE2），与前端可能存在语法差异。

## 13. `POST /api/settings/request-redaction/preview`

#### 方法与路径

`POST /api/settings/request-redaction/preview`

#### 权限 / 幂等 / 审计

- 仅管理员；只读预览（不创建密文、不写入日志/设置），无幂等、无审计；响应头 `Cache-Control: no-store`。

#### 路径与查询参数

无路径参数；不解析查询串。

#### 请求体解析

严格 JSON，**独立的 1 MiB body 上限**（`Content-Length > 1 MiB` 直接 `413 REQUEST_TOO_LARGE`；未知长度读取超过 1 MiB 也返回 `413`）：

| 字段 | 类型 | 约束 |
| --- | --- | --- |
| `rules` | array | 必填且不能为 null；`Rule[]`（同上；可为 `[]`） |
| `text` | string | 必填且不能为 null；合法 UTF-8，字节数 `<= 64 KiB`；可为空串 |

在绑定后校验：`rules` 为 null 或 `text` 为 null 返回 `400 VALIDATION_FAILED`；未知字段/规则未知字段/重复字段返回 `400 INVALID_JSON`。

- `rules` 通过 `requestredact.Compile` 校验（任何 `error` 即失败），失败返回 `400 VALIDATION_FAILED`，`data` 为 `{ "request_redaction": [Issue...] }`。
- `text` 校验：非合法 UTF-8 或超过 64 KiB 返回 `400 VALIDATION_FAILED`，`data` 为 `{ "preview": "invalid_text" }`；匹配数超过 200 返回 `400 VALIDATION_FAILED`，`data` 为 `{ "preview": "too_many_matches" }`。
- 预览规则：按规则顺序在所有规则上查找非零长度匹配并合并重叠区间（保留最早规则优先级）；替换文本按字面展示不再次匹配；`encrypt` 模式不下发 `replacement`；JSON 文本按普通文本处理，不解析结构。

#### 响应字段

`requestredact.Preview`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `match_count` | int | 合并后的匹配段数（0..200） |
| `segments` | array | 按原文顺序的分段：`{ "kind": "text"\|"match", "text": string, "rule_index"?: int, "mode"?: "replace"\|"encrypt", "replacement"?: string }` |

`text` 段只有 `kind/text`；`match` 段包含 `rule_index`、`mode`（空 mode 规范化为 `replace`）以及仅 replace 模式提供的 `replacement`（可为空串）。

#### 示例请求

```bash
curl -sS -X POST "http://127.0.0.1:3001/api/settings/request-redaction/preview" \
  -H "Authorization: Bearer $AUTH_KEY" \
  -H "Content-Type: application/json" \
  -d '{"rules":[{"pattern":"private","replacement":"[REDACTED]"},{"pattern":"secret[0-9]+","mode":"encrypt"}],"text":"private value and secret42"}'
```

请求体：

```json
{
  "rules": [
    {
      "pattern": "private",
      "replacement": "[REDACTED]"
    },
    {
      "pattern": "secret[0-9]+",
      "mode": "encrypt"
    }
  ],
  "text": "private value and secret42"
}
```

#### 示例响应

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "match_count": 2,
    "segments": [
      {
        "kind": "match",
        "text": "private",
        "rule_index": 0,
        "mode": "replace",
        "replacement": "[REDACTED]"
      },
      {
        "kind": "text",
        "text": " value and "
      },
      {
        "kind": "match",
        "text": "secret42",
        "rule_index": 1,
        "mode": "encrypt"
      }
    ]
  }
}
```

#### 错误与注意事项

- 空文本 + 空规则返回 `{"match_count":0,"segments":[]}`。
- 零长度匹配（如 `^|$`）不产生 match 段，`match_count=0`，整段作为 `text`。
- 超时/取消只影响本请求；不会改变配置或日志。

## 14. `GET /api/system/info`

#### 方法与路径

`GET /api/system/info`

#### 权限 / 幂等 / 审计

- 仅管理员；只读，无幂等、无审计。AccessKey 返回 `403 FORBIDDEN`。

#### 路径与查询参数

无路径参数；handler 不解析查询串。

#### 请求体解析

无请求体。

#### 响应字段

`systemInfoResponse`（仅安全元数据，不包含任何密钥/DSN 值）：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `version` | string | 版本 |
| `deployment` | object | `{ "instance_mode": "single", "database": "sqlite"\|"mysql"\|"postgres", "distribution": "single_binary" }` |
| `data_dir` | string | 数据目录路径 |
| `auth_key` | object | `{ "source": "environment"\|"key_file", "path": string\|null }`；仅 `key_file` 时返回路径，环境变量来源为 null |
| `encryption` | object | `{ "enabled": true, "source": "environment"\|"key_file", "path": string\|null }` |

#### 示例请求

```bash
curl -sS "http://127.0.0.1:3001/api/system/info" \
  -H "Authorization: Bearer $AUTH_KEY"
```

#### 示例响应

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "version": "2.0.0",
    "deployment": {
      "instance_mode": "single",
      "database": "sqlite",
      "distribution": "single_binary"
    },
    "data_dir": "./data",
    "auth_key": {
      "source": "key_file",
      "path": "data/auth.key"
    },
    "encryption": {
      "enabled": true,
      "source": "environment",
      "path": null
    }
  }
}
```

#### 错误与注意事项

- 响应刻意省略数据库 DSN、认证密钥值、加密密钥值与外部数据库来源等敏感信息。
- 部署模式固定为单实例单二进制投影（当前实现）。

## 15. `GET /api/system/update`

#### 方法与路径

`GET /api/system/update`

#### 权限 / 幂等 / 审计

- 仅管理员；只读（按需检查远程发布，可能访问外部 GitHub Release API），无幂等、无审计。AccessKey 返回 `403 FORBIDDEN`。

#### 路径与查询参数

无路径参数。查询串仅允许空或单个 `force` 参数：

| 参数 | 类型 | 默认 | 约束 |
| --- | --- | --- | --- |
| `force` | bool | `false` | 仅允许出现一次且为唯一查询键；使用 Go `strconv.ParseBool` 解析（接受 `true`/`false` 及 `1`/`0`、`t`/`f`、`TRUE`/`FALSE` 等 Go 布尔拼写）；裸 `?`、其他键、重复 `force`、空值返回 `400 BAD_REQUEST` |

#### 请求体解析

无请求体。

#### 响应字段

`systemUpdateResponse`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `update` | object / null | 有可用更新时为 `{ "version": string, "release_url": string, "published_at_ms": int64 }`；无更新为 `null` |

#### 示例请求

```bash
curl -sS "http://127.0.0.1:3001/api/system/update?force=true" \
  -H "Authorization: Bearer $AUTH_KEY"
```

#### 示例响应

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "update": {
      "version": "v2.0.0",
      "release_url": "https://github.com/example/gpt-load/releases/tag/v2.0.0",
      "published_at_ms": 1760000000000
    }
  }
}
```

无更新：

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "update": null
  }
}
```

#### 错误与注意事项

- 查询参数校验失败在发起远程检查前返回 `400 BAD_REQUEST`。
- 远程发布检查失败/超时返回 `502 BAD_GATEWAY`，不暴露上游错误细节；服务未配置更新检查器返回 `500 INTERNAL_SERVER_ERROR`。
- 该接口只报告更新信息，不执行下载/替换；自动更新由 CLI/服务进程机制另行处理。

## 16. `GET /api/modern/groups`

#### 方法与路径

`GET /api/modern/groups`

#### 权限 / 幂等 / 审计

- 仅管理员；只读，无幂等、无审计。AccessKey 返回 `403 FORBIDDEN`。响应头 `Cache-Control: no-store`。

#### 路径与查询参数

无路径参数；查询串必须为空（`RawQuery != "" || ForceQuery` 返回 `400 BAD_REQUEST`）。

#### 请求体解析

无请求体。

#### 响应字段

`ModernGroupsResponse`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `auto_models` | string[] | 已启用 auto model 条目的模型名列表（`autoModelNames()`） |
| `observed_at_ms` | int64 | 观察时间 |
| `items` | array | 全部分组（无分页、包含停用分组）的 `ModernGroupItem[]` |

`ModernGroupItem`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `priority` | int32 | 分组优先级 |
| `concurrency` | object | `{ "current", "limit" }` 分组并发 |
| `id` / `name` | uint / string | 分组标识 |
| `channel_id` / `channel_name` / `channel_mark` / `channel_icon` | string | 渠道展示元数据 |
| `connection_type` | string | `api_key` 或 `subscription` |
| `endpoint` | string | 分组参数 `base_url`；为空时回退渠道 `default_base_url`；仍为空则 `""` |
| `enabled` | bool | 是否启用 |
| `availability` | string | `paused`（分组停用）、`no_credentials`（无凭据）、`no_models`（非 Codex 且无模型）、`unavailable`（无可用凭据）、`limited`（部分凭据可用或有模型冷却）、`ready` |
| `weight` | int | 配置权重（未设置为 50，可 0） |
| `price_multiplier` | string | 价格倍率规范十进制字符串 |
| `model_count` | int64 | 模型数量 |
| `model_names` | string[] | 模型外部名称列表（alias 非空取 alias，否则 id；按模型存储顺序） |
| `credentials` | object | `GroupCollectionCredentialCounts`：`{ "model_cooldown", "total", "available", "cooldown", "blacklisted", "disabled" }` |
| `last_active_hour_ms` | int64 / null | 最近有请求的 UTC 小时桶起始毫秒；无活动为 null |
| `last_active_hour_requests` | int64 | 最近活跃小时的请求数 |

#### 示例请求

```bash
curl -sS "http://127.0.0.1:3001/api/modern/groups" \
  -H "Authorization: Bearer $AUTH_KEY"
```

#### 示例响应

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "auto_models": ["auto"],
    "observed_at_ms": 1760000000000,
    "items": [
      {
        "priority": 100,
        "concurrency": {
          "current": 1,
          "limit": 20
        },
        "id": 7,
        "name": "primary",
        "channel_id": "openai",
        "channel_name": "OpenAI",
        "channel_mark": "OA",
        "channel_icon": "openai",
        "connection_type": "api_key",
        "endpoint": "https://api.openai.com",
        "enabled": true,
        "availability": "ready",
        "weight": 50,
        "price_multiplier": "1",
        "model_count": 2,
        "model_names": ["gpt-5", "gpt-5-mini"],
        "credentials": {
          "model_cooldown": 0,
          "total": 4,
          "available": 4,
          "cooldown": 0,
          "blacklisted": 0,
          "disabled": 0
        },
        "last_active_hour_ms": 1759996800000,
        "last_active_hour_requests": 9
      }
    ]
  }
}
```

#### 错误与注意事项

- 该视图面向现代工作区，**不提供分页**，按分组 ID 升序返回全部组；经典 `/api/groups` 的分页与字段契约不受影响。
- 查询参数（含裸 `?`）返回 `400 BAD_REQUEST`；分组/渠道读取不一致返回 `500`。

## 17. `GET /api/modern/access-keys`

#### 方法与路径

`GET /api/modern/access-keys`

#### 权限 / 幂等 / 审计

- 仅管理员；只读，无幂等、无审计。AccessKey 调用返回 `403 FORBIDDEN`（该路径不在 AccessKey 白名单中）。

#### 路径与查询参数

无路径参数。查询参数与经典 `/api/access-keys` 使用同一严格解析器（`parseAccessKeyCollectionQuery`），仅多允许 `sort=rpm_peak_desc`（经典接口会拒绝该排序并返回 `400 BAD_REQUEST`）：

| 参数 | 类型 | 默认 | 约束/语义 |
| --- | --- | --- | --- |
| `q` | string | 空 | 去空白后 rune 数 `<= 200`；大小写不敏感匹配 `name` 或 `masked_key` |
| `status` | string | 不过滤 | `active` 或 `disabled` |
| `group_id` | uint | 不过滤 | 规范十进制正整数；密钥未设置分组过滤时视为可访问所选分组；设置了分组过滤时仅匹配包含该组 ID 的密钥 |
| `expiry` | string | 不过滤 | `never`（无过期时间）、`active`（有且未过期）、`expired`（已过期） |
| `page` | int | `1` | 正整数（无前导零） |
| `page_size` | int | `20` | 正整数、`<= 100` |
| `sort` | string | 默认（更新时间降序、ID 降序） | `updated_desc`、`cost_desc`、`expires_asc`、`rpm_peak_desc` |

查询解析失败（未知键、重复键、非法枚举/数值、裸 `?`）返回 `400 BAD_REQUEST`。

排序语义（过滤后、分页前）：

- `cost_desc`：按固定 7 天对齐窗口的预估成本降序，再按更新时间降序、ID 降序。
- `expires_asc`：无过期时间排最后；有值按到期时间升序，再按更新时间降序、ID 降序。
- `rpm_peak_desc`：按过去 1 小时峰值 RPM 降序（无数据排最后，观测到的 0 排在无数据之前），再按更新时间降序、ID 降序。
- 其他/默认：更新时间降序、ID 降序。

用量窗口固定：以观察时刻对齐到 6 小时桶并取 28 个桶（7 天），响应 `usage_window` 返回精确 `from_ms`/`to_ms`；每个条目的 `usage` 是该窗口内聚合。

#### 请求体解析

无请求体。

#### 响应字段

响应为 `AccessKeyCollectionResponse` + 覆盖后的 `items`（`ModernAccessKeyCollectionItem[]`）：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `usage_window` | object | `{ "observed_at_ms", "range": "7d", "from_ms", "to_ms" }` |
| `summary` | object | `{ "total", "active", "disabled" }`，基于**全部**密钥（过滤前） |
| `items` | array | 当前页 `ModernAccessKeyCollectionItem[]` |
| `pagination` | object | `{ "page", "page_size", "total_items", "total_pages" }`（`total_items` 为过滤后总数） |

`ModernAccessKeyCollectionItem` = `AccessKeyCollectionItem`（`AccessKeyMetadata` + `usage?` + `last_request_at_ms` + `expired`）+：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `rpm_peak_hour` | int64，可选 | 过去 1 小时峰值 RPM；窗口内无分钟记录或查询失败时省略（仅当统计源返回该 ID 的峰值时出现） |

#### 示例请求

```bash
curl -sS "http://127.0.0.1:3001/api/modern/access-keys?sort=rpm_peak_desc&page=1&page_size=20" \
  -H "Authorization: Bearer $AUTH_KEY"
```

#### 示例响应

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "usage_window": {
      "observed_at_ms": 1760000000000,
      "range": "7d",
      "from_ms": 1759406400000,
      "to_ms": 1760011200000
    },
    "summary": {
      "total": 1,
      "active": 1,
      "disabled": 0
    },
    "items": [
      {
        "id": 1,
        "name": "ops",
        "masked_key": "sk-gl-****ab12",
        "status": "active",
        "filters": {
          "groups": [],
          "protocols": [],
          "models": [],
          "allowed_cidrs": []
        },
        "concurrency_limit": null,
        "concurrency": {
          "current": 0,
          "limit": 20
        },
        "price_multiplier": "1",
        "rpm_limit": 60,
        "cost_limit_rules": [],
        "expires_at_ms": null,
        "created_at_ms": 1759000000000,
        "updated_at_ms": 1759500000000,
        "record_request_body": false,
        "usage": {
          "request_count": 120,
          "total_tokens": 3000,
          "estimated_cost_nano_usd": "1800000000"
        },
        "last_request_at_ms": 1760000000000,
        "expired": false,
        "rpm_peak_hour": 40
      }
    ],
    "pagination": {
      "page": 1,
      "page_size": 20,
      "total_items": 1,
      "total_pages": 1
    }
  }
}
```

#### 错误与注意事项

- 经典 `/api/access-keys` 拒绝 `sort=rpm_peak_desc`；该现代投影额外返回 `rpm_peak_hour`，经典接口不返回该字段。
- `summary` 统计全部密钥，不受 `q`/`status`/`group_id`/`expiry` 过滤影响；`pagination.total_items` 为过滤后结果数。

## 18. `GET /api/modern/groups/usage`

#### 方法与路径

`GET /api/modern/groups/usage`

#### 权限 / 幂等 / 审计

- 仅管理员；只读，无幂等、无审计。AccessKey 返回 `403 FORBIDDEN`。响应头 `Cache-Control: no-store`。

#### 路径与查询参数

无路径参数。查询串必须**恰好**包含一个参数 `group_ids`（其余键、重复键、空查询均 `400 BAD_REQUEST`）：

| 参数 | 类型 | 约束 |
| --- | --- | --- |
| `group_ids` | string | 逗号分隔的规范正整数 ID 列表；元素不可重复、不可为 0、不可有前导零/符号；数量 `1..100` |

非法查询（缺失、空值、重复 ID、非法 ID、超过 100 个、附加其他参数如 `from_ms`）返回 `400 BAD_REQUEST`。不要求分组存在：不存在的 ID 返回零聚合。

固定窗口：`from_ms = max(0, observed_at_ms - 86400000)`，`to_ms = observed_at_ms`，`observed_at_ms` 为服务端当前时间；不按小时对齐，取精确滚动 24 小时。

#### 请求体解析

无请求体。

#### 响应字段

`modernGroupUsageResponse`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `from_ms` / `to_ms` / `observed_at_ms` | int64 | 窗口与观察时间 |
| `data_complete` | bool | 边界明细是否完整覆盖窗口（窗口对齐到整小时或请求日志明细仍保留窗口起点时为 true，否则 false 表示边界数据可能不完整） |
| `collection_health` | object | `{ "scope": "current_process", "dropped_total", "write_failure_total", "last_write_failure_at_ms" }` |
| `items` | array | 与输入 `group_ids` 顺序一致的 `modernGroupUsageItem[]`：`{ "group_id": uint, ...usageAggregateResponse 字段 }` |

#### 示例请求

```bash
curl -sS "http://127.0.0.1:3001/api/modern/groups/usage?group_ids=7,8" \
  -H "Authorization: Bearer $AUTH_KEY"
```

#### 示例响应

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "from_ms": 1759913600000,
    "to_ms": 1760000000000,
    "observed_at_ms": 1760000000000,
    "data_complete": true,
    "collection_health": {
      "scope": "current_process",
      "dropped_total": 0,
      "write_failure_total": 0,
      "last_write_failure_at_ms": null
    },
    "items": [
      {
        "group_id": 7,
        "request_count": 27,
        "success_count": 27,
        "failure_count": 0,
        "uncached_input_tokens": 27,
        "cache_read_tokens": 0,
        "cache_write_5m_tokens": 0,
        "cache_write_1h_tokens": 0,
        "cache_write_unknown_tokens": 0,
        "output_tokens": 0,
        "total_tokens": 27,
        "estimated_cost_nano_usd": "18900000",
        "usage_missing_count": 0,
        "partial_count": 0,
        "unpriced_request_count": 0,
        "pricing_partial_count": 0
      },
      {
        "group_id": 8,
        "request_count": 0,
        "success_count": 0,
        "failure_count": 0,
        "uncached_input_tokens": 0,
        "cache_read_tokens": 0,
        "cache_write_5m_tokens": 0,
        "cache_write_1h_tokens": 0,
        "cache_write_unknown_tokens": 0,
        "output_tokens": 0,
        "total_tokens": 0,
        "estimated_cost_nano_usd": "0",
        "usage_missing_count": 0,
        "partial_count": 0,
        "unpriced_request_count": 0,
        "pricing_partial_count": 0
      }
    ]
  }
}
```

#### 错误与注意事项

- 不存在的分组 ID 不报错，返回全零聚合。
- 该接口只汇总分组维度用量，不返回趋势序列、分布或排行榜。
- 查询参数严格，`group_ids` 为空或多参数返回 `400 BAD_REQUEST`。

## 19. `GET /api/modern/credentials/options`

#### 方法与路径

`GET /api/modern/credentials/options`

#### 权限 / 幂等 / 审计

- 仅管理员；只读，无幂等、无审计。AccessKey 返回 `403 FORBIDDEN`。响应头 `Cache-Control: no-store`。

#### 路径与查询参数

无路径参数；查询串必须为空（`RawQuery != "" || ForceQuery` 返回 `400 BAD_REQUEST`）。

#### 请求体解析

无请求体。

#### 响应字段

响应 `{ "items": ModernCredentialOption[] }`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `key` | string | 64 位小写十六进制稳定身份键，按 `channel_id + connection_type + 当前真实身份` 哈希；用于现代凭据列表 `credential_key` 过滤 |
| `channel_id` | string | 渠道 ID |
| `connection_type` | string | `api_key` 或 `subscription` |
| `label` | string | 展示标签：API Key 为掩码；订阅账号为完整邮箱，缺省回退邮箱掩码/分组名 |
| `names` | string[]，可选 | 该身份下出现过的非空凭据名称去重列表（按行顺序） |
| `group_ids` | uint[] | 该身份出现的分组 ID 去重列表 |

按当前解析出的真实身份去重（订阅账号使用 driver 解析身份；API Key 使用凭据指纹），不按持久化 ID 或历史身份指纹拆分；同一账号跨多个分组只出现一次并聚合 `group_ids`。结果按首次出现（凭据 ID 升序）排列。`names` 为空时省略。响应不包含明文凭据或记录 ID。

#### 示例请求

```bash
curl -sS "http://127.0.0.1:3001/api/modern/credentials/options" \
  -H "Authorization: Bearer $AUTH_KEY"
```

#### 示例响应

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "items": [
      {
        "names": ["ops-account"],
        "connection_type": "subscription",
        "key": "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
        "channel_id": "codex",
        "label": "ops@example.com",
        "group_ids": [7, 9]
      },
      {
        "connection_type": "api_key",
        "key": "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210",
        "channel_id": "openai",
        "label": "sk-****abcd",
        "group_ids": [7]
      }
    ]
  }
}
```

#### 错误与注意事项

- 查询参数（含裸 `?`）返回 `400 BAD_REQUEST`；凭据解析/快照不一致返回 `500`。
- 标签可能包含订阅邮箱（管理面明示行为），不返回 API Key 明文。

## 20. `GET /api/modern/groups/:group_id/credentials`

#### 方法与路径

`GET /api/modern/groups/:group_id/credentials`

#### 权限 / 幂等 / 审计

- 仅管理员；只读，无幂等、无审计。AccessKey 返回 `403 FORBIDDEN`。

#### 路径与查询参数

| 参数 | 位置 | 约束 |
| --- | --- | --- |
| `group_id` | path | 非 0 正整数（`strconv.ParseUint(..., 10, IntSize)`），非法 `400 BAD_REQUEST`；不存在 `404 NOT_FOUND` |

查询参数由 `parseModernCredentialQuery` 严格解析：仅允许下列键且各最多一次；未知键、重复键、非法枚举返回 `400 BAD_REQUEST`：

| 参数 | 类型 | 默认 | 约束/语义 |
| --- | --- | --- | --- |
| `q` | string | 空 | 去空白后匹配 `name`、`mask`、`account.email`（大小写不敏感子串） |
| `status` | string | 不过滤 | 精确匹配 `effective_status`：`available`/`cooldown`/`blacklisted`/`disabled` |
| `page` | int | `1` | 十进制正整数 |
| `page_size` | int | `50` | 只能为 `20`、`50` 或 `100` |
| `sort` | string | `priority` | `priority`、`newest`、`oldest`、`name`、`weight_desc`、`weight_asc`、`failures`、`rpm_peak_desc` |
| `proxy` | string | 不过滤 | 匹配 `proxy.configured_mode`：`inherit`、`direct`、`custom` |
| `reset` | string | 不过滤 | 基于观测快照 `reset_credits_available`：`available`（>0）、`none`（==0）、`unknown`（字段为 null/无观测） |
| `credential_key` | string | 不过滤 | 必须为 64 位小写十六进制；精确匹配当前身份键（来自 `/api/modern/credentials/options` 或首页 `credential_key`） |

过滤与排序均在分页前执行；`summary` 统计整个分组的全部凭据（过滤前）。默认 `sort=priority` 按状态桶顺序 `blacklisted`、`cooldown`、`available`、`disabled`，再按凭据 ID 升序；其他排序按对应字段并最终按 ID 升序（`newest`/`oldest` 比较 `created_at_ms`；`name` 比较名称→邮箱→掩码小写；`weight_desc`/`weight_asc` 比较配置权重；`failures` 比较 `recent_failure_count` 降序；`rpm_peak_desc` 按峰值降序、无数据最后）。现代列表会为订阅凭据查询 1 小时 RPM 峰值并补充凭据活动信息（`last_used_at_ms`、`last_failure_summary`、`daily_usage`）。

#### 请求体解析

无请求体。

#### 响应字段

响应为嵌入 `CredentialCollectionResponse` 且 `items` 为 `ModernCredentialItem[]`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `observed_at_ms` | int64 | 观察时间 |
| `stats_window_seconds` | int64 | 固定 `300` |
| `summary` | object | `{ "total", "available", "cooldown", "blacklisted", "disabled" }`（整组，过滤前） |
| `items` | array | 当前页 `ModernCredentialItem[]`（字段见“凭据条目与观测”；包含 `weight_manual` 与 `rpm_peak_hour?`） |
| `pagination` | object | `{ "page", "page_size", "total_items", "total_pages" }`（过滤后） |

#### 示例请求

```bash
curl -sS "http://127.0.0.1:3001/api/modern/groups/7/credentials?sort=rpm_peak_desc&proxy=inherit&page=1&page_size=50" \
  -H "Authorization: Bearer $AUTH_KEY"
```

#### 示例响应

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "observed_at_ms": 1760000000000,
    "stats_window_seconds": 300,
    "summary": {
      "total": 2,
      "available": 1,
      "cooldown": 1,
      "blacklisted": 0,
      "disabled": 0
    },
    "items": [
      {
        "name": "ops-key",
        "model_cooldowns": [],
        "credential_id": 42,
        "connection_type": "api_key",
        "secret_version": 1,
        "mask": "sk-****abcd",
        "account": {},
        "auth_state": "ready",
        "configured_status": "active",
        "effective_status": "available",
        "weight": 50,
        "weight_manual": null,
        "rpm_peak_hour": 40,
        "recent_success_count": 12,
        "recent_failure_count": 0,
        "consecutive_failure_count": 0,
        "last_failure_category": "ambiguous",
        "last_failure_summary": "",
        "last_status_code": null,
        "cooldown_until_ms": null,
        "last_used_at_ms": 1760000000000,
        "daily_usage": {
          "window_seconds": 86400,
          "success_count": 12,
          "failure_count": 0,
          "data_complete": true
        },
        "recovery": {
          "mode": "none",
          "automatic": false,
          "at_ms": null
        },
        "proxy": {
          "configured_mode": "inherit",
          "effective_mode": "direct",
          "effective_source": "default",
          "has_auth": false
        }
      }
    ],
    "pagination": {
      "page": 1,
      "page_size": 50,
      "total_items": 2,
      "total_pages": 1
    }
  }
}
```

#### 错误与注意事项

- 经典接口 `/api/groups/:group_id/credentials` 只接受 `q`/`status`/`page`/`page_size`；携带 `sort`/`proxy`/`reset`/`credential_key` 返回 `400 BAD_REQUEST`。
- `credential_key` 非 64 位小写十六进制、重复或为空串返回 `400 BAD_REQUEST`。
- 过滤/排序在分页前生效；`summary` 不受过滤影响。
- 分组不存在返回 `404 NOT_FOUND`；数据库/快照不一致返回 `500`。

## 21. `GET /api/modern/groups/:group_id/credentials/:credential_id`

#### 方法与路径

`GET /api/modern/groups/:group_id/credentials/:credential_id`

#### 权限 / 幂等 / 审计

- 仅管理员；只读，无幂等、无审计。AccessKey 返回 `403 FORBIDDEN`。

#### 路径与查询参数

| 参数 | 位置 | 约束 |
| --- | --- | --- |
| `group_id` | path | 非 0 正整数，非法 `400 BAD_REQUEST` |
| `credential_id` | path | 非 0 正整数，非法 `400 BAD_REQUEST` |

handler 不解析查询串。

#### 请求体解析

无请求体。

#### 响应字段

`{ "credential": ModernCredentialItem, "observation": CredentialObservationResponse }`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `credential` | object | `ModernCredentialItem`（`CredentialItemResponse` 字段 + `weight_manual` + `rpm_peak_hour?`）。详情会补充凭据活动（`last_used_at_ms`、`last_failure_summary`、`daily_usage`）；API Key 组同样补充活动统计。详情不查询 RPM 峰值，因此 `rpm_peak_hour` 通常省略 |
| `observation` | object | `CredentialObservationResponse`（字段见公共结构）；非订阅/无观测/身份不匹配时为 `{ "state": "unavailable", ... }` 形式；缺失快照时为 `snapshot: null` 且其余字段为零值/缺省。快照中的额度窗口会补齐 `observed_usage`（基于窗口时间范围的用量与参考成本） |

`credential.observation` 内仍保留订阅凭据的观测投影（与顶层 `observation` 同源；API Key 省略）。

#### 示例请求

```bash
curl -sS "http://127.0.0.1:3001/api/modern/groups/7/credentials/42" \
  -H "Authorization: Bearer $AUTH_KEY"
```

#### 示例响应

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "credential": {
      "name": "ops-account",
      "model_cooldowns": [],
      "credential_id": 42,
      "connection_type": "subscription",
      "secret_version": 1,
      "mask": "o***s@example.com",
      "account": {
        "email": "ops@example.com",
        "email_mask": "o***s@example.com",
        "expires_at_ms": 1830000000000,
        "last_refresh_at_ms": 1760000000000
      },
      "auth_state": "ready",
      "observation": {
        "state": "fresh",
        "snapshot": {
          "plan_summary": {
            "name": "Pro",
            "level": "standard"
          },
          "quota_windows": [
            {
              "id": "primary",
              "label": "5h",
              "scope": "account",
              "unit": "percent",
              "used": 20,
              "limit": 100,
              "remaining": 80,
              "utilization": 0.2,
              "reset_at_ms": 1760000600000,
              "window_seconds": 18000,
              "state": "available",
              "is_primary": true
            }
          ],
          "reset_credits_available": 1,
          "reset_credits": [
            {
              "expires_at_ms": 1760086400000
            }
          ]
        },
        "observation_version": 3,
        "observed_at_ms": 1760000000000,
        "last_attempt_at_ms": 1760000000000
      },
      "configured_status": "active",
      "effective_status": "available",
      "weight": 50,
      "weight_manual": null,
      "recent_success_count": 12,
      "recent_failure_count": 0,
      "consecutive_failure_count": 0,
      "last_failure_category": "ambiguous",
      "last_failure_summary": "",
      "last_status_code": null,
      "cooldown_until_ms": null,
      "last_used_at_ms": 1760000000000,
      "daily_usage": {
        "window_seconds": 86400,
        "success_count": 12,
        "failure_count": 0,
        "data_complete": true
      },
      "recovery": {
        "mode": "none",
        "automatic": false,
        "at_ms": null
      },
      "proxy": {
        "configured_mode": "inherit",
        "effective_mode": "direct",
        "effective_source": "default",
        "has_auth": false
      }
    },
    "observation": {
      "state": "fresh",
      "snapshot": {
        "plan_summary": {
          "name": "Pro",
          "level": "standard"
        },
        "quota_windows": [
          {
            "id": "primary",
            "label": "5h",
            "scope": "account",
            "unit": "percent",
            "used": 20,
            "limit": 100,
            "remaining": 80,
            "utilization": 0.2,
            "reset_at_ms": 1760000600000,
            "window_seconds": 18000,
            "state": "available",
            "is_primary": true
          }
        ],
        "reset_credits_available": 1,
        "reset_credits": [
          {
            "expires_at_ms": 1760086400000
          }
        ]
      },
      "observation_version": 3,
      "observed_at_ms": 1760000000000,
      "last_attempt_at_ms": 1760000000000
    }
  }
}
```

#### 错误与注意事项

- 分组不存在或凭据不属于该分组返回 `404 NOT_FOUND`；路径 ID 非正整数返回 `400 BAD_REQUEST`。
- 身份指纹不匹配的历史观测按 `unavailable` 处理，不会把旧账号身份数据归到当前凭据。
- 详情中的 `weight_manual` 保留显式值（未设置时为 null），与 `weight`（展示生效值，未设置默认 50）并存。

## 22. `GET /api/modern/groups/:group_id/credentials/:credential_id/rpm`

#### 方法与路径

`GET /api/modern/groups/:group_id/credentials/:credential_id/rpm`

#### 权限 / 幂等 / 审计

- 仅管理员；只读，无幂等、无审计。AccessKey 返回 `403 FORBIDDEN`。

#### 路径与查询参数

| 参数 | 位置 | 约束 |
| --- | --- | --- |
| `group_id` | path | 非 0 正整数，非法 `400 BAD_REQUEST` |
| `credential_id` | path | 非 0 正整数，非法 `400 BAD_REQUEST` |

查询串必须为空（`RawQuery != "" || ForceQuery` 返回 `400 BAD_REQUEST`，例如 `?range=7d` 会被拒绝）。无任何 RPM 查询参数；窗口固定为最近 1 小时。

#### 请求体解析

无请求体。

#### 响应字段

`requestlog.RPMReport`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `from_ms` / `to_ms` / `observed_at_ms` | int64 | 最近 1 小时窗口 `[now-1h, now]` 与观察时间 |
| `bucket_width_ms` | int64 | 固定 `60000`（1 分钟） |
| `current` | object，可选 | 仅当存在峰值数据时返回当前滑动 60 秒计数 `{ "requests": int64, "rejected": int64 }`（凭据 rejected 恒为 0） |
| `peak_rpm` | int64，可选 | 窗口内分钟桶峰值；无任何数据时省略 |
| `requests` | int64 | 窗口内总请求数（按分钟桶合并进程内快照与持久化统计，取绝对值不重复累加） |
| `rejected` | int64 | 窗口内被 AccessKey RPM 限流器拒绝的请求数（凭据统计恒为 0；不含费用额度、并发等其他拒绝） |
| `points` | array | 按 `bucket_start_ms` 升序的分钟点：`{ "bucket_start_ms": int64, "peak_rpm": int64, "requests": int64, "rejected": int64 }`；无数据为 `[]` |

查询范围受请求日志保留期截断：起始分钟不早于 `now - request_log_retention_days*24h`，并对齐到分钟边界；当前进程 RPM 快照优先覆盖持久化同分钟数据（取最大值防重复）。

#### 示例请求

```bash
curl -sS "http://127.0.0.1:3001/api/modern/groups/7/credentials/42/rpm" \
  -H "Authorization: Bearer $AUTH_KEY"
```

#### 示例响应

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "from_ms": 1759996400000,
    "to_ms": 1760000000000,
    "observed_at_ms": 1760000000000,
    "bucket_width_ms": 60000,
    "current": {
      "requests": 2,
      "rejected": 0
    },
    "peak_rpm": 9,
    "requests": 7,
    "rejected": 0,
    "points": [
      {
        "bucket_start_ms": 1759999940000,
        "peak_rpm": 9,
        "requests": 7,
        "rejected": 0
      }
    ]
  }
}
```

#### 错误与注意事项

- 凭据必须属于该 `group_id`；不存在或跨分组返回 `404 NOT_FOUND`。
- 任意查询参数返回 `400 BAD_REQUEST`。
- 该路由与 `GET /api/access-keys/:id/rpm` 共用同一 `QueryRPM` 实现，仅统计对象不同（credential 与 access_key）。

## 23. `GET /api/access-keys/:id/rpm`

#### 方法与路径

`GET /api/access-keys/:id/rpm`

#### 权限 / 幂等 / 审计

- 仅管理员；只读，无幂等、无审计。AccessKey（即使 `id` 等于自身）返回 `403 FORBIDDEN`。

#### 路径与查询参数

| 参数 | 位置 | 约束 |
| --- | --- | --- |
| `id` | path | 由 `accessKeyID` 解析：`strconv.ParseUint(..., 10, IntSize)`，非 0 正整数；非法返回 `400 BAD_REQUEST` |

查询串必须为空（`RawQuery != "" || ForceQuery` 返回 `400 BAD_REQUEST`）。无查询参数。

#### 请求体解析

无请求体。

#### 响应字段

与 `GET /api/modern/groups/:group_id/credentials/:credential_id/rpm` 相同的 `RPMReport` 结构：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `from_ms` / `to_ms` / `observed_at_ms` | int64 | 最近 1 小时窗口 |
| `bucket_width_ms` | int64 | `60000` |
| `current` | object，可选 | 当前滑动 60 秒 `{requests,rejected}`；仅在存在峰值记录时出现 |
| `peak_rpm` | int64，可选 | 窗口峰值；无记录省略 |
| `requests` | int64 | 窗口内请求总数 |
| `rejected` | int64 | 窗口内被 AccessKey RPM 限流器拒绝的请求数；费用额度检查在 RPM 之前执行，额度耗尽直接返回时不会递增此计数，并发限制拒绝等其他失败也不计入 |
| `points` | array | 分钟点数组，无数据为 `[]` |

该接口统计 `kind=access_key` 的 RPM 分钟统计（`rpm` 存储），保留期与合并规则同上。

#### 示例请求

```bash
curl -sS "http://127.0.0.1:3001/api/access-keys/1/rpm" \
  -H "Authorization: Bearer $AUTH_KEY"
```

#### 示例响应

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "from_ms": 1759996400000,
    "to_ms": 1760000000000,
    "observed_at_ms": 1760000000000,
    "bucket_width_ms": 60000,
    "current": {
      "requests": 3,
      "rejected": 1
    },
    "peak_rpm": 40,
    "requests": 120,
    "rejected": 4,
    "points": [
      {
        "bucket_start_ms": 1759996800000,
        "peak_rpm": 40,
        "requests": 60,
        "rejected": 2
      }
    ]
  }
}
```

#### 错误与注意事项

- 访问密钥不存在时返回 `404 NOT_FOUND`；非法 ID 返回 `400 BAD_REQUEST`。
- 任意查询参数（例如 `?range=1h`）返回 `400 BAD_REQUEST`；客户端按固定 1 小时窗口展示。
- 该路由不在 AccessKey 白名单，AccessKey 调用返回 `403 FORBIDDEN`。

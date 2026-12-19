# 凭据与 Credential Stages API

本文档覆盖 `internal/control/http_routes.go` 中声明的全部分组凭据路由（`/api/groups/:group_id/credentials...`）与 Credential Stages 路由（`/api/credential-stages...`）。内容以当前仓库源码中的路由表、DTO、handler、服务实现与契约测试为准。

> 示例中的 `$AUTH_KEY`、`<group_id>`、`<credential_id>`、`<stage_id>` 以及各项 token、邮箱、代理地址均为占位符或合成数据，不包含真实凭据。
>
> 响应文案由 `Accept-Language` 本地化（默认 `zh-CN`）；以下 JSON 示例按 `Accept-Language: en-US` 展示 `message` 文本。

## 通用约定

### 鉴权与权限

- 所有路由都属于控制面模块 `control`（`httproute.AuthControl`），在 `/api` 前缀下由 `Server.authenticate()` 校验 `Authorization: Bearer <token>`。
- 这些凭据与 Credential Stages 路由仅允许管理员密钥（`AUTH_KEY` 或 `${DATA_DIR}/auth.key`）访问。访问密钥（AccessKey）在控制面只允许访问极少数只读路由（`/api/auth/session`、`/api/home`、`/api/home/statistics`、`/api/models`、`/api/usage`、`/api/logs`、`/api/logs/:request_id`）；用 AccessKey 调用本文档中的路由会返回 `403 FORBIDDEN`。
- 缺失或无效的管理员密钥返回 `401 UNAUTHORIZED`；同一来源连续认证失败会触发 `429 AUTH_LOCKED`，并带 `Retry-After` 响应头。
- 成功响应固定包裹：

```json
{
  "code": 0,
  "message": "Success",
  "data": {}
}
```

- 错误响应使用字符串错误码与本地化 `message`；仅部分错误携带 `data`：

```json
{
  "code": "VALIDATION_FAILED",
  "message": "Bad request",
  "data": {
    "entry": 1,
    "field": "credential",
    "reason_code": "incomplete_auth_method"
  }
}
```

- 服务端返回 `data: nil` 时，由于 `SuccessResponse.Data` 带有 `omitempty`，响应中会省略 `data` 字段（例如 `DELETE` 凭据、取消 Stage），不是 `"data": null`。

### 路由级严格解析

**路径参数**

- `group_id`、`credential_id`：由 `groupID` / `credentialID` 使用 `strconv.ParseUint(..., 10, strconv.IntSize)` 解析，必须为非 0 正整数；非法值返回 `400 BAD_REQUEST`。
- `GET .../quota-history` 对 `group_id`、`credential_id` 额外使用 `parseCanonicalSafePlatformUint`：必须是规范十进制（无前导零、无符号）、不超过 `2^53-1`，否则返回 `400 BAD_REQUEST`。
- `stage_id`：由各 Stage handler `strings.TrimSpace` 后传入服务层；生成值是小写 UUID v4。空值在不同接口分别映射为 `BAD_REQUEST` 或 `AUTHORIZATION_STATE_INVALID`（见各路由）。

**严格 JSON（`bindStrictJSON`）**

- 请求体上限 `32 MiB`；超过返回 `413 REQUEST_TOO_LARGE`。
- 请求体必须是单个 JSON 对象（去除前导空白后首字符必须为 `{`）。
- 递归拒绝重复字段、拒绝未知字段（`DisallowUnknownFields`）、拒绝尾随第二个 JSON 值。
- 解析失败统一映射为 `400 INVALID_JSON`（`ErrRequestTooLarge` 除外）。
- 依赖 `optionalField[T]` 的字段会区分“未提供”“显式 `null`”与“提供了值”，具体语义见各 DTO。

**可选空对象（`bindOptionalEmptyJSONObject`）**

- 允许空请求体、仅空白请求体或空对象 `{}`。
- 若提供内容，必须是空 JSON 对象；`null`、非空对象、数组、第二个 JSON 值均返回 `400 INVALID_JSON`。
- 请求体上限同样是 `32 MiB`。

**可选探测请求体（`bindOptionalProbeJSON`）**

- 空请求体或仅空白请求体视为没有字段。
- 非空时必须满足严格 JSON 对象规则；可携带可选字段 `protocol`、`model`。

**`optionalField[T]` 语义**

- 字段未出现：`Set=false`，无需解码。
- 字段显式出现为 `null`：`Set=true`、`Null=true`，不保留元素值；由各服务逻辑决定拒绝或按“清除/无值”处理。
- 字段出现为非 null 值：`Set=true`、`Null=false`，按内部严格 JSON 规则解码（拒绝嵌套未知字段、尾随值）；解码错误在路由层通常映射为 `400 INVALID_JSON`。

**查询参数**

- `GET /api/groups/:group_id/credentials`：仅允许 `q`、`status`、`page`、`page_size`，且每个键最多出现一次；未知键、重复键、非法值返回 `400 BAD_REQUEST`。
- `GET /api/groups/:group_id/credentials/:credential_id/quota-history`：要求查询参数**恰好**为 `from_ms` 与 `to_ms` 两个键，各出现一次，不允许任何额外键；否则返回 `400 BAD_REQUEST`。
- 其他 GET 接口未定义查询参数解析，源码不读取查询字符串。

### 幂等语义

#### 1. `Idempotency-Key` 控制操作（`import` / `connect`）

- 必需请求头：`Idempotency-Key`，必须恰好出现一次且非空；缺失返回 `428 IDEMPOTENCY_KEY_REQUIRED`，格式非法返回 `400 INVALID_IDEMPOTENCY_KEY`。
- 格式要求：36 字符规范小写 UUID v4（连字符位于 8/13/18/23 位，版本位第 15 字符为 `4`，变体位第 20 字符为 `8`/`9`/`a`/`b`，其余仅 `0-9a-f`）。
- 参与摘要的要素：方法 `POST`、操作类型 `credential_import`、路径模板（`/api/groups/:group_id/credentials/import` 或 `/api/groups/:group_id/credentials/connect`）、资源标识 `group:<group_id>`、鉴权作用域 `control-admin-v1`、规范化请求体。
- 规范化请求体：
  - `import`：`credentials` 按行拆分、`TrimSpace`、丢弃空行后**排序**得到的字符串数组（最多 5000 行）；因此同一组凭据行的顺序变化不改变摘要，但摘要不包含通道校验结果。
  - `connect`：`staged_credential_ids` 每个元素 `TrimSpace` 后**排序**得到的数组。
- 相同 `Idempotency-Key` 且摘要一致：直接重放第一次持久化的 `CredentialImportResult`，不重复执行变更；`connect` 即使在 Stage 已被消费后也可以用同一键重放。响应不包含 `replayed` 字段，重放与原响应同形。
- 相同键但摘要不同（不同分组、不同凭据行/Stage 集合）：返回 `409 IDEMPOTENCY_KEY_REUSED`，错误 `data` 为 `{ "operation_id": "...", "operation_kind": "credential_import" }`。
- 结果保留 7 天后压缩清除可重放结果，之后相同键返回 `410 IDEMPOTENCY_RESULT_EXPIRED`，`data` 为 `{ "operation_id", "operation_kind", "resource_identity", "completed_at_ms" }`。
- 变更已提交但运行时恢复未完成：返回 `503 CONTROL_OPERATION_INCOMPLETE`，`data` 为 `{ "operation_id", "operation_kind", "last_completed_stage", "failed_stage", "can_reconcile": true }`；更早的已提交操作仍在恢复时返回 `503 CONTROL_RECOVERY_PENDING`，`data` 为 `{ "operation_id", "operation_kind", "failed_stage", "retry_after_ms": 250 }`。
- 校验失败或事务回滚不会创建可重放的持久化操作记录。

#### 2. 重置卡消耗（`reset-credits/consume`）

- 同样要求规范小写 UUID v4 的 `Idempotency-Key`，错误码同 `IDEMPOTENCY_KEY_REQUIRED` / `INVALID_IDEMPOTENCY_KEY`。
- 使用独立的持久化操作表 `credential_reset_operations`；摘要绑定 `group_id`、`credential_id`、凭据身份指纹以及解析后的上游 `baseURL`（自定义上游地址与官方地址使用不同摘要），不跨凭据或跨目标复用。
- 相同键重放已成功结果时 `replayed: true`，不重新消耗上游客服端重置卡、不重新发起上游兑换；`observation` 来自当前缓存的观测读取，`observation_pending` 可能为 `true`。
- 相同键但分组、凭据、身份或上游目标变化返回 `409 IDEMPOTENCY_KEY_REUSED`。
- 失败重试规则：
  - `RESET_CREDIT_PREPARATION_FAILED` 或 `OUTCOME_UNKNOWN` 状态允许用同一键重试；`prepared` 状态超过 `30s`（`defaultSubscriptionControlTimeout`）后也允许同键重试。
  - 服务会查看该凭据最近一条 `prepared`/`succeeded`/`outcome_unknown` 操作：若最新状态不是 `succeeded`（即最新为 `prepared` 或 `outcome_unknown`），使用**新键**返回 `503 RESET_CREDIT_OUTCOME_UNKNOWN`；最新一次成功后允许立即使用新键继续消耗下一张重置卡。
- 结果状态只有 `succeeded` 被持久化并重放；`windows_reset` 不得为负。

### 审计

以下路由通过 `auditMutation` 记录控制面变更审计日志（日志事件 `event=mutation`，包含 `peer_ip`、`operation`、`resource_type`、`resource_locator`、`outcome`、`status_code`、`error_code`；无查询 API）。成功响应的 locator 可在 handler 内被覆盖。

| 路由 | `operation` | `resource_type` | `resource_locator` |
| --- | --- | --- | --- |
| `POST .../download-all` | `group_credentials_download_all` | `group_credential` | `group:<group_id>/credentials` |
| `POST .../observation-refresh` | `group_credential_observation_refresh` | `group_credential` | `group:<group_id>/credential:<credential_id>` |
| `POST .../refresh` | `group_credential_refresh` | `group_credential` | 同上 |
| `POST .../reset-credits/consume` | `group_credential_reset_credit_consume` | `group_credential` | 同上 |
| `POST .../reveal` | `group_credential_reveal` | `group_credential` | 同上 |
| `POST .../download` | `group_credential_download` | `group_credential` | 同上 |
| `PUT .../credentials/:credential_id` | `group_credential_update` | `group_credential` | 同上 |
| `POST .../restore` | `group_credential_restore` | `group_credential` | 同上 |
| `POST .../test/restore` | `group_credential_test_restore` | `group_credential` | 同上 |
| `POST .../batch` | `group_credentials_batch` | `group_credential` | `group:<group_id>/credentials` |
| `DELETE .../:credential_id` | `group_credential_delete` | `group_credential` | `group:<group_id>/credential:<credential_id>` |
| `POST .../import` | `group_credential_import` | `group_credential` | `group:<group_id>/credentials` |
| `POST .../connect` | `group_credential_connect` | `group_credential` | `group:<group_id>/credentials` |
| `POST /api/credential-stages/authorizations` | `credential_stage_authorize` | `credential_stage` | 初始 `new`，成功时覆盖为 `credential-stage:<stage_id>` |
| `POST /api/credential-stages/import` | `credential_stage_import` | `credential_stage` | 初始 `new`，成功时覆盖为 `credential-stage:<stage_id>` |
| `POST /api/credential-stages/import-batch` | `credential_stage_import` | `credential_stage` | `batch` |
| `POST /api/credential-stages/:stage_id/oauth-callback` | `credential_stage_oauth_callback` | `credential_stage` | `credential-stage:<stage_id>`（非 UUID 时为 `credential-stage:unknown`） |
| `POST /api/credential-stages/:stage_id/device-poll` | `credential_stage_device_poll` | `credential_stage` | `credential-stage:<stage_id>` |
| `DELETE /api/credential-stages/:stage_id` | `credential_stage_cancel` | `credential_stage` | `credential-stage:<stage_id>`（非 UUID 时为 `credential-stage:unknown`） |

不记录变更审计的路由：所有 GET 路由、`POST .../test`、`POST .../connect/inspect`。

### 秘密与缓存头

- 凭据明文只通过显式 `POST .../reveal`（非订阅组）、`POST .../download`（订阅组）与 `POST .../download-all`（两种组均支持）返回。
- 列表、详情、更新、恢复、批量、测试、观测、导入/连接等响应只包含掩码、账号展示信息或观测数据，不返回 `api_key`、`access_token`、`refresh_token` 等原文。
- `reveal`、`download`、`download-all`、`refresh` 以及 Stage 的 `authorizations`、`import`、`import-batch`、`GET :stage_id`、`oauth-callback`、`device-poll` 在成功时设置 `Cache-Control: no-store` 与 `Pragma: no-cache`。
- `GET .../quota-history` 仅设置 `Cache-Control: no-store`。
- `observation-refresh`、`reset-credits/consume`、`DELETE :stage_id` 及普通管理路由不额外设置上述秘密缓存头。
- Stage 从不返回加密 payload、PKCE verifier、OAuth state、device code 或 provider token；错误和摘要只保留安全字段。

### 访问密钥 USD 费用额度 vs 订阅凭据额度观测

- 访问密钥费用额度（`/api/access-keys` 与 `/api/access-keys/:id/cost-limits/adjust|reset`，见 [access-keys.md](access-keys.md)）是**网关侧**对请求成本设置的 USD 预算规则（`limit_usd` / `used_usd` / `remaining_usd` 等）。
- 本文中的 `observation.snapshot.quota_windows`、`credits`、`reset_credits` 是**上游订阅账号**的额度/点数观测值；`POST .../reset-credits/consume` 消耗的是上游提供方的重置卡，不是网关的 USD 费用额度。两类接口互不替代，字段也不应混用。
- `CredentialItemResponse` 的 `recent_success_count` / `recent_failure_count` 来自内存健康统计窗口（5 分钟，重启清零），`daily_usage` 来自 24 小时活动聚合，均不是 USD 费用额度。

### 常见错误码

| HTTP | `code` | 触发场景 | 可选 `data` |
| --- | --- | --- | --- |
| 400 | `BAD_REQUEST` | 非法路径 ID、非法列表/额度历史查询、更新请求未提供任何字段、取消 Stage 时 ID 为空 | 无 |
| 400 | `INVALID_JSON` | 严格 JSON 解析失败、非对象、未知/重复字段、可选空对象却提供非空内容、探测 JSON 非法 | 无 |
| 400 | `VALIDATION_FAILED` | 分组连接类型不符、字段约束失败、不可用通道/探测目标、导入凭据校验失败 | 导入凭据校验：`entry`、`field`、`reason_code` |
| 400 | `OAUTH_FILE_INVALID` | OAuth/Stage 导入文件、multipart 结构、prepared ID、proxy/group 字段错误 | 部分导入文档错误：`import_error` |
| 400 | `AUTHORIZATION_STATE_INVALID` | OAuth 回调/设备轮询的 Stage 状态、方法、state、回调路径不匹配，或回调重放 | 无 |
| 401 | `UNAUTHORIZED` | 缺少或无效管理员密钥 | 无 |
| 403 | `FORBIDDEN` | 非管理员密钥、订阅组 `reveal`、订阅组 `test`、带 proof 的订阅组 `test/restore` | 无 |
| 404 | `NOT_FOUND` | 分组、凭据或 Stage 不存在；提示消息按 operation/资源映射为 `Group not found` 或 `Credential not found`（Stage 相关 404 当前也使用 `Credential not found` 文案） | 无 |
| 409 | `INVALID_CREDENTIAL_STATE` | 凭据不处于可恢复的冷却/黑名单/模型冷却状态 | 无 |
| 409 | `CREDENTIAL_VERSION_CONFLICT` | `test/restore` 的 proof 无效/过期，或凭据变更导致版本冲突 | 无 |
| 409 | `CREDENTIAL_REAUTHORIZATION_REQUIRED` | 订阅令牌刷新/导入/重置准备要求重新授权 | 无 |
| 409 | `CREDENTIAL_AUTH_OUTCOME_UNKNOWN` | 订阅令牌刷新结果不确定 | 无 |
| 409 | `STAGED_CREDENTIAL_NOT_READY` | 连接/检查中 Stage 缺失或非 ready；取消接口中 Stage 不存在或状态不可取消 | 无 |
| 409 | `STAGED_CREDENTIAL_CONSUMED` | Stage 已被消费且使用新键再次连接 | 无 |
| 409 | `STAGED_CREDENTIAL_MISMATCH` | Stage 的通道/连接类型/身份指纹与目标分组不匹配 | 无 |
| 409 | `DUPLICATE_CREDENTIAL_IDENTITY` | 持久层报告订阅账号身份重复（输入列表重复 ID 在连接接口中先被归一化为 `VALIDATION_FAILED`） | 无 |
| 409 | `RESET_CREDIT_UNAVAILABLE` | 当前没有可用的重置卡（上游 409/404 或准备阶段 409） | 无 |
| 409 | `IDEMPOTENCY_KEY_REUSED` | 同一幂等键用于不同请求摘要/目标 | 控制操作：`operation_id`、`operation_kind`；重置卡无 |
| 410 | `STAGED_CREDENTIAL_EXPIRED` | Stage 已过期（连接/校验/回调） | 无 |
| 410 | `IDEMPOTENCY_RESULT_EXPIRED` | 幂等结果已过保留期 | `operation_id`、`operation_kind`、`resource_identity`、`completed_at_ms` |
| 413 | `REQUEST_TOO_LARGE` | 请求体超过上限或 multipart 整体超过预算 | 无 |
| 413 | `OAUTH_FILE_TOO_LARGE` | 单文件 Stage 导入内容超过 64 KiB | 无 |
| 428 | `IDEMPOTENCY_KEY_REQUIRED` | 缺少 `Idempotency-Key` | 无 |
| 429 | `AUTH_LOCKED` | 认证失败被临时锁定 | `retry_after_seconds` |
| 502 | `BAD_GATEWAY` | 上游导入/刷新/观测失败、导入超时或网络错误 | 无 |
| 502 | `AUTHORIZATION_EXCHANGE_FAILED` | OAuth 回调/设备轮询的上游交换失败 | 无 |
| 502 | `RESET_CREDIT_REJECTED` | 上游拒绝重置卡 | 无 |
| 503 | `AUTHORIZATION_UNAVAILABLE` | 浏览器/设备授权入口或订阅刷新实现不可用 | 无 |
| 503 | `CREDENTIAL_REFRESH_TEMPORARILY_UNAVAILABLE` | 订阅令牌刷新暂时不可用 | 无 |
| 503 | `RESET_CREDIT_PREPARATION_FAILED` | 重置准备失败，未消耗重置卡 | 无 |
| 503 | `RESET_CREDIT_OUTCOME_UNKNOWN` | 重置结果不确定，需用同一幂等键重试 | 无 |
| 503 | `CONTROL_OPERATION_INCOMPLETE` / `CONTROL_RECOVERY_PENDING` | 幂等变更已提交但运行时恢复未完成/仍有待恢复操作 | 见“幂等语义” |
| 500 | `INTERNAL_SERVER_ERROR` / `DATABASE_ERROR` | 内部一致性问题、数据库失败 | 无 |

## 公共响应结构

### 凭据集合

`CredentialCollectionResponse`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `observed_at_ms` | int64 | 服务端生成列表时的 UTC 毫秒时间戳 |
| `stats_window_seconds` | int64 | 近期健康统计窗口秒数；当前 `health.StatsWindow = 5m`，值为 `300` |
| `summary` | object | `CredentialSummaryResponse`，统计**整个分组**的全部凭据（在 `q`/`status` 过滤之前计算） |
| `items` | array | 当前页 `CredentialItemResponse`；无数据时为 `[]` |
| `pagination` | object | `CredentialPaginationResponse` |

`CredentialSummaryResponse`：`total`、`available`、`cooldown`、`blacklisted`、`disabled`（均为 int，且 total = 四者之和）。

`CredentialPaginationResponse`：`page`（int）、`page_size`（20/50/100）、`total_items`（过滤后的总数）、`total_pages`（总数 0 时为 0，否则 `ceil(total_items/page_size)`）。

`CredentialItemResponse`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `name` | string | 管理展示别名，默认 `""`；可由更新接口设置 |
| `model_cooldowns` | array | 活跃模型冷却列表，元素为 `{ "model": string, "cooldown_until_ms": int64 }`，按 model 升序；空时为 `[]` |
| `credential_id` | uint | 凭据 ID |
| `connection_type` | string | `api_key` 或 `subscription` |
| `secret_version` | uint64 | 密钥版本，>= 1 |
| `mask` | string | 展示掩码：API Key 取 `api_key`/`access_key`/`client_id`/`role_arn` 或 service account email 的掩码（长度 <=16 为 `****`，否则前 4 + `****` + 后 4）；订阅账号优先 `email_mask`，为空时为 `Subscription #<id>` |
| `account` | object | 订阅账号展示信息；API Key 为 `{}` |
| `auth_state` | string | `ready`、`refreshing`、`reauthorization_required`、`outcome_unknown` |
| `auth_error_code` | string，可选 | 安全内部错误码（小写 `[a-z0-9_]`，最长 64）。当前仅列表映射赋值；详情/变更接口的 `CredentialItemResponse` 未赋值该字段 |
| `observation` | object，可选 | 订阅组返回 `CredentialObservationResponse`（无观测/身份不匹配时 `state: "unavailable"`）；API Key 组省略 |
| `configured_status` | string | `active` 或 `disabled` |
| `effective_status` | string | `available`、`cooldown`、`blacklisted`、`disabled`；由分组启用状态、分组权重、凭据状态、认证状态、凭据 0 权重及运行时状态共同决定 |
| `weight` | int | `state.ConfiguredWeight`：`weight_manual` 未设置时为 50，显式值原样返回（含历史 0） |
| `recent_success_count` | uint64 | 5 分钟内存窗口内成功数（重启清零） |
| `recent_failure_count` | uint64 | 5 分钟内存窗口内失败数 |
| `consecutive_failure_count` | uint64 | 连续失败数 |
| `last_failure_category` | string | 失败分类；原始 `ok` 会被规范化为 `ambiguous`。可能值：`ambiguous`、`rate_limited`、`model_unavailable`、`invalid_key`、`upstream_host_error`、`client_error`、`conversion_unsupported`、`downstream_cancel`、`authentication_required` |
| `last_failure_summary` | string，可选 | 最近失败的安全摘要；仅在详情对订阅凭据的活动聚合可用时填充 |
| `last_status_code` | int / null | 最近失败状态码，仅 `100..999` 有效，否则 `null` |
| `cooldown_until_ms` | int64 / null | 仅 `effective_status=cooldown` 时为冷却到期毫秒；其他状态为 `null` |
| `last_used_at_ms` | int64，可选 | 最近使用时间；仅在详情对订阅凭据的活动聚合可用时填充 |
| `daily_usage` | object，可选 | `CredentialDailyUsageResponse`；仅在详情对订阅凭据的活动聚合可用时填充 |
| `recovery` | object | `CredentialRecoveryResponse` |
| `proxy` | object | `outboundproxy.View`，见下表 |

`account`（`CredentialAccountResponse`）：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `email` | string，可选 | 订阅账号邮箱（完整值）；API Key 不存在 |
| `email_mask` | string，可选 | 邮箱掩码（如 `o***e@example.com`） |
| `expires_at_ms` | int64，可选 | 账号/令牌到期时间（可用时） |
| `last_refresh_at_ms` | int64，可选 | 最近刷新时间（可用时） |

`daily_usage`（`CredentialDailyUsageResponse`）：`window_seconds`（固定 `86400`）、`success_count`、`failure_count`、`data_complete`（false 表示统计未覆盖完整 24h 窗口，计数偏低）。

`recovery`（`CredentialRecoveryResponse`）：`mode`、`automatic`、`at_ms`（int64 / null）：

| `effective_status` | `recovery` |
| --- | --- |
| `available` | `{ "mode": "none", "automatic": false, "at_ms": null }` |
| `cooldown` | `{ "mode": "cooldown", "automatic": true, "at_ms": <cooldown_until_ms> }` |
| `blacklisted` | `{ "mode": "probe", "automatic": true, "at_ms": null }` |
| `disabled` | `{ "mode": "manual", "automatic": false, "at_ms": null }` |

`proxy`（`outboundproxy.View`）：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `configured_mode` | string | 凭据自身的覆盖配置：`inherit`（未配置）、`direct`、`custom` |
| `effective_mode` | string | 解析后的生效模式：`direct`、`custom` 或 `environment` |
| `effective_source` | string | 生效来源：`credential`、`group`、`global`、`environment`、`default` |
| `display_url` | string，可选 | 生效代理的脱敏展示 URL（custom 时出现，密码显示为 `******`） |
| `has_auth` | bool | 生效代理是否含认证信息 |
| `proxy_id` | uint，可选 | 凭据引用的托管代理 ID |
| `proxy_name` | string，可选 | 托管代理名称（存在时） |
| `reference_state` | string，可选 | 托管代理引用状态：`enabled`、`disabled`、`deleted` |

**列表与详情的补齐差异（源码行为）**

- 列表路由不读取 24 小时活动聚合：`items[]` 不会带 `last_used_at_ms`、`last_failure_summary`、`daily_usage`，也不会为缓存观测附加 `observed_usage`。
- 详情路由（`GET .../:credential_id`）会为订阅凭据补齐活动字段，并为详情中的观测附加 `observed_usage`；活动聚合仅对 `connection_type=subscription` 生效，API Key 凭据即使详情也不会补齐这些字段。
- `auth_error_code` 仅在列表映射中从数据库安全过滤后带出；详情/更新/恢复/刷新/测试恢复使用另一条映射路径，目前不返回该字段。
- 列表排序固定为 `effective_status` 桶顺序：`blacklisted` → `cooldown` → `available` → `disabled`，同桶内按 `credential_id` 升序。
- `q` 以区分大小写的原始值去空白后，对 `name`、`mask`、`account.email` 做小写子串匹配；`status` 精确匹配 `effective_status`；过滤发生在 `summary` 计算之后。

### 凭据详情与 Observation

`CredentialDetailResponse`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `credential` | object | `CredentialItemResponse`；订阅凭据会带 `observation`，API Key 不省略 `account` 但为 `{}` |
| `observation` | object | `CredentialObservationResponse`，始终存在；API Key 或无缓存观测时为 `state: "unavailable"` |

`CredentialObservationResponse`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `state` | string | 状态枚举：`fresh`、`stale`、`refreshing`、`error`、`unavailable`。当前持久化/映射路径实际写入 `fresh`、`stale`、`error`；无观测或身份不匹配时合成 `unavailable`；模型定义的 `refreshing` 在现有源码中未发现赋值路径 |
| `snapshot` | object / null | `CredentialObservationSnapshot`；无快照时为 `null` |
| `observation_version` | uint64 | 观测版本，成功刷新时递增；无观测时为 0 |
| `observed_at_ms` | int64 / null | 最近一次有效观测时间；无则为 `null` |
| `last_attempt_at_ms` | int64 / null | 最近一次尝试时间；无则为 `null` |
| `last_error_code` | string，可选 | 安全错误/部分成功标记：`observation_partial`、`observation_payload_invalid`、`observation_authorization_failed`、`observation_access_denied`、`observation_upstream_failed` 等 |

`CredentialObservationSnapshot`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `subscription` | object，可选 | `subscription { state, period_end_ms?, will_renew? }`；`state` 可为 `confirmed`、`error`、`unavailable` |
| `plan_summary` | object | `{ "name"?: string, "level"?: "free"|"standard"|"premium"|"elite" }`；无数据时为 `{}`。即使没有持久化快照，也可由凭据账号 `plan_type` 作为展示提示填充 |
| `account_summary` | object，可选 | 见下表；所有字段均为可选/omitempty |
| `quota_windows` | array | `ObservationQuotaWindow[]`；通常为数组（无数据时可为 `[]`） |
| `credits` | object，可选 | `{ "balance"?: string, "has_credits"?: bool, "unlimited"?: bool, "observed_at_ms"?: int64 }`；`balance` 为十进制字符串 |
| `reset_credits_available` | int64，可选 | 可用重置卡数量（提供方上报时） |
| `reset_credits` | array，可选 | `{ "expires_at_ms"?: int64 }[]`；仅包含可用重置卡（由提供方归一化） |

`account_summary`（`ObservationAccountSummary`，全部字段可省略）：

`display_name`、`email`、`organization_name`、`organization_type`、`organization_role`、`workspace_role`、`organization_rate_limit_tier`、`user_rate_limit_tier`、`seat_tier`、`billing_type`、`extra_usage_enabled`（bool）、`extra_usage_disabled_reason`、`account_created_at_ms`（int64）、`subscription_created_at_ms`（int64）。

`ObservationQuotaWindow`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `source_id` | string，可选 | 提供方额度来源 ID |
| `id` | string | 窗口 ID |
| `label` | string | 展示标签（如 `5h`、`7d`） |
| `label_key` | string，可选 | 标签键：`session`、`weekly`、`extra_usage`、`included_usage`、`pay_as_you_go`、`oauth_apps` 等提供方归一化值 |
| `scope` | string | 额度作用域（如 `account`、模型/模型组作用域） |
| `unit` | string | 单位（如 `percent`、`credits`、`usd`） |
| `used` | number，可选 | 已用量，>= 0 |
| `limit` | number，可选 | 限额，>= 0 |
| `remaining` | number，可选 | 剩余量，>= 0 |
| `utilization` | number，可选 | 使用比例，0..1 |
| `reset_at_ms` | int64，可选 | 重置时间（毫秒） |
| `window_seconds` | int64，可选 | 窗口长度（秒） |
| `model_ids` | string[]，可选 | 作用模型列表（提供方上报时） |
| `state` | string | `available`、`exhausted`、`unknown` |
| `is_primary` | bool，可选 | 是否主窗口；false 时省略，同一快照最多一个主窗口 |
| `observed_usage` | object，可选 | `ObservationWindowUsage`，读时注解，不持久化 |

`observed_usage`（`ObservationWindowUsage`）：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `window_start_ms` | int64 | 窗口开始（`reset_at_ms - window_seconds*1000`） |
| `window_end_ms` | int64 | 窗口结束（`reset_at_ms`） |
| `source` | string | 统计来源：`usage_stats`（小时聚合）或 `request_logs`；当前观测补齐使用 `usage_stats` |
| `data_complete` | bool | 数据是否覆盖完整窗口 |
| `usage_complete` | bool | 是否无缺失/部分用量记录 |
| `pricing_complete` | bool | 是否无未定价/部分定价请求 |
| `request_count` | int64 | 请求数 |
| `input_tokens` | int64 | 输入 token 总数（含缓存读写等分量） |
| `output_tokens` | int64 | 输出 token 数 |
| `total_tokens` | int64 | 输入 + 输出 |
| `estimated_reference_cost_nano_usd` | string | 纳美元成本十进制字符串，避免超出 JS 安全整数 |
| `last_used_at_ms` | int64，可选 | 最近使用时间 |

`observed_usage` 的填充条件与范围：仅在观测 `state` 为 `fresh`、快照非空且窗口 `scope == "account"`、具有正的 `reset_at_ms` 与 `window_seconds` 时查询小时聚合；`GET 详情`、`GET 观测读取`（详情/重放）、`observation-refresh` 与重置后的观测刷新会附加该注解；经典列表与变更接口的缓存观测不附加。

**观测刷新行为补充（对应 `POST observation-refresh`）**

- 仅 `subscription` 分组可用，且通道必须支持额度观测（`subscriptions.QuotaObservation(channelID)` 返回支持）；否则 `400 VALIDATION_FAILED`。
- 相同 `group_id + credential_id` 的并发刷新使用单飞（singleflight）：后到请求等待并返回同一结果/错误。
- 上游请求使用 `30s` 超时（`defaultSubscriptionControlTimeout`）；若上游返回 `401` 且当前观测尚未针对该 `secret_version` 做过授权刷新，会强制刷新一次订阅令牌并重试一次观测。
- 成功时递增 `observation_version`（初始为 1），`observed_at_ms` 取最终响应/额度观测完成时间，`last_attempt_at_ms` 取尝试开始时间；部分成功时可能返回 `200`、`state: "stale"` 或保持 `fresh` 并带 `last_error_code: "observation_partial"`，同时合并/保留上次快照。
- 上游失败返回 `502 BAD_GATEWAY`，但仍会持久化失败元数据：若原状态为 `fresh`，保持 `state: "fresh"` 并保留 last-known-good 快照，仅更新 `last_error_code`/`last_attempt_at_ms`；原状态非 `fresh` 时置为 `error`。
- 成功观测会在 `fresh` 状态下应用额度窗口到运行时展示/额度状态，并在额度恢复时恢复已标记的配额冷却；不会修改凭据配置，现有测试确认刷新观测不改变调度候选集合。

### 下载、探测、批量与导入结果

`CredentialDownloadResult`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `filename` | string | 安全文件名；订阅为 `<channel>-<sanitized-email-or-credential-id>.json`，API Key 批量导出为 `<channel>-group-<group_id>.txt` |
| `credential` | object，可选 | 提供方规范化后的凭据 JSON 对象（`json.RawMessage`）；订阅下载时出现 |
| `content` | string，可选 | API Key 批量导出的文本内容；每行一个凭据，末尾带换行 |

`CredentialDownloadAllResult`：`files`（`CredentialDownloadResult[]`）、`credential_count`（导出凭据条数）。

`CredentialImportResult`（用于 `import` 与 `connect`）：`group_id`（uint）、`credentials_added`（int）、`credentials_duplicated`（int）。

`CredentialBatchResponse`：`affected_credential_ids`（uint[]）、`summary`（`CredentialSummaryResponse`，变更后的整组统计）。

`ResetCreditConsumeResponse`（`POST reset-credits/consume`）：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `status` | string | 固定 `succeeded`（只有成功的上游结果会被持久化并返回） |
| `windows_reset` | int | 上游重置的窗口数量，>= 0 |
| `redeemed_at_ms` | int64，可选 | 上游返回的兑换时间 |
| `observation` | object，可选 | 重置后的 `CredentialObservationResponse`（刷新后的观测；若刷新失败也可能返回带错误/旧快照的观测） |
| `observation_pending` | bool，可选 | 仅在为 `true` 时出现（omitempty）：观测尚未达到 `fresh`、刷新失败、目标已变化或刷新仍在进行 |
| `replayed` | bool | 是否重放已成功结果 |

`CredentialProbeResponse`（`POST .../test`）：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `outcome` | string | `passed`、`failed`、`inconclusive` |
| `model` | string | 实际探测使用的模型 |
| `protocol` | string | 实际使用的协议（最终成功的探测尝试或最后一次尝试） |
| `latency_ms` | int64 | 探测耗时（毫秒，>= 0） |
| `reason` | string / null | 通过时为 `null`；`failed` 时可为 `invalid_credential`、`model_unavailable`；`inconclusive` 时可为 `rate_limited`、`timeout`、`upstream_error`、`probe_incompatible`、`unknown` |
| `error_detail` | string，可选 | 安全、已脱敏、截断的错误详情；不包含上游原始响应体或 token |
| `can_restore` | bool | 是否提供可用的恢复 proof |
| `restore_proof` | string / null | 仅在 `outcome=passed` 且凭据当前为 active + blacklisted、目标/密钥/代理/失败代际/冷却未变化时返回；否则 `null` |
| `tested_at_ms` | int64 | 测试完成时间 |

`CredentialStageResult`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `stage_id` | string | Stage UUID |
| `status` | string | 见 Stage 状态表 |
| `authorization_method` | string，可选 | `browser_oauth`、`device_oauth`、`oauth_file` |
| `authorization_url` | string，可选 | 浏览器授权 URL 或设备验证 URL（取决于流程与安全摘要） |
| `redirect_uri` | string，可选 | 声明的本地 OAuth 回调地址（浏览器流程 pending/exchanging，或初始授权响应） |
| `user_code` | string，可选 | 设备授权用户码 |
| `next_poll_at_ms` | int64，可选 | 下次可轮询时间；0 时省略 |
| `account` | object | `{ "email_mask"?: string, "expires_at_ms"?: int64, "last_refresh_at_ms"?: int64 }`；pending 时通常为 `{}` |
| `expires_at_ms` | int64 | Stage 过期时间（毫秒） |
| `error_code` | string，可选 | 仅 `failed` / `outcome_unknown` 状态返回，安全小写 `[a-z0-9_]`，最长 64；其他状态省略 |

Stage 状态枚举：`pending_authorization`、`exchanging`、`ready`、`consumed`、`failed`、`cancelled`、`expired`、`outcome_unknown`。

Stage 关键 TTL：浏览器 pending `5 分钟`；设备 pending 使用提供方到期时间且不超过 `30 分钟`；ready `30 分钟`；exchanging 认领期 `30 秒`；终态 tombstone 在 updated_at 超过 24 小时后由清理任务删除。读取 pending/ready 且已过期会转为 `expired`；读取 exchanging 且已过期会转为 `outcome_unknown` 且 `error_code: "authorization_exchange_interrupted"`，并清除密文/状态哈希。

`CredentialImportBatchResult` / `CredentialImportBatchItem`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `items` | array | 每个输入条目一个结果，按文件顺序与文档内顺序 |
| `items[].file_index` | int | 文件在本次 multipart 中的序号（从 1 开始） |
| `items[].index` | int | 条目在所属文档中的序号（从 1 开始；单文件解析失败时为 1） |
| `items[].import_id` | string，可选 | 64 位小写十六进制 SHA-256 指纹；可提交到 `prepared_import_ids` 跳过已准备项 |
| `items[].format` | string，可选 | `cpa`、`sub2api`、`claude-code`、`codex` |
| `items[].channel_id` | string，可选 | 解析出的渠道 ID |
| `items[].status` | string | `ready`、`skipped`、`failed` |
| `items[].stage` | object，可选 | 仅 `ready` 时出现，为 `CredentialStageResult`（状态 `ready`） |
| `items[].error_code` | string，可选 | 非 ready 时出现（`skipped`/`failed` 的可定位错误码） |

## 分组凭据路由

### 1. `GET /api/groups/:group_id/credentials`

#### 方法与路径

`GET /api/groups/:group_id/credentials`

#### 权限 / 幂等 / 审计

- 管理员权限；无 `Idempotency-Key`；只读，不写审计。

#### 路径参数

| 参数 | 位置 | 约束 |
| --- | --- | --- |
| `group_id` | path | 非 0 正整数，非法返回 `400 BAD_REQUEST` |

#### 查询参数

| 参数 | 约束 | 默认 | 说明 |
| --- | --- | --- | --- |
| `q` | 最多一次 | 空 | 去除首尾空白后对 `name`、`mask`、`account.email` 做大小写不敏感子串匹配 |
| `status` | 最多一次，取值 `available`/`cooldown`/`blacklisted`/`disabled` | 不过滤 | 精确匹配 `effective_status` |
| `page` | 最多一次，十进制正整数 | `1` | 页码 |
| `page_size` | 最多一次，`20`/`50`/`100` | `50` | 每页数量 |

未知键、重复键、非数字、`page<=0` 或非法 `page_size`/`status` 返回 `400 BAD_REQUEST`。

#### 请求体 / 表单解析

无请求体；handler 不解析 body。查询串按上述严格规则解析。

#### 响应字段

`CredentialCollectionResponse`（见“凭据集合”）：`observed_at_ms`、`stats_window_seconds`、`summary`（整组统计，不受过滤影响）、`items`（当前页，按状态桶与 ID 排序）、`pagination`（过滤后的 `total_items` 与 `total_pages`）。本接口的条目不会补齐 `daily_usage`、`last_used_at_ms`、`last_failure_summary`，也不会给缓存观测补齐 `observed_usage`；详情接口会补齐。

#### 请求示例

```bash
curl -sS "http://127.0.0.1:3001/api/groups/12/credentials?status=available&page=1&page_size=20" \
  -H "Authorization: Bearer $AUTH_KEY"
```

#### 响应示例

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "observed_at_ms": 1800000000000,
    "stats_window_seconds": 300,
    "summary": {
      "total": 1,
      "available": 1,
      "cooldown": 0,
      "blacklisted": 0,
      "disabled": 0
    },
    "items": [
      {
        "name": "ops-account",
        "model_cooldowns": [],
        "credential_id": 202,
        "connection_type": "subscription",
        "secret_version": 1,
        "mask": "o***e@example.com",
        "account": {
          "email": "one@example.com",
          "email_mask": "o***e@example.com",
          "expires_at_ms": 1830000000000,
          "last_refresh_at_ms": 1800000000000
        },
        "auth_state": "ready",
        "observation": {
          "state": "fresh",
          "snapshot": {
            "plan_summary": {
              "name": "Pro 20x",
              "level": "elite"
            },
            "quota_windows": [
              {
                "id": "primary",
                "label": "5h",
                "label_key": "session",
                "scope": "account",
                "unit": "percent",
                "used": 20,
                "limit": 100,
                "remaining": 80,
                "utilization": 0.2,
                "reset_at_ms": 1800000600000,
                "window_seconds": 18000,
                "state": "available",
                "is_primary": true
              }
            ],
            "reset_credits_available": 1,
            "reset_credits": [
              {
                "expires_at_ms": 1800600000000
              }
            ]
          },
          "observation_version": 3,
          "observed_at_ms": 1800000000000,
          "last_attempt_at_ms": 1799999995000
        },
        "configured_status": "active",
        "effective_status": "available",
        "weight": 50,
        "recent_success_count": 18,
        "recent_failure_count": 1,
        "consecutive_failure_count": 0,
        "last_failure_category": "rate_limited",
        "last_status_code": 429,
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

- `400 BAD_REQUEST`：非法 `group_id`、查询串非法/未知键/重复键/非法 `status`/`page`/`page_size`。
- `404 NOT_FOUND`：分组不存在（消息为 `Group not found`）。
- `400 VALIDATION_FAILED`：分组 `channel_id` 为空导致凭据无法解码/映射。
- `500 INTERNAL_SERVER_ERROR`：数据库与运行时注册表不一致、凭据解密/校验失败等。
- `summary` 是整组统计；即使用 `q`/`status` 过滤后 `items`/`pagination` 缩小，`summary` 不变。
- `page` 超过总页数时返回空 `items`，`total_pages` 按过滤后总数计算（0 时为 0）。

### 2. `POST /api/groups/:group_id/credentials/download-all`

#### 方法与路径

`POST /api/groups/:group_id/credentials/download-all`

#### 权限 / 幂等 / 审计

- 管理员权限；无 `Idempotency-Key`；审计：`group_credentials_download_all` / `group_credential` / `group:<group_id>/credentials`。

#### 路径参数

| 参数 | 位置 | 约束 |
| --- | --- | --- |
| `group_id` | path | 非 0 正整数，非法 `400 BAD_REQUEST` |

#### 查询参数

无。

#### 请求体 / 表单解析

可选空 JSON 对象：允许空 body 或 `{}`；非空对象/非对象/`null` 返回 `400 INVALID_JSON`；超过 `32 MiB` 返回 `413 REQUEST_TOO_LARGE`。

#### 响应字段

`CredentialDownloadAllResult`（见“下载、探测、批量与导入结果”）：

- `files`：按凭据 ID 升序导出的文件列表。`api_key` 分组固定为一个文本文件 `{filename, content}`（文件名 `<channel>-group-<group_id>.txt`，`content` 为按凭据 ID 升序、每行一条并以 `\n` 结尾的文本）；`subscription` 分组为每个凭据一个 `{filename, credential}`，`credential` 为提供方规范化 JSON 对象。
- `credential_count`：分组内全部凭据数量（不受分页/筛选影响）。
- API Key 文本行：若规范化对象只有一个 `api_key` 字段且不含 CR/LF、且不以 `{` 开头，输出该值；否则输出紧凑 JSON，保证可重新导入。
- 成功响应设置 `Cache-Control: no-store` 与 `Pragma: no-cache`；响应包含明文凭据，仅用于管理员显式导出。

#### 请求示例

```bash
curl -sS -X POST "http://127.0.0.1:3001/api/groups/12/credentials/download-all" \
  -H "Authorization: Bearer $AUTH_KEY" \
  -H "Content-Type: application/json" \
  -d '{}'
```

#### 响应示例

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "files": [
      {
        "filename": "codex-export-01-example.com.json",
        "credential": {
          "type": "codex",
          "access_token": "placeholder-access-token-01",
          "refresh_token": "placeholder-refresh-token-01",
          "account_id": "account-export-01",
          "email": "export-01@example.com",
          "expired": "2035-01-01T00:00:00Z"
        }
      },
      {
        "filename": "codex-export-02-example.com.json",
        "credential": {
          "type": "codex",
          "access_token": "placeholder-access-token-02",
          "refresh_token": "placeholder-refresh-token-02",
          "account_id": "account-export-02",
          "email": "export-02@example.com",
          "expired": "2035-01-01T00:00:00Z"
        }
      }
    ],
    "credential_count": 2
  }
}
```

#### 错误与注意事项

- `400 BAD_REQUEST`：非法 `group_id`。
- `400 INVALID_JSON` / `413 REQUEST_TOO_LARGE`：可选空对象解析失败或超限。
- `400 VALIDATION_FAILED`：分组 `channel_id` 为空。
- `404 NOT_FOUND`：分组不存在。
- `500 INTERNAL_SERVER_ERROR`：凭据解密/校验失败、空 canonical、导出文本行转换失败等。
- 不应用列表的 `q`/`status`/分页；按 `id ASC` 导出该组全部凭据。
- 响应含明文；文件名由通道、邮箱/ID 经小写与字符清洗生成（最多 80 字符，空值回退 `subscription`/`credential-<id>`）。

### 3. `GET /api/groups/:group_id/credentials/:credential_id`

#### 方法与路径

`GET /api/groups/:group_id/credentials/:credential_id`

#### 权限 / 幂等 / 审计

- 管理员权限；无 `Idempotency-Key`；只读，不写审计。

#### 路径参数

| 参数 | 位置 | 约束 |
| --- | --- | --- |
| `group_id` | path | 非 0 正整数 |
| `credential_id` | path | 非 0 正整数；必须属于该分组 |

非法路径值返回 `400 BAD_REQUEST`。

#### 查询参数

未定义/未读取。

#### 请求体 / 表单解析

无请求体；不解析 body。

#### 响应字段

`CredentialDetailResponse`：`credential`（`CredentialItemResponse`）、`observation`（`CredentialObservationResponse`，始终存在）。详情会：
- 为订阅凭据补齐 `last_used_at_ms`、`last_failure_summary`、`daily_usage`（活动聚合可用时），并给 `CredentialItemResponse.observation` 及顶层 `observation` 的 `quota_windows[].observed_usage` 添加读时注解；
- 订阅凭据的 `credential.observation` 与顶层 `observation` 内容一致；
- API Key 凭据的 `credential.observation` 省略，顶层 `observation` 为 `{state:"unavailable", snapshot:null, observation_version:0, observed_at_ms:null, last_attempt_at_ms:null}`。
- 不返回凭据明文。

#### 请求示例

```bash
curl -sS "http://127.0.0.1:3001/api/groups/12/credentials/202" \
  -H "Authorization: Bearer $AUTH_KEY"
```

#### 响应示例

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "credential": {
      "name": "ops-account",
      "model_cooldowns": [],
      "credential_id": 202,
      "connection_type": "subscription",
      "secret_version": 1,
      "mask": "o***e@example.com",
      "account": {
        "email": "one@example.com",
        "email_mask": "o***e@example.com",
        "expires_at_ms": 1830000000000,
        "last_refresh_at_ms": 1800000000000
      },
      "auth_state": "ready",
      "observation": {
        "state": "fresh",
        "snapshot": {
          "plan_summary": {
            "name": "Pro 20x",
            "level": "elite"
          },
          "quota_windows": [
            {
              "id": "primary",
              "label": "5h",
              "label_key": "session",
              "scope": "account",
              "unit": "percent",
              "used": 20,
              "limit": 100,
              "remaining": 80,
              "utilization": 0.2,
              "reset_at_ms": 1800000600000,
              "window_seconds": 18000,
              "state": "available",
              "is_primary": true,
              "observed_usage": {
                "window_start_ms": 1799982600000,
                "window_end_ms": 1800000600000,
                "source": "usage_stats",
                "data_complete": true,
                "usage_complete": true,
                "pricing_complete": true,
                "request_count": 12,
                "input_tokens": 12000,
                "output_tokens": 3000,
                "total_tokens": 15000,
                "estimated_reference_cost_nano_usd": "1234567890",
                "last_used_at_ms": 1799999880000
              }
            }
          ],
          "reset_credits_available": 1,
          "reset_credits": [
            {
              "expires_at_ms": 1800600000000
            }
          ]
        },
        "observation_version": 3,
        "observed_at_ms": 1800000000000,
        "last_attempt_at_ms": 1799999995000
      },
      "configured_status": "active",
      "effective_status": "available",
      "weight": 50,
      "recent_success_count": 18,
      "recent_failure_count": 1,
      "consecutive_failure_count": 0,
      "last_failure_category": "rate_limited",
      "last_failure_summary": "Selected model is at capacity. Please try a different model.",
      "last_status_code": 429,
      "cooldown_until_ms": null,
      "last_used_at_ms": 1799999880000,
      "daily_usage": {
        "window_seconds": 86400,
        "success_count": 12,
        "failure_count": 3,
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
          "name": "Pro 20x",
          "level": "elite"
        },
        "quota_windows": [
          {
            "id": "primary",
            "label": "5h",
            "label_key": "session",
            "scope": "account",
            "unit": "percent",
            "used": 20,
            "limit": 100,
            "remaining": 80,
            "utilization": 0.2,
            "reset_at_ms": 1800000600000,
            "window_seconds": 18000,
            "state": "available",
            "is_primary": true,
            "observed_usage": {
              "window_start_ms": 1799982600000,
              "window_end_ms": 1800000600000,
              "source": "usage_stats",
              "data_complete": true,
              "usage_complete": true,
              "pricing_complete": true,
              "request_count": 12,
              "input_tokens": 12000,
              "output_tokens": 3000,
              "total_tokens": 15000,
              "estimated_reference_cost_nano_usd": "1234567890",
              "last_used_at_ms": 1799999880000
            }
          }
        ],
        "reset_credits_available": 1,
        "reset_credits": [
          {
            "expires_at_ms": 1800600000000
          }
        ]
      },
      "observation_version": 3,
      "observed_at_ms": 1800000000000,
      "last_attempt_at_ms": 1799999995000
    }
  }
}
```

#### 错误与注意事项

- `400 BAD_REQUEST`：非法 `group_id`/`credential_id`。
- `404 NOT_FOUND`：分组不存在（`Group not found`）或凭据不属于该分组/不存在（`Credential not found`）。
- `400 VALIDATION_FAILED`：分组 `channel_id` 为空。
- `500 INTERNAL_SERVER_ERROR`：凭据解密/格式校验失败、运行时注册表不一致、时间戳超出安全整数等。
- 活动聚合查询失败不会使详情失败，只会导致 `daily_usage`/`last_used_at_ms`/`last_failure_summary` 缺失；`observed_usage` 同理。
- 不得通过本接口获取明文；明文仅通过 `reveal`/`download`/`download-all` 获取。

### 4. `GET /api/groups/:group_id/credentials/:credential_id/quota-history`

#### 方法与路径

`GET /api/groups/:group_id/credentials/:credential_id/quota-history`

#### 权限 / 幂等 / 审计

- 管理员权限；无 `Idempotency-Key`；只读，不写审计。

#### 路径参数

| 参数 | 位置 | 约束 |
| --- | --- | --- |
| `group_id` | path | 规范十进制非 0 且 <= `2^53-1`；非法 `400 BAD_REQUEST` |
| `credential_id` | path | 规范十进制非 0 且 <= `2^53-1`；非法 `400 BAD_REQUEST` |

#### 查询参数

必须**恰好**包含 `from_ms` 与 `to_ms` 两个键，各出现一次；不允许任何额外键、重复键或额外参数。

| 参数 | 约束 |
| --- | --- |
| `from_ms` | 规范十进制非负安全整数（`strconv.FormatInt` 往返一致，<= `2^53-1`）；闭区间起点 |
| `to_ms` | 同上；开区间终点，必须满足 `to_ms > from_ms`，且 `to_ms - from_ms <= 35 天`（`35 * 86,400,000 ms`，恰好 35 天允许） |

任一不满足返回 `400 BAD_REQUEST`。

#### 请求体 / 表单解析

无请求体；不解析 body。查询串由 handler 先校验键数量与键名，再调用 `parseUsageQuery` 校验时间范围，并追加 35 天跨度限制。

#### 响应字段

`quotaHistoryResponse`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `from_ms` | int64 | 回显查询起点 |
| `to_ms` | int64 | 回显查询终点（不包含） |
| `observed_at_ms` | int64 | 本次读取的服务端 UTC 毫秒时间 |
| `windows` | array | 按窗口聚合的实际历史点；无数据为 `[]` |

`windows[]`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `key` | string | 窗口键（`window_key`） |
| `id` | string | 窗口 ID |
| `source_id` | string | 提供方额度来源 ID（可能为空字符串） |
| `label` | string | 窗口标签 |
| `label_key` | string | 标签键（可能为空字符串） |
| `scope` | string | 窗口作用域 |
| `window_seconds` | int64 | 窗口秒数（仅返回 `>= 86400` 的窗口，即 24 小时及以上周期） |
| `points` | array | 原始观测点，按 `observed_at_ms` 升序；不重采样 |

`points[]`：`observed_at_ms`（int64）、`used_basis_points`（int64，0..10000，10000 表示 100%）、`reset_at_ms`（int64 / null）。

排序：窗口按 `scope` 升序，若两者 `window_seconds` 均非空则按其升序，最后按 `key` 升序；点按 `observed_at_ms` 升序。查询按当前账号的目标身份（凭据身份指纹 + 分组通道/连接类型/参数派生）过滤，不返回旧身份记录；时间范围为 `from_ms <= observed_at_ms < to_ms`。

响应设置 `Cache-Control: no-store`。

#### 请求示例

```bash
curl -sS "http://127.0.0.1:3001/api/groups/12/credentials/202/quota-history?from_ms=1799971200000&to_ms=1800000000000" \
  -H "Authorization: Bearer $AUTH_KEY"
```

#### 响应示例

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "from_ms": 1799971200000,
    "to_ms": 1800000000000,
    "observed_at_ms": 1800000000500,
    "windows": [
      {
        "key": "secondary",
        "id": "secondary",
        "source_id": "codex",
        "label": "7d",
        "label_key": "weekly",
        "scope": "account",
        "window_seconds": 604800,
        "points": [
          {
            "observed_at_ms": 1799974800000,
            "used_basis_points": 1250,
            "reset_at_ms": 1800547200000
          },
          {
            "observed_at_ms": 1799985600000,
            "used_basis_points": 1800,
            "reset_at_ms": 1800547200000
          }
        ]
      }
    ]
  }
}
```

#### 错误与注意事项

- `400 BAD_REQUEST`：路径 ID 非规范/为 0、查询键不是恰好 `from_ms`/`to_ms`、时间非规范十进制、为负或超安全整数、`to_ms <= from_ms`、跨度超过 35 天。
- `400 BAD_REQUEST`：分组 `connection_type` 不是精确的 `subscription`（注意该接口直接比较存储值，不做 `TrimSpace` 归一化）。
- `404 NOT_FOUND`：分组不存在，或凭据不存在/不属于该分组。
- `500 INTERNAL_SERVER_ERROR`：存储数据 `used_basis_points` 不在 `0..10000`、时间戳/窗口秒数超出安全整数等损坏数据。
- 仅返回 `window_seconds >= 86400` 的窗口；短周期窗口（如 5 小时）和 `window_seconds` 为空的记录会被过滤。
- `to_ms` 为开区间；正好等于 `to_ms` 的观测不返回。
- 本接口返回的是上游订阅额度历史（基点），不是 AccessKey 的 USD 费用额度使用历史。

### 5. `POST /api/groups/:group_id/credentials/:credential_id/observation-refresh`

#### 方法与路径

`POST /api/groups/:group_id/credentials/:credential_id/observation-refresh`

#### 权限 / 幂等 / 审计

- 管理员权限；无 `Idempotency-Key`（相同凭据并发请求会合并到同一个进行中的刷新）；审计：`group_credential_observation_refresh` / `group_credential` / `group:<group_id>/credential:<credential_id>`。

#### 路径参数

| 参数 | 位置 | 约束 |
| --- | --- | --- |
| `group_id` | path | 非 0 正整数 |
| `credential_id` | path | 非 0 正整数，且属于该分组 |

#### 查询参数

无。

#### 请求体 / 表单解析

可选空 JSON 对象：空 body 或 `{}`；其他内容 `400 INVALID_JSON`，超 `32 MiB` 为 `413 REQUEST_TOO_LARGE`。

#### 响应字段

`CredentialObservationResponse`（见“凭据详情与 Observation”）：`state`、`snapshot`、`observation_version`、`observed_at_ms`、`last_attempt_at_ms`、可选 `last_error_code`。响应会附带 `observed_usage`（若 `fresh` 且窗口满足条件）。

#### 请求示例

```bash
curl -sS -X POST "http://127.0.0.1:3001/api/groups/12/credentials/202/observation-refresh" \
  -H "Authorization: Bearer $AUTH_KEY" \
  -H "Content-Type: application/json" \
  -d '{}'
```

#### 响应示例

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "state": "fresh",
    "snapshot": {
      "plan_summary": {
        "name": "Pro 20x",
        "level": "elite"
      },
      "account_summary": {
        "display_name": "Owner",
        "email": "one@example.com",
        "organization_name": "Example Org"
      },
      "quota_windows": [
        {
          "id": "primary",
          "label": "5h",
          "label_key": "session",
          "scope": "account",
          "unit": "percent",
          "used": 20,
          "limit": 100,
          "remaining": 80,
          "utilization": 0.2,
          "reset_at_ms": 1800000600000,
          "window_seconds": 18000,
          "state": "available",
          "is_primary": true,
          "observed_usage": {
            "window_start_ms": 1799982600000,
            "window_end_ms": 1800000600000,
            "source": "usage_stats",
            "data_complete": true,
            "usage_complete": true,
            "pricing_complete": true,
            "request_count": 12,
            "input_tokens": 12000,
            "output_tokens": 3000,
            "total_tokens": 15000,
            "estimated_reference_cost_nano_usd": "1234567890",
            "last_used_at_ms": 1799999880000
          }
        }
      ],
      "credits": {
        "balance": "12.5",
        "has_credits": true,
        "unlimited": false,
        "observed_at_ms": 1800000000000
      },
      "reset_credits_available": 1,
      "reset_credits": [
        {
          "expires_at_ms": 1800600000000
        }
      ]
    },
    "observation_version": 4,
    "observed_at_ms": 1800000000000,
    "last_attempt_at_ms": 1799999998000
  }
}
```

#### 错误与注意事项

- `400 BAD_REQUEST`：非法路径 ID。
- `400 INVALID_JSON` / `413 REQUEST_TOO_LARGE`：body 解析失败或超限。
- `400 VALIDATION_FAILED`：分组不是 `subscription`，或通道不支持额度观测；参数/目标解析失败等也可能映射为验证错误。
- `404 NOT_FOUND`：分组或凭据不存在/不属于该分组。
- `502 BAD_GATEWAY`：上游观测失败（`observation_upstream_failed`）、授权失败（`observation_authorization_failed`）、访问被拒绝（`observation_access_denied`）或 payload 无效（`observation_payload_invalid`）。此时失败元数据已写入观测；若之前为 `fresh`，仍保留 last-known-good 快照和 `state=fresh`，但 HTTP 返回错误；需重新 `GET` 详情查看保存状态。
- 部分成功返回 `200`：可能 `state="fresh"` 且 `last_error_code="observation_partial"`（保留旧配额）或 `state="stale"`（无可用配额且已有旧配额/不可用）。
- 不自动重置/消耗重置卡；重置卡后刷新由 `reset-credits/consume` 触发。
- 处理 `401` 时最多强制刷新一次订阅令牌并重试观测；并发请求共享同一单飞结果。
- 该 handler 不额外设置 `no-store`，但响应不包含凭据明文。

### 6. `POST /api/groups/:group_id/credentials/:credential_id/refresh`

#### 方法与路径

`POST /api/groups/:group_id/credentials/:credential_id/refresh`

#### 权限 / 幂等 / 审计

- 管理员权限；无 `Idempotency-Key`；每次请求都会尝试强制刷新订阅令牌；审计：`group_credential_refresh` / `group_credential` / `group:<group_id>/credential:<credential_id>`。

#### 路径参数

| 参数 | 位置 | 约束 |
| --- | --- | --- |
| `group_id` | path | 非 0 正整数 |
| `credential_id` | path | 非 0 正整数，且属于该分组 |

#### 查询参数

无。

#### 请求体 / 表单解析

可选空 JSON 对象：空 body 或 `{}`；其他 `400 INVALID_JSON`；超限 `413 REQUEST_TOO_LARGE`。

#### 响应字段

`CredentialItemResponse`（见“凭据集合”）。仅强制刷新订阅令牌，不刷新账号额度观测；订阅凭据会带缓存的 `observation`（无则 `unavailable`），但不附加 `daily_usage` 等活动字段或 `observed_usage`。成功响应设置 `Cache-Control: no-store` 与 `Pragma: no-cache`。

#### 请求示例

```bash
curl -sS -X POST "http://127.0.0.1:3001/api/groups/12/credentials/202/refresh" \
  -H "Authorization: Bearer $AUTH_KEY" \
  -H "Content-Type: application/json" \
  -d '{}'
```

#### 响应示例

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "name": "ops-account",
    "model_cooldowns": [],
    "credential_id": 202,
    "connection_type": "subscription",
    "secret_version": 2,
    "mask": "o***e@example.com",
    "account": {
      "email": "one@example.com",
      "email_mask": "o***e@example.com",
      "expires_at_ms": 1830000000000,
      "last_refresh_at_ms": 1800000000000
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
    "recent_success_count": 0,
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
```

#### 错误与注意事项

- `400 BAD_REQUEST`：非法路径 ID。
- `400 INVALID_JSON` / `413 REQUEST_TOO_LARGE`：body 解析失败或超限。
- `403 FORBIDDEN`：分组不是 `subscription`（`loadSubscriptionCredentialTarget` 返回 `ErrForbidden`）。
- `404 NOT_FOUND`：分组或凭据不存在/不属于该分组；分组不存在时消息可能是 `Credential not found`（该 operation 的 404 文案选择）。
- `400 VALIDATION_FAILED`：分组 `channel_id` 为空。
- `503 AUTHORIZATION_UNAVAILABLE`：服务未配置 token 刷新/恢复实现。
- `503 CREDENTIAL_REFRESH_TEMPORARILY_UNAVAILABLE`、`409 CREDENTIAL_REAUTHORIZATION_REQUIRED`、`409 CREDENTIAL_AUTH_OUTCOME_UNKNOWN`、`502 BAD_GATEWAY`、`500 INTERNAL_SERVER_ERROR`：上游刷新失败/结果不确定/刷新后身份变化/内部错误等。处于 `reauthorization_required` 或 `outcome_unknown` 的凭据会尝试通过恢复流程刷新；是否成功以响应为准。
- 不消耗重置卡，不修改额度观测快照；观测刷新请使用独立接口。

### 7. `POST /api/groups/:group_id/credentials/:credential_id/reset-credits/consume`

#### 方法与路径

`POST /api/groups/:group_id/credentials/:credential_id/reset-credits/consume`

#### 权限 / 幂等 / 审计

- 管理员权限；必须提供合法 `Idempotency-Key`（规范小写 UUID v4）；审计：`group_credential_reset_credit_consume` / `group_credential` / `group:<group_id>/credential:<credential_id>`。

#### 路径参数

| 参数 | 位置 | 约束 |
| --- | --- | --- |
| `group_id` | path | 非 0 正整数 |
| `credential_id` | path | 非 0 正整数，且属于该分组 |

#### 查询参数

无。

#### 请求体 / 表单解析

可选空 JSON 对象：空 body 或 `{}`；其他 `400 INVALID_JSON`；超 `32 MiB` `413 REQUEST_TOO_LARGE`。先校验路径与 `Idempotency-Key`，再解析 JSON body。

#### 响应字段

`ResetCreditConsumeResponse`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `status` | string | 固定 `succeeded` |
| `windows_reset` | int | 被重置的窗口数，>= 0 |
| `redeemed_at_ms` | int64，可选 | 上游兑换时间 |
| `observation` | object，可选 | 重置后的观测（首次成功会尝试执行一次 `observationRefreshAfterReset` 刷新） |
| `observation_pending` | bool，可选 | 仅 true 时出现：观测未 fresh、刷新失败、目标变化或刷新仍在进行 |
| `replayed` | bool | 是否来自已成功操作的幂等重放 |

首次成功时，服务端会尽力恢复凭据运行时健康（清除模型冷却、恢复运行时冷却/黑名单状态并清理问题统计状态）；该恢复失败不改变成功响应（仍返回 `200` 与 `status: succeeded`），只记录告警日志。幂等重放只读取已保存结果并查询当前观测，不会再次恢复运行时状态或重新消耗上游重置卡。调用方若需确认运行时健康/状态，请重新调用 `GET /api/groups/:group_id/credentials/:credential_id` 或观察接口。

#### 请求示例

```bash
curl -sS -X POST "http://127.0.0.1:3001/api/groups/12/credentials/202/reset-credits/consume" \
  -H "Authorization: Bearer $AUTH_KEY" \
  -H "Content-Type: application/json" \
  -H "Idempotency-Key: 9f0f4c32-89d2-4bcb-9e19-052940dc2f16" \
  -d '{}'
```

#### 响应示例

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "status": "succeeded",
    "windows_reset": 1,
    "redeemed_at_ms": 1800000123456,
    "observation": {
      "state": "fresh",
      "snapshot": {
        "plan_summary": {
          "name": "Pro 20x",
          "level": "elite"
        },
        "quota_windows": [
          {
            "id": "primary",
            "label": "5h",
            "label_key": "session",
            "scope": "account",
            "unit": "percent",
            "used": 0,
            "limit": 100,
            "remaining": 100,
            "utilization": 0,
            "reset_at_ms": 1800001800000,
            "window_seconds": 18000,
            "state": "available",
            "is_primary": true
          }
        ],
        "reset_credits_available": 0
      },
      "observation_version": 5,
      "observed_at_ms": 1800000123456,
      "last_attempt_at_ms": 1800000120000
    },
    "replayed": false
  }
}
```

#### 错误与注意事项

- `400 BAD_REQUEST`：非法路径 ID。
- `428 IDEMPOTENCY_KEY_REQUIRED` / `400 INVALID_IDEMPOTENCY_KEY`：幂等头缺失或格式错误。
- `400 INVALID_JSON` / `413 REQUEST_TOO_LARGE`：body 非法或超限。
- `400 VALIDATION_FAILED`：分组不是 `subscription`、通道不支持额度观测，或通道不支持重置卡动作。
- `404 NOT_FOUND`：分组或凭据不存在/不属于该分组。
- `409 IDEMPOTENCY_KEY_REUSED`：相同键用于不同分组/凭据/身份/上游目标。
- `409 CREDENTIAL_REAUTHORIZATION_REQUIRED`：准备或兑换阶段上游 401/403，需重新授权。
- `409 RESET_CREDIT_UNAVAILABLE`：上游 409/404 或准备阶段 409，无可用重置卡。
- `502 RESET_CREDIT_REJECTED`：上游其他拒绝；`503 RESET_CREDIT_PREPARATION_FAILED`：准备失败（未消耗，可同键重试）；`503 RESET_CREDIT_OUTCOME_UNKNOWN`：结果不确定（必须用同键重试；新键会被拒绝，直到该凭据有最新成功记录）。
- 成功响应即使后续观测刷新失败仍返回 `200`、`status: succeeded`，并通过 `observation_pending: true`（以及可选的错误观测）提示；此时可用新键继续下一次重置（若提供方还有卡）。
- 幂等重放的 `observation` 来自 `GetCredentialObservation` 缓存读取，不会再次调用上游观测刷新；若观测不是 `fresh` 或刷新仍在进行，`observation_pending` 为 `true`。
- 上游返回结果中 `status` 非 `succeeded` 或 `windows_reset < 0` 被视为结果未知。
- 此接口不设置 `no-store` 响应头，但响应不含凭据明文。

### 8. `POST /api/groups/:group_id/credentials/:credential_id/reveal`

#### 方法与路径

`POST /api/groups/:group_id/credentials/:credential_id/reveal`

#### 权限 / 幂等 / 审计

- 管理员权限；无 `Idempotency-Key`；审计：`group_credential_reveal` / `group_credential` / `group:<group_id>/credential:<credential_id>`。

#### 路径参数

| 参数 | 位置 | 约束 |
| --- | --- | --- |
| `group_id` | path | 非 0 正整数 |
| `credential_id` | path | 非 0 正整数，且属于该分组 |

#### 查询参数

无。

#### 请求体 / 表单解析

可选空 JSON 对象：空 body 或 `{}`；非空对象等返回 `400 INVALID_JSON`。

#### 响应字段

`CredentialRevealResult`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `credential_id` | uint | 凭据 ID |
| `credential` | object | 通道规范化后的明文凭据 JSON 对象（`json.RawMessage`）；不是字符串转义 |
| `revealed_at_ms` | int64 | 揭示时间（UTC 毫秒） |

仅允许 `api_key` 连接类型；`subscription` 分组固定返回 `403 FORBIDDEN`。成功响应设置 `Cache-Control: no-store` 与 `Pragma: no-cache`。

#### 请求示例

```bash
curl -sS -X POST "http://127.0.0.1:3001/api/groups/12/credentials/101/reveal" \
  -H "Authorization: Bearer $AUTH_KEY" \
  -H "Content-Type: application/json" \
  -d '{}'
```

#### 响应示例

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "credential_id": 101,
    "credential": {
      "api_key": "sk-placeholder-test-key"
    },
    "revealed_at_ms": 1800000000000
  }
}
```

#### 错误与注意事项

- `400 BAD_REQUEST`：非法路径 ID。
- `400 INVALID_JSON` / `413 REQUEST_TOO_LARGE`：body 解析失败/超限。
- `403 FORBIDDEN`：分组为 `subscription`。
- `404 NOT_FOUND`：分组不存在（`Group not found`）或凭据不存在/不属于分组（`Credential not found`）。
- `400 VALIDATION_FAILED`：分组 `channel_id` 为空。
- `500 INTERNAL_SERVER_ERROR`：凭据解密/通道校验失败、时间戳错误。
- 响应包含明文；这是显式秘密出口，调用方需确保传输安全与不落日志/缓存。

### 9. `POST /api/groups/:group_id/credentials/:credential_id/download`

#### 方法与路径

`POST /api/groups/:group_id/credentials/:credential_id/download`

#### 权限 / 幂等 / 审计

- 管理员权限；无 `Idempotency-Key`；审计：`group_credential_download` / `group_credential` / `group:<group_id>/credential:<credential_id>`。

#### 路径参数

| 参数 | 位置 | 约束 |
| --- | --- | --- |
| `group_id` | path | 非 0 正整数 |
| `credential_id` | path | 非 0 正整数，且属于该分组 |

#### 查询参数

无。

#### 请求体 / 表单解析

可选空 JSON 对象：空 body 或 `{}`；其他 `400 INVALID_JSON`。

#### 响应字段

`CredentialDownloadResult`（`content` 不出现）：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `filename` | string | 安全文件名：`<sanitized-channel>-<sanitized-email>.json`；邮箱清洗后为空时用 `credential-<id>`，通道为空时回退 `subscription` |
| `credential` | object | 提供方规范化后的订阅凭据 JSON 对象（明文） |

仅允许 `subscription` 分组；`api_key` 分组返回 `403 FORBIDDEN`。成功响应设置 `Cache-Control: no-store` 与 `Pragma: no-cache`。

#### 请求示例

```bash
curl -sS -X POST "http://127.0.0.1:3001/api/groups/12/credentials/202/download" \
  -H "Authorization: Bearer $AUTH_KEY" \
  -H "Content-Type: application/json" \
  -d '{}'
```

#### 响应示例

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "filename": "codex-one-example.com.json",
    "credential": {
      "type": "codex",
      "access_token": "placeholder-access-token",
      "refresh_token": "placeholder-refresh-token",
      "account_id": "account-placeholder",
      "email": "one@example.com",
      "expired": "2035-01-01T00:00:00Z"
    }
  }
}
```

#### 错误与注意事项

- `400 BAD_REQUEST`：非法路径 ID。
- `400 INVALID_JSON` / `413 REQUEST_TOO_LARGE`：body 解析失败/超限。
- `403 FORBIDDEN`：分组不是 `subscription`。
- `404 NOT_FOUND`：分组或凭据不存在/不属于分组（该 operation 的 404 文案为 `Credential not found`）。
- `400 VALIDATION_FAILED`：分组 `channel_id` 为空。
- `500 INTERNAL_SERVER_ERROR`：解密/提供方解析失败或 canonical 为空。
- 这是 JSON 响应内的文件导出结构，不设置 `Content-Disposition`；客户端使用 `filename` 与 `credential` 自行生成下载文件。
- 响应包含订阅 token 明文；需严格限制访问与日志。

### 10. `PUT /api/groups/:group_id/credentials/:credential_id`

#### 方法与路径

`PUT /api/groups/:group_id/credentials/:credential_id`

#### 权限 / 幂等 / 审计

- 管理员权限；无 `Idempotency-Key`（按请求内容直接更新）；审计：`group_credential_update` / `group_credential` / `group:<group_id>/credential:<credential_id>`。

#### 路径参数

| 参数 | 位置 | 约束 |
| --- | --- | --- |
| `group_id` | path | 非 0 正整数 |
| `credential_id` | path | 非 0 正整数，且属于该分组 |

#### 查询参数

无。

#### 请求体 / 表单解析

严格 JSON 对象，字段均为可选（使用 `optionalField`）。必须至少提供以下四个字段之一，否则 `400 BAD_REQUEST`。

| 字段 | 类型 | `null` 语义 | 约束 |
| --- | --- | --- | --- |
| `name` | string | 拒绝（`400 VALIDATION_FAILED`） | 去除首尾空白后按 Unicode rune 计数 <=255，不得含控制字符；空白/空字符串允许，用于清空别名 |
| `status` | string | 拒绝（`400 VALIDATION_FAILED`） | 仅 `active` 或 `disabled` |
| `weight_manual` | int | 清除手动权重（写入 NULL） | 非 null 时必须 `1 <= value <= 100`；不能是小数/字符串 |
| `proxy` | object | 清除凭据代理覆盖（写入 NULL） | 非 null 时按 `outboundproxy.Normalize` 归一化；仅允许 `direct` 或 `custom`（`inherit` 会被拒绝），`custom` 可带 `url` 或 `proxy_id`（二者互斥）；分组通道必须支持出站代理；`proxy_id` 必须指向存在且启用的托管代理；对象内未知字段会导致 `400 INVALID_JSON` |

未知顶层字段、重复字段、类型错误返回 `400 INVALID_JSON`。`name`/`status`/`weight_manual`/`proxy` 全为未提供（如 `{}`）返回 `400 BAD_REQUEST`。`weight_manual` 与 `proxy` 的显式 `null` 合法且分别清除对应覆盖值；`name`/`status` 的 `null` 非法。

#### 响应字段

`CredentialItemResponse`（见“凭据集合”）。映射路径不补齐 `daily_usage`/活动字段/`observed_usage`，且当前不赋值 `auth_error_code`；订阅凭据会带缓存 `observation`（含 `unavailable` 形态）。不返回凭据明文。

#### 请求示例

```bash
curl -sS -X PUT "http://127.0.0.1:3001/api/groups/12/credentials/101" \
  -H "Authorization: Bearer $AUTH_KEY" \
  -H "Content-Type: application/json" \
  -d '{"name":"primary","status":"active","weight_manual":80,"proxy":{"mode":"direct"}}'
```

#### 响应示例

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "name": "primary",
    "model_cooldowns": [],
    "credential_id": 101,
    "connection_type": "api_key",
    "secret_version": 1,
    "mask": "sk-p****-key",
    "account": {},
    "auth_state": "ready",
    "configured_status": "active",
    "effective_status": "available",
    "weight": 80,
    "recent_success_count": 0,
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
      "configured_mode": "direct",
      "effective_mode": "direct",
      "effective_source": "credential",
      "has_auth": false
    }
  }
}
```

#### 错误与注意事项

- `400 BAD_REQUEST`：非法路径 ID；请求未提供任何可更新字段。
- `400 INVALID_JSON` / `413 REQUEST_TOO_LARGE`：严格 JSON 错误/未知/重复字段/超限。
- `400 VALIDATION_FAILED`：`name` 非法（null/超过 255 rune/控制字符）、`status` 非法、`weight_manual` 超出 1..100、`proxy` 非 `direct`/`custom` 或配置非法、通道不支持出站代理、代理引用不存在/禁用等。
- `404 NOT_FOUND`：分组或凭据不存在/不属于分组。
- `500 INTERNAL_SERVER_ERROR`：数据库/注册表不一致、时间版本递增失败、代理加密/解析失败等。
- 仅改 `name` 时只更新展示元数据与注册表名称，不触碰调度/健康/凭据密文；其他变更按服务层做持久化与运行时同步。
- 状态/权重变更必须考虑分组级禁用、分组权重 0 以及 `auth_state` 对 `effective_status` 的影响；`configured_status` 与 `effective_status` 不同是预期情况。

### 11. `POST /api/groups/:group_id/credentials/:credential_id/restore`

#### 方法与路径

`POST /api/groups/:group_id/credentials/:credential_id/restore`

#### 权限 / 幂等 / 审计

- 管理员权限；无 `Idempotency-Key`；审计：`group_credential_restore` / `group_credential` / `group:<group_id>/credential:<credential_id>`。

#### 路径参数

| 参数 | 位置 | 约束 |
| --- | --- | --- |
| `group_id` | path | 非 0 正整数 |
| `credential_id` | path | 非 0 正整数，且属于该分组 |

#### 查询参数

无。

#### 请求体 / 表单解析

可选空 JSON 对象：空 body 或 `{}`；其他 `400 INVALID_JSON`。本接口不接受恢复 proof；普通恢复不需要 proof。

#### 响应字段

`CredentialItemResponse`（见“凭据集合”）。成功响应不补齐活动/观测用量字段；订阅凭据可能带缓存观测。

#### 请求示例

```bash
curl -sS -X POST "http://127.0.0.1:3001/api/groups/12/credentials/101/restore" \
  -H "Authorization: Bearer $AUTH_KEY" \
  -H "Content-Type: application/json" \
  -d '{}'
```

#### 响应示例

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "name": "primary",
    "model_cooldowns": [],
    "credential_id": 101,
    "connection_type": "api_key",
    "secret_version": 1,
    "mask": "sk-p****-key",
    "account": {},
    "auth_state": "ready",
    "configured_status": "active",
    "effective_status": "available",
    "weight": 50,
    "recent_success_count": 0,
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
```

#### 错误与注意事项

- 仅当凭据处于可恢复状态（`effective_status` 为 `cooldown` 或 `blacklisted`，或存在未过期的模型冷却）时允许；否则返回 `409 INVALID_CREDENTIAL_STATE`。
- 恢复成功后清除模型冷却、运行时冷却/黑名单与问题状态（不清除历史成功/失败计数）；不发送任何上游请求，也不修改存储的凭据数据。
- `400 BAD_REQUEST`：非法路径 ID。
- `400 INVALID_JSON` / `413 REQUEST_TOO_LARGE`：body 解析失败/超限。
- `404 NOT_FOUND`：分组或凭据不存在/不属于分组。
- `400 VALIDATION_FAILED`：分组 `channel_id` 为空。
- 订阅分组也允许调用本接口做普通恢复；但带 `restore_proof` 的 `test/restore` 对订阅分组返回 `403 FORBIDDEN`。
- 不能恢复 `disabled` 凭据（其 `effective_status=disabled`），需先通过更新/批量启用改为 `active`。

### 12. `DELETE /api/groups/:group_id/credentials/:credential_id`

#### 方法与路径

`DELETE /api/groups/:group_id/credentials/:credential_id`

#### 权限 / 幂等 / 审计

- 管理员权限；无 `Idempotency-Key`；审计：`group_credential_delete` / `group_credential` / `group:<group_id>/credential:<credential_id>`。

#### 路径参数

| 参数 | 位置 | 约束 |
| --- | --- | --- |
| `group_id` | path | 非 0 正整数 |
| `credential_id` | path | 非 0 正整数，且属于该分组 |

#### 查询参数

无。

#### 请求体 / 表单解析

可选空 JSON 对象：空 body 或 `{}`；其他 `400 INVALID_JSON`。

#### 响应字段

成功响应无 `data` 字段（`SuccessI18n(..., nil)` 且 `data` 为 `omitempty`）：

```json
{
  "code": 0,
  "message": "Success"
}
```

#### 请求示例

```bash
curl -sS -X DELETE "http://127.0.0.1:3001/api/groups/12/credentials/101" \
  -H "Authorization: Bearer $AUTH_KEY" \
  -H "Content-Type: application/json" \
  -d '{}'
```

#### 响应示例

```json
{
  "code": 0,
  "message": "Success"
}
```

#### 错误与注意事项

- `400 BAD_REQUEST`：非法路径 ID。
- `400 INVALID_JSON` / `413 REQUEST_TOO_LARGE`：body 解析失败/超限。
- `404 NOT_FOUND`：分组或凭据不存在/不属于分组。
- `400 VALIDATION_FAILED`：分组 `channel_id` 为空。
- `500 INTERNAL_SERVER_ERROR`：数据库/注册表不一致或事务失败。
- 删除会移除数据库凭据记录、运行时注册表条目并重置该凭据的内存统计；重复删除同一 ID 将返回 `404 NOT_FOUND`。
- 审计记录 locator 在请求开始解析，非法 ID 的失败调用 locator 为 `group:unknown/credential:unknown` 等安全值。

### 13. `POST /api/groups/:group_id/credentials/:credential_id/test`

#### 方法与路径

`POST /api/groups/:group_id/credentials/:credential_id/test`

#### 权限 / 幂等 / 审计

- 管理员权限；无 `Idempotency-Key`；不写变更审计；探测不修改凭据的持久化状态、冷却/黑名单/禁用状态。

#### 路径参数

| 参数 | 位置 | 约束 |
| --- | --- | --- |
| `group_id` | path | 非 0 正整数 |
| `credential_id` | path | 非 0 正整数，且属于该分组 |

#### 查询参数

无。

#### 请求体 / 表单解析

可选请求体：空 body/仅空白视为未提供字段；否则必须是严格 JSON 对象，允许字段：

| 字段 | 类型 | 约束 |
| --- | --- | --- |
| `protocol` | string，可选 | 必须为受支持协议之一：`openai-completions`、`openai-responses`、`openai-images`、`openai-embeddings`、`openai-decisions`、`codex-live`、`rerank`、`decisions`、`audio-speech`、`anthropic`、`gemini`、`gemini-embeddings`、`gemini-decisions`、`mistral`；显式 `null` 返回 `400 VALIDATION_FAILED` |
| `model` | string，可选 | 去除首尾空白后非空、UTF-8 字节长度 <=255、不得含控制字符；显式 `null` 返回 `400 VALIDATION_FAILED` |

未知字段/重复字段/非 JSON 对象返回 `400 INVALID_JSON`；`model`/`protocol` 约束不满足返回 `400 VALIDATION_FAILED`。未提供字段时使用分组当前验证协议/模型配置；最终探测目标由 `buildGroupValidationTarget` 校验，目标非法返回 `400 VALIDATION_FAILED`。探测执行器会在满足条件时尝试协议回退，响应 `protocol` 为实际最后一次/成功的协议。

仅支持 `api_key` 分组；订阅分组返回 `403 FORBIDDEN`。分组停用也可探测：服务会为停用分组编译临时视图，不发布运行时快照。

#### 响应字段

`CredentialProbeResponse`（见“下载、探测、批量与导入结果”）：`outcome`、`model`、`protocol`、`latency_ms`、`reason`（可为 null）、可选 `error_detail`、`can_restore`、`restore_proof`（可为 null）、`tested_at_ms`。

- `outcome=passed`：HTTP 200，`reason=null`；仅当被探测凭据当前仍为 `active` + blacklisted、且目标签名/凭据版本/代理/失败代际/冷却未变化时返回 `can_restore=true` 与非空 `restore_proof`，否则 `can_restore=false`、`restore_proof=null`。
- `outcome=failed`：HTTP 200，`reason` 为 `invalid_credential` 或 `model_unavailable`。
- `outcome=inconclusive`：HTTP 200，`reason` 为 `rate_limited`、`timeout`、`upstream_error`、`probe_incompatible`、`unknown`。
- `error_detail` 仅包含安全分级元数据（如 `HTTP 401 · request_id=...` 与脱敏摘要），不包含上游原始 body/头或 API key。

#### 请求示例

```bash
curl -sS -X POST "http://127.0.0.1:3001/api/groups/12/credentials/101/test" \
  -H "Authorization: Bearer $AUTH_KEY" \
  -H "Content-Type: application/json" \
  -d '{"protocol":"openai-completions","model":"gpt-4o"}'
```

#### 响应示例

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "outcome": "passed",
    "model": "gpt-4o",
    "protocol": "openai-completions",
    "latency_ms": 412,
    "reason": null,
    "can_restore": false,
    "restore_proof": null,
    "tested_at_ms": 1800000000000
  }
}
```

#### 错误与注意事项

- `400 BAD_REQUEST`：非法路径 ID。
- `400 INVALID_JSON`：请求体非 JSON 对象、未知/重复字段、字段类型错误。
- `400 VALIDATION_FAILED`：协议/模型非法、探测目标无效、通道无法构造目标等。
- `403 FORBIDDEN`：分组为 `subscription`。
- `404 NOT_FOUND`：分组或凭据不存在/不属于分组。
- `413 REQUEST_TOO_LARGE`：body 超过 `32 MiB`。
- `500 INTERNAL_SERVER_ERROR`：内部执行/加密/探测准备失败等。
- 已完成的探测（包括上游鉴权失败、限流、超时）返回 `200` 与 `outcome` 数据，不返回错误包裹；只有请求/准备失败才返回 HTTP 错误。
- 探测本身不会改变凭据健康状态；若要恢复处于黑名单的凭据，需用 `restore_proof` 调用 `test/restore` 或普通 `restore`。

### 14. `POST /api/groups/:group_id/credentials/:credential_id/test/restore`

#### 方法与路径

`POST /api/groups/:group_id/credentials/:credential_id/test/restore`

#### 权限 / 幂等 / 审计

- 管理员权限；无 `Idempotency-Key`；审计：`group_credential_test_restore` / `group_credential` / `group:<group_id>/credential:<credential_id>`。

#### 路径参数

| 参数 | 位置 | 约束 |
| --- | --- | --- |
| `group_id` | path | 非 0 正整数 |
| `credential_id` | path | 非 0 正整数，且属于该分组 |

#### 查询参数

无。

#### 请求体 / 表单解析

严格 JSON 对象，必需字段：

| 字段 | 类型 | 约束 |
| --- | --- | --- |
| `restore_proof` | string | 非空（去除首尾空白后）；由 `POST .../test` 在 `can_restore=true` 时返回。缺失/null/空字符串在服务层校验为 `400 VALIDATION_FAILED`；非对象/未知字段/重复字段为 `400 INVALID_JSON` |

#### 响应字段

`CredentialItemResponse`（见“凭据集合”），恢复后的状态通常为 `effective_status=available`、`recovery.mode=none`。映射路径不补齐活动/观测用量字段，订阅凭据带缓存观测；不返回凭据明文。

#### 请求示例

```bash
curl -sS -X POST "http://127.0.0.1:3001/api/groups/12/credentials/101/test/restore" \
  -H "Authorization: Bearer $AUTH_KEY" \
  -H "Content-Type: application/json" \
  -d '{"restore_proof":"opaque-restore-proof-placeholder"}'
```

#### 响应示例

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "name": "primary",
    "model_cooldowns": [],
    "credential_id": 101,
    "connection_type": "api_key",
    "secret_version": 1,
    "mask": "sk-p****-key",
    "account": {},
    "auth_state": "ready",
    "configured_status": "active",
    "effective_status": "available",
    "weight": 50,
    "recent_success_count": 0,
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
```

#### 错误与注意事项

- `400 BAD_REQUEST`：非法路径 ID。
- `400 INVALID_JSON`：body 非对象、未知/重复字段、字段类型错误。
- `400 VALIDATION_FAILED`：`restore_proof` 缺失/null/空白或非法。
- `403 FORBIDDEN`：分组为 `subscription`（且提供了非空 proof）。
- `404 NOT_FOUND`：分组或凭据不存在/不属于分组。
- `409 CREDENTIAL_VERSION_CONFLICT`：proof 与当前状态不匹配——包括 proof 伪造/已使用、凭据不再 active+blacklisted、凭据密钥版本/密文/代理/身份代际变化、失败代际变化、冷却变化，或分组验证目标（验证协议/模型、headers、参数、代理等）变化导致 target signature 变化。
- `500 INTERNAL_SERVER_ERROR`：内部运行时快照不可用等。
- proof 不透明且绑定目标与凭据状态；成功恢复后再次使用同一 proof 会因状态不再满足而返回 `409 CREDENTIAL_VERSION_CONFLICT`。
- 成功恢复清除黑名单、模型冷却与问题状态，保留历史成功/失败计数；不请求上游。
- 本接口专门用于“测试通过后恢复黑名单凭据”；普通恢复（无需 proof）使用 `POST .../restore`。

### 15. `POST /api/groups/:group_id/credentials/batch`

#### 方法与路径

`POST /api/groups/:group_id/credentials/batch`

#### 权限 / 幂等 / 审计

- 管理员权限；无 `Idempotency-Key`；审计：`group_credentials_batch` / `group_credential` / `group:<group_id>/credentials`。

#### 路径参数

| 参数 | 位置 | 约束 |
| --- | --- | --- |
| `group_id` | path | 非 0 正整数 |

#### 查询参数

无。

#### 请求体 / 表单解析

严格 JSON 对象：

| 字段 | 类型 | 约束 |
| --- | --- | --- |
| `action` | string | 必填；`enable`、`disable`、`delete`、`restore` |
| `credential_ids` | uint[]，可选 | 显式 ID 列表；非 `scope=all` 时长度必须 `1..100`，全部 `>0` 且不重复（服务端排序后返回）；`scope=all` 时不得非空 |
| `scope` | string，可选 | 仅允许 `all`；只能与 `enable`/`disable`/`restore` 组合，不能用于 `delete`；`scope` 存在时不能同时提供非空 `credential_ids` |

规则汇总：

- `action=restore`：只能使用 `scope:"all"`，不能提供显式 `credential_ids`（`null`/缺失或空数组按服务端长度判断视为未提供）；只恢复实际处于可恢复状态的凭据。
- `action=delete`：不能使用 `scope:"all"`；只能用 1..100 个显式 ID。
- `scope:"all"`：对该分组全部凭据生效；不允许同时提供显式 ID；允许 `action=enable|disable|restore`（delete 除外）。
- 显式 ID 路径：所有 ID 必须存在且属于该分组，否则 `404 NOT_FOUND` 且无部分变更；任何非法 action/scope/ID 列表返回 `400 VALIDATION_FAILED`。
- `action=enable|disable` 不要求当前状态；`action=delete` 删除记录并移除运行时；`action=restore` 只处理实际处于 cooldown/blacklisted/模型冷却的凭据，跳过健康/禁用/非 ready 凭证。

未知字段/重复字段/类型错误返回 `400 INVALID_JSON`。

#### 响应字段

`CredentialBatchResponse`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `affected_credential_ids` | uint[] | 显式 ID 时按排序后的请求 ID 返回；`scope=all` 时按数据库 ID 升序的匹配凭据（`restore` 时只包含实际恢复的 ID，可能为空数组 `[]`） |
| `summary` | object | `CredentialSummaryResponse`，变更后**整个分组**的运行时统计 |

#### 请求示例

```bash
curl -sS -X POST "http://127.0.0.1:3001/api/groups/12/credentials/batch" \
  -H "Authorization: Bearer $AUTH_KEY" \
  -H "Content-Type: application/json" \
  -d '{"action":"disable","credential_ids":[102,101]}'
```

#### 响应示例

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "affected_credential_ids": [
      101,
      102
    ],
    "summary": {
      "total": 2,
      "available": 0,
      "cooldown": 0,
      "blacklisted": 0,
      "disabled": 2
    }
  }
}
```

#### 错误与注意事项

- `400 BAD_REQUEST`：非法 `group_id`。
- `400 VALIDATION_FAILED`：`action` 非法；`restore` 未使用 `scope=all` 或带了 ID；`delete` 使用 `scope=all`；`scope=all` 同时带非空 `credential_ids`；显式 ID 数量不在 1..100、含 0 或重复；其他非法组合。
- `400 INVALID_JSON` / `413 REQUEST_TOO_LARGE`：严格 JSON 错误/超限。
- `404 NOT_FOUND`：分组不存在，或显式 ID 中有凭据不存在/不属于该分组（拒绝整批，不做部分变更）。
- `400 VALIDATION_FAILED`：分组 `channel_id` 为空。
- `503 CONTROL_RECOVERY_PENDING` / `500 INTERNAL_SERVER_ERROR`：存在未恢复的先前操作阻断，或注册表/事务补偿失败。
- 显式 `restore` 不被接受；批量恢复必须使用 `{"action":"restore","scope":"all"}`；恢复不修改持久化凭据，只清除运行时问题状态。
- `enable` 先持久化再发布运行时可路由权限；`disable`/`delete` 使用运行时先行与补偿，失败时保留/恢复一致性。
- 重复调用 `enable`/`disable` 具有幂等结果；重复 `delete` 会因 ID 不存在返回 `404`。
- 此接口不使用 `Idempotency-Key`；若需要去重请由调用方控制。

### 16. `POST /api/groups/:group_id/credentials/import`

#### 方法与路径

`POST /api/groups/:group_id/credentials/import`

#### 权限 / 幂等 / 审计

- 管理员权限；必须提供合法 `Idempotency-Key`（规范小写 UUID v4，见“幂等语义”）；审计：`group_credential_import` / `group_credential` / `group:<group_id>/credentials`。

#### 路径参数

| 参数 | 位置 | 约束 |
| --- | --- | --- |
| `group_id` | path | 非 0 正整数 |

#### 查询参数

无。

#### 请求体 / 表单解析

严格 JSON 对象：

| 字段 | 类型 | 约束 |
| --- | --- | --- |
| `credentials` | string | 必填（可为空字符串但会被校验拒绝）。按以下规则解析为若干凭据条目 |

凭据文本解析规则（`credentialInputEntries` / `normalizeCredentials`）：

1. 若整个 `credentials` 去除首尾空白后以 `{` 开头且整体是合法 JSON，则视为**单个**结构化凭据对象（不会按换行拆分为多个对象）。
2. 否则按 `\n` 拆分（`\r` 由 `TrimSpace` 去除）；丢弃空白行；去除每行首尾空白；最多 `5000` 个非空条目（超过返回 `400 VALIDATION_FAILED`）。
3. 每个条目：
   - 不以 `{` 开头：包装为 `{"api_key":"<trimmed line>"}`；
   - 以 `{` 开头：作为 JSON 对象交给通道 `ValidateCredential`；对 Google Vertex，`{"type":"service_account",...}` 且没有 `service_account_json` 外层时会被包装为 `{"service_account_json":"<原对象文本>"}`。
4. 通道校验失败返回 `400 VALIDATION_FAILED`，`data` 为 `{ "entry": <非空条目从 1 开始的序号>, "field": "credential" 或 "credential.<schema 字段>", "reason_code": ... }`；`field` 只暴露通道声明的安全字段名，`reason_code` 可为 `unknown_field`、`required`、`invalid_type`、`invalid_json`、`missing_required_field`、`conflicting_auth_methods`、`incomplete_auth_method`、`invalid_value`。
5. 条目按规范化 JSON 的加密哈希去重：请求内重复条目计入 `credentials_duplicated`；与分组已有凭据重复的条目也计入 `credentials_duplicated`；其余新增。
6. 没有任何非空条目 -> `400 VALIDATION_FAILED`。分组必须为 `api_key` 连接类型；`subscription` 分组返回 `400 VALIDATION_FAILED`。

请求体必须为严格 JSON 对象；未知字段（包括旧版 `keys`）、重复字段、类型错误均返回 `400 INVALID_JSON`；超过 `32 MiB` 返回 `413 REQUEST_TOO_LARGE`。

#### 响应字段

`CredentialImportResult`：`group_id`、`credentials_added`、`credentials_duplicated`。幂等重放返回第一次保存的同一 JSON（`data` 完全相同，无 `replayed` 字段）。

#### 请求示例

```bash
curl -sS -X POST "http://127.0.0.1:3001/api/groups/12/credentials/import" \
  -H "Authorization: Bearer $AUTH_KEY" \
  -H "Content-Type: application/json" \
  -H "Idempotency-Key: 00000000-0000-4000-8000-0000000000c1" \
  -d '{"credentials":"sk-placeholder-one\nsk-placeholder-two\nsk-placeholder-one\n"}'
```

#### 响应示例

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "group_id": 12,
    "credentials_added": 2,
    "credentials_duplicated": 1
  }
}
```

#### 错误与注意事项

- `400 BAD_REQUEST`：非法 `group_id`。
- `428 IDEMPOTENCY_KEY_REQUIRED` / `400 INVALID_IDEMPOTENCY_KEY`：幂等键缺失/非法（在 JSON 解析之前检查）。
- `400 INVALID_JSON` / `413 REQUEST_TOO_LARGE`：JSON 解析失败/未知字段/超限。
- `400 VALIDATION_FAILED`：凭据文本为空、超过 5000 个条目、通道校验失败（带安全 `data`）、分组不是 `api_key` 等。
- `404 NOT_FOUND`：分组不存在（`Group not found`）。
- `409 IDEMPOTENCY_KEY_REUSED`：相同键用于不同分组或不同规范化条目集合（`data` 含 `operation_id`/`operation_kind`）。
- `410 IDEMPOTENCY_RESULT_EXPIRED`：结果已过 7 天保留期被压缩。
- `503 CONTROL_OPERATION_INCOMPLETE` / `503 CONTROL_RECOVERY_PENDING`：提交后的运行时恢复未完成/存在待恢复操作。
- `500 INTERNAL_SERVER_ERROR`：加密、注册表同步/内部状态失败。
- 幂等摘要忽略空行并对条目顺序不敏感（`TrimSpace` 后排序比较），但对每个非空条目文本（包括重复条目）敏感；同一键重放不会重复创建凭据，即使首次结果中的重复计数基于当时分组状态。
- 订阅分组不能通过本接口导入；请使用 Credential Stages + `connect`/创建分组。

### 17. `POST /api/groups/:group_id/credentials/connect/inspect`

#### 方法与路径

`POST /api/groups/:group_id/credentials/connect/inspect`

#### 权限 / 幂等 / 审计

- 管理员权限；无 `Idempotency-Key`；只读检查，不消费 Stage、不修改凭据、不写变更审计。

#### 路径参数

| 参数 | 位置 | 约束 |
| --- | --- | --- |
| `group_id` | path | 非 0 正整数 |

#### 查询参数

无。

#### 请求体 / 表单解析

严格 JSON 对象：

| 字段 | 类型 | 约束 |
| --- | --- | --- |
| `staged_credential_ids` | string[] | 必填；`1..1000` 个元素；每个元素去除首尾空白后非空；不允许重复（重复在归一化阶段返回 `400 VALIDATION_FAILED`）；服务端内部按字符串排序 |

未知字段/重复字段/类型错误返回 `400 INVALID_JSON`；超过 `32 MiB` 返回 `413 REQUEST_TOO_LARGE`。

检查前会校验目标分组必须是 `subscription` 且通道与分组一致；所有 Stage 必须存在、属于同一通道、状态为 `ready`、未过期且身份指纹非空。任一 Stage 不满足时不会返回部分检查结果，而是返回相应的冲突/过期/不匹配错误。

#### 响应字段

`CredentialConnectInspection`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `duplicated_stage_ids` | string[] | 连接时将被跳过的 Stage ID 列表（空数组 `[]` 表示无重复）。包括：身份已存在于分组且 `auth_state` 不是 `reauthorization_required`/`outcome_unknown` 的 Stage；以及本批次中同身份的后续 Stage（保留先出现者，其余列入）。`reauthorization_required`/`outcome_unknown` 的现有凭据视为可替换，不列为重复 |

#### 请求示例

```bash
curl -sS -X POST "http://127.0.0.1:3001/api/groups/12/credentials/connect/inspect" \
  -H "Authorization: Bearer $AUTH_KEY" \
  -H "Content-Type: application/json" \
  -d '{"staged_credential_ids":["11111111-1111-4111-8111-111111111111","22222222-2222-4222-8222-222222222222"]}'
```

#### 响应示例

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "duplicated_stage_ids": [
      "22222222-2222-4222-8222-222222222222"
    ]
  }
}
```

#### 错误与注意事项

- `400 BAD_REQUEST`：非法 `group_id`。
- `400 INVALID_JSON` / `413 REQUEST_TOO_LARGE`：请求体解析失败/超限。
- `400 VALIDATION_FAILED`：ID 列表为空/超过 1000/含空元素/含重复/分组不是 `subscription`/分组或 Stage 通道为空等。
- `404 NOT_FOUND`：分组不存在。
- `409 STAGED_CREDENTIAL_NOT_READY`：Stage 数量与请求不符（不存在）、状态不是 `ready`。
- `410 STAGED_CREDENTIAL_EXPIRED`：任一 Stage 已过 `expires_at_ms`。
- `409 STAGED_CREDENTIAL_CONSUMED`：任一 Stage 已被消费。
- `409 STAGED_CREDENTIAL_MISMATCH`：Stage 的通道/连接类型与分组不一致，或身份指纹为空。
- 本接口不消费 Stage；结果仅供调用方展示/确认，随后用 `POST .../connect` 真正连接。

### 18. `POST /api/groups/:group_id/credentials/connect`

#### 方法与路径

`POST /api/groups/:group_id/credentials/connect`

#### 权限 / 幂等 / 审计

- 管理员权限；必须提供合法 `Idempotency-Key`（规范小写 UUID v4）；审计：`group_credential_connect` / `group_credential` / `group:<group_id>/credentials`。

#### 路径参数

| 参数 | 位置 | 约束 |
| --- | --- | --- |
| `group_id` | path | 非 0 正整数 |

#### 查询参数

无。

#### 请求体 / 表单解析

严格 JSON 对象，字段与校验同 `connect/inspect`：

| 字段 | 类型 | 约束 |
| --- | --- | --- |
| `staged_credential_ids` | string[] | 必填；`1..1000` 个；去除首尾空白后非空、无重复（否则 `400 VALIDATION_FAILED`）；内部排序后参与幂等摘要与消费 |

未知字段/重复字段/类型错误返回 `400 INVALID_JSON`；超过 `32 MiB` 返回 `413 REQUEST_TOO_LARGE`。分组必须为 `subscription`，且所有 Stage 必须是该分组的通道、状态 `ready`、未过期；否则返回验证/不匹配/过期/已消费错误。

#### 响应字段

`CredentialImportResult`：`group_id`、`credentials_added`、`credentials_duplicated`。

语义：
- `credentials_added`：成功创建的新凭据数 + 对 `auth_state` 为 `reauthorization_required`/`outcome_unknown` 的现有同身份凭据执行替换（`secret_version+1`、`auth_state=ready`、清空 `auth_error_code`）的数量。
- `credentials_duplicated`：被跳过的 Stage 数（同身份已存在健康/其他不可替换凭据，或本批次内同身份后续 Stage）。
- 提供给连接的**每个** Stage（包括被跳过的重复 Stage）都会被标记为 `consumed`，并清空其密文/state hash。
- 幂等：相同键 + 相同排序后的 Stage ID 集合 + 相同分组重放第一次结果；其他情况下相同键返回 `409 IDEMPOTENCY_KEY_REUSED`；Stage 已消费后使用新键返回 `409 STAGED_CREDENTIAL_CONSUMED`。

#### 请求示例

```bash
curl -sS -X POST "http://127.0.0.1:3001/api/groups/12/credentials/connect" \
  -H "Authorization: Bearer $AUTH_KEY" \
  -H "Content-Type: application/json" \
  -H "Idempotency-Key: 33333333-3333-4333-8333-333333333333" \
  -d '{"staged_credential_ids":["11111111-1111-4111-8111-111111111111","22222222-2222-4222-8222-222222222222"]}'
```

#### 响应示例

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "group_id": 12,
    "credentials_added": 1,
    "credentials_duplicated": 1
  }
}
```

#### 错误与注意事项

- `400 BAD_REQUEST`：非法 `group_id`。
- `428 IDEMPOTENCY_KEY_REQUIRED` / `400 INVALID_IDEMPOTENCY_KEY`：幂等头缺失/非法（在 body 解析之前检查）。
- `400 INVALID_JSON` / `413 REQUEST_TOO_LARGE`：body 解析失败/超限。
- `400 VALIDATION_FAILED`：ID 列表为空/超过 1000/空元素/重复/分组不是 `subscription`/通道为空等。
- `404 NOT_FOUND`：分组不存在（消息为 `Group not found`）。Stage 缺失而不是分组缺失时返回 `409 STAGED_CREDENTIAL_NOT_READY`，不会返回 `404`。
- `409 STAGED_CREDENTIAL_NOT_READY` / `409 STAGED_CREDENTIAL_CONSUMED` / `410 STAGED_CREDENTIAL_EXPIRED` / `409 STAGED_CREDENTIAL_MISMATCH`：Stage 校验失败（与 inspect 相同；消息为空的分组通道导致验证错误）。
- `409 IDEMPOTENCY_KEY_REUSED`（`data` 含 `operation_id`、`operation_kind`）、`410 IDEMPOTENCY_RESULT_EXPIRED`、`503 CONTROL_OPERATION_INCOMPLETE`、`503 CONTROL_RECOVERY_PENDING`：幂等控制操作错误，见“幂等语义”。
- `500 INTERNAL_SERVER_ERROR`：事务/注册表/内部状态失败。
- 重复身份在当前实现中作为跳过/可替换处理，不是错误；输入列表的重复 ID 在归一化阶段返回 `VALIDATION_FAILED`。
- 连接操作要求 Stage 仍有效（ready 默认 30 分钟 TTL）；已过期需重新导入/授权。

## Credential Stages 路由

Stage 响应结构与枚举见“公共响应结构 → `CredentialStageResult`”。Stage 的密文 payload、OAuth state hash、PKCE verifier、device code 等不会出现在任何响应中。授权入口要求通道声明对应授权方式：浏览器 OAuth（`browser_oauth`）、设备 OAuth（`device_oauth`）或 OAuth 文件（`oauth_file`）；文件导入仅支持声明 `oauth_file` 的订阅通道。

### 19. `POST /api/credential-stages/authorizations`

#### 方法与路径

`POST /api/credential-stages/authorizations`

#### 权限 / 幂等 / 审计

- 管理员权限；无 `Idempotency-Key`；审计：`credential_stage_authorize` / `credential_stage`，初始 locator `new`，成功后覆盖为 `credential-stage:<stage_id>`（失败保持 `new`）。

#### 路径参数

无。

#### 查询参数

无。

#### 请求体 / 表单解析

严格 JSON 对象：

| 字段 | 类型 | 约束 |
| --- | --- | --- |
| `channel_id` | string | 必填；必须为已注册且具有订阅 driver 的通道；为空/未知/非订阅通道 -> `400 VALIDATION_FAILED` |
| `proxy` | object，可选 | `outboundproxy.Config` 结构 `{ "mode": "direct"|"custom", "url"?: string, "proxy_id"?: uint }`；只能与无 `group_id` 时使用；`mode=inherit`/`environment` 或非法配置 -> `400 VALIDATION_FAILED`；`custom` 需带 `url` 或 `proxy_id`（托管代理须存在且启用）；对象内未知字段 -> `400 INVALID_JSON` |
| `group_id` | uint，可选 | 非 0 且不能同时提供非 null `proxy`（否则 `400 VALIDATION_FAILED`）；必须指向已存在的 `subscription` 分组且其 `channel_id` 等于请求 `channel_id`（分组不存在 `404`，不匹配/非订阅 `400 VALIDATION_FAILED`）；使用该分组现有代理配置 |

- `group_id` 与 `proxy` 不能同时生效（`proxy` 为 `null` 等价于未提供，因为指针字段解析为 `nil`）。
- 通道若同时声明浏览器与设备授权，优先选择 `browser_oauth`；否则选择 `device_oauth`；都不支持返回 `400 VALIDATION_FAILED`。
- 严格 JSON 解析：未知字段/重复字段/类型错误 -> `400 INVALID_JSON`；body 上限 `32 MiB`。
- 浏览器流程的 `authorization_url` 只在此初始响应中返回；GET Stage 不会重新返回浏览器授权 URL（仅返回安全的 `redirect_uri` 等）。
- 设备流程会校验提供方挑战：验证 URL 必须为绝对 `https` URL、无 userinfo/fragment、长度 <=4096；user code 为 1..128 可见 ASCII；driver state 非空且 <=64 KiB；poll interval 在 1s..1m；到期时间在未来且不超过 30 分钟。校验失败或授权入口不可用返回 `503 AUTHORIZATION_UNAVAILABLE`。
- 浏览器流程：分配 `5 分钟` Stage TTL；尝试启动本地回调监听器，启动失败仅记录警告，仍返回可用 URL 并支持手动 `oauth-callback`。设备流程：TTL 使用提供方到期时间（<=30 分钟），返回 `next_poll_at_ms`。

#### 响应字段

`CredentialStageResult`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `stage_id` | string | 新 Stage 的 UUID |
| `status` | string | `pending_authorization` |
| `authorization_method` | string | `browser_oauth` 或 `device_oauth` |
| `authorization_url` | string | 授权/验证 URL |
| `redirect_uri` | string，可选 | 浏览器流程的声明回调地址；仅当 driver 返回非空 redirect URI 时出现 |
| `user_code` | string，可选 | 设备流程用户码 |
| `next_poll_at_ms` | int64，可选 | 设备流程首次可轮询时间；浏览器流程省略 |
| `account` | object | 初始为 `{}` |
| `expires_at_ms` | int64 | Stage 过期毫秒时间 |
| `error_code` | string，可选 | 初始响应不返回 |

成功响应设置 `Cache-Control: no-store` 与 `Pragma: no-cache`。

#### 请求示例

```bash
curl -sS -X POST "http://127.0.0.1:3001/api/credential-stages/authorizations" \
  -H "Authorization: Bearer $AUTH_KEY" \
  -H "Content-Type: application/json" \
  -d '{"channel_id":"codex"}'
```

#### 响应示例

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "stage_id": "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
    "status": "pending_authorization",
    "authorization_method": "browser_oauth",
    "authorization_url": "https://auth.openai.com/oauth/authorize?client_id=placeholder&state=placeholder",
    "redirect_uri": "http://localhost:1455/auth/callback",
    "account": {},
    "expires_at_ms": 1800000300000
  }
}
```

#### 错误与注意事项

- `400 INVALID_JSON` / `413 REQUEST_TOO_LARGE`：严格 JSON 解析失败/超限。
- `400 VALIDATION_FAILED`：`channel_id` 缺失/未知/不支持；`group_id=0`；`group_id` 与 `proxy` 同时提供；分组通道/连接类型不匹配；proxy 配置非法；通道没有可用授权方式。
- `404 NOT_FOUND`：`group_id` 指向的分组不存在（`Group not found`）。
- `503 AUTHORIZATION_UNAVAILABLE`：浏览器/设备授权实现未配置、driver 开始授权失败或设备挑战不安全。
- 不启动 OAuth 回调监听器的失败不会阻塞浏览器响应；手动回调仍可用。
- 生成的授权 URL 包含临时 state/PKCE 信息；客户端应只展示/使用，不要持久化到日志。
- 此接口不返回 `account` 信息，也不消费 Stage。

### 20. `POST /api/credential-stages/import`

#### 方法与路径

`POST /api/credential-stages/import`

#### 权限 / 幂等 / 审计

- 管理员权限；无 `Idempotency-Key`；审计：`credential_stage_import` / `credential_stage`，初始 locator `new`，成功后覆盖为 `credential-stage:<stage_id>`。

#### 路径参数

无。

#### 查询参数

无。

#### 请求体 / 表单解析

必须为 `multipart/form-data`，由 handler 通过 `MultipartReader` 流式解析（不调用 `ParseMultipartForm`）：

| 表单部件 | 出现次数 | 约束 |
| --- | --- | --- |
| `channel_id`（无 filename） | 恰好 1 次 | 值 `TrimSpace` 后非空、长度 <=128 字节；必须是声明 `oauth_file` 的订阅通道 |
| `file`（必须带 filename） | 恰好 1 次 | 文件内容 <=64 KiB（`maxOAuthFileBytes = 65536`）；文件必须解析为恰好 1 个凭据条目，条目无错误且渠道与 `channel_id` 一致 |
| `proxy`（无 filename） | 0 或 1 次 | 值 <=16 KiB；必须是 `outboundproxy.Config` 的严格 JSON 文本（`{"mode":...}`），且 `mode` 不能为 `inherit`；否则 `400 OAUTH_FILE_INVALID` |
| `group_id`（无 filename） | 0 或 1 次 | <=32 字节；规范十进制正整数（规范安全 uint，>0）；指向已存在的 `subscription` 分组且 `group_id` 的通道必须等于 `channel_id`；缺失/非法返回 `400 OAUTH_FILE_INVALID`，分组不存在 `404 NOT_FOUND`，不匹配/非订阅 `400 VALIDATION_FAILED` |

- `group_id` 与 `proxy` 互斥（同时出现 -> `400 OAUTH_FILE_INVALID`）。
- 未知表单部件、重复 `channel_id`/`proxy`/`group_id`、给文本字段附带 filename、缺少文件或 channel_id 均返回 `400 OAUTH_FILE_INVALID`。
- 非 multipart 请求/错误 boundary 返回 `400 OAUTH_FILE_INVALID`。
- 请求体整体上限：文件上限 `64 KiB` + multipart 开销 `256 KiB` = `327,680` 字节；读取超限（`http.MaxBytesError`）返回 `413 REQUEST_TOO_LARGE`。
- 文件内容超过 64 KiB 但整体 body 未超上限时返回 `413 OAUTH_FILE_TOO_LARGE`。
- 文件格式由 `importfile.Parse` 识别（支持 CPA、codex、claude-code、sub2api 等导出，单文件必须恰好一条且渠道匹配；CPA codex/claude 会经过 driver 解析校验）。文件无效/格式不支持返回 `400 OAUTH_FILE_INVALID`。
- 若条目的 access token 已知且将在 5 分钟内过期，会在暂存前执行一次刷新；上游导入/刷新失败按错误分类（`400 OAUTH_FILE_INVALID`、`502 BAD_GATEWAY`、`409 CREDENTIAL_REAUTHORIZATION_REQUIRED`、`409 CREDENTIAL_AUTH_OUTCOME_UNKNOWN`、`503 CREDENTIAL_REFRESH_TEMPORARILY_UNAVAILABLE` 等）。整个导入上下文有 30 秒超时。
- 使用 `group_id` 时网络上下文取自该分组代理；使用 `proxy` 或都未提供时使用 draft/global 网络上下文。

#### 响应字段

`CredentialStageResult`（成功）：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `stage_id` | string | 新 Stage 的 UUID |
| `status` | string | `ready` |
| `authorization_method` | string | `oauth_file` |
| `account` | object | `email_mask`（提供方邮箱存在时）、可选 `expires_at_ms`、`last_refresh_at_ms` |
| `expires_at_ms` | int64 | ready Stage 过期时间（创建时 +30 分钟） |
| `authorization_url` / `redirect_uri` / `user_code` / `next_poll_at_ms` / `error_code` | — | 不出现 |

成功响应设置 `Cache-Control: no-store` 与 `Pragma: no-cache`；结果不含原始 token。

#### 请求示例

```bash
curl -sS -X POST "http://127.0.0.1:3001/api/credential-stages/import" \
  -H "Authorization: Bearer $AUTH_KEY" \
  -F "channel_id=codex" \
  -F "group_id=12" \
  -F "file=@/path/to/codex-oauth.json;type=application/json"
```

#### 响应示例

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "stage_id": "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb",
    "status": "ready",
    "authorization_method": "oauth_file",
    "account": {
      "email_mask": "o***e@example.com",
      "expires_at_ms": 1830000000000,
      "last_refresh_at_ms": 1800000000000
    },
    "expires_at_ms": 1800001800000
  }
}
```

#### 错误与注意事项

- `400 INVALID_JSON`：不适用于 multipart；文本字段内的 proxy JSON 非法会映射 `400 OAUTH_FILE_INVALID`。
- `400 OAUTH_FILE_INVALID`：multipart 结构/重复或未知字段/缺失 channel 或 file/文件内容无效/渠道不匹配/proxy 或 group_id 字段非法。
- `413 OAUTH_FILE_TOO_LARGE`：单文件超过 64 KiB。
- `413 REQUEST_TOO_LARGE`：整体 multipart 超过预算。
- `400 VALIDATION_FAILED`：通道不支持 `oauth_file`/非订阅；分组与通道不匹配/非订阅；服务基本依赖缺失。
- `404 NOT_FOUND`：`group_id` 对应分组不存在。
- `409 CREDENTIAL_REAUTHORIZATION_REQUIRED`、`409 CREDENTIAL_AUTH_OUTCOME_UNKNOWN`、`502 BAD_GATEWAY`、`503 CREDENTIAL_REFRESH_TEMPORARILY_UNAVAILABLE`、`503 AUTHORIZATION_UNAVAILABLE`：上游导入/刷新/授权不可用。
- `500 INTERNAL_SERVER_ERROR`：加密/持久化/内部错误。
- 成功会创建 `ready` Stage（TTL 30 分钟），随后通过 `connect/inspect` 与 `connect` 连接到现有订阅分组，或用于创建订阅分组。
- 单文件模式若文件包含多条、或渠道不匹配，整体失败而不是返回部分条目；批量多文件请用 `import-batch`。

### 21. `POST /api/credential-stages/import-batch`

#### 方法与路径

`POST /api/credential-stages/import-batch`

#### 权限 / 幂等 / 审计

- 管理员权限；无 `Idempotency-Key`；审计：`credential_stage_import` / `credential_stage` / locator 固定 `batch`（不会被结果覆盖）。

#### 路径参数

无。

#### 查询参数

无。

#### 请求体 / 表单解析

必须为 `multipart/form-data`，流式解析：

| 表单部件 | 出现次数 | 约束 |
| --- | --- | --- |
| `channel_id` | 恰好 1 次 | 非文件字段；`TrimSpace` 后非空、<=128 字节；必须为支持 `oauth_file` 的订阅通道 |
| `file` | 1..1000 次 | 每个必须带 filename；每个文件读取上限 `MaxFileBytes + 1 = 4 MiB + 1`，所有文件内容累计 `<= 4 MiB`；超过 1000 个文件返回 `400 OAUTH_FILE_INVALID` 且 `data.import_error="too_many_entries"` |
| `proxy` | 0 或 1 次 | 非文件；<=16 KiB；严格 JSON `outboundproxy.Config`，`mode` 不能为 `inherit`；与 `group_id` 互斥 |
| `group_id` | 0 或 1 次 | 非文件；<=32 字节；规范十进制正安全整数；指向已存在且通道匹配的 `subscription` 分组；与 `proxy` 互斥 |
| `prepared_import_ids` | 0 或 1 次 | 非文件；<=80 KiB；必须是 JSON 字符串数组，长度 `<=1000`；内容由服务层进一步校验为 64 字符小写十六进制 SHA-256（每个是先前结果的 `import_id`）；格式/大小/数量非法返回 `400 OAUTH_FILE_INVALID` |

- 请求体整体上限：`4 MiB`（文件总内容）+ `256 KiB`（表单余量）+ `1000 * 4 KiB`（每文件 MIME 开销）= `8,552,448` 字节；读取超限返回 `413 REQUEST_TOO_LARGE`。
- 文件累计内容超过 4 MiB：返回 `413 OAUTH_FILE_INVALID`，`data: {"import_error":"file_too_large"}`（由 `credentialImportDocumentError` 构造）。
- 超过 1000 个文件：`400 OAUTH_FILE_INVALID`，`data.import_error="too_many_entries"`。
- 未知/重复/非法部件返回 `400 OAUTH_FILE_INVALID`；proxy、group_id 同时出现返回 `400 OAUTH_FILE_INVALID`（服务层也可能映射验证错误，以实际校验顺序为准；handler 先检查 `groupCount != 0 && proxyCount != 0` 返回 `OAUTH_FILE_INVALID`）。
- 解析：每个文件使用 `importfile.Parse`。单文件请求解析失败返回整体错误 `400 OAUTH_FILE_INVALID` + `data.import_error=<parser code>`（`file_too_large` 为 413）；多文件请求中单个文件解析失败会成为一个 `status:"failed"` 的 item（`index:1`、`error_code` 为 parser code），其余文件继续处理。
- 每个文档最多 1000 个条目；单个条目规范化后凭据 JSON <=64 KiB；所有格式/条目错误转为 item 结果而非整体失败，除非总条目数/总文件大小超限或容器格式错误导致整体终止。
- 网络：`group_id` 非 0 时使用该分组现有代理网络上下文，且禁止同时传 `proxy`；否则使用可选 `proxy` 或全局网络。
- 处理方式：按文件顺序与条目顺序**串行**处理；整批共享 `30 秒` 导入截止时间。同一批中相同 `import_id` 的后续条目会跳过（`duplicate_account` 或复用前一失败结果）；已在 `prepared_import_ids` 中的 `import_id` 直接 `skipped` / `already_prepared`，不调用上游。上游刷新/准备前会先去重，避免同一 refresh token 被并发轮换；准备完成后按新身份再去重。
- 上游错误分类为 item `error_code`：`import_timeout`、`reauthorization_required`、`authorization_unknown`、`upstream_unavailable`、`invalid_credential`、`import_failed` 等。
- 响应不返回凭据明文。

#### 响应字段

`CredentialImportBatchResult`：`items` 数组；每个 item 字段见“公共响应结构 → `CredentialImportBatchItem`”。

`status` 规则：

- `ready`：出现 `stage`（`CredentialStageResult`，`status=ready`），`error_code` 省略；`import_id` 通常存在；`format`/`channel_id` 为解析结果。
- `skipped`：不出现 `stage`，`error_code` 出现，可能值：`channel_mismatch`（条目渠道与请求通道不同）、`already_prepared`（命中 `prepared_import_ids`）、`duplicate_account`（批次内/刷新后身份重复，或前一条同 `import_id` 已成功）。
- `failed`：不出现 `stage`，`error_code` 出现，包含文档/条目解析错误或上游/超时错误（如 `invalid_json`、`unsupported_format`、`invalid_credential`、`credential_too_large`、`missing_refresh_token`、`unsupported_auth_mode`、`import_timeout`、`reauthorization_required`、`authorization_unknown`、`upstream_unavailable`、`import_failed`）。若同批前一条同 `import_id` 失败，后续条目复制其 `error_code` 并保持 `failed`。
- `import_id` 为 64 位小写十六进制 SHA-256 指纹：同通道 + 相同 `refresh_token`（去空白）的条目具有相同 `import_id`；无 refresh token 时按条目内容原件哈希。可将其放入后续请求的 `prepared_import_ids` 避免重复准备。

成功响应设置 `Cache-Control: no-store` 与 `Pragma: no-cache`。

#### 请求示例

```bash
curl -sS -X POST "http://127.0.0.1:3001/api/credential-stages/import-batch" \
  -H "Authorization: Bearer $AUTH_KEY" \
  -F "channel_id=codex" \
  -F "file=@/path/to/codex-cpa.json;type=application/json" \
  -F "file=@/path/to/codex-native.json;type=application/json"
```

#### 响应示例

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "items": [
      {
        "file_index": 1,
        "index": 1,
        "import_id": "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
        "format": "cpa",
        "channel_id": "codex",
        "status": "ready",
        "stage": {
          "stage_id": "dddddddd-dddd-4ddd-8ddd-dddddddddddd",
          "status": "ready",
          "authorization_method": "oauth_file",
          "account": {
            "email_mask": "o***e@example.com",
            "expires_at_ms": 1830000000000
          },
          "expires_at_ms": 1800001800000
        }
      },
      {
        "file_index": 2,
        "index": 1,
        "import_id": "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
        "format": "codex",
        "channel_id": "codex",
        "status": "skipped",
        "error_code": "duplicate_account"
      }
    ]
  }
}
```

#### 错误与注意事项

- `400 OAUTH_FILE_INVALID`：multipart 结构错误、字段非法/重复/未知、文件数量/条目数量超限、解析失败等；错误响应可能带 `data.import_error`（`too_many_entries`、`file_too_large`、`unsupported_format`、`invalid_document` 等）。
- `413 OAUTH_FILE_INVALID` + `data.import_error="file_too_large"`：文件累计内容超过 4 MiB。
- `413 REQUEST_TOO_LARGE`：整体 multipart body 超过预算（流式读取/ContentLength 检查）。
- `400 VALIDATION_FAILED`：通道不支持 `oauth_file`/非订阅、分组不匹配/非订阅、服务依赖缺失等。
- `404 NOT_FOUND`：`group_id` 分组不存在。
- `400 OAUTH_FILE_INVALID`：`prepared_import_ids` 元素不是 64 位小写 hex SHA-256。
- `500 INTERNAL_SERVER_ERROR`：内部持久化/加密/加密状态错误等。
- 单文件解析失败返回整体错误；多文件中的单文件解析失败会成为 item 而不中断整批。
- 批次串行执行且共享 30 秒超时；超时前已完成的 ready 条目会保留在结果中，尚未完成/等待中的条目返回 `failed`/`import_timeout`（已完成上游刷新并落盘的 Stage 可能仍存在，客户端可结合 `import_id` 与后续 `prepared_import_ids` 重试）。
- 每个 ready Stage 独立获得 30 分钟 `ready` TTL；大量文件不会并行刷新 token，避免 refresh token 并发轮换。
- 结果 item 顺序稳定；`file_index` 从 1 开始，`index` 在每个文件内从 1 开始，组合 `(file_index,index)` 唯一。

### 22. `GET /api/credential-stages/:stage_id`

#### 方法与路径

`GET /api/credential-stages/:stage_id`

#### 权限 / 幂等 / 审计

- 管理员权限；无 `Idempotency-Key`；只读（但读取时可能把已过期的 pending/ready/exchanging Stage 持久化为终态）；不写变更审计。

#### 路径参数

| 参数 | 位置 | 约束 |
| --- | --- | --- |
| `stage_id` | path | `TrimSpace` 后非空；空值返回 `400 BAD_REQUEST`；不存在返回 `404 NOT_FOUND` |

#### 查询参数

无。

#### 请求体 / 表单解析

无请求体；不解析 body。

#### 响应字段

`CredentialStageResult`（见“公共响应结构”）：

- 若 `status` 为 `pending_authorization` 或 `exchanging` 且已到 `expires_at_ms`：读取时会将 `pending_authorization` 持久化为 `expired`，将 `exchanging` 持久化为 `outcome_unknown`（`error_code="authorization_exchange_interrupted"`，并清除密文与 state hash），然后返回更新后的结果。
- 若安全摘要仍是授权挑战（设备流程尚未变为 ready），响应会带 `authorization_url`、`user_code`、`next_poll_at_ms`；浏览器 pending Stage 的初始授权 URL 不持久化在安全摘要中，因此 GET 通常只返回 `redirect_uri`（若通道声明本地回调）而不返回 `authorization_url`。
- `redirect_uri` 仅在 `status` 为 `pending_authorization` 或 `exchanging` 且该通道存在本地回调配置时返回。
- `account` 为解码后的安全摘要：ready 后为 `email_mask`/`expires_at_ms`/`last_refresh_at_ms`；pending/无账户摘要时为 `{}`。
- `error_code` 仅当 `status` 为 `failed` 或 `outcome_unknown` 时返回（安全小写字符串，最长 64）；`expired`/`cancelled`/`consumed` 等即使数据库存有内部错误码也不在 API 中暴露。
- 成功响应设置 `Cache-Control: no-store` 与 `Pragma: no-cache`。

#### 请求示例

```bash
curl -sS "http://127.0.0.1:3001/api/credential-stages/cccccccc-cccc-4ccc-8ccc-cccccccccccc" \
  -H "Authorization: Bearer $AUTH_KEY"
```

#### 响应示例

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "stage_id": "cccccccc-cccc-4ccc-8ccc-cccccccccccc",
    "status": "pending_authorization",
    "authorization_method": "device_oauth",
    "authorization_url": "https://auth.x.ai/device",
    "user_code": "ABCD-EFGH",
    "next_poll_at_ms": 1800000005000,
    "account": {},
    "expires_at_ms": 1800001200000
  }
}
```

#### 错误与注意事项

- `400 BAD_REQUEST`：`stage_id` 去除空白后为空。
- `404 NOT_FOUND`：Stage 不存在（或 tombstone 已被清理）。
- `500 DATABASE_ERROR` / `INTERNAL_SERVER_ERROR`：过期落库竞争/数据库错误。
- 终态记录会保留到 `updated_at` 超过 24 小时的清理周期后被删除；不要假设已取消/过期 Stage 永久可查。
- 返回的 `authorization_url`/`user_code` 仍是临时授权挑战，不包含 token；客户端应在 Stage 过期或 ready 后停止展示。
- 不返回 `account.email` 明文，只返回 `email_mask`。

### 23. `POST /api/credential-stages/:stage_id/oauth-callback`

#### 方法与路径

`POST /api/credential-stages/:stage_id/oauth-callback`

#### 权限 / 幂等 / 审计

- 管理员权限；无 `Idempotency-Key`；审计：`credential_stage_oauth_callback` / `credential_stage` / `credential-stage:<stage_id>`（stage 参数不是规范 UUID 时为 `credential-stage:unknown`）。

#### 路径参数

| 参数 | 位置 | 约束 |
| --- | --- | --- |
| `stage_id` | path | `TrimSpace` 后非空；必须指向浏览器 OAuth 创建的 Stage；空值/状态不匹配返回 `400 AUTHORIZATION_STATE_INVALID`；不存在返回 `404 NOT_FOUND` |

#### 查询参数

无。

#### 请求体 / 表单解析

严格 JSON 对象：

| 字段 | 类型 | 约束 |
| --- | --- | --- |
| `callback_url` | string | 必填；`TrimSpace` 后非空且长度 <=16 KiB；必须是绝对 `http` URL，无 userinfo、无 fragment；scheme 大小写不敏感，主机名/端口/转义路径必须与通道声明的本地回调地址一致；查询参数必须恰好有一个非空 `state`，并且：(a) 恰好一个非空 `code` 且无 `error`/`error_description`，或 (b) 恰好一个非空 `error`、无 `code`、至多一个 `error_description`。不满足返回 `400 VALIDATION_FAILED` |

严格 JSON 解析失败/未知字段/重复字段返回 `400 INVALID_JSON`；超 `32 MiB` 返回 `413 REQUEST_TOO_LARGE`。该接口不要求本地回调监听器已启动，手动回传 URL 即可。

#### 响应字段

`CredentialStageResult`：

- 成功交换：`status: "ready"`、`authorization_method: "browser_oauth"`、`account`（`email_mask`/可选到期/刷新时间）、`expires_at_ms`（成功后 30 分钟）、`stage_id`；不返回 token 或授权 URL。
- Provider 在回调中返回错误（如 `error=access_denied`）：将 Stage 置为 `failed`（`error_code` 为 `authorization_denied` 或 `authorization_failed`），清除密文/state hash，然后返回当前 `CredentialStageResult`（HTTP 200，`status` 为 `failed`，仅 failed/outcome_unknown 状态暴露 `error_code`）。
- 成功交换后响应设置 `Cache-Control: no-store` 与 `Pragma: no-cache`。

#### 请求示例

```bash
curl -sS -X POST "http://127.0.0.1:3001/api/credential-stages/aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa/oauth-callback" \
  -H "Authorization: Bearer $AUTH_KEY" \
  -H "Content-Type: application/json" \
  -d '{"callback_url":"http://localhost:1455/auth/callback?code=placeholder-code&state=placeholder-state"}'
```

#### 响应示例

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "stage_id": "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
    "status": "ready",
    "authorization_method": "browser_oauth",
    "account": {
      "email_mask": "o***e@example.com",
      "expires_at_ms": 1830000000000,
      "last_refresh_at_ms": 1800000000000
    },
    "expires_at_ms": 1800001800000
  }
}
```

#### 错误与注意事项

- `400 INVALID_JSON` / `413 REQUEST_TOO_LARGE`：严格 JSON 失败/超限。
- `400 VALIDATION_FAILED`：`callback_url` 缺失/空/超长/格式或查询参数非法、回调与声明地址不匹配。
- `404 NOT_FOUND`：Stage 不存在。
- `400 AUTHORIZATION_STATE_INVALID`：Stage 渠道没有本地回调声明；Stage 不处于 `pending_authorization`；`state` 不匹配或已被消费（回调重放）；Stage ID 为空等。成功交换是**一次性**的：第一次回调后 Stage 进入 ready，再次提交同一回调会返回 `400 AUTHORIZATION_STATE_INVALID`。
- `410 STAGED_CREDENTIAL_EXPIRED`：Stage 在交换前已过期（检查 `expires_at_ms`）；过期/状态检查失败也可能映射为 `AUTHORIZATION_STATE_INVALID`。
- `502 AUTHORIZATION_EXCHANGE_FAILED`：上游 token 交换失败；对浏览器 driver 明确拒绝的情况 Stage 置为 `failed`（`error_code="authorization_exchange_rejected"`），否则置为 `outcome_unknown`（`error_code="authorization_exchange_unknown"`）。
- `500 INTERNAL_SERVER_ERROR`：加密/落库/状态更新失败、Stage 状态竞争等。
- Provider 拒绝回调（`error=...`）不是 HTTP 错误：返回 200 的 `failed` Stage 结果；客户端应检查 `status` 与 `error_code`。
- 交换请求有 30 秒上游超时；客户端断开后已认领的交换仍会完成收尾；状态哈希在认领时清空。
- 手动回调只校验 URL 查询内容，不会访问 `callback_url` 本身。

### 24. `POST /api/credential-stages/:stage_id/device-poll`

#### 方法与路径

`POST /api/credential-stages/:stage_id/device-poll`

#### 权限 / 幂等 / 审计

- 管理员权限；无 `Idempotency-Key`；审计：`credential_stage_device_poll` / `credential_stage` / `credential-stage:<stage_id>`。

#### 路径参数

| 参数 | 位置 | 约束 |
| --- | --- | --- |
| `stage_id` | path | `TrimSpace` 后非空；必须是设备授权方法（`device_oauth`）创建的 Stage；空值/方法或状态不匹配返回 `400 AUTHORIZATION_STATE_INVALID`；不存在返回 `404 NOT_FOUND` |

#### 查询参数

无。

#### 请求体 / 表单解析

handler 不解析请求体和 `Content-Type`；body 被忽略（可空、任意内容不参与校验）。

#### 响应字段

`CredentialStageResult`：

- `status` 为 `exchanging` 或 Stage 已过期：先按 GET 语义处理过期（`exchanging` 过期 -> `outcome_unknown` + `authorization_exchange_interrupted`）；`exchanging` 未过期时直接返回当前 Stage，不再派发上游。
- 当前时间早于 `next_poll_at_ms`：直接返回当前 `pending_authorization` Stage，不调用上游。
- 到达轮询时间：原子认领为 `exchanging`（过期时间临时设为 `now + 30s`），执行一次上游设备码轮询（30 秒超时）：
  - `pending`：写回最新 driver state、更新 `next_poll_at_ms`（新间隔必须在 1s..1m）并恢复 `pending_authorization`，返回当前 Stage。
  - `authorized`：交换并持久化 `ready` Stage（TTL 30 分钟），返回 ready Stage 结果（`account` 为掩码账号摘要）。
  - `denied`：置为 `failed`，内部错误码 `authorization_denied`；返回当前 Stage（API 对 failed 状态显示 `error_code: "authorization_denied"`）。
  - `expired`：置为 `expired`（内部错误码 `authorization_expired`；API 对 expired 状态不返回 `error_code`）；返回当前 Stage。
  - 其他状态/上游错误：置为 `outcome_unknown`（`authorization_exchange_unknown`）并返回 `502 AUTHORIZATION_EXCHANGE_FAILED`；若密文/state 损坏也按交换失败处理。
- 响应设置 `Cache-Control: no-store` 与 `Pragma: no-cache`（成功时）。

#### 请求示例

```bash
curl -sS -X POST "http://127.0.0.1:3001/api/credential-stages/cccccccc-cccc-4ccc-8ccc-cccccccccccc/device-poll" \
  -H "Authorization: Bearer $AUTH_KEY"
```

#### 响应示例

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "stage_id": "cccccccc-cccc-4ccc-8ccc-cccccccccccc",
    "status": "pending_authorization",
    "authorization_method": "device_oauth",
    "authorization_url": "https://auth.x.ai/device",
    "user_code": "ABCD-EFGH",
    "next_poll_at_ms": 1800000010000,
    "account": {},
    "expires_at_ms": 1800001200000
  }
}
```

#### 错误与注意事项

- `400 AUTHORIZATION_STATE_INVALID`：Stage ID 空、授权方法不是 `device_oauth`、Stage 状态为终态或非 `pending_authorization`/`exchanging`、Stage 安全摘要缺失授权挑战、过期检查竞争等。
- `404 NOT_FOUND`：Stage 不存在。
- `502 AUTHORIZATION_EXCHANGE_FAILED`：上游轮询/交换失败、解码失败、driver state 非法；Stage 会被标记 `outcome_unknown`。
- `500 INTERNAL_SERVER_ERROR`：状态落库失败/内部错误。
- 轮询间隔限制：提供方/更新后的 poll interval 必须在 1 秒到 1 分钟之间；早于 `next_poll_at_ms` 的调用不会触达上游。
- 并发轮询通过状态条件更新只允许一个请求认领 `exchanging`，其他请求返回当前 Stage。
- 此接口不使用 `Idempotency-Key`；客户端应按 `next_poll_at_ms` 控制轮询频率，不要轮询过快。
- 授权成功后返回 ready Stage，仍需通过 `connect` 消费该 Stage 才会创建分组凭据。

### 25. `DELETE /api/credential-stages/:stage_id`

#### 方法与路径

`DELETE /api/credential-stages/:stage_id`

#### 权限 / 幂等 / 审计

- 管理员权限；无 `Idempotency-Key`；审计：`credential_stage_cancel` / `credential_stage` / `credential-stage:<stage_id>`（非 UUID 时为 `credential-stage:unknown`）。不设置秘密响应头。

#### 路径参数

| 参数 | 位置 | 约束 |
| --- | --- | --- |
| `stage_id` | path | `TrimSpace` 后非空；空值返回 `400 BAD_REQUEST`；不存在或不可取消返回 `409 STAGED_CREDENTIAL_NOT_READY` |

#### 查询参数

无。

#### 请求体 / 表单解析

handler 不解析请求体；body 被忽略。

#### 响应字段

成功响应无 `data` 字段（`SuccessI18n(..., nil)`）：

```json
{
  "code": 0,
  "message": "Success"
}
```

取消只允许 `pending_authorization` 或 `ready` 状态：更新为 `cancelled`，清空 `encrypted_payload` 与 `oauth_state_hash`。其他状态（`exchanging`、`consumed`、`failed`、`cancelled`、`expired`、`outcome_unknown`）或不存在记录都会影响 0 行并返回 `409 STAGED_CREDENTIAL_NOT_READY`（接口不区分“已不存在”与“不可取消”）。

#### 请求示例

```bash
curl -sS -X DELETE "http://127.0.0.1:3001/api/credential-stages/aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa" \
  -H "Authorization: Bearer $AUTH_KEY"
```

#### 响应示例

```json
{
  "code": 0,
  "message": "Success"
}
```

#### 错误与注意事项

- `400 BAD_REQUEST`：`stage_id` 去除空白后为空。
- `409 STAGED_CREDENTIAL_NOT_READY`：Stage 不存在，或当前状态不是 `pending_authorization`/`ready`，或并发状态已变化。
- `500 DATABASE_ERROR`：数据库更新失败。
- 取消后再次取消同一 Stage 返回 `409 STAGED_CREDENTIAL_NOT_READY`；终态 tombstone 会在 24 小时后清理，之后仍返回同一状态码（不再存在与不可取消在响应上不可区分）。
- 取消操作不会删除已生成的 `ready` 凭据或 Stage 之外的数据；`consumed` Stage 不可取消。
- 该接口不设置 `no-store`，但成功响应不含任何秘密或 Stage 内容。

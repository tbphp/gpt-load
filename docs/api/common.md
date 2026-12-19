# 通用约定与鉴权

本文描述 GPT-Load 控制面 `/api/...` 的通用请求/响应约定，以及数据面 AccessKey 提取规则。各资源接口的字段与路由细节见对应分册（[access-keys.md](access-keys.md)、[groups.md](groups.md)、[credentials.md](credentials.md)、[models-pricing-proxies.md](models-pricing-proxies.md)、[monitoring-system.md](monitoring-system.md)、[data-plane.md](data-plane.md)）。

文中的 `$AUTH_KEY`、`$ACCESS_KEY`、`sk-gl-...`、`https://gpt-load.example.com` 均为占位符，不代表真实凭据或部署地址。响应示例为便于阅读使用 `Accept-Language: en-US`（成功消息为 `Success`）；不携带该头时默认 `zh-CN`，成功消息为 `操作成功`。

---

## 1. 管理面鉴权

控制面属于 `OwnerControl`，所有 `/api` 路由在进入 handler 前统一经过控制面认证中间件。认证载体固定为：

```http
Authorization: Bearer <credential>
```

`Authorization` 必须恰好由两个空白分隔字段组成，且第一个字段忽略大小写等于 `Bearer`；否则视为没有提供凭据。

### 1.1 管理员 AUTH_KEY

- `AUTH_KEY` 来自环境变量 `AUTH_KEY`（不允许包含空白字符）；未显式配置时读取或生成 `${DATA_DIR}/auth.key`。
- 管理员 principal 类型为 `admin`，可访问全部控制面路由。
- `AUTH_KEY` 仅是管理面/管理界面密钥，**不是数据面 AccessKey**；它不会被加载到数据面的 AccessKey 集合中。数据面请求携带 `AUTH_KEY` 通常得到 `401 invalid_access_key`（除非其值恰好与某个已启用 AccessKey 相同，属于应避免的冲突配置）。
- 创建或修改 AccessKey 时，若自定义 `key` 与 `AUTH_KEY` 相同（常量时间摘要比较），分别返回 `400 ACCESS_KEY_ADMIN_CONFLICT`，不会创建或写入。

### 1.2 AccessKey 只读 principal

满足以下全部条件的 AccessKey 可以用与管理员令牌相同的方式（`Authorization: Bearer <access_key>`）认证控制面，principal 类型为 `access_key`：

- 状态为 `active`（`disabled` 密钥不在运行时哈希索引中，无法认证）；
- 未过期：请求开始时间早于 `expires_at_ms`（缺失表示永不过期）；
- 若配置了 `filters.allowed_cidrs`，请求来源 IP 命中允许的 CIDR。

AccessKey principal 只读，且仅允许对下列**精确路径**发起 `GET` 请求：

| 允许的 GET 路径 | 说明 |
| --- | --- |
| `/api/auth/session` | 返回当前认证主体信息 |
| `/api/home` | 按该 AccessKey 范围返回首页基础数据 |
| `/api/home/statistics` | 按该 AccessKey 范围统计；顶部排行列表清空 |
| `/api/models` | 强制只返回该密钥可用分组相关的已启用模型 |
| `/api/usage` | 强制只统计该 AccessKey；不允许再指定 `access_key_id`、`group_id`、`channel_id`、`credential_id` |
| `/api/logs` | 强制只查询该 AccessKey 的日志；禁止内部字段过滤条件，并裁剪上游/凭据/尝试等内部信息 |
| `/api/logs/:request_id` | 仅能查看归属该 AccessKey 的请求日志；不归属时按不存在处理 |

除此之外，任何方法与路径（包括对上述路径使用 `POST`/`PUT`/`DELETE`，以及所有其他控制面接口）均返回：

```json
{
  "code": "FORBIDDEN",
  "message": "The current key cannot access this feature"
}
```

HTTP 状态为 `403`。AccessKey principal 认证成功后，后续响应统一带有 `Cache-Control: no-store`。

`GET /api/auth/session` 的 `data` 为：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `authenticated` | boolean | 固定为 `true` |
| `principal_type` | `"admin"` \| `"access_key"` | 当前主体类型 |
| `request_body_recording` | object，可选 | 仅当 principal 为 AccessKey 且该密钥开启 `record_request_body` 时返回；结构为 `{"retention_days": N}` |

### 1.3 认证失败与锁定

控制面认证失败按来源对端 IP（`peer_ip`）计数：

- 30 分钟窗口内累计 5 次认证失败后，锁定该来源 30 分钟。
- 锁定期间，未通过的认证请求返回 `429 AUTH_LOCKED`，同时设置 `Retry-After` 响应头（整数秒），响应体 `data` 为 `{"retry_after_seconds": N}`；`Retry-After` 与 `data.retry_after_seconds` 使用同一向上取整秒数（至少 1）。
- 锁定期间有效管理员密钥仍可认证成功，并立即清除该来源的失败记录；普通成功（第 1–4 次失败后使用有效管理员密钥）同样清除失败记录。
- 认证失败计数按来源对端 IP 记录。有效的 AccessKey principal 请求不增加、不清除管理员失败计数，也不被锁定阻挡。
- 已禁用 AccessKey 不会命中哈希索引，按普通无效凭据处理：未达阈值时返回 `401 UNAUTHORIZED`，并计入管理员失败次数（达到阈值后会返回 `429 AUTH_LOCKED`）。哈希命中但已过期或不满足 IP 限制的 AccessKey 返回 `401 UNAUTHORIZED`，且不会增加或清除管理员失败计数（不触发管理员锁定，即使来源已被锁定也返回 `401` 而非 `429`）。

认证失败响应统一为 `401`：

```json
{
  "code": "UNAUTHORIZED",
  "message": "Invalid authorization key"
}
```

锁定响应示例：

```http
HTTP/1.1 429 Too Many Requests
Retry-After: 1800
Content-Type: application/json; charset=utf-8

{
  "code": "AUTH_LOCKED",
  "message": "Too many authentication attempts; try again later",
  "data": {
    "retry_after_seconds": 1800
  }
}
```

### 1.4 AUTH_KEY 与 AccessKey 冲突处理

- 写入时冲突：`POST /api/access-keys` 与 `PUT /api/access-keys/:id`（携带非空 `key`）都会拒绝与 `AUTH_KEY` 相同的自定义密钥，返回 `400 ACCESS_KEY_ADMIN_CONFLICT`。
- 运行时冲突：若已持久化的**启用中** AccessKey 与当前 `AUTH_KEY` 相同（例如数据库沿用旧密钥后更换了 `AUTH_KEY`），控制面认证不会选择任意一方，而是把该凭据视为无效并返回 `401 UNAUTHORIZED`；不会降级为管理员，也不会降级为 AccessKey principal。
- 已禁用或哈希未命中的 AccessKey 不参与冲突判定；过期但仍在运行时哈希索引中的启用 AccessKey 仍参与冲突判定（冲突凭据依然失败）。

### 1.5 数据面 AccessKey 提取

数据面（`/v1...`、`/v1beta/...`、`/mistral/...` 等）使用 AccessKey，不读取 `AUTH_KEY`。提取优先级从高到低：

1. `Authorization: Bearer <key>`：仅当头部恰好为两个空白分隔字段、方案为 `Bearer`（忽略大小写）且令牌非空时采用；格式不合法时继续检查后续载体。
2. `X-Api-Key`：取去除首尾空白后的非空值。
3. `X-Goog-Api-Key`：取去除首尾空白后的非空值。
4. 查询参数 `key`：仅取第一个名为 `key` 的参数；其值经 URL 解码后去除首尾空白。

规则与注意事项：

- 按上述顺序，**首个非空载体生效**；一旦某个载体提供了非空值，即使该密钥无效，也不会回退到优先级更低的载体。
- 无论最终采用哪个载体，查询字符串中所有名为 `key` 的参数都会在请求转发前被剥离，不传给上游；其余查询参数保持原样。
- 任何认证失败原因——未知密钥、已禁用密钥、已过期密钥（请求开始时间 `>= expires_at_ms`）、来源 IP 不在 `allowed_cidrs`、缺少密钥——在数据面都统一返回 `401`：

```json
{
  "code": "invalid_access_key",
  "message": "Invalid access key."
}
```

- 数据面本地错误不使用控制面的 `code: 0` 成功包裹；其余协议错误、流式行为与配额错误见 [data-plane.md](data-plane.md)。

---

## 2. 控制面响应包裹与错误

### 2.1 成功响应

除 Web/系统端点外，所有成功控制面响应均为 HTTP `200`（包括创建与删除），JSON 结构为：

```json
{
  "code": 0,
  "message": "Success",
  "data": {}
}
```

- `code` 为数值 `0`。
- `message` 是本地化成功文案（`common.success`）：`zh-CN` 为 `操作成功`，`en-US` 为 `Success`，`ja-JP` 为 `成功`。
- `data` 为接口数据；当数据为 `null`（例如删除成功、费用额度重置成功）时，`data` 字段被**省略**，响应形如 `{"code":0,"message":"操作成功"}`，而非 `"data": null`。
- 响应 `Content-Type` 为 `application/json; charset=utf-8`。

### 2.2 错误响应

错误响应使用字符串错误码与本地化消息：

```json
{
  "code": "VALIDATION_FAILED",
  "message": "Bad request"
}
```

- `code` 为稳定、与语言无关的错误码；`message` 通过消息 ID 本地化为当前请求语言，错误码不随语言变化。
- 仅当错误附带结构化信息时才返回 `data`；`data` 为 `null` 时同样被省略。
- HTTP 状态码由错误类型决定，见下表。
- 未匹配的 `/api` 路径返回 `404 ROUTE_NOT_FOUND`；已匹配路径但方法不允许时返回 `405 METHOD_NOT_ALLOWED` 并带 `Allow` 头。已退役的 `PUT /api/groups/:group_id` 固定返回 `404 ROUTE_NOT_FOUND`。
- 数据面本地错误使用独立的错误体格式（如 `invalid_access_key`、`access_key_cost_limit_exceeded`），不套用本节控制面包裹，详见 [data-plane.md](data-plane.md)。

### 2.3 Accept-Language 与本地化

- 支持语言：`zh-CN`（默认）、`en-US`、`ja-JP`。
- `Accept-Language` 按权重协商；`zh`、`mul` 归一到 `zh-CN`，`en` 归一到 `en-US`，`ja` 归一到 `ja-JP`；无法识别或缺失时回退 `zh-CN`。
- 为防止滥用，`Accept-Language` 超过 4 KiB 或逗号分隔条目超过 32 个时按缺失处理并回退默认语言。
- 仅 `message` 被本地化；`code`、`data`、字段名与枚举值均不本地化。
- 普通响应不保证设置 `Content-Language`/`Vary`；`GET /api/settings` 等响应会显式设置 `Content-Language` 与 `Vary: Accept-Language`。

### 2.4 常见错误码表

以下错误码来自 `internal/platform/errors/errors.go` 及路由层错误定义：

| HTTP | 错误码 | 说明 |
| --- | --- | --- |
| 400 | `BAD_REQUEST` | 请求参数、路径或查询不合法 |
| 400 | `INVALID_JSON` | 请求体不是合法 JSON，或违反严格 JSON 约定 |
| 400 | `VALIDATION_FAILED` | 字段值或业务约束校验失败 |
| 400 | `INVALID_CUSTOM_ACCESS_KEY` | 自定义 AccessKey 含不支持字符或超过 256 字节 |
| 400 | `ACCESS_KEY_ADMIN_CONFLICT` | 试图把管理员密钥用作 AccessKey |
| 400 | `OAUTH_FILE_INVALID` | OAuth/导入文件或 multipart 表单无效 |
| 400 | `AUTHORIZATION_STATE_INVALID` | 授权状态无效 |
| 401 | `UNAUTHORIZED` | 控制面认证失败 |
| 403 | `FORBIDDEN` | 已认证但无权访问（含 AccessKey principal 越权） |
| 404 | `NOT_FOUND` | 资源不存在 |
| 404 | `ROUTE_NOT_FOUND` | 路由不存在 |
| 405 | `METHOD_NOT_ALLOWED` | 路径存在但方法不允许 |
| 409 | `DUPLICATE_RESOURCE` | 资源唯一性冲突（如 AccessKey 密钥重复） |
| 409 | `GROUP_IN_USE` | 分组仍被访问密钥引用 |
| 409 | `INVALID_CREDENTIAL_STATE` | 凭据当前状态不允许该操作 |
| 409 | `CHANNEL_TARGET_CONFLICT` | 渠道目标与已有分组冲突 |
| 409 | `MODEL_NAME_CONFLICT` | 分组内客户端模型名冲突 |
| 409 | `NO_ACTIVE_CREDENTIAL` | 分组没有可用凭据 |
| 409 | `IDEMPOTENCY_KEY_REUSED` | 幂等键已用于不同请求 |
| 409 | `MODEL_PRICE_UNPRICED_CONFIRMATION_REQUIRED` | 标记未定价需要显式确认 |
| 409 | `MODEL_PRICE_REFERENCED` | 模型价格仍被分组引用 |
| 409 | `MODEL_PRICE_AUTOMATIC_DELETE_FORBIDDEN` | 自动模型价格不能手动删除 |
| 409 | `MODEL_PRICE_REFERENCE_CYCLE` | 模型价格关联成环 |
| 409 | `MODEL_PRICE_SOURCE_REFERENCED` | 价格来源仍被模型跟随 |
| 409 | `MODEL_PRICE_SOURCE_UNAVAILABLE` | 参考价格来源不可用 |
| 409 | `STAGED_CREDENTIAL_NOT_READY` | 暂存凭据尚未就绪 |
| 409 | `STAGED_CREDENTIAL_CONSUMED` | 暂存凭据已被消费 |
| 409 | `STAGED_CREDENTIAL_MISMATCH` | 暂存凭据与目标不匹配 |
| 409 | `DUPLICATE_CREDENTIAL_IDENTITY` | 订阅账号已存在于分组 |
| 409 | `CREDENTIAL_REAUTHORIZATION_REQUIRED` | 凭据需要重新授权 |
| 409 | `CREDENTIAL_AUTH_OUTCOME_UNKNOWN` | 凭据授权结果未知 |
| 409 | `CREDENTIAL_VERSION_CONFLICT` | 凭据版本已变化 |
| 409 | `RESET_CREDIT_UNAVAILABLE` | 当前没有可用重置卡 |
| 410 | `IDEMPOTENCY_RESULT_EXPIRED` | 幂等结果保留期已过 |
| 410 | `STAGED_CREDENTIAL_EXPIRED` | 暂存凭据已过期 |
| 428 | `IDEMPOTENCY_KEY_REQUIRED` | 缺少必需且非空的 `Idempotency-Key` |
| 413 | `REQUEST_TOO_LARGE` | 请求体超过大小限制 |
| 413 | `OAUTH_FILE_TOO_LARGE` | OAuth 凭据文件过大 |
| 429 | `AUTH_LOCKED` | 认证失败过多，来源被临时锁定 |
| 500 | `INTERNAL_SERVER_ERROR` | 未预期内部错误 |
| 500 | `DATABASE_ERROR` | 数据库操作失败 |
| 502 | `BAD_GATEWAY` | 上游服务错误 |
| 502 | `AUTHORIZATION_EXCHANGE_FAILED` | 授权交换失败 |
| 502 | `RESET_CREDIT_REJECTED` | 重置卡被上游拒绝 |
| 503 | `AUTHORIZATION_UNAVAILABLE` | 浏览器授权不可用 |
| 503 | `RESET_CREDIT_PREPARATION_FAILED` | 重置准备失败（未消耗重置卡） |
| 503 | `RESET_CREDIT_OUTCOME_UNKNOWN` | 重置结果未知，需用同一幂等键重试 |
| 503 | `CREDENTIAL_REFRESH_TEMPORARILY_UNAVAILABLE` | 凭据刷新暂不可用 |
| 503 | `CONTROL_OPERATION_INCOMPLETE` | 资源已提交，但运行时恢复未完成 |
| 503 | `CONTROL_RECOVERY_PENDING` | 更早提交的操作仍在恢复 |

本地化消息可能归并到通用文案（例如 `VALIDATION_FAILED` 与 `INVALID_JSON` 在 `en-US` 下通常返回 `Bad request`）；以 `code` 判断错误类型，不要依赖 `message` 文本。部分带结构化信息的错误在 `data` 中附带 `operation_id`、`operation_kind`、`retry_after_seconds`、`last_completed_stage`、`failed_stage`、`can_reconcile`、`resource_identity`、`completed_at_ms` 等字段，见第 5 节。

---

## 3. 严格请求解析

### 3.1 JSON 请求体

所有声明为 JSON 的控制面写接口使用严格 JSON 解析（`bindStrictJSON` / `decodeStrictControlJSONObject`）：

- 请求体必须是 JSON object；去除首尾空白后首字节必须为 `{`。空请求体、数组、字符串、数字、`null` 均返回 `400 INVALID_JSON`。
- **禁止未知字段**：结构体未声明的字段（`DisallowUnknownFields`）返回 `400 INVALID_JSON`。
- **递归禁止重复字段**：任意嵌套层级中的同一对象出现重复键（包括嵌套对象与数组内对象）都返回 `400 INVALID_JSON`。
- **禁止尾随值**：第一个 JSON 值之后只允许空白；多个 JSON 值或尾随字符返回 `400 INVALID_JSON`。
- 使用 `UseNumber` 解析数字；类型不匹配（例如把字符串传给整数）返回 `400 INVALID_JSON`。
- 请求体最大 **32 MiB**（`32 << 20` = 33,554,432 字节）。`Content-Length` 超过上限或读取时超过上限返回 `413 REQUEST_TOO_LARGE`。
- 自定义字段解码器可能返回业务校验错误（例如 `cost_limit_rules: null`），这类错误通过 `errors.Is(err, ErrValidation)` 映射为 `400 VALIDATION_FAILED`，而不是 `INVALID_JSON`。
- 若请求同时缺少必需的 `Idempotency-Key` 且请求体非法，handler 的检查顺序决定先返回哪个错误；例如 AccessKey 创建先检查幂等头再解析 JSON，而 AccessKey 更新先解析 JSON 再检查幂等头（仅当请求带非空 `key` 时）。具体顺序见各路由分册。

**可选空对象接口**：部分无参数写接口接受“空请求体”或严格空对象 `{}`（例如 `POST /api/access-keys/:id/rotate`、凭据揭示/下载、重置卡消费等）。实现会拒绝非空对象、`null`、数组或尾随值，返回 `400 INVALID_JSON`；允许空请求体的接口在无 body 时 `EOF` 被接受。

**multipart 接口**：凭据阶段导入等接口使用 `multipart/form-data` 手动解析，不使用 JSON 严格解析。例如单文件导入限制为字段 `channel_id`（仅文本、恰好一次、≤128 字节）、`file`（文件、恰好一次、≤64 KiB）、可选 `proxy`（≤16 KiB）或 `group_id`（≤32 字节、规范正的安全整数），二者互斥；批量导入支持多个 `file` 与可选 `prepared_import_ids`，有独立的文件数量/总大小/字段大小限制。未知字段、重复字段、缺失必需字段或超限分别返回 `OAUTH_FILE_INVALID` 或 `REQUEST_TOO_LARGE`；完整字段清单与限制见 [credentials.md](credentials.md)。

### 3.2 严格查询参数

列表与统计类查询接口自行解析 `RawQuery`：

- 仅允许该接口声明的参数；**未知参数、重复参数**（同一 key 出现多次，包括同值重复）、非法 URL 编码通常返回 `400 BAD_REQUEST`。
- 部分接口在请求以裸 `?`（`ForceQuery` 且原始查询为空）或任何非空 query 出现时直接返回 `400 BAD_REQUEST`（例如 `/api/groups/options`、`/api/home`、`/api/modern/groups`、`/api/model-prices/:id`、`/api/access-keys/:id/rpm`）。
- 无参数端点通常也不应携带 query；“当前实现未校验 query、会忽略之”的个别端点会在对应分册中明确标注（如 `/api/access-keys/options`）。
- 搜索参数（如 `q`）通常会去除首尾空白并限制长度（AccessKey、分组、模型列表均为最多 200 个 Unicode 字符，超出返回 `400 BAD_REQUEST`）。
- 分页/枚举参数必须是接口声明的小写枚举值或规范正整数；`page=0`、前导零、符号、空白、非数字或超过上限通常返回 `400 BAD_REQUEST`。

### 3.3 ID、时间、金额与枚举

- **ID**：文档中的路径参数 `:id`、`:group_id` 以及 `*_id` 均为规范十进制正整数：≥1、无前导零、无正负号或空白，且不超过 JavaScript 安全整数上限 `9007199254740991`（`2^53-1`）。严格解析的 query/body 端点对不合规值返回 `400`；响应中的整数 ID、计数与时间戳均保持在安全整数范围内。
- **时间戳**：所有 `*_ms` 字段为 UTC Unix epoch 毫秒整数（非负、≤ JS 安全整数）。请求 query 中的时间戳使用规范十进制字符串（如 `from_ms`、`to_ms`）；写入 `expires_at_ms` 时必须是未来时间（严格大于操作开始时刻），否则 `400 VALIDATION_FAILED`。
- **金额（USD）**：`limit_usd`、`amount_usd` 等为无符号十进制字符串，最多 9 位小数；解析时不允许空白、正负号、科学计数法或空字符串；响应中的规范格式不含多余前导零并去除小数末尾的 0（如 `"10"`、`"0.000000001"`）。费用额度相关金额要求大于 0。解析后必须能装入 int64 nano-USD（最大 `9223372036.854775807`）。
- **nano-USD**：`estimated_cost_nano_usd`、`total_estimated_cost_nano_usd` 等字段为十进制字符串形式的 int64 纳美元（1 USD = 1,000,000,000 nano-USD）；例如 `"15000000000"` 表示 15 USD。
- **枚举**：状态、类型、方向、排序、规则状态等均使用小写字符串（如 `active`、`disabled`、`total`、`periodic`、`increase`、`decrease`、`updated_desc`、`available`、`inactive`、`exhausted`）；协议标识为小写/连字符形式（如 `openai-completions`、`anthropic`）。未知值通常返回 `400 VALIDATION_FAILED` 或 `400 BAD_REQUEST`。

### 3.4 时间范围

- 日志与用量类接口使用 `from_ms` / `to_ms` 表示 `[from_ms, to_ms)` 半开区间（`from_ms` 包含、`to_ms` 不包含）。
- `GET /api/usage` **必须同时提供** `from_ms` 与 `to_ms`；两者需满足 `0 ≤ from_ms < to_ms ≤ 2^53-1`，否则返回 `400 VALIDATION_FAILED`/`BAD_REQUEST`。
- `GET /api/logs` 的 `from_ms`、`to_ms` 可选；同时提供时要求 `from_ms < to_ms`，否则 `400 VALIDATION_FAILED`。
- 不接受 `from_ms`/`to_ms` 的端点有各自的固定窗口：例如 AccessKey 列表固定 7 天（对齐 6 小时桶）、AccessKey RPM 固定最近 1 小时（受日志保留天数截断）、`GET /api/modern/groups/usage` 固定最近 24 小时。

### 3.5 分页约定

标准分页参数为 `page`（默认 1，≥1 的规范正整数）与 `page_size`（正整数）；标准分页响应片段为：

```json
{
  "page": 1,
  "page_size": 20,
  "total_items": 100,
  "total_pages": 5
}
```

`total_pages = ceil(total_items / page_size)`，`total_items = 0` 时 `total_pages = 0`；页码超出范围返回空 `items`。各端点差异如下：

| 端点 | 默认 `page_size` | 允许范围/上限 | 响应与说明 |
| --- | --- | --- | --- |
| `GET /api/groups` | 20 | 1–100 | `observed_at_ms`、`summary`、`items`、`pagination`；严格 query；`summary` 为全集统计，`pagination.total_items` 为筛选后数量 |
| `GET /api/access-keys`、`GET /api/modern/access-keys` | 20 | 1–100 | `usage_window`、`summary`、`items`、`pagination`；严格 query；`summary` 为全集统计；字段细节见 [access-keys.md](access-keys.md) |
| `GET /api/models` | 20 | 1–100 | `summary`、`catalog`、`items`、`pagination`；严格 query；AccessKey principal 强制 `group_status=enabled` 并按密钥范围过滤 |
| `GET /api/model-prices` | 20 | 1–100 | `items`、`pagination`；严格 query |
| `GET /api/groups/:group_id/credentials` | 50 | 仅 `20`、`50`、`100` | `observed_at_ms`、`stats_window_seconds`、`summary`、`items`、`pagination`；其他 `page_size` 值返回 `400 BAD_REQUEST` |
| `GET /api/logs` | 50（`limit` 模式） | 1–200 | 支持 cursor 模式与 page 模式，见下 |
| `GET /api/proxies` | 20 | 1–100（越界回退 20） | 特殊响应，见下；query 解析较宽松 |
| `GET /api/modern/groups` | 无 | 无 | 一次返回全部 `items`，不提供分页；任何非空 query/裸 `?` 返回 `400 BAD_REQUEST` |
| `GET /api/modern/groups/usage` | 无 | 批量最多 100 个 ID | 仅接受 `group_ids=1,2,...`（单个参数、规范正安全整数、去重后 1–100 个），固定最近 24 小时，返回 `items` 批量汇总 |

**`GET /api/logs` 两种分页模式**：

- **cursor 模式（默认）**：使用 `limit`（默认 50，1–200）与可选 `cursor`（不透明字符串）。响应为 `{ "items": [...], "next_cursor": "..." | null }`，无 `pagination` 字段；`next_cursor` 为 `null` 表示没有下一页。
- **page 模式**：提供 `page` 或 `page_size`（`page` 默认 1，`page_size` 默认 50，1–200）。响应额外包含 `pagination: {page,page_size,total_items,total_pages}`，`next_cursor` 为 `null`。
- `limit`/`cursor` 不能与 `page`/`page_size` 混用，混用返回 `400 BAD_REQUEST`。`cursor` 为不透明编码，客户端不得自行构造或解析。
- AccessKey principal 使用该接口时被强制限定到自身 `access_key_id`，且部分内部字段过滤参数会被拒绝；响应会裁剪内部信息。

**`GET /api/proxies` 特殊响应**：

```json
{
  "items": [],
  "total": 0,
  "page": 1,
  "page_size": 20,
  "test_url": "https://www.gstatic.com/generate_204"
}
```

- 不使用 `pagination` 嵌套；`total` 为过滤后的总数，顶层直接给出 `page`/`page_size`。
- `all=true` 表示不分页，返回筛选后的全部条目（`page_size` 仍按默认/合法值输出）。
- 该接口查询解析较宽松：未声明的 query 参数会被忽略，不按严格 query 规则拒绝；`page_size` 越界（如 0、负数、>100）回退为 20。

**批量接口**：`GET /api/modern/groups/usage?group_ids=1,2,3` 要求 `group_ids` 仅出现一次、逗号分隔、无空白、每个 ID 为规范正安全整数且不重复；数量超过 100、包含 0/重复/非法 ID、或出现其他 query 参数时返回 `400 BAD_REQUEST`。响应固定包含 `from_ms`、`to_ms`、`observed_at_ms`、`data_complete`、`collection_health` 与 `items` 数组（`group_id` + `request_count`、`total_tokens`、`estimated_cost_nano_usd`）。

---

## 4. 幂等（Idempotency-Key）

### 4.1 头部格式

- 请求头 `Idempotency-Key` 必须**恰好一个值**，且为规范的**小写 UUID v4**：`xxxxxxxx-xxxx-4xxx-[89ab]xxx-xxxxxxxxxxxx`，固定 36 字符、连字符位置固定、仅小写十六进制；不做首尾空白修剪。
- 缺失头、或仅有一个空字符串值：`428 IDEMPOTENCY_KEY_REQUIRED`，响应无 `data`。
- 多个头值（多行或逗号合并后超出一个值）、大小写不合规范、版本/变体不合规范、长度或字符不合法：`400 INVALID_IDEMPOTENCY_KEY`，响应无 `data`。

### 4.2 必须携带的接口清单

以下控制面接口强制要求 `Idempotency-Key`（当前路由表中的全部强制点）：

| 方法与路径 | 说明 |
| --- | --- |
| `POST /api/groups` | 创建分组 |
| `POST /api/groups/:group_id/credentials/import` | 导入分组凭据（JSON 导入） |
| `POST /api/groups/:group_id/credentials/connect` | 连接暂存凭据到分组（`connect/inspect` 不要求） |
| `POST /api/groups/:group_id/credentials/:credential_id/reset-credits/consume` | 消费重置卡 |
| `POST /api/access-keys` | 创建访问密钥 |
| `POST /api/access-keys/:id/rotate` | 轮换访问密钥 |
| `PUT /api/access-keys/:id` | **仅当请求体携带非空 `key` 字段（更换密钥）时**要求 |
| `POST /api/access-keys/:id/cost-limits/adjust` | 调整访问密钥费用额度 |

其他接口不读取该头（除非对应分册明确说明），发送后也不会产生幂等语义；例如 `PUT /api/access-keys/:id` 未携带 `key` 时即使带了幂等头也会走普通更新。

### 4.3 语义与错误

- 幂等键在所有控制面幂等操作之间全局唯一；只有同一键 + 相同操作/路径/资源/规范化请求体才表示同一操作。首次成功后再次提交相同请求，返回首次持久化的结果，不再执行变更；响应 DTO 带 `replayed` 字段的操作（如 AccessKey 创建、轮换、费用额度调整及重置卡消费）此时 `replayed: true`，首次执行 `replayed: false`。
- 同一幂等键但请求方法、路由、资源或规范化请求体不同：`409 IDEMPOTENCY_KEY_REUSED`，`data` 为 `{"operation_id": "...", "operation_kind": "..."}`；不会修改资源。请求体在进入幂等比较前可能先因基础校验失败而返回 `400`，但合法但不同的请求一定按复用冲突处理。
- 幂等结果保留 **7 天**；后台每小时压缩一次已过保留期的结果载荷。保留期过后用同一键重试同一请求：`410 IDEMPOTENCY_RESULT_EXPIRED`，`data` 为 `{"operation_id": "...", "operation_kind": "...", "resource_identity": "...", "completed_at_ms": 123}`。比较摘要（幂等键与请求摘要）会保留，因此过期后用同一键提交不同请求仍为 `409 IDEMPOTENCY_KEY_REUSED`。
- 明文密钥不进入可重放结果：AccessKey 创建/轮换的首次响应返回明文 `key`，重放响应不包含 `key`（字段被省略）。需要再次获取明文只能调用揭示接口。AccessKey 更新不暴露 `replayed` 字段，但其重复请求同样返回首次结果。费用额度调整的重放响应返回首次调整后的 `rule`（`replayed: true`），`cost_limit_status` 则来自当前运行时快照，可能与首次响应不同。
- 计算幂等摘要时会对请求做规范化（例如名称去除首尾空白、过滤集合排序去重、金额格式化、自定义密钥使用哈希而非明文、`PUT` 更新包含 `key` 的哈希、`cost_limit_rules` 保留规则 ID 等）。因此字段顺序、空白与等价数值格式不影响同一请求的判定。
- **操作恢复**：
  - `503 CONTROL_OPERATION_INCOMPLETE`：数据库事务已提交，但提交后的运行时副作用恢复未完成。`data` 为 `{"operation_id":"...","operation_kind":"...","last_completed_stage":"...","failed_stage":"...","can_reconcile":true}`。资源可能已经存在/已变更；客户端应使用**同一 `Idempotency-Key`** 重试，由服务端恢复并重放，不能换新键重试。
  - `503 CONTROL_RECOVERY_PENDING`：存在更早提交且仍未恢复完成的操作，当前操作被恢复屏障阻挡。`data` 为 `{"operation_id":"...","operation_kind":"...","failed_stage":"...","retry_after_ms":250}`。应稍后使用同一幂等键重试。
  - 服务启动时会先按提交顺序恢复未完成操作；后台恢复循环使用退避重试。
- 存在幂等记录且尚未完成时，重试请求会先尝试恢复该操作；恢复失败返回 `503 CONTROL_OPERATION_INCOMPLETE`，而不是重新执行变更。

---

## 5. 审计与安全响应头

### 5.1 变更审计日志

声明了 `auditMutation` 的变更路由会在请求结束时输出一条结构化日志，`event` 为 `mutation`，字段包括：

| 字段 | 说明 |
| --- | --- |
| `event` | 固定为 `mutation` |
| `peer_ip` | 认证阶段确定的来源对端 IP（无则空） |
| `operation` | 操作名，如 `access_key_create`、`access_key_update`、`access_key_delete`、`access_key_reveal`、`group_update_models` 等 |
| `resource_type` | 资源类型，如 `access_key`、`group`、`group_credential`、`proxy`、`settings` |
| `resource_locator` | 资源定位符，如 `access-key:42`、`group:7/credential:3`；创建类失败时可能为 `new`，成功后常被覆盖为实际 ID（如 `access-key:42`）；非法 ID 归一化为 `unknown` |
| `outcome` | `succeeded`（2xx）、`rejected`（4xx，除下列特殊码）、`failed`（5xx）、`blocked`（`CONTROL_RECOVERY_PENDING`）、`incomplete`（`CONTROL_OPERATION_INCOMPLETE`） |
| `status_code` | 最终 HTTP 状态码；panic 被捕获时按 500 记录 |
| `error_code` | 失败时的错误码；成功时为空字符串；5xx 且未记录具体码时为 `INTERNAL_SERVER_ERROR` |

只读列表/查询接口不经过变更审计中间件；各路由是否审计见各分册。

### 5.2 敏感响应与缓存头

- 明文凭据类成功响应会显式设置：

```http
Cache-Control: no-store
Pragma: no-cache
```

包括 AccessKey 创建（返回明文 `key`）、AccessKey 轮换（返回新 `key`）、AccessKey 揭示（`POST /api/access-keys/:id/reveal`），以及凭据揭示/下载、代理 URL 揭示等。揭示/下载端点由各自成功路径单独调用该设置，而不是全局中间件统一添加；失败路径不保证携带这些头。
- AccessKey principal 认证成功后，认证中间件会在所有后续响应上设置 `Cache-Control: no-store`（包括 403 越权响应）。
- `GET /api/settings` 额外设置 `Cache-Control: no-store`、`Pragma: no-cache`、`Content-Language`、`Vary: Accept-Language`。
- 数据面 `/v1/user/balance` 等响应也使用 `no-store`；具体见 [data-plane.md](data-plane.md)。

### 5.3 CORS 与响应头规则

- 控制面 `/api` 不应用数据面的 CORS/响应头规则；这些规则由系统设置中的 CORS 与响应头配置控制。
- 数据面中间件仅对 `/v1`、`/v1/...`、`/v1beta`、`/v1beta/...` 路径生效（因此包含 `/v1/user/balance`）；`/mistral`、`/user/balance` 与控制面不在该中间件范围内。`/v1/user/balance` 会先设置 `Cache-Control: no-store`，但响应头规则可删除或覆盖该响应头（规则同样作用于该路径）；若需要余额响应保持不可缓存，请勿在响应头规则中移除 `Cache-Control`。
- 允许的 CORS 预检请求（`OPTIONS` + `Origin` + `Access-Control-Request-Method`）在认证前直接返回 `204` 并附带 CORS 响应头；实际响应按配置设置 `Access-Control-Allow-Origin`/`Allow-Credentials`/`Expose-Headers` 及 `Vary`，并按配置覆盖/删除响应头。完整规则见 [data-plane.md](data-plane.md)。

---

## 6. 关键源文件

- `internal/control/auth.go`（认证中间件、AccessKey 只读白名单、session）
- `internal/control/auth_limiter.go`（失败计数与锁定）
- `internal/control/server.go`（严格 JSON 绑定、空对象绑定、错误映射、幂等头提取）
- `internal/control/http_routes.go`（控制面路由与审计挂载）
- `internal/platform/errors/errors.go`（错误码与 HTTP 状态）
- `internal/platform/response/response.go`（统一响应包裹）
- `internal/platform/i18n/i18n.go`、`internal/platform/i18n/middleware.go`、`internal/platform/i18n/locales/`（语言协商与文案）
- `internal/control/idempotency_operation.go`、`internal/control/idempotency_digest.go`、`internal/control/operation_recovery.go`（幂等执行、摘要、恢复与保留）
- `internal/control/mutation_audit.go`（变更审计日志）
- `internal/control/access_key_collection*.go`、`internal/control/project_model_collection_query.go`、`internal/control/model_prices_api.go`、`internal/control/credential_collection_helpers.go`、`internal/control/request_logs.go`、`internal/control/usage.go`、`internal/control/modern_groups.go`、`internal/control/modern_group_usage.go`、`internal/control/proxies.go`（查询与分页约束）
- `internal/gateway/auth.go`、`internal/gateway/reason.go`、`internal/gateway/downstream_headers.go`、`internal/gateway/http_routes.go`（数据面鉴权、错误与响应头/CORS）
- `internal/pricing/nanousd.go`（USD 与 nano-USD 解析/格式化）
- `internal/platform/utils/allowed_cidrs.go`（CIDR 规范化）

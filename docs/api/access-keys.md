# 访问密钥（Access Keys）API

本文覆盖全部访问密钥管理接口、费用额度规则模型及额度调整/重置语义。通用鉴权、响应包裹、严格 JSON/query、幂等协议与错误码见 [common.md](common.md)。示例中的 `$AUTH_KEY`、`$ACCESS_KEY`、`sk-gl-...`、`https://gpt-load.example.com` 均为占位符；`Idempotency-Key` 示例均为合法的小写 UUID v4。

响应示例假设 `Accept-Language: en-US`（成功消息为 `Success`）；不携带时默认 `zh-CN`，成功消息为 `操作成功`，二者只影响 `message` 文案，不影响 `code` 与 `data`。

---

## 1. 资源模型与公共字段

### 1.1 AccessKeyMetadata

创建、更新、列表项与轮换响应都以以下元数据为基础：

| 字段 | 类型 | 可空 | 说明 |
| --- | --- | --- | --- |
| `id` | integer | 否 | 访问密钥 ID（规范正整数，≤ JS 安全整数） |
| `name` | string | 否 | 名称；去除首尾空白后 1–255 字节，不允许控制字符 |
| `masked_key` | string | 否 | 掩码密钥：`<prefix>****<suffix>`。明文长度 >16 时 `prefix` 为前 6 字符，否则为空；明文长度 >8 时 `suffix` 为后 4 字符，否则为 `****` |
| `status` | `"active"` \| `"disabled"` | 否 | 持久化状态；默认 `active`。不存在 `expired` 状态（过期由 `expires_at_ms` 单独判断） |
| `filters` | object | 否 | 访问范围，字段见 1.2；始终返回全部四个数组（空数组也返回） |
| `expires_at_ms` | integer | 是 | 过期时间（UTC epoch ms）；`null` 表示永不过期；写入值必须严格大于操作开始时间 |
| `concurrency_limit` | integer | 是 | 每密钥并发上限覆盖值；`null` 表示使用全局设置 `default_access_key_concurrency_limit`；`0` 表示该密钥不单独限制并发（仅受全局限制） |
| `concurrency` | object | 否 | `{"current": N, "limit": M}`；`current` 为当前在途请求数（运行时内存值），`limit` 为生效上限（密钥覆盖值或全局默认值） |
| `rpm_limit` | integer | 否 | 每分钟请求上限；`0` 表示不限制；非负 |
| `price_multiplier` | string | 否 | 价格倍率字符串，范围 `0`–`1000`、最多 6 位小数，默认 `"1"`；响应为规范十进制字符串（去除多余前导零/末尾小数 0） |
| `record_request_body` | boolean | 否 | 是否记录该密钥数据面请求的客户端原始请求体，默认 `false` |
| `cost_limit_rules` | array | 否 | 费用额度规则定义数组，按 `total` 优先、`periodic` 的 `period_seconds` 升序、`id` 升序排列；无规则时为 `[]` |
| `cost_limit_status` | object | 是 | 运行时额度状态，结构见 2.4。**列表项在存在规则快照时返回，无规则时省略；创建、更新、轮换响应不填充该字段，因 `omitempty` 在 JSON 中省略**；调整接口显式返回且可为 `null` |
| `created_at_ms` | integer | 否 | 创建时间（UTC epoch ms） |
| `updated_at_ms` | integer | 否 | 最近更新时间（UTC epoch ms） |

派生字段：

- 创建结果（`AccessKeyCreateResult`）与轮换结果（`AccessKeyRotateResult`）在元数据基础上增加：
  - `key`：明文密钥，仅首次成功响应中出现；同一 `Idempotency-Key` 的重放响应省略该字段。
  - `replayed`：boolean，首次执行 `false`，幂等重放 `true`。
- 列表项（`AccessKeyCollectionItem`）在元数据基础上增加：
  - `usage`：对象 `{request_count, total_tokens, estimated_cost_nano_usd}`；固定 7 天窗口内的聚合（`estimated_cost_nano_usd` 为 int64 十进制字符串）。
  - `last_request_at_ms`：最近一条请求日志的 `completed_at_ms`，无记录时为 `null`。
  - `expired`：boolean，`expires_at_ms != null && observed_at_ms >= expires_at_ms`。
  - `rpm_peak_hour`（仅 `/api/modern/access-keys`）：最近 1 小时观测到的 RPM 峰值；最近 1 小时无 RPM 数据时省略该字段。

密钥生成与自定义规则：

- 未提供 `key` 或 `key` 为 `""` 时自动生成：`sk-gl-` 前缀 + 32 位小写十六进制（16 字节随机数），共 38 字符。
- 自定义 `key` 必须为 1–256 字节，仅允许 ASCII `!`（0x21）到 `~`（0x7E），不允许空白或控制字符；长度不足时掩码后缀为 `****`。
- 自定义 `key` 不得等于 `AUTH_KEY`；哈希重复（与其他 AccessKey 相同）返回 `409 DUPLICATE_RESOURCE`（本地化消息标识为 `access_key.exists`）。
- 名称不要求唯一；仅密钥哈希唯一。

### 1.2 filters 访问范围

`filters` 为完整替换对象（更新时省略或为 `null` 表示不修改；对象内省略的子字段按空数组处理）：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `groups` | integer[] | 允许访问的分组 ID；每项必须 `>0`；重复项去重并保留顺序；创建或更新新增的分组必须在数据库中存在（启用/禁用均可）。更新时若某分组已不在数据库但曾存在于当前过滤器，可保留或移除，但不能新增不存在的分组 |
| `protocols` | string[] | 允许的协议，仅接受数据面协议：`openai-completions`、`openai-responses`、`openai-images`、`openai-embeddings`、`openai-decisions`、`codex-live`、`rerank`、`decisions`、`audio-speech`、`anthropic`、`gemini`、`gemini-embeddings`、`gemini-decisions`、`mistral`；重复去重，响应按固定数据面协议顺序输出 |
| `models` | string[] | 允许的模型名；逐项去除首尾空白后不得为空；重复去重 |
| `allowed_cidrs` | string[] | 允许的来源 IP/CIDR；最多 64 项；空字符串或非法格式会被拒绝（IPv6 zone 地址、IPv4-mapped IPv6 前缀不支持）；纯 IP 规范化为 `/32` 或 `/128`，CIDR 做掩码规范化；去重后按字典序输出 |

未限制分组的密钥（`groups: []`）在按 `group_id` 过滤或数据面路由时视为对所有分组放行。

### 1.3 名称、时间与状态

- `name`：`strings.TrimSpace` 后长度 1–255 字节，不允许 Unicode 控制字符；否则 `400 VALIDATION_FAILED`。
- `status`：仅 `active` / `disabled`。禁用密钥立即从运行时认证集合移除；其控制面读取与数据面访问均失败。
- 过期：`expires_at_ms` 必须为合法安全毫秒值且严格大于操作开始时刻，否则 `400 VALIDATION_FAILED`。过期后即使 `status` 仍为 `active`，数据面返回 `401 invalid_access_key`，控制面 AccessKey 认证返回 `401 UNAUTHORIZED`；列表中 `expired: true`，可用 `expiry=expired` 筛选。

---

## 2. 费用额度规则模型

### 2.1 规则定义

访问密钥的费用额度以“预估费用”计量，单位为 nano-USD（int64）。每条规则包含：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `id` | integer | 规则 ID，由服务端生成；创建请求中必须省略或为 `0`；更新时用于引用既有规则 |
| `kind` | `"total"` \| `"periodic"` | 规则类型；更新时既有规则的 `kind` 不可变 |
| `limit_usd` | string | 额度上限，USD 十进制字符串；必须 >0，最多 9 位小数，无符号/空白，解析为 int64 nano-USD（最大 `9223372036.854775807`）；响应格式规范化为去除末尾小数 0 |
| `period_seconds` | integer，可选 | `periodic` 必填，范围 60–31536000（闭区间）；`total` 必须省略或为 `0`，响应中省略该字段 |

单密钥约束：

- `total` 最多 1 条；
- `periodic` 最多 10 条；
- `periodic` 的 `period_seconds` 在同一密钥内不得重复；
- `limit_usd` 解析结果必须 >0 且不溢出 int64 nano-USD；
- 规则输出顺序固定为 `total` 优先，随后 `periodic` 按 `period_seconds` 升序，再按 `id` 升序。

### 2.2 更新语义与修订号

`PUT /api/access-keys/:id` 中的 `cost_limit_rules` 是“期望集合”：

- 字段省略：不修改规则；
- `[]`：删除该密钥的全部规则；
- `null`：非法，返回 `400 VALIDATION_FAILED`；
- 数组：按“保留、更新、新增、删除”协调：
  - 带 `id` 的项必须属于当前访问密钥，且 `kind` 必须与既有规则一致；否则 `400 VALIDATION_FAILED`；
  - 带 `id` 且 `period_seconds` 不变：仅更新 `limit_usd`，`rule_revision` 与已用金额/窗口/代次全部保留；
  - 带 `id` 且 `kind=periodic` 的 `period_seconds` 改变：`rule_revision + 1`，并重置该规则状态（`used_nano_usd = 0`、窗口清空、`window_generation = 0`、`snapshot_version = 1`）；
  - 不带 `id`（或 `id = 0`）：新建规则，`rule_revision = 1`，状态初始化为 `used_nano_usd = 0`、`window_generation = 0`、`snapshot_version = 1`；
  - 当前存在但未出现在期望数组中的规则：删除（其状态随外键级联删除）；再次添加会生成新的规则 ID；
  - 数组内重复的 `id`、重复的周期、超过数量上限、变更 `kind`、引用其他密钥的规则 ID 均返回 `400 VALIDATION_FAILED`。
- 调整（`POST .../cost-limits/adjust`）只修改 `limit_nano_usd`，**不改变** `rule_revision`、已用金额、周期窗口、`window_generation` 或 `snapshot_version`。
- 重置（`POST .../cost-limits/reset`）对选中规则 `rule_revision + 1`，并重置 `used_nano_usd = 0`、窗口清空、`window_generation = 0`、`snapshot_version = 1`。

### 2.3 窗口、执行与估算口径

- `total`：累计额度，不自动重置；达到 `used >= limit` 后状态 `exhausted`，不可恢复（`recoverable=false`）。
- `periodic`：循环窗口，**不是固定自然日历窗口**。规则创建后或窗口到期后处于 `inactive`（`used_usd = "0"`，无窗口时间）；在数据面请求准入时调用 `Admit`，若窗口未激活或已过 `window_ends_at_ms`，则以当前时间为起点开启 `[now, now + period_seconds)` 的新窗口，`used_nano_usd` 归零并递增 `window_generation`（达到 uint64 上限后饱和），然后该请求完成时按其估算费用累计。窗口到期后在下次准入前保持 `inactive`，下次准入开启新窗口。
- 无并发预扣/预留：准入只检查当前已累计的 `used`，不预留本请求预计费用；请求完成时才把该请求的估算费用加入 `used`。因此多个并发在途请求可能同时通过准入并共同造成超支；完成前看不到本请求的新增费用，超支后后续请求才会被阻止。
- 估算费用口径：以请求结束时记录的合计估算费用 `estimated_cost_nano_usd` 为准；主请求计价应用分组价格倍率与访问密钥 `price_multiplier`（两者相乘后一次取整），并计入该请求的自动决策/审查等估算费用（如适用）。完全未定价（`unpriced`）或无法计价的部分按 0 计入；部分未定价时只累计已定价分项，未定价分项不计入（同一请求中已定价的自动决策/审查调用仍按各自估算计入合计）。negative/overflow 等异常按运行时保护策略饱和并记录故障日志。
- 准入与完成绑定：`Admit` 返回的 ticket 包含规则 ID、`rule_revision` 与 `window_generation`。请求完成时若规则已删除、修订号改变（周期变更或重置）或窗口代次已变化，该完成累计被忽略，不会污染新修订/新窗口的状态。重置或周期变更后，变更前已在途的请求不会计入新状态。
- 执行拦截：数据面在请求处理前调用 `Check`，在选定候选/真正派发前调用 `Admit` 并再次校验。任一规则 `exhausted` 即阻止：
  - 有 `total` 规则耗尽：`recoverable=false`，`next_available_at_ms=null`；
  - 仅 `periodic` 规则耗尽：`recoverable=true`，`next_available_at_ms` 为所有耗尽周期窗口中最大的 `window_ends_at_ms`。
- 数据面错误：返回 HTTP `429`，code 为 `access_key_cost_limit_exceeded`，body 含 `{code, message, error:{type:"usage_limit_reached", code, message, resets_at?}, data:{recoverable, next_available_at_ms, blocking_rules:[{id,kind,limit_usd,used_usd,period_seconds?,window_ends_at_ms?}]}}`；可恢复时带向上取整秒数的 `Retry-After`。完整数据面格式见 [data-plane.md](data-plane.md)。

### 2.4 运行时状态（cost_limit_status）

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `observed_at_ms` | integer | 快照观测时间（UTC epoch ms） |
| `allowed` | boolean | 当前是否所有规则均未耗尽 |
| `recoverable` | boolean | 若被阻止，是否可通过等待周期窗口恢复；无耗尽规则时为 `true`；存在耗尽的 `total` 规则时为 `false` |
| `next_available_at_ms` | integer \| null | 仅当 `allowed=false` 且 `recoverable=true` 时为耗尽周期窗口中最大的 `window_ends_at_ms`；否则为 `null` |
| `rules` | array | 规则运行时状态，顺序与 `cost_limit_rules` 一致 |

`rules[]` 字段：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `id`、`kind`、`limit_usd` | 同规则定义 | 规则定义 |
| `used_usd` | string | 已用估算费用（USD 规范十进制字符串） |
| `remaining_usd` | string | 剩余额度：`max(limit - used, 0)`；耗尽时为 `"0"` |
| `status` | `"available"` \| `"inactive"` \| `"exhausted"` | `total` 永远不会 `inactive`；未激活/已过期的 `periodic` 为 `inactive`（`used_usd = "0"`、`remaining_usd = limit_usd`，无窗口时间）；`used >= limit` 为 `exhausted` |
| `period_seconds` | integer，可选 | 仅 `periodic` 输出；`total` 省略 |
| `window_started_at_ms` | integer，可选 | 仅处于活动窗口的 `periodic` 输出；`total`、`inactive` 时省略 |
| `window_ends_at_ms` | integer，可选 | 同上 |

---

## 3. 路由详解

### 3.1 `POST /api/access-keys`

#### 权限、幂等与审计

- 权限：仅管理员（`AUTH_KEY`）；AccessKey principal 返回 `403 FORBIDDEN`。
- 幂等：**必须携带** `Idempotency-Key`。handler 先校验 `Idempotency-Key`（缺失/空 `428`，非法 `400`），再解析请求体，因此缺失幂等头时即使请求体非法也返回 `428`。
- 审计：`access_key_create`，`resource_type=access_key`，初始 `resource_locator=new`，成功后覆盖为 `access-key:<id>`。
- 敏感响应头：首次成功响应包含明文 `key`，设置 `Cache-Control: no-store` 与 `Pragma: no-cache`。

#### 路径参数

无。

#### 查询参数

无；handler 不读取 query。

#### 请求体解析

严格 JSON object（不得有未知字段、递归重复键或尾随值，最大 32 MiB）。字段：

| 字段 | 类型 | 必填/默认 | 说明 |
| --- | --- | --- | --- |
| `name` | string | 必填 | 去空白后 1–255 字节，无控制字符 |
| `key` | string | 可选 | 省略或 `""` 自动生成；自定义规则及冲突检查见 1.1；不得等于 `AUTH_KEY` |
| `status` | string | 可选，默认 `active` | `active` 或 `disabled`；`null` 视为未提供（默认 `active`） |
| `filters` | object | 可选，默认全空 | 结构见 1.2；`null` 视为全空过滤器 |
| `expires_at_ms` | integer \| null | 可选，默认 `null` | 安全毫秒值且严格大于操作开始时间；`null` 表示永不过期 |
| `concurrency_limit` | integer \| null | 可选，默认 `null` | `0`–`9007199254740991`；`null` 使用全局默认；负数或超界 `400 VALIDATION_FAILED` |
| `rpm_limit` | integer | 可选，默认 `0` | `>=0`；`0` 表示不限制；显式 `null` 返回 `400 VALIDATION_FAILED` |
| `price_multiplier` | string | 可选，默认 `"1"` | `0`–`1000`，最多 6 位小数；显式 `null` 返回 `400 VALIDATION_FAILED` |
| `record_request_body` | boolean | 可选，默认 `false` | 是否记录客户端原始请求体 |
| `cost_limit_rules` | array | 可选，默认 `[]` | 规则定义数组，字段及约束见第 2 节；显式 `null` 返回 `400 VALIDATION_FAILED`；规则不得带非零 `id` |

#### 响应字段

`AccessKeyCreateResult`：1.1 的 `AccessKeyMetadata` 全部字段 + `key`（仅首次）+ `replayed`。`cost_limit_status` 在创建响应中省略。`cost_limit_rules` 按排序输出并带服务端生成的 `id`。

#### 请求示例

```bash
curl -sS -X POST "https://gpt-load.example.com/api/access-keys" \
  -H "Authorization: Bearer $AUTH_KEY" \
  -H "Content-Type: application/json" \
  -H "Accept-Language: en-US" \
  -H "Idempotency-Key: 3f6c2b1a-8d4e-4f7a-9b2c-1e5d7a9c3b4f" \
  -d '{
    "name": "example-key",
    "status": "active",
    "filters": {
      "groups": [7],
      "protocols": ["openai-completions", "openai-responses"],
      "models": ["gpt-4o-mini"],
      "allowed_cidrs": ["203.0.113.0/24"]
    },
    "expires_at_ms": 1798761600000,
    "concurrency_limit": 4,
    "rpm_limit": 60,
    "price_multiplier": "1.2",
    "record_request_body": false,
    "cost_limit_rules": [
      {"kind": "total", "limit_usd": "100"},
      {"kind": "periodic", "limit_usd": "10", "period_seconds": 3600}
    ]
  }'
```

```json
{
  "name": "example-key",
  "status": "active",
  "filters": {
    "groups": [7],
    "protocols": ["openai-completions", "openai-responses"],
    "models": ["gpt-4o-mini"],
    "allowed_cidrs": ["203.0.113.0/24"]
  },
  "expires_at_ms": 1798761600000,
  "concurrency_limit": 4,
  "rpm_limit": 60,
  "price_multiplier": "1.2",
  "record_request_body": false,
  "cost_limit_rules": [
    {"kind": "total", "limit_usd": "100"},
    {"kind": "periodic", "limit_usd": "10", "period_seconds": 3600}
  ]
}
```

#### 响应示例

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "id": 42,
    "name": "example-key",
    "masked_key": "sk-gl-****cdef",
    "status": "active",
    "filters": {
      "groups": [7],
      "protocols": ["openai-completions", "openai-responses"],
      "models": ["gpt-4o-mini"],
      "allowed_cidrs": ["203.0.113.0/24"]
    },
    "expires_at_ms": 1798761600000,
    "concurrency_limit": 4,
    "concurrency": {"current": 0, "limit": 4},
    "rpm_limit": 60,
    "price_multiplier": "1.2",
    "record_request_body": false,
    "cost_limit_rules": [
      {"id": 101, "kind": "total", "limit_usd": "100"},
      {"id": 102, "kind": "periodic", "limit_usd": "10", "period_seconds": 3600}
    ],
    "created_at_ms": 1796083200000,
    "updated_at_ms": 1796083200000,
    "key": "sk-gl-0123456789abcdef0123456789abcdef",
    "replayed": false
  }
}
```

#### 错误与注意事项

- `428 IDEMPOTENCY_KEY_REQUIRED` / `400 INVALID_IDEMPOTENCY_KEY`：幂等头错误。
- `400 INVALID_JSON`：非 JSON object、未知字段、递归重复键、尾随值、类型错误；`413 REQUEST_TOO_LARGE`：超过 32 MiB。
- `400 VALIDATION_FAILED`：名称/过滤器/协议/周期/规则数量/金额/倍率/并发/到期时间等校验失败，或 `cost_limit_rules: null`、`rpm_limit: null`、`price_multiplier: null`。
- `400 INVALID_CUSTOM_ACCESS_KEY`：自定义 `key` 非法；`400 ACCESS_KEY_ADMIN_CONFLICT`：`key` 等于 `AUTH_KEY`。
- `409 DUPLICATE_RESOURCE`：自定义密钥与已有 AccessKey 重复（消息标识 `access_key.exists`）。
- `409 IDEMPOTENCY_KEY_REUSED`：同一幂等键用于不同请求；`410 IDEMPOTENCY_RESULT_EXPIRED`：结果保留期已过；`503 CONTROL_OPERATION_INCOMPLETE` / `503 CONTROL_RECOVERY_PENDING`：见 [common.md](common.md)。
- 成功状态码固定为 `200`（不是 `201`）。
- 同一幂等键重放相同请求时返回 `200`、`replayed: true`，且省略 `key`；不会创建第二个密钥或第二套规则。重放响应中的元数据来自首次持久化结果，`concurrency` 为当前运行时读数。
- 规则 ID 不能由客户端在创建时指定；提供非零 `id` 返回 `400 VALIDATION_FAILED`。

---

### 3.2 `GET /api/access-keys`

#### 权限、幂等与审计

- 权限：仅管理员；AccessKey principal 返回 `403 FORBIDDEN`。
- 幂等：无（只读）；`Idempotency-Key` 无作用。
- 审计：无变更审计。

#### 路径参数

无。

#### 查询参数

严格 query：仅允许下列参数，每个最多出现一次；未知参数、重复参数、非法编码、裸 `?` 均返回 `400 BAD_REQUEST`。

| 参数 | 类型 | 默认 | 约束与语义 |
| --- | --- | --- | --- |
| `q` | string | 空 | 去除首尾空白；最多 200 个 Unicode 字符；对 `name` 或 `masked_key` 做大小写不敏感（Unicode 简单折叠）子串匹配 |
| `status` | string | 不过滤 | `active` 或 `disabled` |
| `page` | integer | `1` | 规范正整数（无前导零/符号/空白）；超出范围返回空页 |
| `page_size` | integer | `20` | 规范正整数，1–100；`0`/前导零/>100 返回 `400 BAD_REQUEST` |
| `sort` | string | `updated_desc` | `updated_desc`、`cost_desc`、`expires_asc`；**经典接口不接受 `rpm_peak_desc`，传入返回 `400 BAD_REQUEST`** |
| `group_id` | integer | 不过滤 | 规范正十进制整数（无前导零）；匹配 `filters.groups` 包含该 ID **或 `filters.groups` 为空（未限制分组）** 的密钥 |
| `expiry` | string | 不过滤 | `never`（无 `expires_at_ms`）、`active`（有到期时间且尚未过期）、`expired`（已过期，`observed_at_ms >= expires_at_ms`） |

排序规则：

- `updated_desc`：`updated_at_ms` 降序，再按 `id` 降序；
- `cost_desc`：7 天窗口内 `usage.estimated_cost_nano_usd` 降序，相同则回退 `updated_desc`；
- `expires_asc`：有到期时间的按 `expires_at_ms` 升序，永不过期的排最后，相同则回退 `updated_desc`。

#### 请求体解析

无（GET 不解析 body）。

#### 响应字段

`AccessKeyCollectionResponse`：

| 字段 | 说明 |
| --- | --- |
| `usage_window` | `{observed_at_ms, range:"7d", from_ms, to_ms}`；窗口对齐 6 小时桶：`to_ms` 为观测时刻所在 6 小时桶的结束边界，`from_ms = to_ms - 7 天`（28 个 6 小时桶，区间 `[from_ms, to_ms)`） |
| `summary` | `{total, active, disabled}`：**全部密钥**的状态统计，不受 `q/status/group_id/expiry` 筛选影响 |
| `items` | 当前页列表项，字段为 `AccessKeyMetadata`（1.1）+ `usage`、`last_request_at_ms`、`expired`；不包含 `rpm_peak_hour`。`cost_limit_status` 仅在该密钥存在运行时规则快照时返回 |
| `pagination` | `{page, page_size, total_items, total_pages}`：`total_items` 为筛选后的总数，`total_pages` 按 `page_size` 向上取整（0 项时为 0） |

#### 请求示例

```bash
curl -sS "https://gpt-load.example.com/api/access-keys?page=1&page_size=20&status=active&sort=updated_desc&q=example" \
  -H "Authorization: Bearer $AUTH_KEY" \
  -H "Accept-Language: en-US"
```

#### 响应示例

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "usage_window": {
      "observed_at_ms": 1796089200000,
      "range": "7d",
      "from_ms": 1795500000000,
      "to_ms": 1796104800000
    },
    "summary": {
      "total": 2,
      "active": 1,
      "disabled": 1
    },
    "items": [
      {
        "id": 42,
        "name": "example-key",
        "masked_key": "sk-gl-****cdef",
        "status": "active",
        "filters": {
          "groups": [7],
          "protocols": ["openai-completions", "openai-responses"],
          "models": ["gpt-4o-mini"],
          "allowed_cidrs": ["203.0.113.0/24"]
        },
        "expires_at_ms": null,
        "concurrency_limit": null,
        "concurrency": {"current": 0, "limit": 8},
        "rpm_limit": 0,
        "price_multiplier": "1",
        "record_request_body": true,
        "cost_limit_rules": [
          {"id": 101, "kind": "total", "limit_usd": "130"},
          {"id": 103, "kind": "periodic", "limit_usd": "5", "period_seconds": 1800}
        ],
        "cost_limit_status": {
          "observed_at_ms": 1796089200000,
          "allowed": true,
          "recoverable": true,
          "next_available_at_ms": null,
          "rules": [
            {
              "id": 101,
              "kind": "total",
              "limit_usd": "130",
              "used_usd": "15",
              "remaining_usd": "115",
              "status": "available"
            },
            {
              "id": 103,
              "kind": "periodic",
              "limit_usd": "5",
              "used_usd": "0",
              "remaining_usd": "5",
              "period_seconds": 1800,
              "status": "inactive"
            }
          ]
        },
        "created_at_ms": 1796083200000,
        "updated_at_ms": 1796086800000,
        "usage": {
          "request_count": 45,
          "total_tokens": 123456,
          "estimated_cost_nano_usd": "15500000000"
        },
        "last_request_at_ms": 1796088000000,
        "expired": false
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

- `400 BAD_REQUEST`：任何未知/重复 query 参数、`sort=rpm_peak_desc`、非法 `status`/`expiry`/`page`/`page_size`/`group_id`、`q` 超长、裸 `?` 等。
- `403 FORBIDDEN`：AccessKey principal 调用。
- `summary` 是全集统计，可能大于筛选后的 `pagination.total_items`；响应示例即展示筛选 `status=active` 后 `summary.total=2` 而 `total_items=1` 的情形。
- 列表不返回明文 `key`；`usage` 为固定 7 天（按 6 小时对齐）用量/费用汇总，不随 query 改变。
- `cost_limit_status` 的 `next_available_at_ms` 始终存在（可为 `null`），而 `period_seconds` 与窗口时间字段在适用时才出现。
- 排序在内存中对筛选结果执行；`page` 超出页数时 `items` 为 `[]`，`pagination` 仍回显请求的页码与筛选后的总数/总页数。

---

### 3.3 `GET /api/modern/access-keys`

#### 权限、幂等与审计

- 权限：仅管理员；AccessKey principal 返回 `403 FORBIDDEN`。
- 幂等：无（只读）。
- 审计：无变更审计。

#### 路径参数

无。

#### 查询参数

与 `GET /api/access-keys` 完全相同的严格 query 解析和默认值（`q`、`status`、`page`、`page_size`、`sort`、`group_id`、`expiry`；默认 `page=1`、`page_size=20`、`sort=updated_desc`；未知/重复参数 400）。差异：

- `sort` 额外接受 `rpm_peak_desc`：按最近 1 小时 RPM 峰值降序，无数据（`rpm_peak_hour` 缺失）排在已观测值之后，相同则回退 `updated_desc`。
- 列表项额外包含 `rpm_peak_hour`（最近 1 小时观测峰值；无数据时省略）。
- 其他排序与筛选语义同经典接口。

#### 请求体解析

无（GET 不解析 body）。

#### 响应字段

与 `GET /api/access-keys` 相同（`usage_window`、`summary`、`items`、`pagination`），但 `items[]` 额外可能包含 `rpm_peak_hour`。`summary` 仍为全集统计，`pagination` 仍为筛选后分页。

#### 请求示例

```bash
curl -sS "https://gpt-load.example.com/api/modern/access-keys?page=1&page_size=20&sort=rpm_peak_desc&status=active" \
  -H "Authorization: Bearer $AUTH_KEY" \
  -H "Accept-Language: en-US"
```

#### 响应示例

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "usage_window": {
      "observed_at_ms": 1796089200000,
      "range": "7d",
      "from_ms": 1795500000000,
      "to_ms": 1796104800000
    },
    "summary": {
      "total": 2,
      "active": 1,
      "disabled": 1
    },
    "items": [
      {
        "id": 42,
        "name": "example-key",
        "masked_key": "sk-gl-****cdef",
        "status": "active",
        "filters": {
          "groups": [7],
          "protocols": ["openai-completions", "openai-responses"],
          "models": ["gpt-4o-mini"],
          "allowed_cidrs": ["203.0.113.0/24"]
        },
        "expires_at_ms": null,
        "concurrency_limit": null,
        "concurrency": {"current": 0, "limit": 8},
        "rpm_limit": 0,
        "price_multiplier": "1",
        "record_request_body": true,
        "cost_limit_rules": [
          {"id": 101, "kind": "total", "limit_usd": "130"},
          {"id": 103, "kind": "periodic", "limit_usd": "5", "period_seconds": 1800}
        ],
        "cost_limit_status": {
          "observed_at_ms": 1796089200000,
          "allowed": true,
          "recoverable": true,
          "next_available_at_ms": null,
          "rules": [
            {
              "id": 101,
              "kind": "total",
              "limit_usd": "130",
              "used_usd": "15",
              "remaining_usd": "115",
              "status": "available"
            },
            {
              "id": 103,
              "kind": "periodic",
              "limit_usd": "5",
              "used_usd": "0",
              "remaining_usd": "5",
              "period_seconds": 1800,
              "status": "inactive"
            }
          ]
        },
        "created_at_ms": 1796083200000,
        "updated_at_ms": 1796086800000,
        "usage": {
          "request_count": 45,
          "total_tokens": 123456,
          "estimated_cost_nano_usd": "15500000000"
        },
        "last_request_at_ms": 1796088000000,
        "expired": false,
        "rpm_peak_hour": 12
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

- `400 BAD_REQUEST`：未知/重复 query、非法参数值、裸 `?` 等；与经典接口不同，`sort=rpm_peak_desc` 在此合法。
- `403 FORBIDDEN`：AccessKey principal 调用。
- `rpm_peak_hour` 来自数据面 RPM 统计的最近 1 小时峰值；没有观测数据时字段省略，与 `rpm_peak_hour: 0` 不同。
- 经典接口 `GET /api/access-keys` 会明确拒绝 `rpm_peak_desc`，客户端应按版本选择端点。

---

### 3.4 `GET /api/access-keys/options`

#### 权限、幂等与审计

- 权限：仅管理员；AccessKey principal 返回 `403 FORBIDDEN`。
- 幂等：无（只读）。
- 审计：无变更审计。

#### 路径参数

无。

#### 查询参数

无定义查询参数；客户端应省略 query。**注意**：按接口约定该端点不接受 query（“拒绝 query”指调用方不应携带）；当前源码 handler 未校验 query 与 `ForceQuery`，若携带会被忽略并仍返回同一数组，而不是返回 `400`（与 `/api/groups/options` 的严格拒绝不同）。

#### 请求体解析

无。

#### 响应字段

`data` 直接为数组（不是分页对象），按 `id` 升序：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `id` | integer | 访问密钥 ID |
| `name` | string | 名称 |
| `status` | `"active"` \| `"disabled"` | 状态 |
| `key_suffix` | string | 密钥后 4 位；明文长度 ≤8 时为 `"****"`（不披露全部/大部分凭据） |

不返回 `masked_key`、`key`、过滤器或规则等详细信息。

#### 请求示例

```bash
curl -sS "https://gpt-load.example.com/api/access-keys/options" \
  -H "Authorization: Bearer $AUTH_KEY" \
  -H "Accept-Language: en-US"
```

#### 响应示例

```json
{
  "code": 0,
  "message": "Success",
  "data": [
    {"id": 7, "name": "short-key", "status": "disabled", "key_suffix": "****"},
    {"id": 42, "name": "example-key", "status": "active", "key_suffix": "cdef"}
  ]
}
```

#### 错误与注意事项

- `403 FORBIDDEN`：AccessKey principal 调用。
- `500 INTERNAL_SERVER_ERROR`：持久化状态异常或读取失败。
- 当前实现不解析/拒绝 query；应始终不携带查询参数以避免依赖未定义行为。
- 数组可为空 `[]`；客户端不应假设至少返回一项。

---

### 3.5 `PUT /api/access-keys/:id`

#### 权限、幂等与审计

- 权限：仅管理员；AccessKey principal 返回 `403 FORBIDDEN`。
- 幂等：**仅当请求体包含非空 `key` 字段时**必须携带合法 `Idempotency-Key` 并走幂等操作；不带 `key` 或 `key` 为 `""` 时为普通更新，`Idempotency-Key` 不被读取也不生效。handler 先解析严格 JSON，再在 `request.Key != ""` 时校验幂等头，因此携带 `key` 但缺幂等头时，若 JSON 本身非法会先返回 `400 INVALID_JSON`。
- 审计：`access_key_update`，`resource_type=access_key`，`resource_locator=access-key:<id>`（非法 id 归一化为 `unknown`）。
- 敏感响应头：不返回明文，不设置 secret 响应头。

#### 路径参数

| 参数 | 类型 | 说明 |
| --- | --- | --- |
| `:id` | integer | 访问密钥 ID；非法/0 返回 `400 BAD_REQUEST`；不存在返回 `404 NOT_FOUND` |

#### 查询参数

无；handler 不读取 query。

#### 请求体解析

严格 JSON object；所有字段可选，但必须至少修改一个字段。空对象 `{}` 或仅包含不生效值（如 `key:""`、`name:null`、`filters:null`、`record_request_body:null`）会因没有任何更新项返回 `400 BAD_REQUEST`。

| 字段 | 类型 | 省略/`null` 语义 | 说明 |
| --- | --- | --- | --- |
| `name` | string \| null | 省略或 `null`：不修改 | 非空字符串按 1.1 规范化校验 |
| `status` | string \| null | 省略或 `null`：不修改 | `active` / `disabled` |
| `filters` | object \| null | 省略或 `null`：不修改 | 对象为完整替换（内部未给子字段按空数组）；组 ID 规则见 1.2 |
| `expires_at_ms` | integer \| null | 省略：不修改；`null`：清除过期时间（设为永不过期） | 非 `null` 值必须为安全毫秒且严格大于操作开始时间 |
| `concurrency_limit` | integer \| null | 省略：不修改；`null`：清除覆盖，恢复使用全局默认 | `0`–`9007199254740991`；`0` 表示该密钥不单独限制并发 |
| `rpm_limit` | integer | 省略：不修改 | `>=0`；`0` 表示不限制；显式 `null` 返回 `400 VALIDATION_FAILED` |
| `price_multiplier` | string | 省略：不修改 | 同创建；显式 `null` 返回 `400 VALIDATION_FAILED` |
| `record_request_body` | boolean \| null | 省略或 `null`：不修改 | 布尔值覆盖开关 |
| `key` | string | 省略或 `""`：不修改 | 非空时为自定义密钥，规则同创建（1–256 可见 ASCII、不得等于 `AUTH_KEY`、不得与其他密钥重复）；必须同时提供幂等头 |
| `cost_limit_rules` | array \| null | 省略：不修改；`null`：`400 VALIDATION_FAILED`；`[]`：删除全部规则 | 数组为期望集合；带 `id` 更新既有规则、无 `id` 新建、未出现的既有规则删除；`kind` 不可变；周期变更递增 `rule_revision` 并重置状态；详见 2.1–2.2 |

#### 响应字段

`AccessKeyMetadata`（1.1）。不包含 `key`、`replayed`、`cost_limit_status`；`cost_limit_rules` 为协调后的规则定义（含新生成的 `id`，按排序输出）。`concurrency` 按更新后的并发限制与当前在途数计算。

#### 请求示例

```bash
curl -sS -X PUT "https://gpt-load.example.com/api/access-keys/42" \
  -H "Authorization: Bearer $AUTH_KEY" \
  -H "Content-Type: application/json" \
  -H "Accept-Language: en-US" \
  -d '{
    "name": "example-key-renamed",
    "status": "active",
    "filters": {
      "groups": [7],
      "protocols": ["openai-completions", "openai-responses"],
      "models": ["gpt-4o-mini", "gpt-4.1-mini"],
      "allowed_cidrs": ["203.0.113.0/24"]
    },
    "expires_at_ms": null,
    "concurrency_limit": null,
    "rpm_limit": 0,
    "price_multiplier": "1",
    "record_request_body": true,
    "cost_limit_rules": [
      {"id": 101, "kind": "total", "limit_usd": "120"},
      {"kind": "periodic", "limit_usd": "5", "period_seconds": 1800}
    ]
  }'
```

```json
{
  "name": "example-key-renamed",
  "status": "active",
  "filters": {
    "groups": [7],
    "protocols": ["openai-completions", "openai-responses"],
    "models": ["gpt-4o-mini", "gpt-4.1-mini"],
    "allowed_cidrs": ["203.0.113.0/24"]
  },
  "expires_at_ms": null,
  "concurrency_limit": null,
  "rpm_limit": 0,
  "price_multiplier": "1",
  "record_request_body": true,
  "cost_limit_rules": [
    {"id": 101, "kind": "total", "limit_usd": "120"},
    {"kind": "periodic", "limit_usd": "5", "period_seconds": 1800}
  ]
}
```

更换密钥（需幂等头）的请求形式：

```bash
curl -sS -X PUT "https://gpt-load.example.com/api/access-keys/42" \
  -H "Authorization: Bearer $AUTH_KEY" \
  -H "Content-Type: application/json" \
  -H "Idempotency-Key: 7c9e2d41-5a6b-4c8d-8e1f-2b3a4c5d6e7f" \
  -d '{"key": "sk-gl-custom-key-0001"}'
```

#### 响应示例

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "id": 42,
    "name": "example-key-renamed",
    "masked_key": "sk-gl-****cdef",
    "status": "active",
    "filters": {
      "groups": [7],
      "protocols": ["openai-completions", "openai-responses"],
      "models": ["gpt-4o-mini", "gpt-4.1-mini"],
      "allowed_cidrs": ["203.0.113.0/24"]
    },
    "expires_at_ms": null,
    "concurrency_limit": null,
    "concurrency": {"current": 0, "limit": 8},
    "rpm_limit": 0,
    "price_multiplier": "1",
    "record_request_body": true,
    "cost_limit_rules": [
      {"id": 101, "kind": "total", "limit_usd": "120"},
      {"id": 103, "kind": "periodic", "limit_usd": "5", "period_seconds": 1800}
    ],
    "created_at_ms": 1796083200000,
    "updated_at_ms": 1796086800000
  }
}
```

#### 错误与注意事项

- `400 BAD_REQUEST`：路径 ID 非法/0，或请求体没有任何可更新的字段。
- `400 INVALID_JSON`：非 object、未知字段、重复键、尾随值、类型错误；`413 REQUEST_TOO_LARGE` 超限。
- `400 VALIDATION_FAILED`：字段校验失败；`cost_limit_rules: null`；规则 `id` 不存在/属于其他密钥/`kind` 变更/周期重复/数量超限；新增不存在的组；`expires_at_ms` 不大于当前时间；`price_multiplier: null` 等。
- `404 NOT_FOUND`：访问密钥不存在。
- 携带非空 `key` 时：
  - `428 IDEMPOTENCY_KEY_REQUIRED` / `400 INVALID_IDEMPOTENCY_KEY`；
  - `400 INVALID_CUSTOM_ACCESS_KEY`、`400 ACCESS_KEY_ADMIN_CONFLICT`、`409 DUPLICATE_RESOURCE`；
  - `409 IDEMPOTENCY_KEY_REUSED`、`410 IDEMPOTENCY_RESULT_EXPIRED`、`503 CONTROL_OPERATION_INCOMPLETE` / `503 CONTROL_RECOVERY_PENDING`。
- 不携带 `key` 时即使带了 `Idempotency-Key` 也不会幂等；重复发送同一更新会再次修改并将 `updated_at_ms` 推进到新时间。
- 规则协调：示例中 `101` 仅修改额度，保持原修订号与已用/窗口；未出现的 `102` 被删除；无 `id` 的周期规则被创建为 `103`。`[]` 清空规则、`null` 拒绝；字段省略保持原规则。周期变更或重置会使旧修订在途请求的完成累计失效。
- 更新响应不包含 `cost_limit_status`；如需读取最新额度状态可调用列表接口或调整接口返回的 `cost_limit_status`。

---

### 3.6 `POST /api/access-keys/:id/cost-limits/adjust`

#### 权限、幂等与审计

- 权限：仅管理员；AccessKey principal 返回 `403 FORBIDDEN`。
- 幂等：**必须携带** `Idempotency-Key`。handler 先校验路径 ID，再校验幂等头，再解析请求体；缺失头为 `428 IDEMPOTENCY_KEY_REQUIRED`，非法头为 `400 INVALID_IDEMPOTENCY_KEY`。
- 审计：`access_key_cost_limit_adjust`，`resource_type=access_key`，`resource_locator=access-key:<id>`。
- 不返回明文，不设置 secret 响应头。

#### 路径参数

| 参数 | 类型 | 说明 |
| --- | --- | --- |
| `:id` | integer | 访问密钥 ID；非法/0 返回 `400 BAD_REQUEST`；不存在返回 `404 NOT_FOUND` |

#### 查询参数

无；handler 不读取 query。

#### 请求体解析

严格 JSON object：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `rule_id` | integer | 是 | 必须 `>0`，且属于路径指定的访问密钥；`0`、不存在或属于其他密钥返回 `400 VALIDATION_FAILED` |
| `direction` | string | 是 | `"increase"` 或 `"decrease"`；其他值/缺失返回 `400 VALIDATION_FAILED` |
| `amount_usd` | string | 是 | 调整金额；必须严格 `>0`，最多 9 位小数，无符号/空白，可解析为 int64 nano-USD；`"0"`、负数、空白包裹、科学计数法、超过 9 位小数、空串等返回 `400 VALIDATION_FAILED` |

运算约束：

- `increase`：`new_limit = current_limit + amount`；必须保持 `new_limit > 0` 且不溢出 int64 nano-USD；溢出返回 `400 VALIDATION_FAILED`。
- `decrease`：`new_limit = current_limit - amount`；`amount` 必须严格小于当前额度，即 `new_limit > 0`；`amount >= current_limit` 返回 `400 VALIDATION_FAILED`。
- 在单个数据库事务/幂等操作内原子增减 `limit_nano_usd`；`rule_revision`、`used_nano_usd`、周期窗口、`window_generation`、`snapshot_version` 均保持不变。
- 减少后的 `new_limit` 可以小于或等于已用金额 `used_nano_usd`，此时操作成功但该规则立即表现为 `exhausted`（`remaining_usd = "0"`），并可能使 `cost_limit_status.allowed=false`。`total` 规则耗尽时 `recoverable=false`、`next_available_at_ms=null`；仅活动周期的 `periodic` 规则耗尽时 `recoverable=true`，`next_available_at_ms` 为该窗口结束时间。
- 幂等摘要使用规范化后的 `rule_id`、`direction` 与 `amount_usd`（按 nano-USD 格式化为规范 USD 字符串，因此 `"10"`、`"10.0"`、`"10.00"` 摘要相同）。

#### 响应字段

`AccessKeyCostLimitAdjustResult`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `rule` | object | 调整后的规则定义：`{id, kind, limit_usd, period_seconds?}`；`total` 省略 `period_seconds`，`periodic` 包含；`limit_usd` 为规范化字符串 |
| `cost_limit_status` | object \| null | 操作完成后从运行时快照读取的该密钥完整状态（结构见 2.4）。若运行时无该密钥/规则快照（例如服务依赖不可用或尚未协调）则为 `null`。重放时该字段为**当前**运行时状态，可能与首次响应不同 |
| `replayed` | boolean | 首次执行为 `false`；幂等重放为 `true` |

#### 请求示例

```bash
curl -sS -X POST "https://gpt-load.example.com/api/access-keys/42/cost-limits/adjust" \
  -H "Authorization: Bearer $AUTH_KEY" \
  -H "Content-Type: application/json" \
  -H "Accept-Language: en-US" \
  -H "Idempotency-Key: a1b2c3d4-e5f6-4a7b-9c8d-0e1f2a3b4c5d" \
  -d '{"rule_id": 101, "direction": "increase", "amount_usd": "10"}'
```

```json
{
  "rule_id": 101,
  "direction": "increase",
  "amount_usd": "10"
}
```

#### 响应示例

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "rule": {
      "id": 101,
      "kind": "total",
      "limit_usd": "130"
    },
    "cost_limit_status": {
      "observed_at_ms": 1796088600000,
      "allowed": true,
      "recoverable": true,
      "next_available_at_ms": null,
      "rules": [
        {
          "id": 101,
          "kind": "total",
          "limit_usd": "130",
          "used_usd": "15",
          "remaining_usd": "115",
          "status": "available"
        },
        {
          "id": 103,
          "kind": "periodic",
          "limit_usd": "5",
          "used_usd": "0",
          "remaining_usd": "5",
          "period_seconds": 1800,
          "status": "inactive"
        }
      ]
    },
    "replayed": false
  }
}
```

减少额度至不大于已用金额的示例（假设规则 101 当前额度 20、已用 15，减少 10 后新额度 10 ≤ 15）：

```bash
curl -sS -X POST "https://gpt-load.example.com/api/access-keys/42/cost-limits/adjust" \
  -H "Authorization: Bearer $AUTH_KEY" \
  -H "Content-Type: application/json" \
  -H "Idempotency-Key: 0f1e2d3c-4b5a-4c6d-8e7f-9a0b1c2d3e4f" \
  -d '{"rule_id": 101, "direction": "decrease", "amount_usd": "10"}'
```

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "rule": {
      "id": 101,
      "kind": "total",
      "limit_usd": "10"
    },
    "cost_limit_status": {
      "observed_at_ms": 1796088660000,
      "allowed": false,
      "recoverable": false,
      "next_available_at_ms": null,
      "rules": [
        {
          "id": 101,
          "kind": "total",
          "limit_usd": "10",
          "used_usd": "15",
          "remaining_usd": "0",
          "status": "exhausted"
        },
        {
          "id": 103,
          "kind": "periodic",
          "limit_usd": "5",
          "used_usd": "0",
          "remaining_usd": "5",
          "period_seconds": 1800,
          "status": "inactive"
        }
      ]
    },
    "replayed": false
  }
}
```

#### 错误与注意事项

- `428 IDEMPOTENCY_KEY_REQUIRED`（缺少/空幂等头）：

```json
{
  "code": "IDEMPOTENCY_KEY_REQUIRED",
  "message": "Idempotency-Key is required"
}
```

- `400 INVALID_IDEMPOTENCY_KEY`（非规范小写 UUID v4、多个头值等）。
- `400 VALIDATION_FAILED`（`rule_id=0`、方向/金额非法、规则不属于该密钥、规则不存在、减少后额度 ≤0、增加溢出 int64 nano-USD 等；尾随值/未知字段等为 `400 INVALID_JSON`）：

```json
{
  "code": "VALIDATION_FAILED",
  "message": "Bad request"
}
```

- `409 IDEMPOTENCY_KEY_REUSED`（同一幂等键但 `rule_id`/`direction`/`amount_usd` 规范化后不同）：

```json
{
  "code": "IDEMPOTENCY_KEY_REUSED",
  "message": "Idempotency-Key was already used for another request",
  "data": {
    "operation_id": "c2d3e4f5-a6b7-4c8d-9e0f-1a2b3c4d5e6f",
    "operation_kind": "access_key_cost_limit_adjust"
  }
}
```

- `404 NOT_FOUND`：路径指定的访问密钥不存在。注意：访问密钥存在但 `rule_id` 不存在或属于其他密钥时是 `400 VALIDATION_FAILED`，不是 `404`。
- `410 IDEMPOTENCY_RESULT_EXPIRED`：同一幂等键的结果已过 7 天保留期；`503 CONTROL_OPERATION_INCOMPLETE` / `503 CONTROL_RECOVERY_PENDING`：见 [common.md](common.md)。
- 成功响应固定 `200`。并发/重试：
  - 同一幂等键的并发或重试由服务端串行化/重放，最终只应用一次增减；网络超时、连接中断或 503 后**必须复用同一 `Idempotency-Key`** 重试，不要生成新键，否则会再次增减额度。
  - 不同幂等键的并发调整会各自生效；服务端控制面写操作在进程内串行执行并基于最新规则额度计算，但不要用同一逻辑操作生成多个不同幂等键来“重试”。
  - 重放响应不会再次修改额度；`rule.limit_usd` 来自首次成功结果，`cost_limit_status` 来自当前运行时快照，`replayed=true`。
- 调整不会改变规则修订号或重置已用金额/周期窗口；调整后列表与后续请求立即看到新额度。减少到 ≤ 已用值会立即耗尽该规则，后续请求返回数据面 `429 access_key_cost_limit_exceeded`（见 2.3 与 [data-plane.md](data-plane.md)）。
- `amount_usd` 超过 9 位小数、含 `+`/`-`、前后空白、`"0"`/`"0.000000000"` 都会被拒绝。

---

### 3.7 `POST /api/access-keys/:id/cost-limits/reset`

#### 权限、幂等与审计

- 权限：仅管理员；AccessKey principal 返回 `403 FORBIDDEN`。
- 幂等：不要求 `Idempotency-Key`，该头被忽略。重置不是幂等操作：重复调用会再次递增选中规则的修订号并重置状态（每次均成功）。
- 审计：`access_key_cost_limits_reset`，`resource_type=access_key`，`resource_locator=access-key:<id>`。

#### 路径参数

| 参数 | 类型 | 说明 |
| --- | --- | --- |
| `:id` | integer | 访问密钥 ID；非法/0 返回 `400 BAD_REQUEST`；不存在返回 `404 NOT_FOUND` |

#### 查询参数

无；handler 不读取 query。

#### 请求体解析

严格 JSON object，仅允许 `rule_ids` 字段（未知字段/重复键/尾随值 `400 INVALID_JSON`）：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `rule_ids` | integer[] | 是 | 非空数组；元素必须 `>0`、不重复；长度 1–11（最多 1 条 total + 10 条 periodic）；每一项必须属于路径指定的访问密钥 |

#### 响应字段

成功时 `data` 为 `null`（被省略），仅返回 `code` 与 `message`。被选规则的 `rule_revision` 递增 1，运行时/持久化状态重置为 `used_nano_usd=0`、窗口清空、`window_generation=0`、`snapshot_version=1`；未被选中的规则不变。`total` 规则重置后立即可用；`periodic` 规则重置后变为 `inactive`，直到下一次准入开启新窗口。

#### 请求示例

```bash
curl -sS -X POST "https://gpt-load.example.com/api/access-keys/42/cost-limits/reset" \
  -H "Authorization: Bearer $AUTH_KEY" \
  -H "Content-Type: application/json" \
  -H "Accept-Language: en-US" \
  -d '{"rule_ids": [101, 103]}'
```

```json
{
  "rule_ids": [101, 103]
}
```

#### 响应示例

```json
{
  "code": 0,
  "message": "Success"
}
```

#### 错误与注意事项

- `400 BAD_REQUEST`：`rule_ids` 缺失/为 `null`/为空数组，或数组长度超过 11（如 `{"rule_ids":[]}` 或 `{}`）。
- `400 VALIDATION_FAILED`：`rule_ids` 含 `0`、重复项、不存在的规则 ID，或规则属于其他访问密钥（所有 ID 必须属于该密钥，否则整个请求失败）。
- `404 NOT_FOUND`：访问密钥不存在。
- `400 INVALID_JSON` / `413 REQUEST_TOO_LARGE`：严格 JSON/大小限制。
- 重置仅影响选中规则；其他规则的修订号、已用金额与窗口保持不变。
- 重置后旧修订以及在途请求携带的旧 ticket 不会计入新状态；下一次准入前 `periodic` 为 `inactive`（状态快照中 `used_usd: "0"`、无窗口时间）。
- 重复调用会再次递增修订号并再次重置（即使金额已为 0）；重置不是幂等操作，如需防重，客户端应自行保证只调用一次。费用额度调整接口（`POST .../cost-limits/adjust`）只修改额度、不清除已用量，不能替代重置。

---

### 3.8 `POST /api/access-keys/:id/rotate`

#### 权限、幂等与审计

- 权限：仅管理员；AccessKey principal 返回 `403 FORBIDDEN`。
- 幂等：**必须携带** `Idempotency-Key`；handler 先校验路径 ID，再校验幂等头，再解析可选空对象。缺失头 `428`，非法头 `400`（在 body 解析前）。
- 审计：`access_key_rotate`，`resource_type=access_key`，`resource_locator=access-key:<id>`。
- 敏感响应头：首次响应含新明文 `key`，设置 `Cache-Control: no-store` 与 `Pragma: no-cache`。

#### 路径参数

| 参数 | 类型 | 说明 |
| --- | --- | --- |
| `:id` | integer | 访问密钥 ID；非法/0 返回 `400 BAD_REQUEST`；不存在返回 `404 NOT_FOUND` |

#### 查询参数

无；handler 不读取 query。

#### 请求体解析

可选空对象：允许空请求体（EOF）或严格空对象 `{}`；任何非空字段、`null`、数组、尾随值返回 `400 INVALID_JSON`。不能指定自定义新密钥，服务端总是生成新的 `sk-gl-<32 hex>`。

#### 响应字段

`AccessKeyRotateResult`：1.1 的 `AccessKeyMetadata` + `key`（仅首次）+ `replayed`。`cost_limit_rules` 保留原规则定义与 ID，额度状态/已用金额/窗口不受轮换影响；响应不包含 `cost_limit_status`（省略）。

#### 请求示例

```bash
curl -sS -X POST "https://gpt-load.example.com/api/access-keys/42/rotate" \
  -H "Authorization: Bearer $AUTH_KEY" \
  -H "Content-Type: application/json" \
  -H "Accept-Language: en-US" \
  -H "Idempotency-Key: b6c7d8e9-0f1a-4b2c-8d3e-4f5a6b7c8d9e" \
  -d '{}'
```

```json
{}
```

#### 响应示例

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "id": 42,
    "name": "example-key",
    "masked_key": "sk-gl-****3210",
    "status": "active",
    "filters": {
      "groups": [7],
      "protocols": ["openai-completions", "openai-responses"],
      "models": ["gpt-4o-mini"],
      "allowed_cidrs": ["203.0.113.0/24"]
    },
    "expires_at_ms": 1798761600000,
    "concurrency_limit": 4,
    "concurrency": {"current": 0, "limit": 4},
    "rpm_limit": 60,
    "price_multiplier": "1.2",
    "record_request_body": false,
    "cost_limit_rules": [
      {"id": 101, "kind": "total", "limit_usd": "130"},
      {"id": 103, "kind": "periodic", "limit_usd": "5", "period_seconds": 1800}
    ],
    "created_at_ms": 1796083200000,
    "updated_at_ms": 1796091000000,
    "key": "sk-gl-fedcba9876543210fedcba9876543210",
    "replayed": false
  }
}
```

#### 错误与注意事项

- `428 IDEMPOTENCY_KEY_REQUIRED`、`400 INVALID_IDEMPOTENCY_KEY`。
- `400 INVALID_JSON`：请求体非空对象（例如 `{"key":"..."}`、`null`、数组）。`413 REQUEST_TOO_LARGE`。
- `404 NOT_FOUND`：访问密钥不存在。
- `409 IDEMPOTENCY_KEY_REUSED`：同一幂等键用于其他请求；`410 IDEMPOTENCY_RESULT_EXPIRED`；`503 CONTROL_OPERATION_INCOMPLETE` / `503 CONTROL_RECOVERY_PENDING`。
- 首次成功后旧密钥立即失效（新配置快照发布后），新密钥在响应中返回；重放（`replayed: true`）不再返回明文 `key`，也不会再次轮换。若首次响应丢失，可重放同一幂等键拿到元数据，但明文只能通过 `POST /api/access-keys/:id/reveal` 获取。
- 轮换不修改名称、状态、过滤器、过期时间、倍率、并发/RPM 设置；费用额度规则及其运行状态保留。
- 成功状态码固定 `200`。

---

### 3.9 `POST /api/access-keys/:id/reveal`

#### 权限、幂等与审计

- 权限：仅管理员；AccessKey principal 返回 `403 FORBIDDEN`。
- 幂等：无（不要求也不读取 `Idempotency-Key`）。
- 审计：`access_key_reveal`，`resource_type=access_key`，`resource_locator=access-key:<id>`。
- 敏感响应头：成功响应设置 `Cache-Control: no-store` 与 `Pragma: no-cache`。

#### 路径参数

| 参数 | 类型 | 说明 |
| --- | --- | --- |
| `:id` | integer | 访问密钥 ID；非法/0 返回 `400 BAD_REQUEST`；不存在返回 `404 NOT_FOUND` |

#### 查询参数

无；handler 不读取 query。

#### 请求体解析

不解析请求体；即使发送 body 也会被忽略（不会因非空 body 返回 `INVALID_JSON`，也不会要求 `{}`）。

#### 响应字段

`AccessKeyRevealResult`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `id` | integer | 访问密钥 ID |
| `key` | string | 解密后的明文密钥 |
| `revealed_at_ms` | integer | 揭示时的服务端时间（UTC epoch ms，安全整数） |

#### 请求示例

```bash
curl -sS -X POST "https://gpt-load.example.com/api/access-keys/42/reveal" \
  -H "Authorization: Bearer $AUTH_KEY" \
  -H "Accept-Language: en-US"
```

#### 响应示例

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "id": 42,
    "key": "sk-gl-0123456789abcdef0123456789abcdef",
    "revealed_at_ms": 1796091600000
  }
}
```

#### 错误与注意事项

- `404 NOT_FOUND`：访问密钥不存在（提示：当前错误消息映射可能复用通用资源不存在文案，以 `code` 为准）。
- `400 BAD_REQUEST`：路径 ID 非法或为 0。
- `500 INTERNAL_SERVER_ERROR`：密文无法解密或解密结果不符合密钥格式。
- 响应包含可直接使用的明文密钥，必须通过安全通道传输且不要缓存、记录日志或写入前端持久化存储；`Cache-Control: no-store`/`Pragma: no-cache` 已设置。
- 揭示不会轮换密钥、不会改变任何配置，也不会更新 `updated_at_ms`。
- 每次揭示都会产生一条审计日志；高频调用应避免。

---

### 3.10 `DELETE /api/access-keys/:id`

#### 权限、幂等与审计

- 权限：仅管理员；AccessKey principal 返回 `403 FORBIDDEN`。
- 幂等：无（不要求也不读取 `Idempotency-Key`）；删除成功后再次删除返回 `404 NOT_FOUND`。
- 审计：`access_key_delete`，`resource_type=access_key`，`resource_locator=access-key:<id>`。

#### 路径参数

| 参数 | 类型 | 说明 |
| --- | --- | --- |
| `:id` | integer | 访问密钥 ID；非法/0 返回 `400 BAD_REQUEST`；不存在返回 `404 NOT_FOUND` |

#### 查询参数

无；handler 不读取 query。

#### 请求体解析

不解析请求体。

#### 响应字段

无业务数据；`data` 被省略：

```json
{
  "code": 0,
  "message": "Success"
}
```

删除会级联删除该密钥的费用额度规则与额度状态，并发布新的运行时快照；密钥立即从控制面只读认证与数据面认证中失效。历史请求日志仍保留其访问密钥引用（日志中标记为已删除/匿名化引用，具体见日志分册）。

#### 请求示例

```bash
curl -sS -X DELETE "https://gpt-load.example.com/api/access-keys/42" \
  -H "Authorization: Bearer $AUTH_KEY" \
  -H "Accept-Language: en-US"
```

#### 响应示例

```json
{
  "code": 0,
  "message": "Success"
}
```

#### 错误与注意事项

- `400 BAD_REQUEST`：路径 ID 非法/0。
- `404 NOT_FOUND`：访问密钥不存在（包含重复删除）。
- 删除不可撤销；需要保留密钥时请改用 `status: "disabled"`。
- 成功状态码固定为 `200`，`data` 字段不存在（不是 `null`）。
- 删除不要求幂等键；网络超时后重试若返回 `404`，说明此前删除已生效。

---

### 3.11 `GET /api/access-keys/:id/rpm`

#### 权限、幂等与审计

- 权限：仅管理员；AccessKey principal 返回 `403 FORBIDDEN`（该路径不在只读白名单内）。
- 幂等：无（只读）。
- 审计：无变更审计。

#### 路径参数

| 参数 | 类型 | 说明 |
| --- | --- | --- |
| `:id` | integer | 访问密钥 ID；非法/0 返回 `400 BAD_REQUEST`；不存在返回 `404 NOT_FOUND` |

#### 查询参数

**该端点不接受任何查询参数**：`from_ms`、`to_ms` 等均不支持；只要 `RawQuery` 非空或存在裸 `?`（`ForceQuery`），一律返回 `400 BAD_REQUEST`。时间窗口固定为查询时刻往前 1 小时。

#### 请求体解析

无（GET 不解析 body）。

#### 响应字段

`requestlog.RPMReport`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `from_ms` | integer | 名义窗口起点：`now - 1h` |
| `to_ms` | integer | 窗口终点：`now` |
| `observed_at_ms` | integer | 观测时刻（与 `to_ms` 相同，来自服务端时钟） |
| `bucket_width_ms` | integer | 固定 `60000`（1 分钟） |
| `current` | object，可选 | 当前 60 秒滑动窗口计数 `{"requests": N, "rejected": M}`；仅在窗口存在观测数据且 RPM 存储可用时返回，否则省略 |
| `peak_rpm` | integer，可选 | 窗口内观测到的最高 RPM（每分钟滑动窗口峰值）；窗口内无任何数据时省略 |
| `requests` | integer | 窗口内总请求数（分钟桶 `requests` 之和） |
| `rejected` | integer | 窗口内被拒绝的请求数（当前仅统计因 AccessKey RPM 上限被拒绝的请求） |
| `points` | array | 按 `bucket_start_ms` 升序的分钟点；无数据的分钟不会补零，无数据时为空数组 `[]` |

`points[]` 字段：`bucket_start_ms`（分钟桶起点）、`peak_rpm`（该分钟峰值）、`requests`（该分钟请求数）、`rejected`（该分钟拒绝数）。

数据来源与实际窗口：

- RPM 统计来自数据面 AccessKey 维度请求记录（经 RPM 限流器 `Allow` 的成功与限流拒绝请求），不包含控制面只读访问。
- 逻辑查询窗口为 `[now-1h, now]`；实际查询起点会受请求日志保留天数截断：取 `max(now-1h, now-retention_days*24h)` 并对齐到下一个整分钟（分钟汇总只返回窗口内分钟）。
- `current` 为内存滑动窗口当前值；`peak_rpm` 为窗口内分钟峰值最大值（分钟数据由绝对快照与持久化行按 session/分钟合并）。

#### 请求示例

```bash
curl -sS "https://gpt-load.example.com/api/access-keys/42/rpm" \
  -H "Authorization: Bearer $AUTH_KEY" \
  -H "Accept-Language: en-US"
```

#### 响应示例

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "from_ms": 1796086800000,
    "to_ms": 1796090400000,
    "observed_at_ms": 1796090400000,
    "bucket_width_ms": 60000,
    "current": {
      "requests": 3,
      "rejected": 0
    },
    "peak_rpm": 12,
    "requests": 45,
    "rejected": 2,
    "points": [
      {
        "bucket_start_ms": 1796087400000,
        "peak_rpm": 12,
        "requests": 20,
        "rejected": 0
      },
      {
        "bucket_start_ms": 1796089200000,
        "peak_rpm": 9,
        "requests": 25,
        "rejected": 2
      }
    ]
  }
}
```

窗口内无数据时响应示例：

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "from_ms": 1796086800000,
    "to_ms": 1796090400000,
    "observed_at_ms": 1796090400000,
    "bucket_width_ms": 60000,
    "requests": 0,
    "rejected": 0,
    "points": []
  }
}
```

#### 错误与注意事项

- `400 BAD_REQUEST`：路径 ID 非法/0，或携带任何 query（包括 `?from_ms=...&to_ms=...` 甚至裸 `?`）。**不要传递 `from_ms`/`to_ms`**；如需其他时间范围，请使用 `GET /api/usage` 或 `GET /api/logs`。
- `404 NOT_FOUND`：访问密钥不存在（先查访问密钥，再读取 RPM）。
- `500 INTERNAL_SERVER_ERROR`：RPM 读取器不可用或内部查询失败。
- `peak_rpm` 与 `current` 在无数据时省略而非 `0`；`requests`/`rejected` 仍为 `0`，`points` 为 `[]`。
- 分钟点只包含有数据的分钟，客户端绘制连续曲线时应自行补齐空桶。

---

## 4. 访问密钥审计事件与操作名

以下为所有会记录变更审计的访问密钥路由映射（字段约定见 [common.md](common.md) 第 5 节）：

| 路由 | `operation` | `resource_type` | `resource_locator` |
| --- | --- | --- | --- |
| `POST /api/access-keys` | `access_key_create` | `access_key` | 失败为 `new`；成功后 `access-key:<id>` |
| `PUT /api/access-keys/:id` | `access_key_update` | `access_key` | `access-key:<id>` |
| `POST /api/access-keys/:id/cost-limits/adjust` | `access_key_cost_limit_adjust` | `access_key` | `access-key:<id>` |
| `POST /api/access-keys/:id/cost-limits/reset` | `access_key_cost_limits_reset` | `access_key` | `access-key:<id>` |
| `POST /api/access-keys/:id/rotate` | `access_key_rotate` | `access_key` | `access-key:<id>` |
| `POST /api/access-keys/:id/reveal` | `access_key_reveal` | `access_key` | `access-key:<id>` |
| `DELETE /api/access-keys/:id` | `access_key_delete` | `access_key` | `access-key:<id>` |

`GET /api/access-keys`、`GET /api/modern/access-keys`、`GET /api/access-keys/options`、`GET /api/access-keys/:id/rpm` 为只读接口，不产生变更审计。审计成功时 `error_code` 为空字符串；失败时记录稳定错误码（如 `VALIDATION_FAILED`、`IDEMPOTENCY_KEY_REUSED`、`NOT_FOUND`、`CONTROL_OPERATION_INCOMPLETE`、`CONTROL_RECOVERY_PENDING`），`outcome` 按 `succeeded`/`rejected`/`failed`/`blocked`/`incomplete` 分类。

---

## 5. 关键源文件

- `internal/control/access_keys.go`（创建/更新/揭示/删除、DTO、过滤器校验与规范化）
- `internal/control/access_key_idempotency.go`、`internal/control/access_key_update_idempotency.go`、`internal/control/access_key_rotation.go`（AccessKey 幂等创建/更新/轮换）
- `internal/control/access_key_collection.go`、`internal/control/access_key_collection_http.go`、`internal/control/access_key_collection_query.go`（经典/modern 列表、过滤、排序、分页、7 天用量窗口）
- `internal/control/access_key_cost_limits.go`、`internal/control/access_key_cost_limits_test.go`（规则规范化/协调、调整、重置、状态映射）
- `internal/accessquota/runtime.go`（运行时准入、完成累计、窗口、状态与溢出保护）
- `internal/control/server.go`、`internal/control/http_routes.go`（handler、幂等头与严格 JSON、路由与审计/资源定位）
- `internal/control/auth.go`（AccessKey 只读 principal 与白名单）
- `internal/control/rpm.go`、`internal/requestlog/rpm.go`、`internal/rpm/store.go`（RPM 查询、报告与统计存储）
- `internal/gateway/handler.go`、`internal/gateway/reason.go`、`internal/gateway/concurrency.go`、`internal/gateway/request_log.go`（准入/完成、429 费用额度错误、估算费用与价格倍率）
- `internal/pricing/nanousd.go`、`internal/pricing/price_multiplier.go`、`internal/pricing/quote.go`（金额解析/格式化、倍率与计价口径）
- `internal/control/idempotency_operation.go`、`internal/control/idempotency_digest.go`、`internal/control/operation_recovery.go`（幂等操作、摘要、恢复与保留）
- `internal/storage/models/access_key.go`、`internal/storage/models/access_key_cost_limit.go`（持久化约束）
- `internal/platform/errors/errors.go`、`internal/platform/response/response.go`（错误码与响应包裹）
- `web/src/frontends/classic/app/resources/access-keys.ts`、`web/src/frontends/classic/api/control/types.ts`、`web/src/frontends/modern/api/access-keys.ts`（客户端字段契约参考）

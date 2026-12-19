# 分组 API

本文档描述 GPT-Load 控制面 `/api` 下的分组管理接口。内容以当前仓库源码中的路由声明、DTO、handler 与测试为准；通用鉴权、响应包裹、严格解析、错误码与幂等约定见 [common.md](common.md)。

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| `GET` | `/api/groups` | 分组列表（筛选、排序、分页） |
| `GET` | `/api/groups/options` | 分组选项目录（禁止查询串） |
| `GET` | `/api/groups/:group_id` | 分组摘要（详情页头部字段） |
| `GET` | `/api/groups/:group_id/settings` | 分组设置与生效配置 |
| `POST` | `/api/groups` | 创建分组（必须携带 `Idempotency-Key`） |
| `PUT` | `/api/groups/:group_id/settings` | 更新分组设置 |
| `PUT` | `/api/groups/:group_id/channel` | 切换 API Key 分组的渠道 |
| `GET` | `/api/groups/:group_id/models` | 获取分组模型 |
| `PUT` | `/api/groups/:group_id/models` | 整体替换分组模型 |
| `POST` | `/api/groups/:group_id/models/discover` | 使用分组已保存配置发现模型 |
| `DELETE` | `/api/groups/:group_id` | 删除分组 |
| `PUT` | `/api/groups/:group_id` | 已退役路由，固定返回 `404 ROUTE_NOT_FOUND` |

## 通用约定

### 鉴权与权限

- 所有分组路由均注册在控制面模块 `control` 下，使用管理员鉴权：请求必须携带 `Authorization: Bearer <AUTH_KEY>`。
- 管理员密钥校验失败或缺失返回 `401 UNAUTHORIZED`；同一来源连续失败会触发 `429 AUTH_LOCKED`（带 `Retry-After`），详见 [common.md](common.md)。
- AccessKey 主体只允许访问白名单只读端点（`/api/auth/session`、`/api/home`、`/api/home/statistics`、`/api/models`、`/api/usage`、`/api/logs`、`/api/logs/:request_id`）。**本页所有分组路由都不在白名单中**：AccessKey 主体访问任意分组路由（包括 GET）都会得到 `403 FORBIDDEN`。
- 成功响应统一为 HTTP 200 的 `{ "code": 0, "message": "...", "data": ... }`；错误响应为对应 HTTP 状态码的 `{ "code": "...", "message": "...", "data": ... }`（`data` 为空时省略）。`message` 受 `Accept-Language` 影响（支持 `zh-CN`、`en-US`、`ja-JP`，未携带时默认 `zh-CN`）；示例统一假设 `Accept-Language: en-US`，因此消息为英文。`code` 不受语言影响。
- 分组响应不会额外设置 `Cache-Control: no-store` 或 `Pragma: no-cache`；鉴权中间件只对 AccessKey 主体设置 `no-store`，而 AccessKey 主体无法通过分组路由鉴权。

### 路径 ID 规则

- 所有 `:group_id` 路径参数通过 `strconv.ParseUint(..., 10, strconv.IntSize)` 解析；必须是大于 0 的无符号十进制整数。`0`、负数、非数字、超出平台 `uint` 范围均返回 `400 BAD_REQUEST`。
- 路径 ID 在读取/解析请求体之前校验；无效 ID 会先于 JSON 错误返回。

### 严格查询解析

- `GET /api/groups` 与 `GET /api/groups/options` 对原始查询串做严格校验：
  - `url.ParseQuery` 解析失败（如非法 `%` 转义）返回 `400 BAD_REQUEST`；
  - 未知查询键、同一键重复出现返回 `400 BAD_REQUEST`；
  - 只有问号没有查询内容（裸 `?`，`ForceQuery=true` 且 `RawQuery=""`）返回 `400 BAD_REQUEST`。
- `GET /api/groups/options` 不接受任何查询串：只要 `RawQuery` 非空或存在裸 `?`，均在访问服务前返回 `400 BAD_REQUEST`。
- 其他分组路由（摘要、设置 GET、模型 GET、发现、更新、删除）不解析查询串，额外查询参数会被忽略。

### 严格 JSON 解析与请求体

- 带 JSON 请求体的路由使用 `bindStrictJSON`：读取原始请求体并执行严格对象解析。
  - 请求体大小上限为 32 MiB（`33,554,432` 字节）；`Content-Length` 超限或流式读取超限返回 `413 REQUEST_TOO_LARGE`。
  - 顶层必须是 JSON 对象（`{...}`）；空请求体、`null`、数组、标量均失败。
  - 任意层级出现重复字段、未知字段、多个顶层 JSON 值、语法错误或字段类型不匹配，返回 `400 INVALID_JSON`；模型条目、代理对象和嵌套对象同样拒绝未知字段。
  - `models` 等字段的自定义反序列化在语义校验失败时可返回 `400 VALIDATION_FAILED`（例如 `models` 为 `null`、模型条目缺少 `alias_enabled`）。
  - 业务/领域校验失败返回 `400 VALIDATION_FAILED`；`mapControlJSONError` 会将非 `ErrValidation` 的解码错误统一映射为 `INVALID_JSON`，将 `http.MaxBytesError` 映射为 `REQUEST_TOO_LARGE`。
- `POST /api/groups/:group_id/models/discover` 使用 `bindOptionalEmptyJSONObject`：允许无请求体（空/空白）或恰好为 `{}`；`null`、数组、非空对象、带字段的对象、多个 JSON 值均返回 `400 INVALID_JSON`；同样受 32 MiB 限制。
- 处理器不依赖 `Content-Type` 分支，仍建议发送 `Content-Type: application/json`。

### 幂等与审计

- `POST /api/groups` **必须**携带 `Idempotency-Key`（规范小写 UUID v4），规则见该路由章节；其余分组写路由不读取也不校验 `Idempotency-Key`，每次成功请求都会作为一次新的写操作执行（不提供重放去重）。
- 变更路由挂载了 `auditMutation` 中间件，将审计事件写入控制面日志（结构化日志，不改变 API 响应）：

| 路由 | 审计 `operation` | `resource_type` | 资源定位符 |
| --- | --- | --- | --- |
| `POST /api/groups` | `group_create` | `group` | 失败时 `new`；成功后覆盖为 `group:<group_id>` |
| `PUT /api/groups/:group_id/settings` | `group_settings_update` | `group` | `group:<id>`；无效 ID 为 `group:unknown` |
| `PUT /api/groups/:group_id/channel` | `group_channel_update` | `group` | 同上 |
| `PUT /api/groups/:group_id/models` | `group_update_models` | `group` | 同上 |
| `DELETE /api/groups/:group_id` | `group_delete` | `group` | 同上 |

- 审计 `outcome` 取值：`succeeded`（2xx）、`rejected`（4xx，排除 `CONTROL_RECOVERY_PENDING`/`CONTROL_OPERATION_INCOMPLETE`）、`blocked`（`CONTROL_RECOVERY_PENDING`）、`incomplete`（`CONTROL_OPERATION_INCOMPLETE`）、`failed`（5xx 或 panic）。日志字段包含 `peer_ip`、`operation`、`resource_type`、`resource_locator`、`outcome`、`status_code`、`error_code`。
- 只读路由与 `POST .../models/discover` 未挂载变更审计中间件。

### 通用错误码

| HTTP | `code` | 触发场景 |
| --- | --- | --- |
| 400 | `BAD_REQUEST` | 无效路径 ID、查询串不合法、`GET /api/groups/options` 携带查询串、设置更新空对象 |
| 400 | `INVALID_JSON` | 严格 JSON 解析失败：非对象、重复字段、未知字段、多个值、类型不匹配、语法错误 |
| 400 | `VALIDATION_FAILED` | 字段约束/渠道参数/凭据/模型/设置校验失败 |
| 400 | `INVALID_IDEMPOTENCY_KEY` | `POST /api/groups` 的 `Idempotency-Key` 非规范小写 UUID v4，或出现多个该请求头 |
| 401 | `UNAUTHORIZED` | 未携带或携带无效管理员密钥 |
| 403 | `FORBIDDEN` | AccessKey 主体访问分组路由 |
| 404 | `NOT_FOUND` | 分组不存在 |
| 404 | `ROUTE_NOT_FOUND` | 已退役的 `PUT /api/groups/:group_id` |
| 409 | `CHANNEL_TARGET_CONFLICT` | 相同渠道目标冲突（创建/切换渠道） |
| 409 | `GROUP_IN_USE` | 删除时仍被访问密钥显式引用 |
| 409 | `DUPLICATE_RESOURCE` | 分组名称唯一键冲突 |
| 409 | `DUPLICATE_CREDENTIAL_IDENTITY` | `staged_credential_ids` 出现精确重复的阶段 ID（以及凭据连接等场景的身份冲突） |
| 409 | `IDEMPOTENCY_KEY_REUSED` | 同一幂等键用于不同规范化请求 |
| 409 | `NO_ACTIVE_CREDENTIAL` | 分组模型发现时没有可用的 active 凭据 |
| 409 | `STAGED_CREDENTIAL_NOT_READY` / `STAGED_CREDENTIAL_CONSUMED` / `STAGED_CREDENTIAL_MISMATCH` | 订阅阶段状态或渠道/连接类型不匹配 |
| 409 | `CREDENTIAL_REAUTHORIZATION_REQUIRED` / `CREDENTIAL_AUTH_OUTCOME_UNKNOWN` | 订阅凭据需要重新授权或授权结果未知 |
| 410 | `STAGED_CREDENTIAL_EXPIRED` | 订阅阶段已过期 |
| 410 | `IDEMPOTENCY_RESULT_EXPIRED` | 幂等结果已超过保留期并被压缩 |
| 413 | `REQUEST_TOO_LARGE` | 请求体超过 32 MiB |
| 428 | `IDEMPOTENCY_KEY_REQUIRED` | `POST /api/groups` 缺少 `Idempotency-Key` |
| 500 | `DATABASE_ERROR` / `INTERNAL_SERVER_ERROR` | 数据库基础设施失败 / 不变量或内部失败 |
| 502 | `BAD_GATEWAY` | 模型发现访问上游失败 |
| 503 | `CONTROL_RECOVERY_PENDING` / `CONTROL_OPERATION_INCOMPLETE` | 既有已提交操作仍在恢复 / 资源已提交但运行时恢复未完成 |

## GET /api/groups

### 方法与路径

`GET /api/groups`

### 权限/幂等/审计

仅管理员。只读、天然幂等；不需要 `Idempotency-Key`，不写变更审计日志。

### 路径参数

无。

### 查询参数

严格解析；未知键、重复键、非法转义、裸 `?` 均返回 `400 BAD_REQUEST`。

| 参数 | 类型 | 默认值 | 约束 | 说明 |
| --- | --- | --- | --- | --- |
| `q` | string | 无 | 先做 `TrimSpace`；裁剪后按 Unicode 码点计数最多 200 个；可裁剪为空 | 在分组 `name`、`channel_id`、规范化 `params` JSON 字符串上做 Unicode simple-fold 大小写不敏感的子串匹配；**不搜索**模型 ID/别名、凭据、状态等 |
| `status` | string | 无 | `available` \| `unavailable` \| `disabled` | 精确筛选计算后的分组状态 |
| `connection_type` | string | 无 | `api_key` \| `subscription` | 精确筛选连接类型 |
| `sort` | string | `recent` | `recent` \| `status` \| `name` \| `credentials` \| `created` | 排序方式，见下文 |
| `page` | 正整数十进制字符串 | `1` | 仅 ASCII 数字；禁止符号和前导零；解析为 int64；`>0` | 页码 |
| `page_size` | 正整数十进制字符串 | `20` | 同上，且 `<= 100` | 每页条数 |

排序规则：

- `recent`（默认）：按最近活跃小时桶的 `last_active_at_ms` 降序；同一小时按该小时 `request_count` 总和降序；有过活动的分组排在无活动分组之前；其余按名称 simple-fold、原始名称、ID 升序。该排序会读取 `usage_stats` 聚合。
- `status`：按状态顺序 `unavailable`（0）→ `available`（1）→ `disabled`（2），再按名称、ID 升序。
- `name`：按 Unicode simple-fold 名称升序，再按原始名称、ID 升序。
- `credentials`：按凭据总数 `credential_counts.total` 降序，再按名称、ID 升序。
- `created`：按持久化创建时间毫秒降序，再按 ID 降序；`created_at_ms` 不会出现在响应中。
- 除 `recent` 外的排序不读取 `usage_stats`。

筛选与汇总：

- `summary` 在筛选**之前**基于完整分组集合计算，不受 `q`/`status`/`connection_type` 与分页影响。
- `pagination.total_items`/`total_pages` 基于筛选后的集合计算；`total_pages = ceil(total_items / page_size)`，`total_items=0` 时为 `0`。
- 越界页码返回空数组 `items: []`，但保留 `total_items` 和按公式计算的 `total_pages`。
- 分组状态计算（`status`）：
  1. `!enabled` 或 `weight_manual == 0` → `disabled`（无原因）；
  2. 可用凭据数为 0 → `unavailable`，原因为 `no_available_credentials`；
  3. `model_count > 0` 或 `channel_id == "codex"` → `available`；
  4. 否则 → `unavailable`，原因为 `no_models`。
- `model_count` 统计存储模型中除去 Codex 内置 Live 模型（`gpt-live-1-codex`，仅对 `codex` 渠道隐藏）后的数量；Codex 分组允许 0 模型仍为 `available`。
- 凭据计数（`credential_counts`）：
  - `total` 为该分组全部凭据数；
  - `available` / `cooldown` / `blacklisted` / `disabled` 为互斥桶：分组禁用、`group.weight_manual == 0`、凭据状态非 `active`、凭据 `auth_state` 非空且非 `ready`、或 `credential.weight_manual == 0` 时归入 `disabled`；否则运行时状态 `blacklisted` 归入 `blacklisted`，`cooldown` 归入 `cooldown`，其余归入 `available`；
  - `model_cooldown` 单独统计当前存在任意模型冷却的凭据数量，可能与其他桶重叠。

### 请求体解析

无请求体。

### 响应字段

`data` 为 `GroupCollectionResponse`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `observed_at_ms` | int64 | 本次采集的统一观测时间（UTC 毫秒） |
| `summary` | object | 完整分组集合的汇总 |
| `summary.total` | int64 | 分组总数 |
| `summary.available` | int64 | `status=available` 的数量 |
| `summary.unavailable` | int64 | `status=unavailable` 的数量 |
| `summary.disabled` | int64 | `status=disabled` 的数量 |
| `items` | array | 当前页分组项，始终为数组 |
| `pagination` | object | 分页信息 |
| `pagination.page` | int64 | 当前页码 |
| `pagination.page_size` | int64 | 每页条数 |
| `pagination.total_items` | int64 | 筛选后总条数 |
| `pagination.total_pages` | int64 | 筛选后总页数 |

`items[]` 为 `GroupCollectionItem`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `priority` | int32 | 分组优先级（可为负数） |
| `concurrency` | object | `{ "current": int64, "limit": int64 }`；`current` 为运行时当前并发，`limit` 为当前运行时快照中该分组的并发上限（`0` 表示不限制；禁用分组不在启用快照视图中时可为 `0`） |
| `price_multiplier` | string | 规范化十进制价格倍率字符串，默认 `"1"` |
| `id` | uint | 分组 ID |
| `name` | string | 分组名称 |
| `channel_id` | string | 渠道 ID |
| `connection_type` | string | `api_key` 或 `subscription` |
| `params` | object | 经渠道校验并规范化的参数 JSON 对象 |
| `status` | string | `available` \| `unavailable` \| `disabled` |
| `model_count` | int64 | 可见模型数量 |
| `credential_counts` | object | `model_cooldown`、`total`、`available`、`cooldown`、`blacklisted`、`disabled`，均为整数 |

### 请求示例

```bash
curl -sS "http://127.0.0.1:3001/api/groups?status=available&sort=recent&page=1&page_size=20" \
  -H "Authorization: Bearer $AUTH_KEY" \
  -H "Accept-Language: en-US"
```

### 响应示例

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "observed_at_ms": 1767225600000,
    "summary": {
      "total": 3,
      "available": 1,
      "unavailable": 1,
      "disabled": 1
    },
    "items": [
      {
        "priority": 10,
        "concurrency": {
          "current": 0,
          "limit": 0
        },
        "price_multiplier": "1",
        "id": 12,
        "name": "relay-primary",
        "channel_id": "openai_compatible",
        "connection_type": "api_key",
        "params": {
          "base_url": "https://api.example.com/v1"
        },
        "status": "available",
        "model_count": 2,
        "credential_counts": {
          "model_cooldown": 0,
          "total": 3,
          "available": 2,
          "cooldown": 1,
          "blacklisted": 0,
          "disabled": 0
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

### 错误与注意事项

- 查询串不合法返回 `400 BAD_REQUEST`（包括未知键、重复键、`q` 超过 200 码点、`sort` 非枚举值、`status`/`connection_type` 非枚举值、`page`/`page_size` 为零/负数/带符号/前导零/溢出、`page_size > 100`、裸 `?`、非法百分号转义）。
- 服务从数据库与运行时快照采集分组；若持久化数据与运行时目录/凭据注册表不一致或渠道参数/模型校验失败，返回 `500 INTERNAL_SERVER_ERROR`；数据库基础设施失败返回 `500 DATABASE_ERROR`。
- `q` 对 `params` 搜索的是规范化 JSON 文本；模型映射变化不会被该查询匹配。
- 响应不暴露 `created_at_ms`、模型详情、凭据明文或密钥哈希。

## GET /api/groups/options

### 方法与路径

`GET /api/groups/options`

### 权限/幂等/审计

仅管理员。只读、天然幂等；不需要 `Idempotency-Key`，不写变更审计日志。

### 路径参数

无。

### 查询参数

无。**任何**查询串都会被拒绝：包括任意键值、未知键、裸 `?`（`ForceQuery=true` 且 `RawQuery=""`），返回 `400 BAD_REQUEST`。

### 请求体解析

无请求体。

### 响应字段

`data` 为 `GroupOption` 数组（不是对象包裹），按分组 `id` 升序返回全部分组：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `auto_models` | []string，可省略 | 全局自动模型启用时，为所有已启用自动模型的名称列表；该列表对每个选项相同。为空时因 `omitempty` 省略 |
| `id` | uint | 分组 ID |
| `name` | string | 分组名称 |
| `channel_id` | string | 渠道 ID |
| `connection_type` | string | `api_key` 或 `subscription` |
| `params` | object | 经渠道校验并规范化的参数对象 |
| `enabled` | bool | 是否启用 |
| `models` | []string | 分组对外模型名称：每条映射取去空白后的 `alias`，为空则取去空白后的 `id`；按首次出现顺序去重；隐藏 Codex 内置 Live 模型；已禁用别名在存储时被丢弃，因此使用上游 ID |

### 请求示例

```bash
curl -sS "http://127.0.0.1:3001/api/groups/options" \
  -H "Authorization: Bearer $AUTH_KEY" \
  -H "Accept-Language: en-US"
```

### 响应示例

```json
{
  "code": 0,
  "message": "Success",
  "data": [
    {
      "id": 12,
      "name": "relay-primary",
      "channel_id": "openai_compatible",
      "connection_type": "api_key",
      "params": {
        "base_url": "https://api.example.com/v1"
      },
      "enabled": true,
      "models": [
        "public-gpt-4o",
        "gpt-4o-mini"
      ]
    }
  ]
}
```

### 错误与注意事项

- 携带任何查询串（含裸 `?`）返回 `400 BAD_REQUEST`。
- 与列表接口不同，本接口没有分页、筛选或排序参数；始终返回全部已存分组。
- 持久化分组参数/模型非法（无法被渠道注册表校验）、或渠道注册表校验失败，返回 `500 INTERNAL_SERVER_ERROR`；数据库失败返回 `500 DATABASE_ERROR`。
- 响应不包含任何凭据、密钥哈希或加密字段。

## GET /api/groups/:group_id

### 方法与路径

`GET /api/groups/:group_id`

### 权限/幂等/审计

仅管理员。只读、天然幂等；不需要 `Idempotency-Key`，不写变更审计日志。

### 路径参数

| 参数 | 类型 | 约束 |
| --- | --- | --- |
| `group_id` | uint | 大于 0 的十进制整数；无效格式或 0 返回 `400 BAD_REQUEST` |

### 查询参数

不解析查询串；额外查询参数被忽略。

### 请求体解析

无请求体。

### 响应字段

`data` 为 `GroupSummaryResponse`，仅包含详情页头部字段（明确**不包含** `effective`、`overrides`、`models`、`enabled`、`weight_manual`、`validation_model`、`proxy` 等；如需生效配置请调用 `GET /api/groups/:group_id/settings`）：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `price_multiplier` | string | 规范化十进制倍率字符串 |
| `id` | uint | 分组 ID |
| `name` | string | 分组名称 |
| `channel_id` | string | 渠道 ID |
| `connection_type` | string | `api_key` 或 `subscription` |
| `params` | object | 经渠道校验并规范化的参数对象 |
| `service_status` | string | `available` \| `unavailable` \| `disabled`；计算规则与列表 `status` 相同 |
| `service_status_reason` | string \| null | `unavailable` 时为 `no_available_credentials` 或 `no_models`；`available`/`disabled` 时为 `null` |
| `credential_count` | int64 | 分组全部凭据总数（不按可用/冷却等分桶） |
| `model_count` | int | 可见模型数量（不含 Codex 内置 Live 模型） |

### 请求示例

```bash
curl -sS "http://127.0.0.1:3001/api/groups/12" \
  -H "Authorization: Bearer $AUTH_KEY" \
  -H "Accept-Language: en-US"
```

### 响应示例

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "price_multiplier": "1",
    "id": 12,
    "name": "relay-primary",
    "channel_id": "openai_compatible",
    "connection_type": "api_key",
    "params": {
      "base_url": "https://api.example.com/v1"
    },
    "service_status": "available",
    "service_status_reason": null,
    "credential_count": 3,
    "model_count": 2
  }
}
```

### 错误与注意事项

- 无效 `group_id`（`0`、负数、非数字、溢出）返回 `400 BAD_REQUEST`。
- 分组不存在返回 `404 NOT_FOUND`（本地化为 “Group not found”）。
- 未认证返回 `401 UNAUTHORIZED`；AccessKey 主体返回 `403 FORBIDDEN`。
- 该接口返回的是 `GroupSummaryResponse`，**不包含 Effective 配置**；分组生效配置、持久化 overrides、验证协议与代理视图需通过 `GET /api/groups/:group_id/settings` 获取。

## GET /api/groups/:group_id/settings

### 方法与路径

`GET /api/groups/:group_id/settings`

### 权限/幂等/审计

仅管理员。只读、天然幂等；不需要 `Idempotency-Key`，不写变更审计日志。

### 路径参数

| 参数 | 类型 | 约束 |
| --- | --- | --- |
| `group_id` | uint | 大于 0 的十进制整数；无效格式或 0 返回 `400 BAD_REQUEST` |

### 查询参数

不解析查询串；额外查询参数被忽略。

### 请求体解析

无请求体。

### 响应字段

`data` 为 `GroupSettingsResponse`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `default_error_rules` | []ErrorRule | 当前系统级错误规则数组（不是分组生效规则） |
| `priority` | int32 | 分组优先级 |
| `price_multiplier` | string | 规范化价格倍率字符串 |
| `channel_id` | string | 渠道 ID |
| `connection_type` | string | `api_key` \| `subscription` |
| `params` | object | 渠道校验后的规范化参数 |
| `name` | string | 分组名称 |
| `validation_protocol` | string \| null | 保存的验证协议；为空时按探测模型选择渠道首选协议；无可用协议时为 `null` |
| `validation_protocols` | []string | 当前渠道目标支持 `OperationProbe` 的协议列表；订阅分组恒为空数组 `[]` |
| `validation_model` | string \| null | 显式验证模型；未设置时为 `null` |
| `enabled` | bool | 是否启用 |
| `weight_manual` | int \| null | 手动权重（1..100）；未设置（自动权重）时为 `null` |
| `overrides` | object | 持久化的分组级稀疏覆盖配置；无覆盖时为 `{}`；历史 `retry_count` 被过滤，不返回 |
| `effective` | object | 系统运行时设置叠加分组 `overrides` 后的生效配置（见下表） |
| `proxy` | object | 分组代理视图，`configured_mode`/`effective_mode`/`effective_source`/`display_url`/`has_auth`/`proxy_id`/`proxy_name`/`reference_state` |

`effective`（`GroupEffectiveConfigResponse`）：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `error_rules` | []ErrorRule | 解析后的分组错误规则；分组未覆盖时继承系统规则 |
| `concurrency_limit` | int64 | 解析后的分组并发上限；`0` 表示不限制；默认取系统 `default_group_concurrency_limit` |
| `first_byte_timeout` | int64 | 首字节超时（秒，正整数） |
| `request_timeout` | int64 | 请求超时（秒，正整数） |
| `stream_idle_timeout` | int64 | 流空闲超时（秒，正整数） |
| `header_rules` | object | `{ "set": {name:value}, "remove": [name], "default"?: {name:value} }`；`set` 始终为对象，`remove` 始终为数组；`default` 为空时省略 |
| `blacklist_threshold` | int | 黑名单阈值（非负整数） |
| `affinity_enabled` | bool | 是否参与亲和调度 |
| `codex_live_mode` | string | `off` \| `direct` \| `relay` |
| `responses_websocket_enabled` | bool | 是否启用 Responses WebSocket |
| `empty_response_retry` | bool | 是否重试空响应 |

`proxy`（`outboundproxy.View`）：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `configured_mode` | string | 分组自身配置模式：`inherit`（未覆盖）\| `direct` \| `custom` |
| `effective_mode` | string | 解析后的生效模式：`direct` \| `environment` \| `custom` |
| `effective_source` | string | `group` \| `global` \| `environment` \| `default`（视图类型定义也包含 `credential`，但分组设置解析链为 分组 > 全局 > 环境 > 直连默认） |
| `display_url` | string，可省略 | 生效自定义代理的安全显示地址；密码替换为 `******`；非 custom 或 environment 模式省略 |
| `has_auth` | bool | 生效自定义代理地址是否包含认证信息 |
| `proxy_id` | uint，可省略 | 分组引用的托管代理 ID（仅 `custom` 引用时存在） |
| `proxy_name` | string，可省略 | 托管代理名称 |
| `reference_state` | string，可省略 | 托管代理引用状态：`enabled` \| `disabled` \| `deleted` |

### 请求示例

```bash
curl -sS "http://127.0.0.1:3001/api/groups/12/settings" \
  -H "Authorization: Bearer $AUTH_KEY" \
  -H "Accept-Language: en-US"
```

### 响应示例

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "default_error_rules": [],
    "priority": 10,
    "price_multiplier": "1",
    "channel_id": "openai_compatible",
    "connection_type": "api_key",
    "params": {
      "base_url": "https://api.example.com/v1"
    },
    "name": "relay-primary",
    "validation_protocol": "openai-completions",
    "validation_protocols": [
      "openai-completions",
      "openai-responses",
      "openai-embeddings",
      "openai-decisions",
      "rerank",
      "anthropic",
      "gemini"
    ],
    "validation_model": null,
    "enabled": true,
    "weight_manual": null,
    "overrides": {},
    "effective": {
      "error_rules": [],
      "concurrency_limit": 0,
      "first_byte_timeout": 120,
      "request_timeout": 600,
      "stream_idle_timeout": 300,
      "header_rules": {
        "set": {},
        "remove": []
      },
      "blacklist_threshold": 3,
      "affinity_enabled": true,
      "codex_live_mode": "direct",
      "responses_websocket_enabled": true,
      "empty_response_retry": false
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

### 错误与注意事项

- 分组不存在返回 `404 NOT_FOUND`。
- `default_error_rules` 是系统级规则；`effective.error_rules` 才是该分组最终生效规则（分组 `overrides.error_rules` 可覆盖）。
- `overrides` 只包含持久化的稀疏字段，不等于 `effective`；例如 `overrides` 只有 `request_timeout` 时，其余 `effective` 字段继承系统默认值。
- `effective` 不包含 `parameter_overrides`、`route_strategy`、`retry_count`；`parameter_overrides` 仅出现在 `overrides` 中。
- 订阅分组的 `validation_protocols` 固定为 `[]`，且不支持保存 `validation_protocol`。
- 代理配置仅以安全视图暴露；不会返回代理 URL 中的明文密码。

## POST /api/groups

### 方法与路径

`POST /api/groups`

### 权限/幂等/审计

- 仅管理员；AccessKey 主体返回 `403 FORBIDDEN`。
- **强制幂等**：必须携带单个 `Idempotency-Key` 请求头。
  - 缺失或值为空字符串 → `428 IDEMPOTENCY_KEY_REQUIRED`；
  - 出现多个该请求头，或值不是规范小写 UUID v4（36 字符，第 15 位为 `4`，第 20 位为 `8`/`9`/`a`/`b`，其余为小写十六进制或连字符）→ `400 INVALID_IDEMPOTENCY_KEY`；
  - 请求头校验在 JSON 解析之前执行。
  - 相同 key + 相同规范化请求摘要 → 返回已保存的同一 `GroupCreateResult`（不会重复创建分组/凭据，不返回 `replayed` 字段），重放不再触发目录同步；
  - 相同 key + 不同请求摘要 → `409 IDEMPOTENCY_KEY_REUSED`，`data` 为 `{ "operation_id": "...", "operation_kind": "group_create" }`；
  - 成功结果至少保留 7 天（后台每小时压缩一次超过保留期的终态结果）；压缩后重放返回 `410 IDEMPOTENCY_RESULT_EXPIRED`，`data` 为 `{ "operation_id": "...", "operation_kind": "group_create", "resource_identity": "group:<id>", "completed_at_ms": ... }`。
  - 请求在计算摘要前先按与普通创建相同的规则做规范化与校验；摘要基于规范化后的字段（默认 `priority=0` 与显式 `0` 等价、默认倍率 `"1"` 与 `"1.000000"` 等价、`alias_enabled=false` 时被丢弃的 alias 不参与摘要、凭据行去空白/跳过空行/排序后参与摘要且保留重复行数）。
- 审计：路由挂载 `auditMutation`，`operation=group_create`、`resource_type=group`，失败时定位符 `new`，成功后覆盖为 `group:<group_id>`。

### 路径参数

无。

### 查询参数

不解析查询串；额外查询参数被忽略。

### 请求体解析

严格 JSON 对象；字段如下（未知字段、重复字段、非对象、多值均 `400 INVALID_JSON`）：

| 字段 | 类型 | 必填/默认 | 约束 |
| --- | --- | --- | --- |
| `priority` | int32 | 可选，默认 `0` | 省略取 `0`；显式 `null` 返回 `VALIDATION_FAILED`；范围 `-2147483648..2147483647`，非整数/超范围在严格解码阶段失败并返回 `400` |
| `price_multiplier` | string | 可选，默认 `"1"` | 必须是十进制字符串，非负、最多 6 位小数、范围 `0..1000`；省略为 `1`；`null` 或不可解析的十进制字符串返回 `VALIDATION_FAILED`；非字符串 JSON 类型在严格解码阶段返回 `400`（`INVALID_JSON`）；响应/存储使用规范化表示（如 `"0.125000"` → `"0.125"`） |
| `name` | string \| null | 可选 | 省略或 `null` 使用自动名称；字符串先 `TrimSpace`，不能为空、UTF-8 字节长度 `<= 255`、不能含 Unicode 控制字符。自动名称逻辑：`params.base_url` 存在时取其规范化主机名（小写），否则取渠道描述符名称；与已有名称冲突时自动追加 `-2`、`-3`…；**显式名称**冲突则返回 `409 DUPLICATE_RESOURCE` |
| `channel_id` | string | 必填 | 必须是已注册渠道 ID（如 `openai`、`openai_compatible`、`anthropic`、`codex` 等；完整列表见 `GET /api/channels`）；未知渠道返回 `VALIDATION_FAILED` |
| `connection_type` | string | 必填 | 必须与该渠道声明的连接类型完全一致：`api_key` 或 `subscription`；缺失或不匹配返回 `VALIDATION_FAILED` |
| `params` | object | 条件必填 | 由渠道 schema 校验并规范化（例如 `openai_compatible` 必须提供 `base_url`；URL 会被规范化）；未知字段/缺失必填/格式错误返回 `VALIDATION_FAILED`；规范化结果写入分组并暴露于响应 |
| `models` | array | 必填 | 必须存在且为数组，`null` 返回 `VALIDATION_FAILED`；允许空数组 `[]`。元素对象仅允许 `id`、`alias`、`alias_enabled`，未知字段返回 `INVALID_JSON`；`alias_enabled` **必须显式提供**（缺失返回 `VALIDATION_FAILED`）；`id` `TrimSpace` 后不能为空；`alias_enabled=true` 时 `alias` 必须 `TrimSpace` 后非空，否则丢弃 `alias`；按 `(对外名称, 上游 id)` 去重（保留首次），允许不同上游 ID 共用同一对外名称 |
| `credentials` | string | 条件必填 | `api_key` 分组必填；`subscription` 分组必须为空/仅空白，否则 `VALIDATION_FAILED`。输入处理：若去空白后的文本以 `{` 开头且是合法 JSON，则整体视为一条凭据；否则按换行拆分，每行 `TrimSpace`，跳过空行；非空行数上限 5000；无有效条目返回 `VALIDATION_FAILED`。每条经渠道凭据 schema 校验与规范化；按指纹去重，请求内重复条目计入 `credentials_duplicated`；至少需要一条有效凭据。校验失败可返回 `VALIDATION_FAILED` 且 `data={ "entry": <从 1 开始的非空条目序号>, "field": "credential" 或 "credential.<声明字段>", "reason_code": "unknown_field"|"required"|"invalid_type"|"invalid_json"|"missing_required_field"|"conflicting_auth_methods"|"incomplete_auth_method"|"invalid_value" }` |
| `staged_credential_ids` | []string | 条件必填 | `subscription` 分组必填，`api_key` 分组必须为空/省略（非空返回 `VALIDATION_FAILED`）。长度 `1..1000`；每项去空白后非空；精确重复的阶段 ID 返回 `409 DUPLICATE_CREDENTIAL_IDENTITY`；规范化时排序以生成稳定摘要，读取阶段按持久化顺序处理。每个阶段必须存在、状态为 `ready`、渠道与连接类型匹配、未过期，否则返回 `STAGED_CREDENTIAL_NOT_READY` / `STAGED_CREDENTIAL_MISMATCH` / `STAGED_CREDENTIAL_CONSUMED` / `STAGED_CREDENTIAL_EXPIRED`；不同阶段若指向相同订阅账号身份，后续身份计入 `credentials_duplicated` 并跳过创建，但所有提供的阶段仍被消费；成功创建后所有阶段标记为已消费并清空敏感载荷 |
| `confirm_same_target` | bool | 可选，默认 `false` | 为 `false` 时若存在相同渠道目标的分组则返回 `409 CHANNEL_TARGET_CONFLICT`；为 `true` 时跳过目标冲突检查（仍受名称唯一约束等限制） |
| `proxy` | object \| null | 可选 | 省略或 `null`：创建无分组代理覆盖（继承）；对象：`{ "mode": "direct" }`、`{ "mode": "custom", "proxy_id": <uint> }` 或 `{ "mode": "custom", "url": "<proxy-url>" }`；显式 `{ "mode": "inherit" }` 返回 `VALIDATION_FAILED`。`custom` 的 URL 支持 `http`、`https`、`socks5`、`socks5h`（规范化为 `socks5`）；`socks5` 必须显式指定端口（`http`/`https` 可省略端口）；禁止非空路径（`/` 除外）、query、fragment；认证需同时提供非空用户名和密码。`custom` URL 会经托管代理去重/创建并转为代理引用；引用的 `proxy_id` 必须存在且启用。渠道不支持出站代理（如 `azure_openai`、`aws_bedrock`、`google_vertex`）时非空对象返回 `VALIDATION_FAILED` |

相同渠道目标判定：

- 目标冲突按 `channel_id` + `connection_type` + 规范化 `params`（去除首尾空白后逐字节相等）匹配现有分组，不比较名称、模型、代理或凭据。
- 冲突返回 `409 CHANNEL_TARGET_CONFLICT`，`data` 为 `{ "groups": [ { "id": <uint>, "name": "<string>" }, ... ] }`，按分组 ID 升序包含所有冲突分组。
- `confirm_same_target=true` 只跳过该冲突检查；若显式 `name` 已存在仍会返回 `409 DUPLICATE_RESOURCE`。

### 响应字段

创建后的状态与副作用：

- 新分组 `enabled=true`、`overrides={}`，验证协议按渠道首选探测协议自动初始化（订阅分组不设置）；`api_key` 凭据默认 active，立即进入运行时注册表并发布配置快照。
- 响应 `GroupCreateResult` 仅包含以下四个字段（不返回模型、配置、凭据或密钥）：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `group_id` | uint | 新分组 ID |
| `group_name` | string | 最终分组名称（可能为自动生成/加后缀名称） |
| `credentials_added` | int | 新持久化凭据数量（API Key）或成功添加的订阅凭据数量 |
| `credentials_duplicated` | int | 被跳过的重复凭据/订阅阶段数量（请求内重复或身份重复） |

- 若 `models` 非空，创建成功后请求目录同步（`catalogSync.RequestGroupSync()`）。
- 返回 HTTP `200`（不是 `201`）。

### 请求示例

```bash
curl -sS -X POST "http://127.0.0.1:3001/api/groups" \
  -H "Authorization: Bearer $AUTH_KEY" \
  -H "Accept-Language: en-US" \
  -H "Content-Type: application/json" \
  -H "Idempotency-Key: 7a2f1c34-5b6d-4e8f-9a0b-1c2d3e4f5a6b" \
  -d '{
    "priority": 5,
    "price_multiplier": "0.8",
    "name": "relay-secondary",
    "channel_id": "openai_compatible",
    "connection_type": "api_key",
    "params": {
      "base_url": "https://api2.example.com/v1"
    },
    "models": [
      {
        "id": "gpt-4o",
        "alias": "public-gpt-4o",
        "alias_enabled": true
      }
    ],
    "credentials": "sk-placeholder-a\nsk-placeholder-b",
    "confirm_same_target": false,
    "proxy": {
      "mode": "direct"
    }
  }'
```

### 响应示例

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "group_id": 13,
    "group_name": "relay-secondary",
    "credentials_added": 2,
    "credentials_duplicated": 0
  }
}
```

同目标冲突响应示例：

```json
{
  "code": "CHANNEL_TARGET_CONFLICT",
  "message": "An existing group already uses this channel target",
  "data": {
    "groups": [
      {
        "id": 12,
        "name": "relay-primary"
      }
    ]
  }
}
```

### 错误与注意事项

- 缺失 `Idempotency-Key` 返回 `428 IDEMPOTENCY_KEY_REQUIRED`；非法/多值返回 `400 INVALID_IDEMPOTENCY_KEY`。这两个检查先于 JSON 请求体解析。
- 严格 JSON 规则会产生 `400 INVALID_JSON` 或 `413 REQUEST_TOO_LARGE`；字段/渠道/凭据/阶段/目标校验产生 `400 VALIDATION_FAILED` 或对应冲突/阶段错误。
- 请求中的明文凭据、阶段载荷和代理密码不会出现在响应或审计日志中；响应示例中的 `sk-placeholder-*` 均为占位符。
- 如果资源已提交但运行时恢复（价格发布、注册表应用、快照发布）未完成，可能返回 `503 CONTROL_OPERATION_INCOMPLETE`；使用**同一** `Idempotency-Key` 重试会恢复/重放该操作。若更早的已提交操作仍处于恢复屏障，可能返回 `503 CONTROL_RECOVERY_PENDING`。
- 幂等键仅对成功提交的操作持久化；校验失败或目标冲突的事务会回滚，不占用该 key。
- 订阅分组创建时的 `credentials` 必须留空；`api_key` 分组不要发送非空 `staged_credential_ids`。

## PUT /api/groups/:group_id/settings

### 方法与路径

`PUT /api/groups/:group_id/settings`

### 权限/幂等/审计

- 仅管理员；不要求 `Idempotency-Key`，也不提供基于请求头的重放去重（每次成功调用都作为新的配置写入并发布新快照；重复提交相同内容仍会重新执行）。
- 审计：`group_settings_update`、`resource_type=group`，定位符 `group:<id>`（无效 ID 为 `group:unknown`）。

### 路径参数

| 参数 | 类型 | 约束 |
| --- | --- | --- |
| `group_id` | uint | 大于 0 的十进制整数；无效/0 返回 `400 BAD_REQUEST`（在解析请求体之前） |

### 查询参数

不解析查询串；额外查询参数被忽略。

### 请求体解析

严格 JSON 对象；所有字段均为“可选字段存在性”语义（`optionalField`）：**省略表示保持不变**；显式 `null` 多数被拒绝，但 `validation_model`、`weight_manual`、`proxy` 的 `null` 有明确“清除”语义。

| 字段 | 类型 | 省略时 | 显式 `null` | 非空值约束 |
| --- | --- | --- | --- | --- |
| `priority` | int32 | 不变 | `VALIDATION_FAILED` | int32 整数范围；非整数/超范围在严格解码阶段返回 `400` |
| `price_multiplier` | string | 不变 | `VALIDATION_FAILED` | 同创建：非负十进制字符串、最多 6 位小数、`0..1000`；`null`/不可解析字符串返回 `VALIDATION_FAILED`，非字符串类型在严格解码阶段返回 `400`（`INVALID_JSON`）；规范化存储/返回 |
| `name` | string | 不变 | `VALIDATION_FAILED` | `TrimSpace` 后非空、`<=255` UTF-8 字节、无控制字符；与其他分组重名返回 `409 DUPLICATE_RESOURCE` |
| `params` | object | 不变 | `VALIDATION_FAILED` | 由当前渠道 schema 校验并规范化；可以改成与其他分组相同的渠道目标，**本接口不做 `confirm_same_target` 冲突检查**；目标确实变化时重置凭据健康身份/统计并刷新运行时；订阅分组参数变化还会把凭据观测置为 unavailable |
| `validation_protocol` | string | 不变 | `VALIDATION_FAILED` | 必须是 `protocol.Valid()` 协议值，且属于当前渠道目标的 `validation_protocols`；订阅分组一律拒绝；写入保存值（无法通过 `null` 恢复自动选择） |
| `validation_model` | string \| null | 不变 | 清除（置 `null`） | 非 null 时 `TrimSpace` 后非空、`<=255` 字节、无控制字符；空字符串会被拒绝，清空请用 `null` |
| `enabled` | bool | 不变 | `VALIDATION_FAILED` | 严格布尔值 |
| `weight_manual` | int \| null | 不变 | 清除（恢复自动权重，置 `null`） | 非 null 时范围 `1..100`；**`0` 被拒绝**（`VALIDATION_FAILED`） |
| `overrides` | object | 不变 | `VALIDATION_FAILED` | **整体替换**持久化覆盖配置（不是合并）；`{}` 清空覆盖；允许键见下表；所有键由设置解析器严格校验 |
| `proxy` | object \| null | 不变 | 清除分组代理覆盖（恢复继承 `inherit`） | 同创建：`direct` 或 `custom`（`proxy_id`/`url`）；显式 `{ "mode": "inherit" }` 返回 `VALIDATION_FAILED`；非 null 自定义/直连均要求当前渠道支持出站代理；`custom` 的 `proxy_id` 必须指向启用代理；`custom` URL 会被规范化并解析为托管代理引用 |

`overrides` 允许的分组级键（其余键，包括 `retry_count`、`route_strategy`、`cors` 等，均返回 `VALIDATION_FAILED`）：

| 键 | 值类型/约束 |
| --- | --- |
| `concurrency_limit` | 非负整数（JSON 整数，最大值 JSON 安全整数 `2^53-1`）；`0` 表示不限制；覆盖系统 `default_group_concurrency_limit` |
| `first_byte_timeout` | 正整数秒（不超过 Go duration 可表示范围） |
| `request_timeout` | 正整数秒 |
| `stream_idle_timeout` | 正整数秒 |
| `header_rules` | 对象，仅允许 `set`（string→string）、`remove`（[]string）、`default`（string→string）；HTTP 头名称合法且规范化；跨集合重复（大小写不敏感）拒绝；禁止设置/删除受限请求头与凭据名称头；头值不能含非法控制字符 |
| `blacklist_threshold` | 非负整数（JSON 整数，最大值 `2^53-1`） |
| `affinity_enabled` | 严格 bool |
| `codex_live_mode` | `off` \| `direct` \| `relay` |
| `responses_websocket_enabled` | 严格 bool |
| `empty_response_retry` | 严格 bool |
| `error_rules` | 错误规则数组：最多 100 条、序列化不超过 65535 字节；每条仅允许 `status_codes`、`keywords`、`retry`、`effect`、`cooldown_seconds`。至少一个条件；`status_codes` 为 200..599 整数并去重；`keywords` 去空白、大小写不敏感去重；`retry` 仅 `none`\|`next_candidate`；`effect` 仅 `none`\|`cooldown_credential`\|`cooldown_model`\|`record_credential_failure`\|`skip_group`；`cooldown_seconds` 在 `cooldown_credential`/`cooldown_model` 时必须为正整数，其他效果必须为 0/省略 |
| `parameter_overrides` | 参数覆盖规则数组：最多 100 条、总配置不超过 256 KiB；每条仅允许 `match`（可选 `protocol` 合法协议、`model` 模式）、`set`（对象，禁止根字段 `model`/`stream`/`store`，值需满足 JSON 安全数值等约束，且拒绝 `-0`/`-0.0`/`-0e3` 等负零字面量）、`remove`（JSON Pointer 数组，去重且禁止根字段）；至少一个 `set` 或 `remove`；最多 256 个 remove 路径；保存时禁止覆盖 `previous_response_id`（Responses 规则）和 `stream_format`（Audio Speech 规则） |

- 必须至少提供一个字段；空对象 `{}`（没有任何字段存在）返回 `400 BAD_REQUEST`。
- 严格 JSON 下未知字段、重复字段、多值、非对象、语法错误返回 `400 INVALID_JSON`。
- 历史持久化 `retry_count` 在 GET 响应中被过滤；未更新 `overrides` 时不会改写存储；一旦通过 `overrides` 替换，`retry_count` 被丢弃；提交包含 `retry_count`（包括 `0`/`null`）会被拒绝。
- 保存前会对现有分组行与更新后的候选行做编译校验；非法覆盖/参数/代理等最终映射为 `400 VALIDATION_FAILED`，且不发布快照。

### 响应字段

成功返回更新后的 `GroupSettingsResponse`，字段与 `GET /api/groups/:group_id/settings` 完全相同（见上文）。返回值由提交后的行和当前运行快照重新解析生成。

### 请求示例

```bash
curl -sS -X PUT "http://127.0.0.1:3001/api/groups/12/settings" \
  -H "Authorization: Bearer $AUTH_KEY" \
  -H "Accept-Language: en-US" \
  -H "Content-Type: application/json" \
  -d '{
    "priority": 0,
    "name": "relay-primary",
    "enabled": true,
    "weight_manual": 50,
    "validation_model": "gpt-4o",
    "overrides": {
      "request_timeout": 480,
      "header_rules": {
        "set": {
          "X-Group": "relay"
        }
      }
    }
  }'
```

### 响应示例

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "default_error_rules": [],
    "priority": 0,
    "price_multiplier": "1",
    "channel_id": "openai_compatible",
    "connection_type": "api_key",
    "params": {
      "base_url": "https://api.example.com/v1"
    },
    "name": "relay-primary",
    "validation_protocol": "openai-completions",
    "validation_protocols": [
      "openai-completions",
      "openai-responses",
      "openai-embeddings",
      "openai-decisions",
      "rerank",
      "anthropic",
      "gemini"
    ],
    "validation_model": "gpt-4o",
    "enabled": true,
    "weight_manual": 50,
    "overrides": {
      "header_rules": {
        "set": {
          "X-Group": "relay"
        }
      },
      "request_timeout": 480
    },
    "effective": {
      "error_rules": [],
      "concurrency_limit": 0,
      "first_byte_timeout": 120,
      "request_timeout": 480,
      "stream_idle_timeout": 300,
      "header_rules": {
        "set": {
          "X-Group": "relay"
        },
        "remove": []
      },
      "blacklist_threshold": 3,
      "affinity_enabled": true,
      "codex_live_mode": "direct",
      "responses_websocket_enabled": true,
      "empty_response_retry": false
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

### 错误与注意事项

- 空对象 `{}` → `400 BAD_REQUEST`；未知字段/重复字段/非对象 → `400 INVALID_JSON`；显式 `null` 于不可清空字段 → `400 VALIDATION_FAILED`。
- 分组不存在 → `404 NOT_FOUND`；无效路径 ID 先返回 `400 BAD_REQUEST`。
- 重名 → `409 DUPLICATE_RESOURCE`（消息本地化为 “Group name already exists”）。
- 与创建/切换渠道不同，修改 `params` 不会触发同目标冲突确认，允许直接指向其他分组已在使用的渠道目标。
- `params` 变化导致目标变更时，会重置分组内凭据的运行时健康身份与统计（黑名单/失败计数等清空），并重建运行时注册表；订阅分组还会把凭据观测置为 unavailable。`params` 未变化时不重置。
- 若写入事务已提交但运行时恢复失败，可能返回 `500 INTERNAL_SERVER_ERROR` 或 `503 CONTROL_RECOVERY_PENDING`；失败响应不代表数据库一定未提交，需以后续读取为准（本接口无幂等键）。

## PUT /api/groups/:group_id/channel

### 方法与路径

`PUT /api/groups/:group_id/channel`

### 权限/幂等/审计

- 仅管理员；不要求 `Idempotency-Key`，无请求头重放去重。
- 审计：`group_channel_update`、`resource_type=group`，定位符 `group:<id>`。
- 注意：重复提交同一“切换到目标渠道”请求不是幂等的——第一次成功后分组已在新渠道，第二次因“目标渠道等于当前渠道”返回 `400 VALIDATION_FAILED`。

### 路径参数

| 参数 | 类型 | 约束 |
| --- | --- | --- |
| `group_id` | uint | 大于 0 的十进制整数；无效/0 返回 `400 BAD_REQUEST` |

### 查询参数

不解析查询串；额外查询参数被忽略。

### 请求体解析

严格 JSON 对象，仅允许以下字段：

| 字段 | 类型 | 必填/默认 | 约束 |
| --- | --- | --- | --- |
| `channel_id` | string | 必填 | 目标渠道 ID；必须已注册且支持 `api_key` 连接类型；不能等于当前渠道 |
| `confirm_same_target` | bool | 可选，默认 `false` | 为 `false` 时检查迁移后参数下的相同目标分组（排除自身）；冲突返回 `409 CHANNEL_TARGET_CONFLICT`；为 `true` 时跳过该检查 |

业务约束与行为：

- 只允许 `connection_type=api_key` 的分组；订阅分组返回 `VALIDATION_FAILED`。目标渠道若只支持订阅（如 `codex`、`claude`）同样返回 `VALIDATION_FAILED`。
- 如果分组当前保存了分组代理配置（`proxy_config` 非空），目标渠道必须支持出站代理，否则返回 `VALIDATION_FAILED`。
- 参数迁移：读取现有 `params`（要求 string→string 对象），对目标渠道声明的每个 `ParamFields` 键，仅复制现存的非空值；目标渠道未声明的键被丢弃；空字符串被跳过；随后按目标渠道 schema 校验（缺失必填项、URL 格式错误等返回 `VALIDATION_FAILED`）。已有 `base_url` 即使等于旧渠道预设也按操作员配置原样保留。
- 已存凭据校验：按凭据 ID 升序解密并逐一按**目标渠道**凭据 schema 校验（包括全部已存状态，不仅 active）；任一条不兼容则返回 `VALIDATION_FAILED`，`data` 为 `{ "entry": <从 1 开始的凭据序号>, "field": "credential"/"credential.<字段>", "reason_code": ... }`；**凭据行本身不会被改写**。
- 目标冲突：若 `confirm_same_target=false`，在 `targetChannel + api_key + 迁移后参数` 上查找其他分组（排除自身），冲突返回 `409 CHANNEL_TARGET_CONFLICT`，`data.groups` 为其他冲突分组 `{id,name}` 列表。
- 成功后：更新 `channel_id`、`params`；清空旧 `validation_protocol` 并重新按目标渠道首选探测协议初始化；`validation_model`、`enabled`、`weight_manual`、`overrides`、`proxy`、模型与凭据保持不变；重建运行时注册表并发布快照，触发目录同步（若已配置）。

### 响应字段

成功返回更新后的完整 `GroupSettingsResponse`（字段同 `GET /api/groups/:group_id/settings`），其中 `channel_id`、`params`、`validation_protocol`/`validation_protocols` 反映目标渠道；`effective` 和 `proxy` 按更新后的分组重新解析。

### 请求示例

```bash
curl -sS -X PUT "http://127.0.0.1:3001/api/groups/13/channel" \
  -H "Authorization: Bearer $AUTH_KEY" \
  -H "Accept-Language: en-US" \
  -H "Content-Type: application/json" \
  -d '{
    "channel_id": "openai",
    "confirm_same_target": false
  }'
```

### 响应示例

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "default_error_rules": [],
    "priority": 5,
    "price_multiplier": "0.8",
    "channel_id": "openai",
    "connection_type": "api_key",
    "params": {
      "base_url": "https://api2.example.com/v1"
    },
    "name": "relay-secondary",
    "validation_protocol": "openai-completions",
    "validation_protocols": [
      "openai-completions",
      "openai-responses",
      "openai-embeddings",
      "openai-decisions",
      "anthropic",
      "gemini"
    ],
    "validation_model": null,
    "enabled": true,
    "weight_manual": null,
    "overrides": {},
    "effective": {
      "error_rules": [],
      "concurrency_limit": 0,
      "first_byte_timeout": 120,
      "request_timeout": 600,
      "stream_idle_timeout": 300,
      "header_rules": {
        "set": {},
        "remove": []
      },
      "blacklist_threshold": 3,
      "affinity_enabled": true,
      "codex_live_mode": "direct",
      "responses_websocket_enabled": true,
      "empty_response_retry": false
    },
    "proxy": {
      "configured_mode": "direct",
      "effective_mode": "direct",
      "effective_source": "group",
      "has_auth": false
    }
  }
}
```

### 错误与注意事项

- 无效 `group_id` → `400 BAD_REQUEST`；分组不存在 → `404 NOT_FOUND`；严格 JSON 失败 → `400 INVALID_JSON`。
- 未知渠道、目标不支持 `api_key`、目标等于当前渠道、订阅分组、目标渠道不支持分组已有代理、参数迁移后缺失必填项、凭据不兼容 → `400 VALIDATION_FAILED`（凭据不兼容带 `data.entry` 等定位信息）。
- 同目标冲突 → `409 CHANNEL_TARGET_CONFLICT`，`data.groups` 不包含自己。
- 参数迁移只保留目标渠道声明且当前已存储的非空参数（例如从 `azure_openai` 的 `endpoint` 切到 `openai` 后只保留 `openai` 声明的参数，结果可能是 `{}`）；切换请求本身不接收 `params`。
  - 如果目标渠道需要的字段当前渠道也声明，可先通过 `PUT .../settings` 更新共享 `params` 后再切换；目标渠道声明的可选字段也可在切换成功后通过 `PUT .../settings` 补充。
  - 如果目标渠道要求的是当前渠道不声明且会拒绝的字段（例如 `azure_openai` 不接受 `base_url`，而目标 `openai_compatible` 强制要求 `base_url`），切换前无法通过 `PUT .../settings` 写入该字段，切换时参数迁移缺少必填项也会返回 `400 VALIDATION_FAILED`，因此无法原地切换。请改为通过 `POST /api/groups` 创建目标渠道的新分组并迁移凭据（API Key 可通过下载/导入或重新录入），再通过 `PUT /api/access-keys/:id` 将访问密钥的 `filters.groups` 指向新分组，最后删除旧分组（旧分组仍被访问密钥显式引用时 `DELETE` 返回 `409 GROUP_IN_USE`）。
- `validation_protocol` 会被重新推导，旧渠道的协议选择不会保留。

## GET /api/groups/:group_id/models

### 方法与路径

`GET /api/groups/:group_id/models`

### 权限/幂等/审计

仅管理员。只读、天然幂等；不需要 `Idempotency-Key`，不写变更审计日志。

### 路径参数

| 参数 | 类型 | 约束 |
| --- | --- | --- |
| `group_id` | uint | 大于 0 的十进制整数；无效/0 返回 `400 BAD_REQUEST` |

### 查询参数

不解析查询串；额外查询参数被忽略。

### 请求体解析

无请求体。

### 响应字段

`data` 为 `GroupModelsResponse`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `items` | array | 模型项数组（保持存储顺序，隐藏 Codex 内置 Live 模型） |
| `total` | int | `items` 长度 |
| `pending` | int | `items` 中 `pricing_status == "pending"` 的数量 |

`items[]` 为 `GroupModelResponse`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `id` | string | 上游模型 ID |
| `alias` | string | 存储的别名；未启用别名时为 `""` |
| `alias_enabled` | bool | 是否启用别名（由 `alias != ""` 推导；存储时已丢弃禁用别名） |
| `client_model` | string | 对外模型名：启用别名时为 `alias`，否则为 `id` |
| `pricing_status` | string | `configured` \| `pending`；按 `(group.channel_id, item.id)` 匹配持久化 `model_prices` 行：`is_manual=true` 或任一价格字段已配置（输入/输出/缓存读写价格、上下文阶梯价、模式价格计划）为 `configured`，无行或未配置为 `pending` |

### 请求示例

```bash
curl -sS "http://127.0.0.1:3001/api/groups/12/models" \
  -H "Authorization: Bearer $AUTH_KEY" \
  -H "Accept-Language: en-US"
```

### 响应示例

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "items": [
      {
        "id": "gpt-4o",
        "alias": "public-gpt-4o",
        "alias_enabled": true,
        "client_model": "public-gpt-4o",
        "pricing_status": "configured"
      },
      {
        "id": "gpt-4o-mini",
        "alias": "",
        "alias_enabled": false,
        "client_model": "gpt-4o-mini",
        "pricing_status": "pending"
      }
    ],
    "total": 2,
    "pending": 1
  }
}
```

### 错误与注意事项

- 分组不存在 → `404 NOT_FOUND`；无效路径 ID → `400 BAD_REQUEST`。
- Codex 渠道的内置模型 `gpt-live-1-codex` 不会出现在 `items`、`total`、`pending` 中。
- 定价状态只按存储的上游模型 ID 查询；不使用别名查找。配置写入路径会同步物化被引用模型的价格行，随后本接口按实际持久化价格状态返回。
- 重复的持久化价格身份会导致 `500 INTERNAL_SERVER_ERROR`；数据库失败返回 `500 DATABASE_ERROR`。

## PUT /api/groups/:group_id/models

### 方法与路径

`PUT /api/groups/:group_id/models`

### 权限/幂等/审计

- 仅管理员；不要求 `Idempotency-Key`，无重放去重。
- 审计：`group_update_models`、`resource_type=group`，定位符 `group:<id>`。
- 本接口是**权威列表整体替换**：请求中的 `models` 成为该分组完整的新模型列表；不会调用上游模型发现，也不会修改访问密钥的 `filters.models`。

### 路径参数

| 参数 | 类型 | 约束 |
| --- | --- | --- |
| `group_id` | uint | 大于 0 的十进制整数；无效/0 返回 `400 BAD_REQUEST`（先于请求体解析） |

### 查询参数

不解析查询串；额外查询参数被忽略。

### 请求体解析

严格 JSON 对象，仅允许 `models` 字段：

| 字段 | 类型 | 约束 |
| --- | --- | --- |
| `models` | array | 必填；缺失 → `VALIDATION_FAILED`；`null` → `VALIDATION_FAILED`；对象/标量/数组元素未知字段 → `INVALID_JSON`；允许空数组 `[]` 清空模型。每个元素仅允许 `id`、`alias`、`alias_enabled`；`id` 必须为字符串，`TrimSpace` 后非空；`alias_enabled` **必须显式提供**布尔值（缺失返回 `VALIDATION_FAILED`）；`alias` 为字符串，`alias_enabled=true` 时 `TrimSpace` 后必须非空，否则丢弃 `alias`（存储为空字符串） |

规范化与冲突处理：

- 按 `(对外名称, 上游模型 ID)` 去重，重复映射保留首次出现，不报错；对外名称在 `alias_enabled=true` 时为去空白后的 `alias`，否则为去空白后的 `id`。
- 不同上游 ID 使用相同对外名称（共享/别名）被允许；同一上游 ID 配置多个不同对外名称也被允许。这类共享名称不是错误，会在路由候选中形成多个目标。
- 当前实现**不会**返回 `409 MODEL_NAME_CONFLICT`（该错误常量与 `ModelNameConflictData` 类型仍存在于代码中，但分组模型更新 handler 不构造它）。
- 若更新后的模型名称/别名与全局自动模型配置中的名称冲突，配置编译会失败，最终映射为 `400 VALIDATION_FAILED`（无结构化 `conflicts` 数据）。
- 更新事务内会校验现有分组与候选行；成功后仅当上游模型 ID 集合发生变化时触发目录同步；运行时凭据注册表不因模型更新而变化。

### 响应字段

成功返回更新后重新读取的 `GroupModelsResponse`，字段与 `GET /api/groups/:group_id/models` 相同（`items`、`total`、`pending`）。

### 请求示例

```bash
curl -sS -X PUT "http://127.0.0.1:3001/api/groups/12/models" \
  -H "Authorization: Bearer $AUTH_KEY" \
  -H "Accept-Language: en-US" \
  -H "Content-Type: application/json" \
  -d '{
    "models": [
      {
        "id": "gpt-4o",
        "alias": "public-gpt-4o",
        "alias_enabled": true
      },
      {
        "id": "gpt-4o-mini",
        "alias": "ignored-alias",
        "alias_enabled": false
      }
    ]
  }'
```

### 响应示例

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "items": [
      {
        "id": "gpt-4o",
        "alias": "public-gpt-4o",
        "alias_enabled": true,
        "client_model": "public-gpt-4o",
        "pricing_status": "configured"
      },
      {
        "id": "gpt-4o-mini",
        "alias": "",
        "alias_enabled": false,
        "client_model": "gpt-4o-mini",
        "pricing_status": "pending"
      }
    ],
    "total": 2,
    "pending": 1
  }
}
```

### 错误与注意事项

- `{}` / 缺少 `models` → `400 VALIDATION_FAILED`（`models` 字段要求存在）；`{"models":null}` → `400 VALIDATION_FAILED`；`{"models":{}}`、未知顶层/嵌套字段、多个 JSON 值 → `400 INVALID_JSON`；空白 `id`、启用别名但 alias 为空白 → `400 VALIDATION_FAILED`；`alias_enabled` 缺失 → `400 VALIDATION_FAILED`。
- 错误请求不会改变持久化模型、运行时快照或注册表；测试覆盖了别名空白、全量编译失败与提交失败回滚。
- 分组不存在（请求体有效时）→ `404 NOT_FOUND`；路径 ID 无效优先返回 `400 BAD_REQUEST`。
- 更新成功后快照发布一次；模型更新不会自动清理或改写已有访问密钥的 `filters.models`。
- 若写入已提交但快照发布失败，可能返回内部/恢复错误；本接口无幂等键。

## POST /api/groups/:group_id/models/discover

### 方法与路径

`POST /api/groups/:group_id/models/discover`

### 权限/幂等/审计

- 仅管理员；不要求 `Idempotency-Key`，不写变更审计日志。
- 本接口只做读取已保存配置并发起上游模型发现，**不修改**分组的持久化模型；发现结果需由调用方决定是否通过 `PUT .../models` 保存。可重复调用，每次都会重新访问上游。

### 路径参数

| 参数 | 类型 | 约束 |
| --- | --- | --- |
| `group_id` | uint | 大于 0 的十进制整数；无效/0 返回 `400 BAD_REQUEST`（先于请求体解析） |

### 查询参数

不解析查询串；额外查询参数被忽略。

### 请求体解析

可选空 JSON 对象：无请求体（空或仅空白）、或恰好 `{}`；`null`、数组、非空对象/带字段对象、多个 JSON 值返回 `400 INVALID_JSON`；请求体超过 32 MiB 返回 `413 REQUEST_TOO_LARGE`。

### 响应字段

`data` 为 `ModelDiscoveryResult`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `models` | array | 模型候选数组 |

`models[]` 为 `ModelCandidate`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `id` | string | 模型 ID（已去空白、去重；隐藏 Codex 内置 `gpt-live-1-codex`） |
| `name` | string | 显示名称；上游/目录缺失时回退为 `id` |
| `sources` | []string | 来源标记：实时上游发现为 `live`；命中目录的实时模型追加 `catalog`；仅目录存在的模型为 `catalog` |
| `pricing_status` | string | `configured` \| `pending`；按持久化价格行与目录自动价格匹配解析 |
| `pricing_source` | string \| null | 自动价格命中的来源名称/标识（如目录 Provider 名称）；无自动来源时为 `null` |

发现行为：

- 使用分组已保存的渠道、`params`、`overrides`（含 `header_rules` 等）、系统设置与分组代理配置；分组禁用也仍可发现。
- 仅使用 `status=active` 的凭据（禁用凭据忽略）；按凭据 ID 升序尝试，直到某个凭据完成模型列表发现。API Key 分组按渠道首选列表协议遍历凭据；订阅分组使用保存的订阅凭据并支持授权失败时刷新重试一次。
- 实时模型保持上游/分页返回顺序（规范化去空白、按首次出现去重）；随后按目录 Provider 匹配追加名称/来源；仅目录存在的模型按名称小写升序、`id` 升序追加。
- 发现不保存模型、不触发配置快照变更；不返回凭据、密钥或上游请求细节。

### 请求示例

```bash
curl -sS -X POST "http://127.0.0.1:3001/api/groups/13/models/discover" \
  -H "Authorization: Bearer $AUTH_KEY" \
  -H "Accept-Language: en-US" \
  -H "Content-Type: application/json" \
  -d '{}'
```

### 响应示例

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "models": [
      {
        "id": "gpt-4o",
        "name": "GPT-4o",
        "sources": [
          "live",
          "catalog"
        ],
        "pricing_status": "configured",
        "pricing_source": "OpenAI"
      },
      {
        "id": "gpt-4.1-mini",
        "name": "gpt-4.1-mini",
        "sources": [
          "live"
        ],
        "pricing_status": "pending",
        "pricing_source": null
      }
    ]
  }
}
```

### 错误与注意事项

- 分组不存在 → `404 NOT_FOUND`。
- 分组不存在 active 凭据（全部禁用或无凭据）→ `409 NO_ACTIVE_CREDENTIAL`。
- 请求体不合法 → `400 INVALID_JSON` / `413 REQUEST_TOO_LARGE`；无效路径 ID → `400 BAD_REQUEST`。
- 渠道无可用模型列表路由/协议不支持（`executeModelDiscovery` 的校验）→ `400 VALIDATION_FAILED`；所有候选凭据访问上游失败或返回非 2xx/无法解析 → `502 BAD_GATEWAY`。
- 订阅凭据前置失败可能返回 `409 CREDENTIAL_REAUTHORIZATION_REQUIRED` / `CREDENTIAL_AUTH_OUTCOME_UNKNOWN` / `BAD_GATEWAY` 等；本接口创建阶段相关的 staged credential 错误不适用（使用已保存凭据）。
- 不要求、不校验 `Idempotency-Key`；重复调用会向上游重复发起请求。

## DELETE /api/groups/:group_id

### 方法与路径

`DELETE /api/groups/:group_id`

### 权限/幂等/审计

- 仅管理员；不要求 `Idempotency-Key`。
- 非幂等语义：首次成功返回 200；再次删除同一分组返回 `404 NOT_FOUND`。
- 审计：`group_delete`、`resource_type=group`，定位符 `group:<id>`。

### 路径参数

| 参数 | 类型 | 约束 |
| --- | --- | --- |
| `group_id` | uint | 大于 0 的十进制整数；无效/0 返回 `400 BAD_REQUEST` |

### 查询参数

不解析查询串；额外查询参数被忽略。

### 请求体解析

不解析请求体（即使提供请求体也不会校验）。

### 响应字段

成功返回 HTTP 200，`data` 为 `nil` 并在响应 JSON 中省略：

```json
{
  "code": 0,
  "message": "Success"
}
```

### 引用检查与副作用

- 删除前检查所有访问密钥的 `filters.groups` 是否显式包含该分组 ID（不区分访问密钥 `active`/`disabled`；未限制分组即 `groups` 为空不算引用）。存在引用时返回 `409 GROUP_IN_USE`，`data` 为：
  - `access_keys`: 数组，元素 `{ "id": uint, "name": string }`，按访问密钥 ID 升序；只暴露 ID 与名称，不暴露密钥值、哈希、状态或过滤器。
- 检查通过后在同一事务内删除分组（凭据由外键级联删除），提交后从运行时注册表移除该分组、淘汰相关凭据运行时并发布新配置快照；若分组拥有任意模型，触发目录同步。
- 若持久化访问密钥过滤器损坏无法解码，返回 `500 INTERNAL_SERVER_ERROR`，不删除；编译/发布失败保持数据库与运行时状态不变（回滚或已提交运行时恢复错误）。

### 请求示例

```bash
curl -sS -X DELETE "http://127.0.0.1:3001/api/groups/12" \
  -H "Authorization: Bearer $AUTH_KEY" \
  -H "Accept-Language: en-US"
```

### 响应示例

```json
{
  "code": 0,
  "message": "Success"
}
```

被访问密钥引用时的错误示例：

```json
{
  "code": "GROUP_IN_USE",
  "message": "The group is still referenced by access keys",
  "data": {
    "access_keys": [
      {
        "id": 3,
        "name": "shared-client"
      }
    ]
  }
}
```

### 错误与注意事项

- 分组不存在 → `404 NOT_FOUND`；无效路径 ID → `400 BAD_REQUEST`。
- 被显式引用 → `409 GROUP_IN_USE`；需要先修改/删除相应访问密钥的分组过滤器。
- 删除不可恢复：分组及其凭据记录、运行时注册表项、快照中的分组目录都会被移除。没有软删除或撤销接口。
- 若此前存在未完成的已提交控制操作，可能返回 `503 CONTROL_RECOVERY_PENDING`。

## PUT /api/groups/:group_id（已退役）

### 方法与路径

`PUT /api/groups/:group_id`

### 权限/幂等/审计

- 路由已注册在控制面模块中，路由名 `control.groups.retired-update`，但其 handler 直接复用 `controlRouteNotFound`，**固定返回 `404 ROUTE_NOT_FOUND`**。
- 该路径仍要求管理员鉴权：未认证请求先返回 `401 UNAUTHORIZED`；认证通过后总是返回 `404 ROUTE_NOT_FOUND`。它不会返回 `405 METHOD_NOT_ALLOWED`，也不会解析路径 ID 或请求体。
- 不写变更审计日志；不要求 `Idempotency-Key`。

### 路径参数

| 参数 | 类型 | 约束 |
| --- | --- | --- |
| `group_id` | string | 不解析、不校验；任意值均走到固定的 404 响应 |

### 查询参数

不解析查询串；额外查询参数被忽略。

### 请求体解析

不解析请求体；任意请求体均不影响 404 结果。

### 响应字段

错误响应 `ErrorResponse`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `code` | string | 固定 `"ROUTE_NOT_FOUND"` |
| `message` | string | 本地化消息；`en-US` 为 `"Route not found"`，`zh-CN` 为 `"路由不存在"` |
| `data` | 任意 | 无，省略 |

### 请求示例

```bash
curl -sS -X PUT "http://127.0.0.1:3001/api/groups/12" \
  -H "Authorization: Bearer $AUTH_KEY" \
  -H "Accept-Language: en-US" \
  -H "Content-Type: application/json" \
  -d '{
    "name": "retired-update"
  }'
```

### 响应示例

```json
{
  "code": "ROUTE_NOT_FOUND",
  "message": "Route not found"
}
```

### 错误与注意事项

- 该路由固定返回 `404 ROUTE_NOT_FOUND`，不是 `405 METHOD_NOT_ALLOWED`；这是路由表仍注册但 handler 显式 not-found 的结果。
- 原“整包更新分组”能力已拆分，请改用：
  - `PUT /api/groups/:group_id/settings`：更新 `priority`、`price_multiplier`、`name`、`params`、`validation_protocol`、`validation_model`、`enabled`、`weight_manual`、`overrides`、`proxy`；
  - `PUT /api/groups/:group_id/channel`：切换分组渠道并迁移参数；
  - `PUT /api/groups/:group_id/models`：整体替换模型列表。
- 未认证访问该路径返回 `401 UNAUTHORIZED`，而非 404。

## 源文件参考

- 路由与统一错误：`internal/control/http_routes.go`（`control.groups.*`、`control.group-models.discover`、`controlRouteNotFound`、`controlMethodNotAllowed`）
- 鉴权/权限/主体：`internal/control/auth.go`（`authenticate`、`principalCanAccessControlRoute`、`accessKeyControlRoutes`）
- 严格解析与 ID/幂等头/错误映射：`internal/control/server.go`（`bindStrictJSON`、`bindOptionalEmptyJSONObject`、`groupID`、`requiredIdempotencyKey`、`writeServiceErrorResponse`、`serviceErrorMessageID`）、`internal/control/strict_json.go`
- 分组列表：`internal/control/group_collection.go`、`group_collection_query.go`、`group_collection_http.go`
- 分组选项：`internal/control/group_options.go`
- 分组摘要与生效配置解析：`internal/control/group_detail.go`、`internal/state/runtime_settings.go`
- 分组创建与写入：`internal/control/group_create.go`、`group_write.go`、`group_idempotency.go`、`idempotency_digest.go`、`idempotency_operation.go`、`operation_recovery.go`
- 分组设置/切换渠道/模型/删除：`internal/control/group_settings.go`、`group_channel.go`、`group_models.go`、`group_delete.go`、`group_update.go`、`price_multiplier.go`、`proxy_config.go`
- 模型发现：`internal/control/discover_group.go`、`discover_executor.go`、`discover_subscription.go`、`model_candidate.go`、`pricing_status.go`
- 审计：`internal/control/mutation_audit.go`
- 错误与响应：`internal/platform/errors/errors.go`、`internal/platform/response/response.go`
- 代理与价格契约：`internal/outboundproxy/proxy.go`、`internal/state/loader/proxy_catalog.go`、`internal/pricing/price_multiplier.go`、`internal/state/snapshot.go`
- 渠道定义与参数/凭据校验：`internal/channel/channel.go`、`internal/channel/modules/*.go`、`internal/channel/spec/definition.go`
- 测试覆盖（行为核对）：`internal/control/group_collection_*_test.go`、`group_detail_test.go`、`group_settings_test.go`、`group_channel_test.go`、`group_models_test.go`、`group_delete_test.go`、`group_options_test.go`、`channel_group_foundation_test.go`、`group_idempotency_phase1_test.go`、`server_test.go`、`server_phase1_test.go`、`group_detail_ledger_routes_test.go`、`mutation_audit_routes_test.go`

# 渠道、模型、模型价格与出站代理 API

本文档覆盖 `internal/control/http_routes.go` 中与以下主题相关的全部控制面路由：

- 渠道目录与模型集合：`/api/channels`、`/api/models`、`/api/models/client-catalog*`、`/api/models/profile`、`/api/models/discover`
- 模型价格：`/api/model-prices*`
- 托管出站代理：`/api/proxies*`

内容以当前仓库源码中的路由表、DTO、handler、服务实现与契约测试为准。通用鉴权、响应包裹、错误码、严格 JSON/查询解析、分页、时间与金额约定可同时参考 [common.md](common.md)（若尚未提供，以本文“通用约定”与服务端源码为准）。

> 示例中的 `$AUTH_KEY`、`$ACCESS_KEY`、`sk-gl-...`、上游地址、模型名、代理地址、ID 与时间戳均为占位符或合成数据，不包含真实凭据。
>
> 响应 `message` 由 `Accept-Language` 本地化；以下 JSON 示例按英文文案展示（如 `"Success"`）。

## 通用约定

### 鉴权与权限

- 所有路由在 `/api` 前缀下，由 `Server.authenticate()` 校验 `Authorization: Bearer <token>`。
- 管理员密钥（`AUTH_KEY` 或 `${DATA_DIR}/auth.key`）可访问本文档全部路由。
- AccessKey 在控制面仅允许访问以下只读 GET 路由：`/api/auth/session`、`/api/home`、`/api/home/statistics`、`/api/models`、`/api/usage`、`/api/logs`、`/api/logs/:request_id`。
  - 因此本文档中 **`GET /api/models` 支持 AccessKey 只读访问（自动按密钥作用域过滤）**；其余路由（包括 `/api/channels`、客户端目录/profile、模型价格、代理全部路由）使用 AccessKey 调用返回 `403 FORBIDDEN`。
- 缺失/无效密钥返回 `401 UNAUTHORIZED`；同一来源连续认证失败可能返回 `429 AUTH_LOCKED`（带 `Retry-After` 与 `data.retry_after_seconds`）。
- AccessKey 成功访问时响应默认带 `Cache-Control: no-store`。

### 响应包裹与错误

成功响应：

```json
{
  "code": 0,
  "message": "Success",
  "data": {}
}
```

错误响应（`code` 为字符串错误码，`message` 本地化）：

```json
{
  "code": "VALIDATION_FAILED",
  "message": "Input validation failed"
}
```

`data` 仅在错误或部分成功响应携带扩展信息时出现。当服务端传 `nil` 数据时，因 `SuccessResponse.Data` 带 `omitempty`，响应中省略 `data` 字段（例如删除、批量启停）。

常见错误码：

| HTTP | `code` | 含义 |
| --- | --- | --- |
| 400 | `BAD_REQUEST` | 路径/查询/ID/JSON 结构不符合格式要求 |
| 400 | `INVALID_JSON` | 严格 JSON 解析失败（格式错误、未知字段、重复字段、尾随值等） |
| 400 | `VALIDATION_FAILED` | 字段值语义校验失败 |
| 401 | `UNAUTHORIZED` | 未认证或凭据无效 |
| 403 | `FORBIDDEN` | AccessKey 访问了未授权路由 |
| 404 | `NOT_FOUND` | 资源不存在（模型价格相关操作文案为 `model_price.not_found`） |
| 409 | `DUPLICATE_RESOURCE` | 代理规范化连接指纹重复 |
| 409 | `MODEL_PRICE_UNPRICED_CONFIRMATION_REQUIRED` | 清空全部价格需要确认；`data` 为 `{ "id": <price_id> }` |
| 409 | `MODEL_PRICE_REFERENCED` | 价格仍被分组/模型引用；`data` 为 `{ "id", "reference_count", "reference_group_count" }` |
| 409 | `MODEL_PRICE_AUTOMATIC_DELETE_FORBIDDEN` | 自动价格不可手动删除；`data` 为 `{ "id": <price_id> }` |
| 409 | `MODEL_PRICE_REFERENCE_CYCLE` | 价格引用形成环 |
| 409 | `MODEL_PRICE_SOURCE_REFERENCED` | 价格来源仍被其他价格引用；`data` 为 `{ "source", "dependents" }` |
| 409 | `MODEL_PRICE_SOURCE_UNAVAILABLE` | 链接来源不存在、未被分组使用或没有已配置价格 |
| 409 | `STAGED_CREDENTIAL_NOT_READY` / `STAGED_CREDENTIAL_MISMATCH` | 模型发现使用的订阅 Stage 不可用/不匹配 |
| 410 | `STAGED_CREDENTIAL_EXPIRED` | 模型发现使用的订阅 Stage 已过期 |
| 413 | `REQUEST_TOO_LARGE` | 请求体超过 `32 MiB` |
| 502 | `BAD_GATEWAY` | 模型发现或模型目录同步访问上游失败 |
| 500 | `INTERNAL_SERVER_ERROR` / `DATABASE_ERROR` | 内部一致性问题或数据库失败 |

### 严格 JSON 与查询解析

- 所有写接口使用 `bindStrictJSON`：
  - 请求体上限 `32 MiB`；超限返回 `413 REQUEST_TOO_LARGE`。
  - 必须是单个 JSON 对象；递归拒绝重复字段、未知字段与第二个 JSON 值。
  - 解析失败统一映射为 `400 INVALID_JSON`（超限除外）；自定义字段解析返回的 `ErrValidation` 映射为 `400 VALIDATION_FAILED`。
- 多数 GET 路由使用严格查询解析：只允许列出的键、每个键最多出现一次、非法值返回 `400 BAD_REQUEST` 或 `400 VALIDATION_FAILED`；对 `GET /api/channels`、`GET /api/models`、`GET /api/model-prices`，带空查询串的裸 `?`（`ForceQuery`）也会被拒绝。
- ID 路径参数通常要求规范十进制非负整数且为 JSON 安全整数范围（`<= 9007199254740991`），并且不能为 0；非规范形式（`01`、`+1`、`-1`、空串、超范围）返回 `400 BAD_REQUEST`。
- 写接口均**不要求** `Idempotency-Key`。`PUT` 为覆盖式语义；重复调用是否幂等取决于具体接口（批量/创建接口重复提交可能返回 `DUPLICATE_RESOURCE` 或重复创建结果）。
- 被 `auditMutation` 包裹的写路由会在控制面日志中输出一条 `event=mutation` JSON 日志，字段包括 `peer_ip`、`operation`、`resource_type`、`resource_locator`、`outcome`（`succeeded`/`rejected`/`blocked`/`incomplete`/`failed`）、`status_code`、`error_code`。审计日志不改变 HTTP 响应。

---

## A. 渠道与模型

### 共享结构：渠道描述符

`GET /api/channels` 的每个元素是 `ChannelListItem` = `channel.Descriptor` + `default_base_url`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `channel_id` | string | 稳定渠道 ID（小写字母/数字/下划线） |
| `name` | string | 渠道展示名 |
| `mark` | string | 渠道短标识 |
| `icon` | string | 前端图标资源名 |
| `search_terms` | string[] | 搜索关键词 |
| `description` | string | 描述 |
| `notices` | array | `[{ "id": string, "tone": "warning" }]` |
| `partner` | object / null | `{ "tier": "principal"\|"featured"\|"standard", "signup_url": string }` |
| `param_fields` | array | 渠道参数字段描述符 `FieldDescriptor[]` |
| `credential_fields` | array | 凭据字段描述符 `FieldDescriptor[]` |
| `connection` | object | `{ "type": "api_key"\|"subscription", "credential_input": string, "authorization_methods"?: string[] }` |
| `capabilities` | object | `{ "model_discovery": bool, "quota_observation": bool, "credential_actions": string[], "outbound_proxy": bool }` |
| `routes` | array | 路由描述符 `RouteDescriptor[]` |
| `client_protocols` | string[] | 支持的客户端协议（按数据面协议固定顺序） |
| `default_base_urls` | string[] | 渠道定义的默认地址列表 |
| `default_base_url` | string | 单个默认地址：优先取 `default_base_urls[0]`；否则若渠道解析出唯一默认地址则填该值，否则为 `""` |

`FieldDescriptor`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `key` | string | 字段键 |
| `label` | string | 展示标签 |
| `input_kind` | string | `text`、`url` 或 `secret` |
| `required` | bool | 是否必填 |
| `sensitive` | bool | 是否敏感（`input_kind=secret` 时为 true） |
| `default_value` | string / null | 非敏感默认值的规范化结果 |

`ConnectionDescriptor` 的 `authorization_methods` 仅在订阅渠道出现，取值为 `browser_oauth`、`device_oauth`、`oauth_file` 之一或组合。

`CapabilityDescriptor` 的 `credential_actions` 当前仅可能包含 `reset_credit`。

`RouteDescriptor`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `client_protocol` | string | 客户端协议 ID，例如 `openai-completions`、`openai-responses`、`anthropic`、`gemini` |
| `operation` | string | 执行操作，例如 `chat_completion`、`responses_create`、`list_models`、`probe` |
| `route_mode` | string | `native` 或 `converted` |
| `model_dependent` | bool | 路由模式是否依赖模型 |
| `possible_modes` | string[]，可选 | 模型相关路由可能出现的模式集合 |

### 1. `GET /api/channels`

#### 方法与路径

`GET /api/channels`

#### 权限 / 幂等 / 审计

- 仅管理员；只读，无幂等、无写审计。
- AccessKey 调用返回 `403 FORBIDDEN`。

#### 路径与查询参数

无路径参数。查询参数：

| 参数 | 类型 | 默认 | 约束 |
| --- | --- | --- | --- |
| `q` | string | 空 | 最多出现一次；仅允许 `q` 键；去除首尾空白后按 Unicode 码点数不超过 `200` |

未知键、重复 `q`、非法 URL 编码、`?` 空查询（`ForceQuery`）或 `q` 超过 200 个 rune 均返回 `400 BAD_REQUEST`。

`q` 非空时，对渠道 `channel_id`、`name`、`description` 与每个 `search_terms` 做**大小写不敏感子串**匹配；结果保持内置产品顺序。

#### 请求体解析

无请求体；handler 不读取 body。

#### 响应字段

`ChannelListResponse`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `items` | array | 匹配的 `ChannelListItem`（无结果时为 `[]`） |
| `total` | int | 等于 `len(items)` |

#### 示例请求

```bash
curl -sS "http://127.0.0.1:3001/api/channels?q=compatible" \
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
        "channel_id": "openai-compatible",
        "name": "OpenAI Compatible",
        "mark": "OC",
        "icon": "compatible",
        "search_terms": ["custom", "proxy", "gateway"],
        "description": "Custom OpenAI-compatible API",
        "notices": [],
        "partner": null,
        "param_fields": [
          {
            "key": "base_url",
            "label": "Base URL",
            "input_kind": "url",
            "required": true,
            "sensitive": false,
            "default_value": null
          }
        ],
        "credential_fields": [
          {
            "key": "api_key",
            "label": "API Key",
            "input_kind": "secret",
            "required": true,
            "sensitive": true,
            "default_value": null
          }
        ],
        "connection": {
          "type": "api_key",
          "credential_input": "batch_text"
        },
        "capabilities": {
          "model_discovery": true,
          "quota_observation": false,
          "credential_actions": [],
          "outbound_proxy": true
        },
        "routes": [
          {
            "client_protocol": "openai-completions",
            "operation": "chat_completion",
            "route_mode": "native",
            "model_dependent": false
          }
        ],
        "client_protocols": [
          "openai-completions",
          "openai-responses",
          "openai-images",
          "openai-embeddings",
          "openai-decisions",
          "rerank",
          "anthropic",
          "gemini"
        ],
        "default_base_urls": [],
        "default_base_url": ""
      }
    ],
    "total": 1
  }
}
```

> 示例中 `routes` 仅展示一条，实际响应会返回该渠道声明的全部路由。

#### 错误与注意事项

- 查询串只允许单个 `q`；携带任意其他参数（例如 `page=1`）返回 `400 BAD_REQUEST`。
- 响应仅暴露安全的渠道描述信息，不包含服务端固定密钥或未公开连接配置。

### 2. `GET /api/models`

#### 方法与路径

`GET /api/models`

#### 权限 / 幂等 / 审计

- 管理员可读取全量视图；AccessKey 仅可读取自身作用域视图（白名单只读路由）。
- 只读，无幂等、无写审计。

#### 路径与查询参数

无路径参数。查询参数严格解析，仅允许以下键且各出现一次：

| 参数 | 类型 | 默认 | 约束与语义 |
| --- | --- | --- | --- |
| `q` | string | 空 | 去除首尾空白后按 rune 数 `<= 200`；大小写不敏感匹配 `client_model`、上游 `model_id`、`price.channel_id`、目录引用的模型名/provider ID/provider 名、`route_groups[].name` |
| `group_status` | string | `enabled` | `enabled` 或 `all`；`enabled` 仅包含启用分组，`all` 包含启用与停用分组 |
| `pricing_status` | string | `all` | `pending`、`configured`、`all` |
| `pricing_method` | string | `all` | `all`、`automatic`、`manual`、`linked`；映射见下 |
| `page` | integer | `1` | 规范十进制、`1..9007199254740991` |
| `page_size` | integer | `20` | 规范十进制、`1..100` |

未知键、重复键、非法枚举、非法 page/page_size、`q` 超长返回 `400 BAD_REQUEST`；裸 `?`（`ForceQuery`）同样返回 `400 BAD_REQUEST`。

`pricing_method` 过滤规则：

- `automatic`：价格 `method` 为空（自动未配置）或 `"auto_sync"`
- `manual`：`"user_set"` 或 `"user_marked_unpriced"`
- `linked`：`"model_reference"`
- `all`：不过滤

AccessKey 调用时的额外强制规则：

- 服务端强制 `group_status=enabled`（即使请求传 `group_status=all` 也会被覆盖）。
- 只保留密钥处于 `active` 且通过分组过滤、协议过滤的启用分组；每个分组的 `client_protocols` 与模型列表按密钥 `filters` 再过滤；过滤后无协议或无模型的分组被丢弃。
- 上游价格仅保留被可见引用使用的价格；`source_price_id` 被置空。
- `route_groups` 与 `affected_groups` 始终返回 `[]`；分组 `params` 投影为 `{}`，不暴露连接信息。
- 可见模型集合为空时返回正常 200 与空 `items`。

#### 请求体解析

无请求体；handler 不读取 body。

#### 响应字段

`ProjectModelListResponse`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `summary` | object | 汇总（在定价状态/方式过滤、搜索与分页之前计算；不受 `q`/`pricing_status`/`pricing_method`/分页影响，受 `group_status` 与 AccessKey 可见范围影响） |
| `catalog` | object | 模型目录同步状态 |
| `items` | array | 当前页 `ProjectModelDTO`，按 `client_model` 升序 |
| `pagination` | object | 分页信息 |

`summary`（`ProjectModelSummaryDTO`）：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `client_model_count` | int | 客户端模型名去重数量 |
| `upstream_model_count` | int | 各客户端模型下上游模型关系数 |
| `price_count` | int | 被可见关系引用的不同价格行数量 |
| `pending_price_count` | int | 上述价格中 `pricing_status=pending` 的数量 |
| `unreferenced_price_count` | int | 所有价格行中 `referenced=false` 的数量 |

`catalog`（`ProjectModelCatalogStatusDTO`）：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `available` | bool | 当前是否存在已加载的目录快照 |
| `checked_at_ms` | int64 | 最近检查时间毫秒；未同步时为 `0` |
| `successful_fetch_at_ms` | int64 | 最近成功拉取时间毫秒；未成功时为 `0` |
| `error_code` | string | 最近同步错误码；无错误时 `""` |

`items[]`（`ProjectModelDTO`）：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `client_model` | string | 客户端模型名（分组模型 `alias` 非空时取 alias，否则取 `id`） |
| `has_overrides` | bool | 该模型名是否存在非空的 profile 元数据覆盖（目录选择/排序字段不计入） |
| `protocols` | string[] | 可见分组支持的客户端协议并集，按数据面协议固定顺序 |
| `upstream_models` | array | `ProjectUpstreamModelDTO[]`，按 `model_id` 再按 `price.channel_id` 升序 |

`upstream_models[]`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `model_id` | string | 上游模型 ID |
| `alias_applied` | bool | 分组模型是否设置了非空 alias |
| `price` | object | `ModelPriceDTO`（字段见“共享结构：价格 DTO”） |
| `route_groups` | array | 实际路由到该上游模型的可见分组 `ProjectModelGroupDTO[]`；AccessKey 调用时恒为 `[]` |
| `affected_groups` | array | 通过同一 `(channel_id, model_id)` 价格身份共享同一价格的所有分组（包括不直接包含该模型的组）；AccessKey 调用时恒为 `[]` |
| `catalog_reference` | object / null | 目录引用信息 `ProjectModelCatalogReferenceDTO` |

`ProjectModelGroupDTO`：`id`（uint）、`name`（string）、`channel_id`（string）、`params`（object，规范化渠道参数；AccessKey 为 `{}`）、`enabled`（bool）、`client_protocols`（string[]）。`route_groups` 按 `name`、`id` 升序；`affected_groups` 同样。

`catalog_reference`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `source` | string | `actual_provider`（价格匹配来源为 `channel_catalog_provider`）或 `reference_provider` |
| `provider_id` | string | 目录 provider ID |
| `provider_name` | string | provider 展示名（为空时回退 provider ID） |
| `model` | object | `ProjectModelCatalogDTO`：`id`、`name`、`description`、`family`、`capabilities{attachment,reasoning,tool_call,structured_output,temperature}`（均为可空 bool）、`modalities{input[],output[]}`、`limits{context,input,output}`（可空 int64）、`knowledge`、`release_date`、`last_updated`、`open_weights`（可空 bool）、`status` |

`pagination`（`ProjectModelPaginationDTO`）：`page`、`page_size`、`total_items`、`total_pages`（`total_items=0` 时为 `0`，否则 `ceil(total_items/page_size)`）。

#### 示例请求

```bash
curl -sS "http://127.0.0.1:3001/api/models?q=gpt-5&group_status=enabled&pricing_status=configured&pricing_method=automatic&page=1&page_size=20" \
  -H "Authorization: Bearer $AUTH_KEY"
```

#### 示例响应

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "summary": {
      "client_model_count": 1,
      "upstream_model_count": 1,
      "price_count": 1,
      "pending_price_count": 0,
      "unreferenced_price_count": 2
    },
    "catalog": {
      "available": true,
      "checked_at_ms": 1760000000000,
      "successful_fetch_at_ms": 1760000000000,
      "error_code": ""
    },
    "items": [
      {
        "client_model": "gpt-5",
        "has_overrides": false,
        "protocols": ["openai-completions", "openai-responses"],
        "upstream_models": [
          {
            "model_id": "gpt-5",
            "alias_applied": false,
            "price": {
              "id": 12,
              "channel_id": "openai",
              "channel_name": "OpenAI",
              "channel_mark": "OA",
              "channel_icon": "openai",
              "model_id": "gpt-5",
              "prices": {
                "input": "1.25",
                "output": "10",
                "cache_read": "0.125",
                "cache_write": null
              },
              "mode_schedules": {},
              "pricing_status": "configured",
              "method": "auto_sync",
              "matched_provider_id": "openai",
              "match_source": "channel_catalog_provider",
              "referenced": true,
              "reference_count": 1,
              "reference_group_count": 1,
              "context_tiers": [],
              "updated_at_ms": 1760000000000,
              "can_reset": false,
              "can_delete": false
            },
            "route_groups": [
              {
                "id": 7,
                "name": "primary",
                "channel_id": "openai",
                "params": {},
                "enabled": true,
                "client_protocols": ["openai-completions", "openai-responses"]
              }
            ],
            "affected_groups": [
              {
                "id": 7,
                "name": "primary",
                "channel_id": "openai",
                "params": {},
                "enabled": true,
                "client_protocols": ["openai-completions", "openai-responses"]
              }
            ],
            "catalog_reference": {
              "source": "actual_provider",
              "provider_id": "openai",
              "provider_name": "OpenAI",
              "model": {
                "id": "gpt-5",
                "name": "GPT-5",
                "description": "Example model",
                "family": "gpt",
                "capabilities": {
                  "attachment": true,
                  "reasoning": true,
                  "tool_call": true,
                  "structured_output": true,
                  "temperature": false
                },
                "modalities": {
                  "input": ["text", "image"],
                  "output": ["text"]
                },
                "limits": {
                  "context": 400000,
                  "input": 272000,
                  "output": 128000
                },
                "knowledge": "2025-01",
                "release_date": "2025-08-07",
                "last_updated": "2025-08-07",
                "open_weights": false,
                "status": "available"
              }
            }
          }
        ]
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

- 内置的 Codex Live 虚拟模型 `gpt-live-1-codex` 不会出现在模型列表中；Codex 渠道客户端协议列表也不包含 `codex-live`。
- 模型列表由当前分组模型与持久化价格行关联生成；若内部一致性缺失（引用价格不存在、重复价格身份等）返回 `500 INTERNAL_SERVER_ERROR`。
- AccessKey 作用域下，即使原始价格被引用，也仅返回可见范围内的关系；`affected_groups`/`route_groups` 不泄漏分组信息。

### 3. `GET /api/models/client-catalog`

#### 方法与路径

`GET /api/models/client-catalog`

#### 权限 / 幂等 / 审计

- 仅管理员；只读，无幂等、无写审计。

#### 路径与查询参数

无路径参数、无查询参数（handler 不读取查询串）。

#### 请求体解析

无请求体。

#### 响应字段

`ClientCatalogDTO`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `models` | array | 全部候选客户端模型的 `ClientModelProfileDTO[]` |
| `selected` | string[] | 当前目录启用的模型列表（按目录排序：手动 `catalog_order` 优先，其余按动态版本号降序与名称排序） |
| `defaults` | string[] | 无覆盖时按默认规则选中的模型列表（`gpt-*` 且非 `gpt-image*`），排序同目录规则 |
| `budget` | object | Codex 自定义目录响应体预算估算结果 |
| `client_version` | string | 客户端模型目录契约版本（当前为 `0.179.0`） |

`ClientModelProfileDTO`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `client_model` | string | 客户端模型名 |
| `automatic` | object | 内置模板解析出的自动 profile |
| `overrides` | object | 当前持久化的元数据覆盖（响应中会包含 `{}`；不会强制携带空字段） |
| `effective` | object | `automatic` 应用 `overrides` 后的有效 profile |
| `has_overrides` | bool | `overrides` 是否非空 |

Profile 形状（`automatic` / `effective`）：

| 字段 | 类型 |
| --- | --- |
| `display_name` | string |
| `description` | string |
| `context_window` | int64 / null |
| `auto_compact_token_limit` | int64 / null |
| `supported_reasoning_levels` | string[] |
| `default_reasoning_level` | string |
| `input_modalities` | string[] |
| `service_tiers` | string[] |

`overrides` 是 `catalog.ClientModelOverrides`，各字段均为可选：`catalog_enabled`（bool）、`catalog_order`（int64）、`display_name`（string）、`description`（string）、`context_window`（int64）、`auto_compact_token_limit`（int64）、`supported_reasoning_levels`（string[]）、`default_reasoning_level`（string）、`input_modalities`（string[]）、`service_tiers`（string[]）。本接口返回的 `overrides` 已剥离目录选择/排序字段（`catalog_enabled`、`catalog_order`）。

`budget`（`clientcatalog.Result`）：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `limit_bytes` | int64 | 字节上限，固定 `1048576`（1 MiB） |
| `response_bytes` | int64 | 实际构造出的目录 JSON 字节数 |
| `selected_bytes` | int64 | 所有选中模型完整序列化后的预算字节（用于展示） |
| `included_count` | int | 实际装入响应的模型数 |
| `entries` | array | `[{ "client_model": string, "bytes": int64, "included": bool }]` |

#### 示例请求

```bash
curl -sS "http://127.0.0.1:3001/api/models/client-catalog" \
  -H "Authorization: Bearer $AUTH_KEY"
```

#### 示例响应

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "models": [
      {
        "client_model": "gpt-5",
        "automatic": {
          "display_name": "GPT-5",
          "description": "Example model",
          "context_window": 400000,
          "auto_compact_token_limit": 272000,
          "supported_reasoning_levels": ["low", "medium", "high"],
          "default_reasoning_level": "medium",
          "input_modalities": ["text", "image"],
          "service_tiers": ["priority"]
        },
        "overrides": {},
        "effective": {
          "display_name": "GPT-5",
          "description": "Example model",
          "context_window": 400000,
          "auto_compact_token_limit": 272000,
          "supported_reasoning_levels": ["low", "medium", "high"],
          "default_reasoning_level": "medium",
          "input_modalities": ["text", "image"],
          "service_tiers": ["priority"]
        },
        "has_overrides": false
      }
    ],
    "selected": ["gpt-5"],
    "defaults": ["gpt-5"],
    "budget": {
      "limit_bytes": 1048576,
      "response_bytes": 512,
      "selected_bytes": 510,
      "included_count": 1,
      "entries": [
        {
          "client_model": "gpt-5",
          "bytes": 508,
          "included": true
        }
      ]
    },
    "client_version": "0.179.0"
  }
}
```

#### 错误与注意事项

- 候选模型集合仅包含可通过 `openai-responses` 的 `responses_create` 调用的非空外部模型名（排除 `no model` 路由键），并包含已启用 auto model 的 fallback preset 模型；当前实现以空 AccessKey 过滤条件计算，供管理员配置使用。
- `budget` 按真实 JSON 字节计算，模型条目可能因 1 MiB 上限被截断（`included=false` 以及后续模型均不装入）。

### 4. `POST /api/models/client-catalog/preview`

#### 方法与路径

`POST /api/models/client-catalog/preview`

#### 权限 / 幂等 / 审计

- 仅管理员；只读预览（不落库、不发布快照），无幂等、无审计。

#### 路径与查询参数

无路径参数、无查询参数。

#### 请求体解析

严格 JSON，结构 `ClientCatalogRequest`：

| 字段 | 类型 | 默认 | 约束 |
| --- | --- | --- | --- |
| `known_models` | string[] | 省略 | 提供时必须是当前候选模型集合的**完整副本**（数量相等、无重复、均存在），否则视为草稿过期并返回 `400 VALIDATION_FAILED` |
| `models` | string[] | 省略 | 提供时表示目录选择与顺序；元素必须是候选模型且无重复；顺序决定 `catalog_order`（从 0 开始），未列出的模型被设为 `catalog_enabled=false` |
| `reset_directory` | bool | `false` | 为 `true` 时重置目录选择/排序；不能同时提供非空 `models` |
| `profiles` | array | 省略 | `ClientModelProfileUpdateRequest[]`，每项 `{ "client_model": string, "overrides": object }`；`client_model` 无重复且必须为候选模型；`overrides` 必填且不能包含 `catalog_enabled`/`catalog_order` |

校验规则：

- 至少提供 `reset_directory=true`、`models`（非 null 数组）、非空 `profiles` 或 `known_models` 之一；空对象 `{}` 返回 `400 VALIDATION_FAILED`。
- `reset_directory=true` 与 `models` 非空数组同时提供返回 `400 VALIDATION_FAILED`。
- `profiles[].overrides` 需满足 `ClientModelOverrides.Validate()`；同时验证解析后的有效推理等级/默认等级与写入值一致，旧式仅选工作模式的配置不允许新写入。
- `profiles` 仅更新元数据覆盖；草稿中保留该模型已有的目录 `catalog_enabled`/`catalog_order`。`reset_directory=true` 时清除所有目录覆盖但保留元数据，随后可叠加 `profiles` 元数据。

#### 响应字段

与 `GET /api/models/client-catalog` 相同的 `ClientCatalogDTO`，基于内存草稿计算，不修改数据库和运行时快照。

#### 示例请求

```bash
curl -sS -X POST "http://127.0.0.1:3001/api/models/client-catalog/preview" \
  -H "Authorization: Bearer $AUTH_KEY" \
  -H "Content-Type: application/json" \
  -d '{"known_models":["gpt-6","gpt-5"],"models":["gpt-5"],"profiles":[{"client_model":"gpt-5","overrides":{"context_window":64000,"display_name":"GPT-5 (client)"}}]}'
```

请求体：

```json
{
  "known_models": ["gpt-6", "gpt-5"],
  "models": ["gpt-5"],
  "profiles": [
    {
      "client_model": "gpt-5",
      "overrides": {
        "context_window": 64000,
        "display_name": "GPT-5 (client)"
      }
    }
  ]
}
```

#### 示例响应

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "models": [
      {
        "client_model": "gpt-5",
        "automatic": {
          "display_name": "GPT-5",
          "description": "Example model",
          "context_window": 400000,
          "auto_compact_token_limit": 272000,
          "supported_reasoning_levels": ["low", "medium", "high"],
          "default_reasoning_level": "medium",
          "input_modalities": ["text", "image"],
          "service_tiers": ["priority"]
        },
        "overrides": {
          "display_name": "GPT-5 (client)",
          "context_window": 64000
        },
        "effective": {
          "display_name": "GPT-5 (client)",
          "description": "Example model",
          "context_window": 64000,
          "auto_compact_token_limit": 272000,
          "supported_reasoning_levels": ["low", "medium", "high"],
          "default_reasoning_level": "medium",
          "input_modalities": ["text", "image"],
          "service_tiers": ["priority"]
        },
        "has_overrides": true
      }
    ],
    "selected": ["gpt-5"],
    "defaults": ["gpt-5"],
    "budget": {
      "limit_bytes": 1048576,
      "response_bytes": 512,
      "selected_bytes": 510,
      "included_count": 1,
      "entries": [
        {
          "client_model": "gpt-5",
          "bytes": 508,
          "included": true
        }
      ]
    },
    "client_version": "0.179.0"
  }
}
```

#### 错误与注意事项

- `known_models` 用于并发编辑防护：若候选模型集合在用户编辑期间变化，携带旧 `known_models` 的草稿会被整体拒绝。
- 严格 JSON 拒绝未知字段与重复字段；请求上限 32 MiB。

### 5. `PUT /api/models/client-catalog`

#### 方法与路径

`PUT /api/models/client-catalog`

#### 权限 / 幂等 / 审计

- 仅管理员；写操作，不要求 `Idempotency-Key`；审计 `operation=client_catalog_update`、`resource_type=client_catalog`、`resource_locator=client-catalog`。

#### 路径与查询参数

无路径参数；不解析查询串。

#### 请求体解析

与 `POST /api/models/client-catalog/preview` 完全相同的 `ClientCatalogRequest` 解析与校验规则（严格 JSON）。

#### 响应字段

返回保存后重新读取配置编译出的 `ClientCatalogDTO`（结构同 `GET /api/models/client-catalog`）。

#### 示例请求

```bash
curl -sS -X PUT "http://127.0.0.1:3001/api/models/client-catalog" \
  -H "Authorization: Bearer $AUTH_KEY" \
  -H "Content-Type: application/json" \
  -d '{"known_models":["gpt-6","gpt-5"],"models":["gpt-5","gpt-6"]}'
```

请求体：

```json
{
  "known_models": ["gpt-6", "gpt-5"],
  "models": ["gpt-5", "gpt-6"]
}
```

#### 示例响应

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "models": [],
    "selected": ["gpt-5", "gpt-6"],
    "defaults": ["gpt-6", "gpt-5"],
    "budget": {
      "limit_bytes": 1048576,
      "response_bytes": 12,
      "selected_bytes": 1024,
      "included_count": 0,
      "entries": []
    },
    "client_version": "0.179.0"
  }
}
```

> 示例中为突出 `selected`/`defaults`，将 `models`/`budget.entries` 简化为空数组；实际每个候选模型都会出现在 `models` 与 `budget.entries` 中。

#### 错误与注意事项

- 保存在一个配置事务内原子写入所有变化：任一 profile 校验失败或写入失败会整体回滚并返回 `500 INTERNAL_SERVER_ERROR`（错误响应不暴露底层细节）。
- 只有与当前值不同的模型覆盖会被写入；清空元数据会删除对应持久化覆盖行。
- `reset_directory` 仅重置目录选择/排序，不影响 profile 元数据。
- 保存后若快照发布失败，服务会回读已提交数据库状态进行恢复并返回 `500`。

### 6. `GET /api/models/profile`

#### 方法与路径

`GET /api/models/profile?model=<client_model>`

#### 权限 / 幂等 / 审计

- 仅管理员；只读，无幂等、无审计。

#### 路径与查询参数

无路径参数。查询参数严格解析：

| 参数 | 类型 | 默认 | 约束 |
| --- | --- | --- | --- |
| `model` | string | 无（必填） | 必须且只能出现一次；仅允许该键；非空、合法 UTF-8、首尾无空白 |

缺少 `model`、重复 `model`、附带其他参数、`?` 空查询或空白模型名返回 `400 BAD_REQUEST`。

#### 请求体解析

无请求体。

#### 响应字段

`ClientModelProfileDTO`：`client_model`、`automatic`、`overrides`、`effective`、`has_overrides`（字段含义见上文“ClientModelProfileDTO”）。

模型必须出现在任意分组的模型列表中（包括停用分组；`alias` 优先作为 `client_model`），否则返回 `404 NOT_FOUND`。

#### 示例请求

```bash
curl -sS "http://127.0.0.1:3001/api/models/profile?model=gpt-5" \
  -H "Authorization: Bearer $AUTH_KEY"
```

#### 示例响应

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "client_model": "gpt-5",
    "automatic": {
      "display_name": "GPT-5",
      "description": "Example model",
      "context_window": 400000,
      "auto_compact_token_limit": 272000,
      "supported_reasoning_levels": ["low", "medium", "high"],
      "default_reasoning_level": "medium",
      "input_modalities": ["text", "image"],
      "service_tiers": ["priority"]
    },
    "overrides": {},
    "effective": {
      "display_name": "GPT-5",
      "description": "Example model",
      "context_window": 400000,
      "auto_compact_token_limit": 272000,
      "supported_reasoning_levels": ["low", "medium", "high"],
      "default_reasoning_level": "medium",
      "input_modalities": ["text", "image"],
      "service_tiers": ["priority"]
    },
    "has_overrides": false
  }
}
```

#### 错误与注意事项

- 未在任意分组配置的模型名返回 `404 NOT_FOUND`。
- `automatic` 始终来自内置模板（包含对未知模型的 fallback profile），不会因覆盖而改变。

### 7. `PUT /api/models/profile`

#### 方法与路径

`PUT /api/models/profile`

#### 权限 / 幂等 / 审计

- 仅管理员；写操作，不要求 `Idempotency-Key`；审计 `operation=client_model_profile_update`、`resource_type=client_model`、定位值为 `client-model:<hash>`（无法取得模型名时初始为 `client-model:unknown`）。

#### 路径与查询参数

无路径参数；不解析查询串。

#### 请求体解析

严格 JSON，`ClientModelProfileUpdateRequest`：

| 字段 | 类型 | 约束 |
| --- | --- | --- |
| `client_model` | string | 必填；非空、合法 UTF-8、无首尾空白；必须是已配置的客户端模型名，否则 `404 NOT_FOUND` |
| `overrides` | object | 必填且非 null；字段集合同 `ClientModelOverrides` 元数据字段 |

约束：

- `catalog_enabled` 与 `catalog_order` **禁止出现**（即使有效也返回 `400 VALIDATION_FAILED`）；目录选择/排序由 `/api/models/client-catalog` 管理。
- 各字段校验：
  - `display_name`：合法 UTF-8、非空白、字节数 `<= 512`
  - `description`：合法 UTF-8、字节数 `<= 4096`
  - `context_window`、`auto_compact_token_limit`：正整数且 `<= 9007199254740991`
  - `supported_reasoning_levels`：非空数组、无重复，取值仅 `none`/`minimal`/`low`/`medium`/`high`/`xhigh`/`max`/`ultra`/`persistent`
  - `default_reasoning_level`：取值必须在上述集合内；若同时提供 `supported_reasoning_levels`，必须包含在其中
  - `input_modalities`：无重复，取值仅 `text`/`image`/`audio`，且必须包含 `text`
  - `service_tiers`：无重复，取值仅 `priority`/`ultrafast`
- 若提供推理等级覆盖，解析后的有效等级/默认等级必须与提交值一致；否则返回 `400 VALIDATION_FAILED`。
- `overrides: {}` 表示清空该模型的元数据覆盖（删除持久化覆盖行），不影响目录选择/排序。
- 写入时保留该模型已有目录 `catalog_enabled`/`catalog_order`。

#### 响应字段

返回更新后的 `ClientModelProfileDTO`（结构同 `GET /api/models/profile`）。

#### 示例请求

```bash
curl -sS -X PUT "http://127.0.0.1:3001/api/models/profile" \
  -H "Authorization: Bearer $AUTH_KEY" \
  -H "Content-Type: application/json" \
  -d '{"client_model":"gpt-5","overrides":{"display_name":"GPT-5 (client)","context_window":64000,"supported_reasoning_levels":["low","high"],"input_modalities":["text"]}}'
```

请求体：

```json
{
  "client_model": "gpt-5",
  "overrides": {
    "display_name": "GPT-5 (client)",
    "context_window": 64000,
    "supported_reasoning_levels": ["low", "high"],
    "input_modalities": ["text"]
  }
}
```

#### 示例响应

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "client_model": "gpt-5",
    "automatic": {
      "display_name": "GPT-5",
      "description": "Example model",
      "context_window": 400000,
      "auto_compact_token_limit": 272000,
      "supported_reasoning_levels": ["low", "medium", "high"],
      "default_reasoning_level": "medium",
      "input_modalities": ["text", "image"],
      "service_tiers": ["priority"]
    },
    "overrides": {
      "display_name": "GPT-5 (client)",
      "context_window": 64000,
      "supported_reasoning_levels": ["low", "high"],
      "input_modalities": ["text"]
    },
    "effective": {
      "display_name": "GPT-5 (client)",
      "description": "Example model",
      "context_window": 64000,
      "auto_compact_token_limit": 272000,
      "supported_reasoning_levels": ["low", "high"],
      "default_reasoning_level": "low",
      "input_modalities": ["text"],
      "service_tiers": ["priority"]
    },
    "has_overrides": true
  }
}
```

#### 错误与注意事项

- 严格 JSON 拒绝未知字段；`overrides` 为 `null`/缺失返回 `400 VALIDATION_FAILED`。
- 成功写入后若快照发布失败，服务会恢复已提交覆盖并返回 `500`。

### 8. `POST /api/models/discover`

#### 方法与路径

`POST /api/models/discover`

#### 权限 / 幂等 / 审计

- 仅管理员；不要求 `Idempotency-Key`；不写审计（发现路由被明确排除在 mutation audit 之外），但会真实访问上游 `/models` 类接口。

#### 路径与查询参数

无路径参数、无查询参数。

#### 请求体解析

严格 JSON，`ModelDiscoveryRequest`：

| 字段 | 类型 | 约束 |
| --- | --- | --- |
| `channel_id` | string | 必填；必须是已注册渠道 ID |
| `connection_type` | string | 必填；必须精确等于渠道声明的连接类型（`api_key` 或 `subscription`），不匹配返回 `400 VALIDATION_FAILED` |
| `params` | object | 渠道参数 JSON（如 `base_url`）；按渠道参数 schema 严格校验（未知字段拒绝、必填检查、规范化） |
| `credentials` | string | `api_key` 渠道的凭据文本（支持多行，按渠道规则拆分/去重/校验）；`subscription` 渠道必须为空或空白 |
| `staged_credential_id` | string | `subscription` 渠道必填的 Stage ID；`api_key` 渠道必须为空或空白 |
| `proxy` | object / 省略 | 可选出站代理覆盖 `{ "mode": "direct"\|"custom", "url"?: string, "proxy_id"?: uint }`；仅渠道 `capabilities.outbound_proxy=true` 时允许；`inherit` 模式、禁用/不存在的 `proxy_id`、非法 URL 返回 `400 VALIDATION_FAILED` |

补充约束：

- API Key 渠道会规范化 `credentials` 并逐个候选凭据调用上游模型列表；空凭据或超过凭据行上限返回 `400 VALIDATION_FAILED`。
- 订阅渠道必须使用 ready 状态的 Stage，不接受明文 `credentials`；Stage 状态/过期/通道不匹配分别返回对应 `STAGED_CREDENTIAL_*` 错误（见错误码表）。
- 请求可携带的 `proxy.mode=custom` 与 `url` 需满足代理 URL 规则（见“出站代理”章节）；未提供 `proxy` 时继承全局/环境代理配置。

#### 响应字段

`ModelDiscoveryResult`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `models` | array | `ModelCandidate[]` |

`ModelCandidate`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `id` | string | 模型 ID |
| `name` | string | 展示名；上游目录匹配时取目录名，否则等于 `id` |
| `sources` | string[] | 来源集合：`["live"]`、`["live","catalog"]` 或 `["catalog"]` |
| `pricing_status` | string | `pending` 或 `configured`（结合已存储价格与目录自动价格解析） |
| `pricing_source` | string / null | 自动目录价格来源展示名；仅当 `pricing_status=configured` 且价格源自目录自动匹配时返回 |

结果合并规则：先按上游发现顺序返回 live 模型（去空白、去重），再追加目录 provider 中未被发现的模型（按名称不区分大小写、再按 ID 排序）。Codex 渠道会排除内置 `gpt-live-1-codex`。发现请求最多翻页 20 页、每页 1000、累计上限 20000 个上游模型。

#### 示例请求

```bash
curl -sS -X POST "http://127.0.0.1:3001/api/models/discover" \
  -H "Authorization: Bearer $AUTH_KEY" \
  -H "Content-Type: application/json" \
  -d '{"channel_id":"openai-compatible","connection_type":"api_key","params":{"base_url":"https://api.example.com/v1"},"credentials":"sk-upstream-example"}'
```

请求体：

```json
{
  "channel_id": "openai-compatible",
  "connection_type": "api_key",
  "params": {
    "base_url": "https://api.example.com/v1"
  },
  "credentials": "sk-upstream-example"
}
```

#### 示例响应

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "models": [
      {
        "id": "gpt-5",
        "name": "GPT-5",
        "sources": ["live", "catalog"],
        "pricing_status": "configured",
        "pricing_source": "OpenAI"
      },
      {
        "id": "custom-model",
        "name": "custom-model",
        "sources": ["live"],
        "pricing_status": "pending",
        "pricing_source": null
      }
    ]
  }
}
```

#### 错误与注意事项

- 无效草稿（未知渠道、参数非法、空凭据、错误连接类型、Stage/凭据混用、代理不支持/引用不存在等）在发起上游请求**之前**返回 `400 VALIDATION_FAILED`。
- 上游全部凭据失败、返回非 2xx、响应无法解析、分页异常或发现超时返回 `502 BAD_GATEWAY`；响应只包含安全错误语，不回显上游敏感内容。
- 订阅渠道 Stage 在上游返回 401 时会尝试强制刷新一次 Stage 凭据后重试；刷新结果不确定可能返回 `CREDENTIAL_AUTH_OUTCOME_UNKNOWN` 等订阅错误。
- 分组级模型发现 `POST /api/groups/:group_id/models/discover` 定义在 [groups.md](groups.md)，不在本文档展开。

---

## B. 模型价格

### 共享结构：价格 DTO

`ModelPriceDTO`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `id` | uint | 价格行 ID |
| `channel_id` | string | 渠道 ID（价格身份维度之一） |
| `channel_name` | string | 渠道展示名 |
| `channel_mark` | string | 渠道短标识 |
| `channel_icon` | string | 渠道图标 |
| `model_id` | string | 上游模型 ID（价格身份维度之一） |
| `prices` | object | `PriceSlotsDTO`：`{ "input", "output", "cache_read", "cache_write" }`，每个为金额字符串或 `null` |
| `mode_schedules` | object | 非标准模式价格表：`{ "<mode>": { "prices": PriceSlotsDTO, "context_tiers": ModelPriceContextTierDTO[] } }`；无模式时为 `{}` |
| `pricing_status` | string | `pending`（无任何已配置值且非手动）或 `configured` |
| `method` | string / null | `null`（自动未配置）、`auto_sync`（自动匹配到目录价格或自动行有值）、`user_set`、`user_marked_unpriced`、`model_reference`（链接来源） |
| `matched_provider_id` | string / null | 自动价格匹配到的目录 provider ID；仅自动、非链接且已配置时有值 |
| `match_source` | string / null | `channel_catalog_provider` 或 `provider_priority_fallback`；与 `matched_provider_id` 同时有值 |
| `referenced` | bool | 是否至少被一个分组的模型引用（`reference_count > 0`） |
| `reference_count` | int | 分组模型引用总数（同一分组多个 alias 也分别计数） |
| `reference_group_count` | int | 引用该价格的不同分组数 |
| `context_tiers` | array | `[{ "threshold_tokens": int64, "prices": PriceSlotsDTO }]`，按阈值升序 |
| `updated_at_ms` | int64 | 最近更新时间毫秒 |
| `can_reset` | bool | `row.IsManual || row.SourcePriceID != nil` |
| `can_delete` | bool | `(row.IsManual || row.SourcePriceID != nil) && reference_count == 0`（仅展示提示；服务端仍会检查下游链接引用） |
| `source_price_id` | uint，可选 | 链接模式下的直接来源价格 ID；仅链接行出现 |

价格金额是“每百万 token 的 USD”十进制字符串；服务端以 nanoUSD 存储，输出使用 `pricing.FormatUSD` 去掉多余尾零（例如 `"2.5"`、`"0.000000007"`）。输入金额字符串要求非负、非空、无首尾空白、仅十进制数字和最多 9 位小数（不接受科学计数法、正负号、数字类型 JSON）。

`pricing_status` 判定：`row.IsManual` 为 true → `configured`；或四个基础槽位、`context_tiers`、`mode_schedules` 任一存在值 → `configured`；否则 `pending`。因此手动“标记未定价”（全空且 `IsManual=true`）仍为 `configured`，`method=user_marked_unpriced`。

### 9. `GET /api/model-prices`

#### 方法与路径

`GET /api/model-prices`

#### 权限 / 幂等 / 审计

- 仅管理员；只读，无幂等、无审计。

#### 路径与查询参数

无路径参数。查询参数严格解析，仅允许以下键且各出现一次：

| 参数 | 类型 | 默认 | 约束与语义 |
| --- | --- | --- | --- |
| `usage` | string | `in_use` | `in_use`（仅 `referenced=true`）、`unreferenced`、`all` |
| `status` | string | `all` | `pending`、`configured`、`all` |
| `search` | string | 空 | 去除首尾空白后 rune 数 `<= 200`；大小写不敏感匹配 `model_id` 或 `channel_id` |
| `page` | integer | `1` | 规范十进制、`1..9007199254740991` |
| `page_size` | integer | `20` | 规范十进制、`1..100` |

未知键、重复键、非法枚举、超范围分页、超长搜索返回 `400 BAD_REQUEST`；裸 `?` 也返回 `400 BAD_REQUEST`。

#### 请求体解析

无请求体。

#### 响应字段

`ModelPriceListResponse`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `items` | array | 当前页 `ModelPriceDTO[]` |
| `pagination` | object | `{ "page", "page_size", "total_items", "total_pages" }`；空结果 `total_pages=0` |

排序规则（过滤后）：`pricing_status=pending` 优先；再 `referenced=true` 优先；再 `model_id` 升序、`channel_id` 升序、`id` 升序。

#### 示例请求

```bash
curl -sS "http://127.0.0.1:3001/api/model-prices?usage=all&status=all&search=gpt-wire&page=1&page_size=20" \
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
        "id": 12,
        "channel_id": "openai-compatible",
        "channel_name": "OpenAI Compatible",
        "channel_mark": "OC",
        "channel_icon": "compatible",
        "model_id": "gpt-wire",
        "prices": {
          "input": "2.5",
          "output": "10",
          "cache_read": null,
          "cache_write": null
        },
        "mode_schedules": {},
        "pricing_status": "configured",
        "method": "auto_sync",
        "matched_provider_id": "openai",
        "match_source": "provider_priority_fallback",
        "referenced": true,
        "reference_count": 1,
        "reference_group_count": 1,
        "context_tiers": [],
        "updated_at_ms": 1760000000000,
        "can_reset": false,
        "can_delete": false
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

- `search` 只匹配 `model_id` 与 `channel_id`，不匹配渠道展示名或价格值。
- `usage=in_use` 是默认值，会隐藏未引用价格；管理后台编辑价格时通常传 `usage=all`。

### 10. `GET /api/model-prices/:id`

#### 方法与路径

`GET /api/model-prices/:id`

#### 权限 / 幂等 / 审计

- 仅管理员；只读，无幂等、无审计。

#### 路径与查询参数

| 参数 | 位置 | 约束 |
| --- | --- | --- |
| `id` | path | 规范十进制正整数、`<= 9007199254740991`、非 0，否则 `400 BAD_REQUEST` |

查询串必须为空（`RawQuery=="" && !ForceQuery`），任意查询参数或裸 `?` 返回 `400 BAD_REQUEST`。

#### 请求体解析

无请求体。

#### 响应字段

`UpstreamModelDetailDTO`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `model_id` | string | 上游模型 ID |
| `price` | object | `ModelPriceDTO`（无列表分页/搜索/状态过滤） |
| `catalog_reference` | object / null | 目录引用信息 `ProjectModelCatalogReferenceDTO`（结构同 `/api/models`） |
| `associations` | array | `UpstreamModelAssociationDTO[]`：`{ "client_model": string, "alias_applied": bool, "group": ProjectModelGroupDTO }` |
| `client_model_count` | int | 关联的不同客户端模型名数量 |
| `group_count` | int | 关联的不同分组数量 |

`associations` 按 `client_model`、`group.name`、`group.id` 升序；包含启用与停用分组。

#### 示例请求

```bash
curl -sS "http://127.0.0.1:3001/api/model-prices/12" \
  -H "Authorization: Bearer $AUTH_KEY"
```

#### 示例响应

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "model_id": "gpt-wire",
    "price": {
      "id": 12,
      "channel_id": "openai-compatible",
      "channel_name": "OpenAI Compatible",
      "channel_mark": "OC",
      "channel_icon": "compatible",
      "model_id": "gpt-wire",
      "prices": {
        "input": "2.5",
        "output": "10",
        "cache_read": null,
        "cache_write": null
      },
      "mode_schedules": {},
      "pricing_status": "configured",
      "method": "auto_sync",
      "matched_provider_id": "openai",
      "match_source": "provider_priority_fallback",
      "referenced": true,
      "reference_count": 1,
      "reference_group_count": 1,
      "context_tiers": [],
      "updated_at_ms": 1760000000000,
      "can_reset": false,
      "can_delete": false
    },
    "catalog_reference": {
      "source": "reference_provider",
      "provider_id": "openai",
      "provider_name": "OpenAI",
      "model": {
        "id": "gpt-wire",
        "name": "GPT Wire",
        "description": "Example model",
        "family": "gpt",
        "capabilities": {
          "attachment": false,
          "reasoning": false,
          "tool_call": true,
          "structured_output": false,
          "temperature": true
        },
        "modalities": {
          "input": ["text"],
          "output": ["text"]
        },
        "limits": {
          "context": 128000,
          "input": 128000,
          "output": null
        },
        "knowledge": "",
        "release_date": "",
        "last_updated": "",
        "open_weights": null,
        "status": ""
      }
    },
    "associations": [
      {
        "client_model": "gpt-wire",
        "alias_applied": false,
        "group": {
          "id": 7,
          "name": "primary",
          "channel_id": "openai-compatible",
          "params": {
            "base_url": "https://api.example.com/v1"
          },
          "enabled": true,
          "client_protocols": ["openai-completions", "openai-responses"]
        }
      }
    ],
    "client_model_count": 1,
    "group_count": 1
  }
}
```

#### 错误与注意事项

- 该接口刻意不受 `/api/models` 的分页、搜索、启用分组与价格状态过滤影响，供价格编辑器查看完整关联。
- 价格 ID 不存在返回 `404 NOT_FOUND`。

### 11. `GET /api/model-prices/sources`

#### 方法与路径

`GET /api/model-prices/sources`

#### 权限 / 幂等 / 审计

- 仅管理员；只读，无幂等、无审计。

#### 路径与查询参数

无路径参数；查询串必须为空（`RawQuery==""`；带任意参数返回 `400 BAD_REQUEST`）。

#### 请求体解析

无请求体。

#### 响应字段

`ModelPriceSourcesResponse`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `items` | array | `ModelPriceSourceDTO[]`，仅包含被至少一个分组模型引用的价格 |

`ModelPriceSourceDTO`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `price` | object | `ModelPriceDTO` |
| `groups` | array | 引用该价格的 `{ "id": uint, "name": string, "enabled": bool }`（每个分组只出现一次，按分组 ID 升序） |
| `aliases` | string[] | 分组模型条目中设置的 alias 列表（排序并去重） |

`items` 按 `channel_id`、`model_id` 升序。

#### 示例请求

```bash
curl -sS "http://127.0.0.1:3001/api/model-prices/sources" \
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
        "price": {
          "id": 12,
          "channel_id": "openai-compatible",
          "channel_name": "OpenAI Compatible",
          "channel_mark": "OC",
          "channel_icon": "compatible",
          "model_id": "gpt-wire",
          "prices": {
            "input": "2.5",
            "output": "10",
            "cache_read": null,
            "cache_write": null
          },
          "mode_schedules": {},
          "pricing_status": "configured",
          "method": "auto_sync",
          "matched_provider_id": "openai",
          "match_source": "provider_priority_fallback",
          "referenced": true,
          "reference_count": 1,
          "reference_group_count": 1,
          "context_tiers": [],
          "updated_at_ms": 1760000000000,
          "can_reset": false,
          "can_delete": false
        },
        "groups": [
          {
            "id": 7,
            "name": "primary",
            "enabled": true
          }
        ],
        "aliases": ["client-gpt-wire"]
      }
    ]
  }
}
```

#### 错误与注意事项

- 返回集合不是全部价格行；仅当价格身份 `(channel_id, model_id)` 被分组引用时才出现。

### 12. `POST /api/model-prices/batch`

#### 方法与路径

`POST /api/model-prices/batch`

#### 权限 / 幂等 / 审计

- 仅管理员；写操作，不要求 `Idempotency-Key`；审计 `operation=model_prices_batch`、`resource_type=model_price`；初始定位值为 `model-prices:batch`，批量成功后覆盖为 `model-prices:<mode>:<ids>`。整个批量在同一事务中执行，失败全部回滚。

#### 路径与查询参数

无路径参数；查询串必须为空（`RawQuery=="" && !ForceQuery`），否则 `400 BAD_REQUEST`。

#### 请求体解析

严格 JSON，`ModelPriceBatchRequest`：

| 字段 | 类型 | 约束 |
| --- | --- | --- |
| `ids` | uint[] | 必填；去重后 `1..100` 个；每个 ID 必须 `1..9007199254740991`；重复 ID 会先去重并按升序处理 |
| `mode` | string | 必填；`copy` 或 `link` |
| `price` | object / 省略 | 仅 `mode=copy` 允许；必填；结构与 `PUT /api/model-prices/:id` 请求完全相同（含 presence 约束） |
| `reference` | object / 省略 | 仅 `mode=link` 允许；必填；`{ "price_id": uint }`，`1..9007199254740991` |

`copy` 模式：

- 所有目标价格行被整体覆盖为 `price` 描述的手动价格（`IsManual=true`、清除链接来源），并重算下游链接价格。
- `price` 中所有价格槽位与 tiers 均为 null 且无 mode schedule 时，若 `confirm_unpriced` 为 false 返回 `409 MODEL_PRICE_UNPRICED_CONFIRMATION_REQUIRED`，`data.id` 为排序后的第一个目标 ID；`confirm_unpriced=true` 则以“手动未定价”保存。

`link` 模式：

- `reference.price_id` 不能出现在目标 `ids` 中，否则 `409 MODEL_PRICE_REFERENCE_CYCLE`。
- 来源价格必须存在（不存在返回 `409 MODEL_PRICE_SOURCE_UNAVAILABLE`）、必须被分组引用且已配置价格（否则同样 `SOURCE_UNAVAILABLE`）。
- 所有目标行必须存在且仍被分组引用（任一不满足返回 `404 NOT_FOUND`）。
- 成功后目标行改为链接来源（`IsManual=false`、`source_price_id=ref.price_id`），复制来源当前有效值。

#### 响应字段

`ModelPriceBatchResponse`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `items` | array | 按去重后的目标 ID 升序返回的更新后 `ModelPriceDTO[]` |

#### 示例请求

```bash
curl -sS -X POST "http://127.0.0.1:3001/api/model-prices/batch" \
  -H "Authorization: Bearer $AUTH_KEY" \
  -H "Content-Type: application/json" \
  -d '{"ids":[12,13],"mode":"link","reference":{"price_id":10}}'
```

请求体（link）：

```json
{
  "ids": [12, 13],
  "mode": "link",
  "reference": {
    "price_id": 10
  }
}
```

copy 请求体示例：

```json
{
  "ids": [12, 13],
  "mode": "copy",
  "price": {
    "input": "1",
    "output": "2",
    "cache_read": null,
    "cache_write": null,
    "context_tiers": [],
    "mode_schedules": {},
    "confirm_unpriced": false
  }
}
```

#### 示例响应

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "items": [
      {
        "id": 12,
        "channel_id": "openai-compatible",
        "channel_name": "OpenAI Compatible",
        "channel_mark": "OC",
        "channel_icon": "compatible",
        "model_id": "gpt-wire",
        "prices": {
          "input": "1",
          "output": "2",
          "cache_read": null,
          "cache_write": null
        },
        "mode_schedules": {},
        "pricing_status": "configured",
        "method": "model_reference",
        "matched_provider_id": null,
        "match_source": null,
        "referenced": true,
        "reference_count": 1,
        "reference_group_count": 1,
        "context_tiers": [],
        "updated_at_ms": 1760000000000,
        "can_reset": true,
        "can_delete": false,
        "source_price_id": 10
      }
    ]
  }
}
```

#### 错误与注意事项

- `ids` 中任一目标不存在时返回 `404 NOT_FOUND`，不指定具体缺失 ID。
- `mode` 与 `price`/`reference` 组合不匹配返回 `400 VALIDATION_FAILED`。
- 批量中任意写入失败整体回滚，不发布部分价格表。

### 13. `POST /api/model-prices/sync`

#### 方法与路径

`POST /api/model-prices/sync`

#### 权限 / 幂等 / 审计

- 仅管理员；写操作，不要求 `Idempotency-Key`；审计 `operation=model_prices_sync`、`resource_type=model_price`、`resource_locator=model-prices:catalog`。

#### 路径与查询参数

无路径参数；查询串必须为空（`RawQuery=="" && !ForceQuery`），否则 `400 BAD_REQUEST`。无请求体（handler 不读取 body）。

#### 请求体解析

无请求体。

#### 响应字段

`CatalogSyncStatus`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `trigger` | string | 固定为 `manual` |
| `checked_at_ms` | int64 | 最近检查完成时间毫秒 |
| `successful_fetch_at_ms` | int64 | 最近成功获取目录的时间毫秒（失败时保留上次成功时间） |
| `not_modified` | bool | 上游返回未修改（304/NotModified）时为 true |
| `skipped` | bool | 手动同步恒为 false（自动同步关闭时才会跳过非手动触发） |
| `error_code` | string，可选 | 失败时为 `catalog_sync_failed` |

语义：

- 触发一次 Models.dev 目录同步：拉取远程目录、必要时更新本地缓存文件、应用目录快照，并协调自动价格（自动行更新、被引用价格重算、清理未引用自动价格）；手动/链接价格保持人工语义。
- 若已有同步在途，本次请求会等待并加入同一结果，不重复发起拉取。
- 失败时保留最后有效目录快照；已写入的缓存或待应用快照按协调器逻辑在下一次同步中继续应用。
- 成功返回 200 + 状态；失败返回 `502 BAD_GATEWAY`，`data` 仍为同一个 `CatalogSyncStatus`（含 `error_code: "catalog_sync_failed"`）。

#### 示例请求

```bash
curl -sS -X POST "http://127.0.0.1:3001/api/model-prices/sync" \
  -H "Authorization: Bearer $AUTH_KEY"
```

#### 示例响应

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "trigger": "manual",
    "checked_at_ms": 1760000000000,
    "successful_fetch_at_ms": 1760000000000,
    "not_modified": false,
    "skipped": false
  }
}
```

失败示例：

```json
{
  "code": "BAD_GATEWAY",
  "message": "Upstream service error",
  "data": {
    "trigger": "manual",
    "checked_at_ms": 1760000000000,
    "successful_fetch_at_ms": 1759990000000,
    "not_modified": false,
    "skipped": false,
    "error_code": "catalog_sync_failed"
  }
}
```

#### 错误与注意事项

- 手动同步不受 `models_dev_auto_sync_enabled=false` 影响（自动同步开关只跳过非手动触发）。
- 同步失败时不暴露底层网络/解析错误细节，仅通过 `error_code` 标识。

### 14. `PUT /api/model-prices/:id`

#### 方法与路径

`PUT /api/model-prices/:id`

#### 权限 / 幂等 / 审计

- 仅管理员；写操作，不要求 `Idempotency-Key`，忽略 `If-Match` 等条件头（无乐观锁）；审计 `operation=model_price_update`、`resource_type=model_price`、`resource_locator=model-price:<id>`。

#### 路径与查询参数

| 参数 | 位置 | 约束 |
| --- | --- | --- |
| `id` | path | 规范十进制正整数、`<= 9007199254740991`，否则 `400 BAD_REQUEST` |

查询串必须为空（`RawQuery=="" && !ForceQuery`），否则 `400 BAD_REQUEST`。

#### 请求体解析

严格 JSON，`ModelPriceUpdateRequest`。以下六个字段**必须全部出现**（presence-aware；缺失任一返回 `400 VALIDATION_FAILED`）：

| 字段 | 类型 | 约束 |
| --- | --- | --- |
| `input` | string / null | 可空十进制 USD 字符串 |
| `output` | string / null | 同上 |
| `cache_read` | string / null | 同上 |
| `cache_write` | string / null | 同上 |
| `context_tiers` | array | 不能为 null；元素 `{ "threshold_tokens": number, "input"?: string\|null, "output"?: string\|null, "cache_read"?: string\|null, "cache_write"?: string\|null }` |
| `mode_schedules` | object | 不能为 null；键为模式名，值 `{ "prices": { "input": string\|null, "output": string\|null, "cache_read": string\|null, "cache_write": string\|null }, "context_tiers": [tier...] }`；`prices` 与其中四个槽位、`context_tiers` 必须全部出现（模式内槽位可 null） |
| `confirm_unpriced` | bool | 可选，默认 `false` |

详细规则：

- 基础槽位金额：
  - `null` 表示清除该槽位。
  - 字符串必须满足 `pricing.ParseUSD`：非空、首尾无空白、仅数字与最多一个小数点、小数位 `<= 9`、非负、结果在 int64 nanoUSD 范围内；JSON 数字会因类型不符导致解析错误（`400 INVALID_JSON`）。
- `context_tiers`：
  - 每项必须提供 `threshold_tokens`，且必须是裸 JSON 数字（字符串、null、小数、负数、超安全整数均拒绝），规范非负安全整数。
  - 阈值必须**严格递增**，每个 tier 至少有一个非 null 价格槽位；所有非 null 价格必须非负。
  - tier 内四个价格槽位接受字符串或 null；未出现的槽位按 null 处理。
- `mode_schedules`：
  - 键必须满足 slug 规则（1..64 字节，小写字母/数字，内部可含 `-`/`_`，不能以分隔符开头或结尾）且不能为 `standard`。
  - 每个模式必须提供完整 `prices` 与 `context_tiers`；`prices` 不能为 null，四个槽位必须都出现（可为 null），且至少一个槽位非 null。
  - `fast` 模式不允许携带 context tiers（`context_tiers` 必须为 `[]`）；其他模式允许 tiers，tier 规则同上。
- 全空判定：若 `mode_schedules` 无条目，四个基础槽位均为 null，且所有 `context_tiers` 的四个槽位也均为 null（或无 tiers），则视为清空全部价格：
  - `confirm_unpriced=false` → `409 MODEL_PRICE_UNPRICED_CONFIRMATION_REQUIRED`，`data: { "id": <id> }`，不修改数据。
  - `confirm_unpriced=true` → 保存为手动“未定价”（`IsManual=true`，`method=user_marked_unpriced`，`pricing_status=configured`）。
- 非全空保存：行被置为 `IsManual=true`（清除链接来源），响应 `method=user_set`；若值未变化则不递增 `updated_at_ms`。
- 嵌套对象均严格拒绝未知字段与尾随数据。

#### 响应字段

返回更新后的 `ModelPriceDTO`（完整字段见“共享结构：价格 DTO”）。

#### 示例请求

```bash
curl -sS -X PUT "http://127.0.0.1:3001/api/model-prices/12" \
  -H "Authorization: Bearer $AUTH_KEY" \
  -H "Content-Type: application/json" \
  -d '{"input":"1","output":"2","cache_read":null,"cache_write":null,"context_tiers":[{"threshold_tokens":128000,"input":"1.5","output":"3","cache_read":null,"cache_write":null}],"mode_schedules":{"fast":{"prices":{"input":"2","output":"4","cache_read":null,"cache_write":null},"context_tiers":[]}},"confirm_unpriced":false}'
```

请求体：

```json
{
  "input": "1",
  "output": "2",
  "cache_read": null,
  "cache_write": null,
  "context_tiers": [
    {
      "threshold_tokens": 128000,
      "input": "1.5",
      "output": "3",
      "cache_read": null,
      "cache_write": null
    }
  ],
  "mode_schedules": {
    "fast": {
      "prices": {
        "input": "2",
        "output": "4",
        "cache_read": null,
        "cache_write": null
      },
      "context_tiers": []
    }
  },
  "confirm_unpriced": false
}
```

#### 示例响应

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "id": 12,
    "channel_id": "openai-compatible",
    "channel_name": "OpenAI Compatible",
    "channel_mark": "OC",
    "channel_icon": "compatible",
    "model_id": "gpt-wire",
    "prices": {
      "input": "1",
      "output": "2",
      "cache_read": null,
      "cache_write": null
    },
    "mode_schedules": {
      "fast": {
        "prices": {
          "input": "2",
          "output": "4",
          "cache_read": null,
          "cache_write": null
        },
        "context_tiers": []
      }
    },
    "pricing_status": "configured",
    "method": "user_set",
    "matched_provider_id": null,
    "match_source": null,
    "referenced": true,
    "reference_count": 1,
    "reference_group_count": 1,
    "context_tiers": [
      {
        "threshold_tokens": 128000,
        "prices": {
          "input": "1.5",
          "output": "3",
          "cache_read": null,
          "cache_write": null
        }
      }
    ],
    "updated_at_ms": 1760000000000,
    "can_reset": true,
    "can_delete": false
  }
}
```

#### 错误与注意事项

- 请求/响应中的 `context_tiers` 形状不对称：**请求**中价格槽位与 `threshold_tokens` 平铺；**响应**中价格嵌套在 `prices` 对象下。
- 更新成功后会在同一控制事务内刷新价格表并发布运行时表；被链接的下游价格同步复制新值并递增其 `updated_at_ms`。
- 价格 ID 不存在返回 `404 NOT_FOUND`。
- 无请求体大小之外的乐观并发控制；重复覆盖最后写入生效。

### 15. `POST /api/model-prices/:id/reset`

#### 方法与路径

`POST /api/model-prices/:id/reset`

#### 权限 / 幂等 / 审计

- 仅管理员；写操作，不要求 `Idempotency-Key`；审计 `operation=model_price_reset`、`resource_type=model_price`、`resource_locator=model-price:<id>`。

#### 路径与查询参数

| 参数 | 位置 | 约束 |
| --- | --- | --- |
| `id` | path | 规范十进制正整数、`<= 9007199254740991`，否则 `400 BAD_REQUEST` |

查询串必须为空，否则 `400 BAD_REQUEST`。

#### 请求体解析

使用 `bindOptionalEmptyJSONObject`：允许无请求体、纯空白或空对象 `{}`；若提供内容则必须是空 JSON 对象（`null`、非空对象、数组、第二值均返回 `400 INVALID_JSON`）；请求体上限 32 MiB（超限 413）。

#### 响应字段

返回重置后的 `ModelPriceDTO`：

- 若目录快照中存在该 `(channel_id, model_id)` 的自动价格匹配，则写入自动价格（基础槽位、context tiers、mode schedules）。
- 若不存在匹配或没有可用价格，则清空所有价格槽位/schedules/tiers。
- 清除手动标记（`IsManual=false`）与链接来源（`source_price_id=nil`）；`method` 回到 `null` 或 `auto_sync`；无值时 `pricing_status=pending`。
- 刷新价格表并更新链接下游；递增 `updated_at_ms`（若发生值变化）。

#### 示例请求

```bash
curl -sS -X POST "http://127.0.0.1:3001/api/model-prices/12/reset" \
  -H "Authorization: Bearer $AUTH_KEY" \
  -H "Content-Type: application/json" \
  -d '{}'
```

#### 示例响应

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "id": 12,
    "channel_id": "openai-compatible",
    "channel_name": "OpenAI Compatible",
    "channel_mark": "OC",
    "channel_icon": "compatible",
    "model_id": "gpt-wire",
    "prices": {
      "input": null,
      "output": null,
      "cache_read": null,
      "cache_write": null
    },
    "mode_schedules": {},
    "pricing_status": "pending",
    "method": null,
    "matched_provider_id": null,
    "match_source": null,
    "referenced": true,
    "reference_count": 1,
    "reference_group_count": 1,
    "context_tiers": [],
    "updated_at_ms": 1760000000000,
    "can_reset": false,
    "can_delete": false
  }
}
```

#### 错误与注意事项

- 重置不需要未定价确认；即使清除全部值也直接回到自动/待定价状态。
- 重置不会解除“仍被分组引用”的关系；该行也不会被删除。
- 价格 ID 不存在返回 `404 NOT_FOUND`。

### 16. `DELETE /api/model-prices/:id`

#### 方法与路径

`DELETE /api/model-prices/:id`

#### 权限 / 幂等 / 审计

- 仅管理员；写操作，不要求 `Idempotency-Key`；审计 `operation=model_price_delete`、`resource_type=model_price`、`resource_locator=model-price:<id>`。

#### 路径与查询参数

| 参数 | 位置 | 约束 |
| --- | --- | --- |
| `id` | path | 规范十进制正整数、`<= 9007199254740991`，否则 `400 BAD_REQUEST` |

查询串必须为空，否则 `400 BAD_REQUEST`。

#### 请求体解析

无请求体。

#### 响应字段

无数据；响应省略 `data` 字段。

#### 示例请求

```bash
curl -sS -X DELETE "http://127.0.0.1:3001/api/model-prices/12" \
  -H "Authorization: Bearer $AUTH_KEY"
```

#### 示例响应

```json
{
  "code": 0,
  "message": "Success"
}
```

#### 错误与注意事项

- 仍被分组模型引用：`409 MODEL_PRICE_REFERENCED`，`data: { "id", "reference_count", "reference_group_count" }`。
- 被其他价格行作为 `source_price_id` 引用：`409 MODEL_PRICE_SOURCE_REFERENCED`，`data: { "source", "dependents" }`（`source` 形如 `OpenAI Compatible · model`，`dependents` 为逗号分隔名称）。
- 自动价格（`IsManual=false` 且 `source_price_id=nil`）禁止手动删除：`409 MODEL_PRICE_AUTOMATIC_DELETE_FORBIDDEN`，`data: { "id" }`。
- 仅手动或链接价格且无引用/下游时可删除；删除在同一事务中刷新价格表并发布。
- 价格 ID 不存在返回 `404 NOT_FOUND`。

---

## C. 出站代理

### 共享结构与校验

`ProxyItem`（列表项、保存响应与测试响应）：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `id` | uint | 代理 ID |
| `name` | string | 名称；可为空 |
| `display_url` | string | 脱敏展示 URL；有密码时形如 `http://user:******@host:port` |
| `scheme` | string | 规范化后的 scheme：`http`、`https` 或 `socks5`（`socks5h` 归一化为 `socks5`） |
| `has_auth` | bool | URL 是否包含认证信息 |
| `enabled` | bool | 是否启用 |
| `group_count` | int | 直接引用该代理的分组数量 |
| `credential_count` | int | 直接引用该代理的凭据数量 |
| `global` | bool | 全局代理配置是否引用该代理 |
| `last_test_url` | string | 最近一次测试目标 URL；未测试为 `""` |
| `last_test_at_ms` | int64 / null | 最近测试时间毫秒 |
| `last_test_duration_ms` | int64 / null | 最近测试耗时毫秒 |
| `last_test_status_code` | int / null | 最近测试 HTTP 状态码；连接失败/超时为 `0`，未测试为 `null` |
| `last_test_error` | string | 最近测试错误码：`""`（收到 HTTP 响应）、`connection_failed`、`timeout` |

`ProxyReference`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `group_id` | uint | 分组 ID |
| `group_name` | string | 分组名 |
| `credential_id` | uint，可选 | 凭据 ID（凭据级引用时出现） |
| `connection_type` | string，可选 | 凭据连接类型（凭据级引用时出现） |
| `label` | string，可选 | 影响分析中凭据的展示标签（订阅账号邮箱掩码或 API 密钥掩码；列表/影响分析中按需填充） |

`ProxyReferences`：`{ "groups": ProxyReference[], "credentials": ProxyReference[], "global": bool }`。

#### 代理 URL 规范化与校验

所有代理 URL 输入（创建/更新/导入/测试/发现请求的 `proxy.url`）都经过 `outboundproxy` 规则：

- 去除首尾空白；必须能解析为绝对 URL 且有 hostname。
- 允许 scheme：`http`、`https`、`socks5`、`socks5h`；`socks5h` 规范化为 `socks5`。
- 端口：`socks5` 必须显式带端口；任何端口必须是 `1..65535` 的十进制数字；`host:` 尾随空端口非法。
- 路径只能为空或 `/`（规范化后清空）；不允许 query、fragment。
- userinfo：若提供，必须同时提供**非空用户名和非空密码**（不允许仅用户名或空密码）。
- 规范化（`CanonicalConnection`）：scheme 小写、host 小写、IP 规范化、去除默认端口（http 80/https 443）、去除末尾 `/`、保留认证信息。重复性判定使用包含认证信息的规范化连接指纹：地址相同但用户名/密码不同视为不同代理。
- 展示（`Display`）：任何密码都被替换为 `******`；列表、错误、日志与影响分析均不返回明文密码（`reveal` 是唯一显式返回完整 URL 的接口，带 `no-store`）。

#### 代理引用与运行时语义

- 引用解析顺序为 **Credential > Group > Global > Environment > Direct**。
- 禁用或删除托管代理**不会**清除分组/凭据/全局配置中的 `proxy_id` 引用；这些引用在运行时无法解析时回退到更低优先级或直连，重新启用后恢复生效。
- 代理配置变更会重建凭据注册表条目并发布快照；代理测试与 `test-url` 设置不会触发数据面快照发布。

### 17. `GET /api/proxies`

#### 方法与路径

`GET /api/proxies`

#### 权限 / 幂等 / 审计

- 仅管理员；只读，无幂等、无审计。

#### 路径与查询参数

无路径参数。handler 使用 `c.Query`（**不拒绝未知参数**，且重复参数取首次值；空值等同未提供）：

| 参数 | 类型 | 默认 | 语义 |
| --- | --- | --- | --- |
| `page` | int | `1` | 非法/非数字解析为 0，最终 `max(1,page)` |
| `page_size` | int | `20` | 小于 1 或大于 100（含非法解析为 0）回退为 `20` |
| `all` | string | 未启用 | 仅精确等于 `"true"` 时禁用分页，返回全部匹配项 |
| `q` | string | 空 | 对 `name + " " + display_url` 做大小写不敏感子串匹配（匹配前对搜索词 `TrimSpace`） |
| `state` | string | 不过滤 | `enabled` 或 `disabled`；其他值不生效 |
| `scheme` | string | 不过滤 | 与规范化后的 `scheme` 精确比较（`http`/`https`/`socks5`）；其他值匹配不到任何项 |
| `used` | string | 不过滤 | `used`（`global=true` 或 `group_count+credential_count>0`）或 `unused`；其他值不生效 |
| `test` | string | 不过滤 | `untested`（`last_test_at_ms == null`）、`success`（`last_test_error==""` 且状态码 2xx）、`failed`（已测试且非 success）；其他值不生效 |
| `sort` | string | 名称 | `latency` 时按已测试耗时升序（未测试排最后），再按名称/`display_url`/ID；其他值按名称（空名回退 `display_url`）、ID 升序 |

排序在分页前执行。`all=true` 时忽略 `page`/`page_size` 分页，返回全部匹配项；由于规范化，响应中的 `page_size` 仍为 `20`，`page` 仍回显 `max(1,page)`。

#### 请求体解析

无请求体。

#### 响应字段

`ProxyList`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `items` | array | `ProxyItem[]`（无数据为 `[]`） |
| `total` | int | 过滤后的总匹配数（分页前） |
| `page` | int | 有效页码（`>=1`） |
| `page_size` | int | 有效页大小（1..100；`all=true` 时为归一化后的 `20`） |
| `test_url` | string | 当前代理测试 URL 设置；未设置时为默认 `https://www.gstatic.com/generate_204` |

#### 示例请求

```bash
curl -sS "http://127.0.0.1:3001/api/proxies?state=enabled&used=used&sort=latency&page=1&page_size=20" \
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
        "id": 3,
        "name": "office",
        "display_url": "http://user:******@proxy.example:8080",
        "scheme": "http",
        "has_auth": true,
        "enabled": true,
        "group_count": 1,
        "credential_count": 0,
        "global": false,
        "last_test_url": "https://www.gstatic.com/generate_204",
        "last_test_at_ms": 1760000000000,
        "last_test_duration_ms": 123,
        "last_test_status_code": 204,
        "last_test_error": ""
      }
    ],
    "total": 1,
    "page": 1,
    "page_size": 20,
    "test_url": "https://www.gstatic.com/generate_204"
  }
}
```

#### 错误与注意事项

- 该接口查询参数解析较宽松：未知键被忽略，非法 `page`/`page_size` 回退默认值，非法枚举值多数不生效；但 `scheme` 非期望值会匹配空集合。
- 列表按当前数据库代理目录与引用聚合生成；不返回代理明文密码。

### 18. `POST /api/proxies`

#### 方法与路径

`POST /api/proxies`

#### 权限 / 幂等 / 审计

- 仅管理员；写操作，不要求 `Idempotency-Key`；审计 `operation=proxy_create`、`resource_type=proxy`、`resource_locator=new`。

#### 路径与查询参数

无路径参数；不解析查询串。

#### 请求体解析

严格 JSON，`ProxySaveRequest`：

| 字段 | 类型 | 约束 |
| --- | --- | --- |
| `name` | string | 去除首尾空白后 rune 数 `<= 255`；可为空；不要求唯一 |
| `url` | string | 必填；满足上述代理 URL 规范化规则 |

#### 响应字段

`ProxyItem`（新代理默认 `enabled=true`，`group_count=0`、`credential_count=0`、`global=false`，`last_test_*` 未测试状态）。

#### 示例请求

```bash
curl -sS -X POST "http://127.0.0.1:3001/api/proxies" \
  -H "Authorization: Bearer $AUTH_KEY" \
  -H "Content-Type: application/json" \
  -d '{"name":"office","url":"http://user:secret@proxy.example:8080"}'
```

请求体：

```json
{
  "name": "office",
  "url": "http://user:secret@proxy.example:8080"
}
```

#### 示例响应

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "id": 3,
    "name": "office",
    "display_url": "http://user:******@proxy.example:8080",
    "scheme": "http",
    "has_auth": true,
    "enabled": true,
    "group_count": 0,
    "credential_count": 0,
    "global": false,
    "last_test_url": "",
    "last_test_at_ms": null,
    "last_test_duration_ms": null,
    "last_test_status_code": null,
    "last_test_error": ""
  }
}
```

#### 错误与注意事项

- URL 非法返回 `400 VALIDATION_FAILED`；规范化连接指纹与已有代理重复（与大小写、默认端口、末尾 `/` 无关，但认证信息参与指纹）返回 `409 DUPLICATE_RESOURCE`。
- IP 地址的字面值会规范化（如 IPv6 压缩、十六进制大小写，按 Go `net.ParseIP`/`net.JoinHostPort` 结果），因此语义相同地址会去重。

### 19. `PUT /api/proxies/:id`

#### 方法与路径

`PUT /api/proxies/:id`

#### 权限 / 幂等 / 审计

- 仅管理员；写操作，不要求 `Idempotency-Key`；审计 `operation=proxy_update`、`resource_type=proxy`、`resource_locator=proxy:<id>`。

#### 路径与查询参数

| 参数 | 位置 | 约束 |
| --- | --- | --- |
| `id` | path | 规范十进制正整数、`<= 9007199254740991`、非 0，否则 `400 BAD_REQUEST` |

#### 请求体解析

严格 JSON，`ProxySaveRequest`：

| 字段 | 类型 | 约束 |
| --- | --- | --- |
| `name` | string | 去除首尾空白后 rune 数 `<= 255`；缺失/空串会覆盖名称为空串 |
| `url` | string | 省略或去空白后为空时保留现有代理 URL 不变；非空时按代理 URL 规则校验并替换 |

#### 响应字段

更新后的 `ProxyItem`（含现有引用计数与最近测试状态）。

#### 示例请求

```bash
curl -sS -X PUT "http://127.0.0.1:3001/api/proxies/3" \
  -H "Authorization: Bearer $AUTH_KEY" \
  -H "Content-Type: application/json" \
  -d '{"name":"office-renamed"}'
```

请求体：

```json
{
  "name": "office-renamed"
}
```

#### 示例响应

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "id": 3,
    "name": "office-renamed",
    "display_url": "http://user:******@proxy.example:8080",
    "scheme": "http",
    "has_auth": true,
    "enabled": true,
    "group_count": 1,
    "credential_count": 0,
    "global": false,
    "last_test_url": "",
    "last_test_at_ms": null,
    "last_test_duration_ms": null,
    "last_test_status_code": null,
    "last_test_error": ""
  }
}
```

#### 错误与注意事项

- 仅修改名称时不改变配置/指纹，也不会触碰测试状态。
- 修改 URL 为与另一代理重复的规范化连接返回 `409 DUPLICATE_RESOURCE`。
- ID 不存在返回 `404 NOT_FOUND`；URL 非法返回 `400 VALIDATION_FAILED`。

### 20. `POST /api/proxies/:id/reveal`

#### 方法与路径

`POST /api/proxies/:id/reveal`

#### 权限 / 幂等 / 审计

- 仅管理员；写操作语义（揭示敏感信息），不要求 `Idempotency-Key`；审计 `operation=proxy_reveal`、`resource_type=proxy`、`resource_locator=proxy:<id>`。

#### 路径与查询参数

| 参数 | 位置 | 约束 |
| --- | --- | --- |
| `id` | path | 规范十进制正整数、`<= 9007199254740991`、非 0，否则 `400 BAD_REQUEST` |

#### 请求体解析

无请求体。

#### 响应字段

`ProxyRevealResult`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `id` | uint | 代理 ID |
| `name` | string | 代理名称 |
| `url` | string | 完整代理 URL（含明文认证信息） |

响应头强制 `Cache-Control: no-store`、`Pragma: no-cache`。

#### 示例请求

```bash
curl -sS -X POST "http://127.0.0.1:3001/api/proxies/3/reveal" \
  -H "Authorization: Bearer $AUTH_KEY"
```

#### 示例响应

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "id": 3,
    "name": "office",
    "url": "http://user:secret@proxy.example:8080"
  }
}
```

#### 错误与注意事项

- 代理不存在返回 `404 NOT_FOUND`；持久化配置损坏或不是自定义托管代理返回 `500 INTERNAL_SERVER_ERROR`。
- 这是唯一返回代理明文 URL 的接口，注意不要记录到日志/缓存。

### 21. `POST /api/proxies/impact`

#### 方法与路径

`POST /api/proxies/impact`

#### 权限 / 幂等 / 审计

- 仅管理员；只读分析，不要求 `Idempotency-Key`；不写审计。

#### 路径与查询参数

无路径参数；不解析查询串。

#### 请求体解析

严格 JSON：

```json
{
  "ids": [3, 4]
}
```

| 字段 | 类型 | 约束 |
| --- | --- | --- |
| `ids` | uint[] | 可选；元素为无符号整数（JSON 负数/小数解析失败）；数量 `<= 10000`，可为空数组；重复 ID 去重 |

#### 响应字段

`ProxyReferences`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `groups` | array | 引用任一指定代理的分组 `ProxyReference[]` |
| `credentials` | array | 引用任一指定代理的凭据 `ProxyReference[]`（含 `credential_id`、`connection_type`、`label`） |
| `global` | bool | 全局代理配置是否引用任一指定代理 |

结果按 ID 首次出现顺序聚合；不存在的 ID 不报错且不产生条目。凭据 `label`：订阅账号取邮箱掩码，API 密钥取掩码。

#### 示例请求

```bash
curl -sS -X POST "http://127.0.0.1:3001/api/proxies/impact" \
  -H "Authorization: Bearer $AUTH_KEY" \
  -H "Content-Type: application/json" \
  -d '{"ids":[3]}'
```

#### 示例响应

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "groups": [
      {
        "group_id": 7,
        "group_name": "primary"
      }
    ],
    "credentials": [
      {
        "group_id": 7,
        "group_name": "primary",
        "credential_id": 42,
        "connection_type": "api_key",
        "label": "sk-****abcd"
      }
    ],
    "global": false
  }
}
```

#### 错误与注意事项

- `ids` 超过 10000 个返回 `400 VALIDATION_FAILED`。
- 响应中的 `label` 为脱敏展示，不包含明文凭据；即使 `proxy_reveal` 也不影响本接口。

### 22. `POST /api/proxies/batch`

#### 方法与路径

`POST /api/proxies/batch`

#### 权限 / 幂等 / 审计

- 仅管理员；写操作，不要求 `Idempotency-Key`；审计 `operation=proxy_batch`、`resource_type=proxy`、`resource_locator=batch`。

#### 路径与查询参数

无路径参数；不解析查询串。

#### 请求体解析

严格 JSON，`ProxyBatchRequest`：

| 字段 | 类型 | 约束 |
| --- | --- | --- |
| `ids` | uint[] | 必填；长度 `1..10000` |
| `action` | string | 必填；`enable`、`disable` 或 `delete` |

#### 响应字段

无数据；响应省略 `data` 字段。

#### 示例请求

```bash
curl -sS -X POST "http://127.0.0.1:3001/api/proxies/batch" \
  -H "Authorization: Bearer $AUTH_KEY" \
  -H "Content-Type: application/json" \
  -d '{"ids":[3,4],"action":"disable"}'
```

请求体：

```json
{
  "ids": [3, 4],
  "action": "disable"
}
```

#### 示例响应

```json
{
  "code": 0,
  "message": "Success"
}
```

#### 错误与注意事项

- 不存在的 ID 会被静默忽略；删除/禁用不会清除外部对代理的 `proxy_id` 引用。
- `ids` 为空、超过 10000 或 `action` 非法返回 `400 VALIDATION_FAILED`。
- 启用会恢复引用解析；禁用/删除使引用在运行时回退（见“代理引用与运行时语义”）。

### 23. `POST /api/proxies/import`

#### 方法与路径

`POST /api/proxies/import`

#### 权限 / 幂等 / 审计

- 仅管理员；写操作，不要求 `Idempotency-Key`；审计 `operation=proxy_import`、`resource_type=proxy`、`resource_locator=batch`。

#### 路径与查询参数

无路径参数；不解析查询串。

#### 请求体解析

严格 JSON：

| 字段 | 类型 | 约束 |
| --- | --- | --- |
| `entries` | string | 必填；按行文本导入。`\r\n` 归一化为 `\n`，去除末尾 `\n` 后按 `\n` 拆分；总行数（含空行）`<= 1000`，否则 `400 VALIDATION_FAILED` |

每行处理：

- 纯空白行跳过，不计数。
- 非空行必须满足代理 URL 规则；非法行**不阻断**导入，其 1-based 行号追加到 `invalid_lines`。
- 规范化连接指纹已存在（数据库中已有或本次前面已导入）时计入 `duplicates`，不重复创建；相同地址不同认证信息视为不同代理。
- 新代理默认启用；名称由 URL host 自动生成（`ProxyCatalog.SuggestedName`），同名时自动区分（追加序号/后缀，保证同地址不同认证的代理名称不同）。

#### 响应字段

`ProxyImportResult`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `imported` | int | 新建代理数量 |
| `duplicates` | int | 因指纹重复跳过的非空行数量 |
| `invalid_lines` | int[] | 非法行的 1-based 行号列表（按行序）；无非法行为 `[]` |

#### 示例请求

```bash
curl -sS -X POST "http://127.0.0.1:3001/api/proxies/import" \
  -H "Authorization: Bearer $AUTH_KEY" \
  -H "Content-Type: application/json" \
  -d '{"entries":"http://proxy-a.example:8080\nsocks5h://proxy-b.example:1080\nftp://bad.example\n"}'
```

请求体：

```json
{
  "entries": "http://proxy-a.example:8080\nsocks5h://proxy-b.example:1080\nftp://bad.example\n"
}
```

#### 示例响应

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "imported": 2,
    "duplicates": 0,
    "invalid_lines": [3]
  }
}
```

#### 错误与注意事项

- `entries` 超过 1000 行（含空行）整体返回 `400 VALIDATION_FAILED`，不导入任何行。
- 空 `entries` 合法，返回 `imported=0, duplicates=0, invalid_lines=[]`。
- 任一行数据库写入失败会事务回滚（此前已创建的代理不保留）。

### 24. `POST /api/proxies/:id/test`

#### 方法与路径

`POST /api/proxies/:id/test`

#### 权限 / 幂等 / 审计

- 仅管理员；不要求 `Idempotency-Key`；不写 mutation 审计。会实际发起一次外部 HTTP GET 探测，并更新该代理的最近测试字段。

#### 路径与查询参数

| 参数 | 位置 | 约束 |
| --- | --- | --- |
| `id` | path | 规范十进制正整数、`<= 9007199254740991`、非 0，否则 `400 BAD_REQUEST` |

#### 请求体解析

严格 JSON：

| 字段 | 类型 | 约束 |
| --- | --- | --- |
| `url` | string | 必填；探测目标 URL。注意字段名是 `url`（不是 `test_url`） |

目标 URL 校验（`validateProxyTestURL`）：

- 去除首尾空白后长度 `<= 2048` 字节。
- 必须是 `http` 或 `https` 绝对 URL；必须能被 `http.NewRequest(GET)` 接受。
- 必须有 hostname；禁止 URL userinfo（`user:pass@`）与 fragment；允许路径/查询串。

#### 响应字段

返回更新后的 `ProxyItem`：

- `last_test_url` = 本次目标 URL。
- `last_test_at_ms` = 本次完成时间毫秒。
- `last_test_duration_ms` = 从发起到收到响应/失败的毫秒耗时。
- `last_test_status_code`：收到 HTTP 响应时为状态码（包括 4xx/5xx）；连接失败或超时为 `0`。
- `last_test_error`：成功收到响应为 `""`；连接失败为 `connection_failed`；超时为 `timeout`。
- 因使用空引用快照构造返回项，本接口响应中的 `group_count=0`、`credential_count=0`、`global=false`（不代表实际引用）。

测试行为：

- **绕过启用状态与继承规则**，显式把指定代理作为出站代理请求目标 URL（即使代理已禁用也会测试）。
- 探测超时 10 秒；最多同时执行 8 个代理测试请求（超出等待信号量或请求上下文取消）。
- 请求上下文取消会中止探测，且不会把未完成结果写入持久化记录。
- 响应状态码非 2xx 仍算“收到响应”并记录该状态码，`last_test_error` 为空；前端/列表的 `test=success` 定义为 2xx。

#### 示例请求

```bash
curl -sS -X POST "http://127.0.0.1:3001/api/proxies/3/test" \
  -H "Authorization: Bearer $AUTH_KEY" \
  -H "Content-Type: application/json" \
  -d '{"url":"https://www.gstatic.com/generate_204"}'
```

请求体：

```json
{
  "url": "https://www.gstatic.com/generate_204"
}
```

#### 示例响应

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "id": 3,
    "name": "office",
    "display_url": "http://user:******@proxy.example:8080",
    "scheme": "http",
    "has_auth": true,
    "enabled": false,
    "group_count": 0,
    "credential_count": 0,
    "global": false,
    "last_test_url": "https://www.gstatic.com/generate_204",
    "last_test_at_ms": 1760000000000,
    "last_test_duration_ms": 123,
    "last_test_status_code": 204,
    "last_test_error": ""
  }
}
```

#### 错误与注意事项

- `url` 缺失/空白、非法 scheme、超长、带 userinfo/fragment 返回 `400 VALIDATION_FAILED`。
- 代理 ID 不存在返回 `404 NOT_FOUND`。
- 代理已禁用也可测试；但测试成功不会自动启用代理。
- 连接失败/超时仍返回 HTTP 200（业务结果在 `last_test_*` 字段中）；只有本轮请求本身失败（非法入参、代理不存在、持久化失败等）才返回错误响应。

### 25. `PUT /api/proxies/test-url`

#### 方法与路径

`PUT /api/proxies/test-url`

#### 权限 / 幂等 / 审计

- 仅管理员；写配置偏好，不要求 `Idempotency-Key`；不在 `auditMutation` 路由中（无 mutation 审计）。不发布数据面快照。

#### 路径与查询参数

无路径参数；不解析查询串。

#### 请求体解析

严格 JSON：

| 字段 | 类型 | 约束 |
| --- | --- | --- |
| `url` | string | 必填；使用与代理测试相同的 `validateProxyTestURL` 规则：去空白后 `<= 2048` 字节，仅 `http`/`https`，有 hostname，无 userinfo、无 fragment |

> 注意：请求字段名是 `url`；响应列表 / 代理条目中的偏好字段名为 `test_url`，两者不同。源码与前端客户端均发送 `{"url": "..."}`。

#### 响应字段

无数据；响应省略 `data` 字段。保存成功后，`GET /api/proxies` 的 `test_url` 会返回新值；该设置仅作为管理界面/客户端的默认测试目标偏好，不会自动修改已有代理的 `last_test_url`。

#### 示例请求

```bash
curl -sS -X PUT "http://127.0.0.1:3001/api/proxies/test-url" \
  -H "Authorization: Bearer $AUTH_KEY" \
  -H "Content-Type: application/json" \
  -d '{"url":"https://www.gstatic.com/generate_204"}'
```

请求体：

```json
{
  "url": "https://www.gstatic.com/generate_204"
}
```

#### 示例响应

```json
{
  "code": 0,
  "message": "Success"
}
```

#### 错误与注意事项

- URL 非法返回 `400 VALIDATION_FAILED`。
- 默认测试 URL 为 `https://www.gstatic.com/generate_204`；写入值为规范化前的去除首尾空白字符串（只做 trim，不做端口/路径重写）。
- 严格 JSON 拒绝未知字段与重复字段；请求体上限 32 MiB。

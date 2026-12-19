# 数据面 API（Data Plane）

本文档描述 GPT-Load 数据面（`/v1`、`/v1beta`、`/mistral` 与 `/user/balance`）的完整路由、鉴权、转发/转换、流式、WebSocket、配额与错误契约。内容以当前仓库源码为准，主要依据：

- `internal/gateway/router.go`、`http_routes.go`、`handler.go`
- `internal/gateway/auth.go`、`reason.go`、`usage.go`、`models.go`、`codex_models.go`
- `internal/gateway/forward.go`、`execution_forward.go`、`response_representation.go`
- `internal/gateway/downstream_headers.go`、`request_id.go`、`request_body_limit.go`
- `internal/gateway/websocket.go`、`websocket_turn.go`、`websocket_interrupt.go`
- `internal/gateway/live.go`、`live_session.go`、`mistral_realtime.go`、`auto_model.go`
- `internal/platform/contentcoding/contentcoding.go`、`accept.go`
- `internal/scheduler/inspect.go`、`scheduler.go`、`internal/state/snapshot.go`
- `internal/accessquota/runtime.go`、`internal/ratelimit/*.go`
- 各协议 dialect（`internal/dialect/*.go`）与 `internal/execution/contracts.go`

> 示例中的 `$ACCESS_KEY`、`$BASE_URL`、`gl-...`、`sk-...`、`resp_...` 等均为占位符。
> 原生协议请求/响应体由上游协议契约决定；本文中的 OpenAI/Anthropic/Gemini/Mistral 示例只展示常见字段的代表性合法 JSON，网关可能执行模型名改写、参数覆盖、请求/响应脱敏与协议转换，但不会改变原生协议的基本语义。

## 1. 路由总表（37 条声明）

路由名、方法、路径来自 `dataPlaneEndpointCatalog()`；顺序与声明顺序一致。所有路由在普通启动下由 `data` HTTP 模块注册（`Auth: access-key`，命名空间前缀 `/v1`、`/v1beta`、`/mistral`）。

| # | 路由名 | 方法 | 路径 | 客户端协议 | 处理类型 |
| --- | --- | --- | --- | --- | --- |
| 1 | `data.usage` | `GET` | `/v1/user/balance` | —（余额） | `endpointUsage` |
| 2 | `data.usage.unversioned` | `GET` | `/user/balance` | —（余额） | `endpointUsage` |
| 3 | `data.openai.completions` | `POST` | `/v1/chat/completions` | `openai-completions` | `endpointForward` |
| 4 | `data.anthropic.messages` | `POST` | `/v1/messages` | `anthropic` | `endpointForward` |
| 5 | `data.anthropic.count_tokens` | `POST` | `/v1/messages/count_tokens` | `anthropic` | `endpointForward` |
| 6 | `data.gemini.generate` | `POST` | `/v1beta/models/:model_action` | `gemini` 或 `gemini-embeddings`（按后缀） | `endpointForward` |
| 7 | `data.gemini.models` | `GET` | `/v1beta/models` | `gemini` | `endpointModels` |
| 8 | `data.gemini.decisions` | `POST` | `/v1beta/decisions` | `gemini-decisions` | `endpointForward` |
| 9 | `data.models` | `GET` | `/v1/models` | `openai-completions` 或 `anthropic`（按请求头） | `endpointModels` |
| 10 | `data.openai.responses` | `GET`, `POST`, `PUT`, `PATCH`, `HEAD`, `OPTIONS`, `DELETE`, `CONNECT`, `TRACE` | `/v1/responses` | `openai-responses` | `endpointForward`（`GET` 升级时为 Responses WebSocket） |
| 11 | `data.openai.responses.resource` | `GET`, `POST`, `PUT`, `PATCH`, `HEAD`, `OPTIONS`, `DELETE`, `CONNECT`, `TRACE` | `/v1/responses/*resource_path` | `openai-responses` | `endpointForward` |
| 12 | `data.openai.images.generations` | `POST` | `/v1/images/generations` | `openai-images` | `endpointForward` |
| 13 | `data.openai.images.edits` | `POST` | `/v1/images/edits` | `openai-images` | `endpointForward` |
| 14 | `data.openai.embeddings` | `POST` | `/v1/embeddings` | `openai-embeddings` | `endpointForward` |
| 15 | `data.openai.decisions` | `POST` | `/v1/decisions` | `openai-decisions` | `endpointForward` |
| 16 | `data.rerank` | `POST` | `/v1/rerank` | `rerank` | `endpointForward` |
| 17 | `data.decisions` | `POST` | `/v1/systemone` | `decisions` | `endpointForward` |
| 18 | `data.audio.speech` | `POST` | `/v1/audio/speech` | `audio-speech` | `endpointForward` |
| 19 | `data.mistral.ocr` | `POST` | `/v1/ocr` | `mistral` | `endpointForward` |
| 20 | `data.mistral.fim` | `POST` | `/v1/fim/completions` | `mistral` | `endpointForward` |
| 21 | `data.mistral.audio.transcriptions` | `POST` | `/v1/audio/transcriptions` | `mistral` | `endpointForward` |
| 22 | `data.mistral.realtime` | `GET` | `/v1/audio/transcriptions/realtime` | `mistral` | `endpointMistralRealtime`（WebSocket） |
| 23 | `data.mistral.voices` | `GET`, `HEAD` | `/mistral/v1/audio/voices` | `mistral` | `endpointForward` |
| 24 | `data.mistral.voices.resource` | `GET`, `HEAD` | `/mistral/v1/audio/voices/*resource_path` | `mistral` | `endpointForward`（路径校验） |
| 25 | `data.mistral.voices.v2` | `GET`, `HEAD` | `/mistral/v2/audio/voices` | `mistral` | `endpointForward` |
| 26 | `data.mistral.voices.v2.resource` | `GET`, `HEAD` | `/mistral/v2/audio/voices/*resource_path` | `mistral` | `endpointForward`（路径校验） |
| 27 | `data.mistral.moderations` | `POST` | `/v1/moderations` | `mistral` | `endpointForward` |
| 28 | `data.mistral.chat.moderations` | `POST` | `/v1/chat/moderations` | `mistral` | `endpointForward` |
| 29 | `data.mistral.classifications` | `POST` | `/v1/classifications` | `mistral` | `endpointForward` |
| 30 | `data.codex.search` | `POST` | `/v1/alpha/search` | `openai-responses`（`web_search`） | `endpointForward`（不参与费用额度） |
| 31 | `data.codex.live` | `POST` | `/v1/live` | `codex-live` | `endpointLiveCreate` |
| 32 | `data.codex.live.sideband` | `GET` | `/v1/live/:call_id` | `codex-live` | `endpointLiveSideband` |
| 33 | `data.codex.live.legacy.hangup` | `POST` | `/v1/live/:call_id/hangup` | `codex-live` | `endpointLiveHangup` |
| 34 | `data.codex.live.calls` | `POST` | `/v1/realtime/calls` | `codex-live` | `endpointLiveCreate` |
| 35 | `data.codex.live.realtime` | `GET` | `/v1/realtime` | `codex-live` | `endpointLiveSideband` |
| 36 | `data.codex.live.call.sideband` | `GET` | `/v1/realtime/calls/:call_id` | `codex-live` | `endpointLiveSideband` |
| 37 | `data.codex.live.hangup` | `POST` | `/v1/realtime/calls/:call_id/hangup` | `codex-live` | `endpointLiveHangup` |

路由处理顺序（`httproute.Registry` + `http_routes.go`）：

1. 路径校验器（`pathValidator`，仅 Gemini `:model_action` 与 Mistral voices 资源路径）先于鉴权执行；校验失败直接 `404 protocol_endpoint_not_found`。
2. `BeforeAuth`：绑定请求生命周期（`lifecycle.BindData`）；拒绝时返回 503（无网关 JSON 错误体）。
3. `Prepare`：按方法/路径/请求头解析路由与协议，并计算 `rejectAfterAuth`（仅 Responses 两条路由使用）。
4. `Authenticate`：统一 AccessKey 鉴权；失败返回 `401 invalid_access_key`。
5. `Handle`：按路由类型分发；若 `locallyRejected` 则返回 `404 protocol_endpoint_not_found`。
6. 未匹配路径：先按命名空间归属交给对应模块的 `NotFound`；数据面命名空间下返回 `404 protocol_endpoint_not_found`；未匹配方法返回 `405 method_not_allowed`（并设置 `Allow`）。这些命名空间级 404/405 不经过 AccessKey 鉴权。

---

## 2. 通用行为

### 2.1 鉴权与 AccessKey 载体优先级

所有数据面路由（包括余额、模型列表、Responses WebSocket 握手、Mistral realtime、Codex Live sideband/hangup）在 handler 执行前均需通过统一鉴权。OAuth 回调和 Web UI/`/health` 不使用此鉴权，见 `system-callbacks-web.md`。

客户端密钥提取优先级（`internal/gateway/auth.go`）：

1. `Authorization: Bearer <key>`：要求按空白切分后恰好两段、首段大小写不敏感等于 `Bearer`、第二段非空。
2. `X-Api-Key`：取该请求头首个值并 `TrimSpace`，非空即用。
3. `X-Goog-Api-Key`：同上。
4. 查询参数 `key`：对原始 query 按 `&` 分段，URL 解码参数名后匹配 `key`；只取**首个名称与值均可 URL 解码**的 `key` 参数值并 `TrimSpace`（即使值为空也视为已取值，后续 `key` 不再覆盖），作为最后回退。
   - 无论最终是否采用查询参数密钥、也无论优先级更高载体是否命中，转发上游前都会从 `URL.RawQuery` 中**剥离所有名为 `key` 的段**（解码后参数名为 `key` 的段全部移除；其余段保持原始字节顺序）。
   - 仅 `key` 被剥离；`api_key` 等其他查询参数不会在通用鉴权阶段删除（Mistral realtime 在构造上游 URL 时额外删除 `api_key` 与 `key`）。

鉴权判定：

- 使用配置中的 AccessKey 哈希查找 `snapshot.AccessKeysByHash`。快照编译时**只把 `active` 状态密钥放入该索引**，`disabled` 密钥被省略，因此禁用密钥按未知密钥处理。
- 过期判定：`ExpiresAtMS != nil && requestStarted.UnixMilli() >= ExpiresAtMS` 则失败（`requestStarted` 为请求进入准备阶段的时间）。
- 来源 IP 限制：若密钥配置了 `AllowedPeerCIDRs`，通过 `utils.ClientIP(request)` 解析出的来源 IP 必须落在允许 CIDR 内，否则失败。
- 上述所有失败（缺失密钥、未知/禁用密钥、过期、来源 IP 不允许）对外**统一返回** `401 invalid_access_key`；日志中区分 `invalid_access_key`、`access_key_expired`、`peer_not_allowed`，响应体不暴露具体原因。
- 鉴权请求处理内部先初始化 `X-GPTLoad-Group: ""` 与 `X-GPTLoad-Attempts: 0` 响应头；即使鉴权失败（在写错误响应前）这两个头通常也会出现，后续由转发尝试更新。
- WebSocket 连接建立后，每轮/侧带/挂断会重新校验密钥哈希、ID、状态、过期时间、CIDR、Origin 与当前配置；失效时关闭连接（`ClosePolicyViolation`）或返回 `codex_live_session_not_found`/`invalid_access_key`。

示例（错误响应）：

```json
{
  "code": "invalid_access_key",
  "message": "Invalid access key."
}
```

### 2.2 协议识别、模型与 AccessKey 过滤器

协议识别只由**方法 + 路径**（以及个别路由的请求头/查询）决定，不依赖 `User-Agent`、`Authorization` 内容或模型名：

- `/v1/chat/completions` → `openai-completions`；`/v1/messages`、`/v1/messages/count_tokens` → `anthropic`。
- `/v1beta/models/:model_action`：路径校验器只接受单段 `<model>:<action>`，`action` 必须为 `generateContent`、`streamGenerateContent`、`countTokens`、`embedContent`、`batchEmbedContents` 之一且模型非空；`embedContent`/`batchEmbedContents` 解析为 `gemini-embeddings`，其余解析为 `gemini`。不匹配的路径（如缺少动作、未知动作、空模型）在鉴权前返回 `404 protocol_endpoint_not_found`。
- `/v1beta/models` → `gemini` 模型列表；`/v1beta/decisions` → `gemini-decisions`。
- `/v1/responses` 与 `/v1/responses/*resource_path` → `openai-responses`；`GET /v1/responses` 且满足 WebSocket 升级意图时进入 Responses WebSocket 模式（见 3.5）。
- `/v1/models`：`anthropic-version` 请求头去空白后非空 → `anthropic` 模型列表格式；否则 → `openai-completions` 模型列表格式。若同时 `query client_version` 非空且最终为 OpenAI 格式，则返回 Codex 客户端目录。
- `/v1/images/generations`、`/v1/images/edits` → `openai-images`；`/v1/embeddings` → `openai-embeddings`；`/v1/decisions` → `openai-decisions`；`/v1/rerank` → `rerank`；`/v1/systemone` → `decisions`；`/v1/audio/speech` → `audio-speech`。
- Mistral：`/v1/ocr`、`/v1/fim/completions`、`/v1/audio/transcriptions`、`/v1/moderations`、`/v1/chat/moderations`、`/v1/classifications`、`/mistral/v1/audio/voices`、`/mistral/v1/audio/voices/*resource_path`、`/mistral/v2/audio/voices`、`/mistral/v2/audio/voices/*resource_path`、`/v1/audio/transcriptions/realtime` 全部为 `mistral` 协议。
- Codex Live：`/v1/live`、`/v1/live/:call_id`、`/v1/live/:call_id/hangup`、`/v1/realtime/calls`、`/v1/realtime`、`/v1/realtime/calls/:call_id`、`/v1/realtime/calls/:call_id/hangup` → `codex-live`。
- `/v1/alpha/search` → `openai-responses` 协议但 operation 为 `web_search`（非流式，需 `model` 与非空 `id`）。

AccessKey 过滤器（`Filters.Groups` / `Filters.Protocols` / `Filters.Models`）语义：

- `groups`：非空时，候选分组 ID 必须属于该集合；模型列表同样只展示在允许分组中可见的模型。
- `protocols`：非空时，按**内部客户端协议 ID** 匹配当前路由解析出的协议（例如 Gemini 嵌入需允许 `gemini-embeddings`，Gemini Decisions 需允许 `gemini-decisions`，Codex 搜索需允许 `openai-responses`，Responses WebSocket 需允许 `openai-responses`，Codex Live 需允许 `codex-live`，Mistral voices 需允许 `mistral`）。过滤不匹配时无不匹配的具体错误码，通常表现为候选为空（最终 `503 no_available_candidate`）或模型列表不展示；若模型过滤器非空且请求未提供模型，则返回 `400 model_required_by_filter`。
- `models`：非空时，请求解析出的客户端模型名必须属于集合；比较的是**对外模型名**（分组模型的 `display name / ExternalName`，即配置了 `alias` 时为别名，否则为模型 ID）。模型列表只展示过滤允许的模型；自动选模预设、advisor 子模型（按外部名过滤）也遵循该集合。
- CIDR：`AllowedPeerCIDRs` 在鉴权阶段执行（见 2.1）。

模型别名（alias）与路由：

- 每个分组的模型配置包含上游模型 `ID` 与可选 `Alias`；对外名称为 `Alias`（去空白后非空）否则 `ID`。
- 路由目标把**对外模型名**映射到 `UpstreamModelID`；发往上游前用各自 dialect 的模型改写逻辑把请求体/路径中的模型改为上游模型 ID；非转换响应中把返回的模型名改写回对外模型名；模型列表展示对外名。
- 自动模型条目（AutoModels）在列表和路由中作为一个特殊对外模型名参与；其选择/绑定、参数覆盖与预算逻辑见 `internal/gateway/auto_model.go`。
- 没有模型的路由（Responses 资源操作、`/v1/responses` 的 `GET`/透传、Mistral voices、Codex Live）使用 `NoModelRouteKey` 候选；若 AccessKey 配置了非空 `models` 过滤，缺少模型时会出现 `model_required_by_filter`（Codex Live 除外，其模型来自请求体/默认值）。

### 2.3 分组选择、调度、重试、冷却、亲和与黑名单

- **候选构造**：按客户端协议、operation、路由要求（`RouteRequirementNative` / `RouteRequirementAny`）、Responses store 偏好、外部模型、advisor 模型与 AccessKey 过滤，从不可变配置快照的 `ExecutionCandidates` 索引中选出组和上游模型目标；排序为原生路由优先于转换路由、GroupID、UpstreamModelID。
- **路由模式**：`native` 表示使用上游原生协议；`converted` 表示由执行层做协议转换。若客户端请求要求原生（例如 Responses 资源操作、Gemini embeddings、Mistral 原生接口、Codex search、Codex Live、WebSocket 能力、advisor 模型、请求携带需要原生状态/工具的字段），调度器只保留满足要求的候选；否则尝试所有可用候选，首轮成功后按选定模式执行。
- **凭据健康**：凭据状态（active/disabled）、权重（组权重 × 凭据权重）、冷却（凭据级/模型级）、黑名单、重试次数与错误规则共同决定调度与健康效果。默认固定冷却 1 分钟；订阅连接使用订阅刷新冷却。错误规则/健康判定可产生模型冷却、凭据冷却、失败计数、达到阈值入黑名单、跳过整个分组等效果；失败响应还会按冷却时间设置 `Retry-After`（如 429/503 命中冷却）。
- **重试**：`Settings.RetryCount` 控制最大转发尝试次数（`retryCount + 1`，最小 1 次）。可重试的传输/上游错误会换候选或按错误规则刷新凭据；对非幂等操作（images、embeddings、rerank、decisions、live、audio、Mistral 非流式等）仅在上游提供“处理前明确拒绝”证据（`rejected_before_processing`）时才允许换候选重放。认证刷新重放和 Codex 加密续接清理重放占用同一重试预算。
- **亲和**：普通请求按提示词前缀或 `prompt_cache_key` 计算亲和键，在同组允许时优先复用之前成功过的组/凭据（受缓存容量/TTL 与组 `AffinityEnabled` 控制）；Responses 续接通过 `previous_response_id`/资源 ID 的归属绑定强制固定到原 AccessKey 名下的原凭据与组；绑定缺失时分别返回 `400 response_binding_not_found`（previous_response_id）或 `404 response_resource_not_found`（资源路径 ID）。
- **黑名单与冷却**：黑名单凭据不会进入候选；冷却中的凭据/模型在冷却到期前不会被选中。若全部候选冷却，接口会返回 `429 upstream_rate_limited`（在冷却时间已知时附带 `Retry-After`）；否则返回 `503 no_available_candidate`。
- **参数覆盖与请求头规则**：分组可配置参数覆盖（`ParameterOverrides`）与请求头 `Set/Remove/Default` 规则。参数覆盖按协议/operation/模型应用，失败且无可用候选时分别映射为 `413 request_too_large` 或 `503 parameter_override_unavailable`；`${API_KEY}` 占位符在请求头规则中使用真实上游凭据替换。转换/重写导致请求体变化时会移除旧的表示元数据头（ETag/Digest/Content-MD5 等）。

### 2.4 请求解析、内容编码与大小限制

所有 `endpointForward`（以及 WebSocket 每轮、Codex Live 创建）在进入转发前处理请求体：

- **JSON 解析**：多数 JSON 协议要求请求体为合法 UTF-8 的单个 JSON 对象，拒绝尾随值/多个 JSON 值；`model` 字段必须唯一、大小写精确为小写 `model`、非空、无首尾空白，长度上限 255 字节；`stream` 若出现必须唯一、小写、布尔；`previous_response_id` 若出现必须唯一、小写、字符串或 null。不同 dialect 另有约束（如 OpenAI Embeddings 必须 JSON 对象与合法 `input`；Rerank 的 `query`/`documents` 校验；Images edits 支持 `multipart/form-data`；Mistral 支持 JSON 与 `multipart/form-data` 提取唯一 `model` 字段；Gemini 从路径读模型）。解析/校验失败 → `400 invalid_protocol_request`。
- **Content-Encoding**（用于普通 HTTP 转发请求；模型列表为无请求体的 GET，只检查 `Accept-Encoding`；不适用于 WebSocket/Codex Live/Mistral realtime 的消息/帧）：
  - 支持：无头/空值/`identity`、单一值 `gzip`、`br`（brotli）、`deflate`（zlib）、`zstd`。
  - 多个 `Content-Encoding` 头字段、逗号分隔多编码或未知编码 → `415 unsupported_content_encoding`，响应带 `Accept-Encoding: identity, gzip, br, deflate, zstd`。
  - 编码体为空、压缩数据损坏、gzip/deflate 校验失败等 → `400 invalid_content_encoding`。
  - 请求体先按编码后大小限量读取，再按解码后大小限量；任一超过限制 → `413 request_too_large`。声明 `Content-Length` 超限也会提前拒绝。
- **请求体大小上限**：默认最大 128 MiB，按进程可用内存的 `1/14` 自动推算并限制在 `16 MiB..128 MiB` 之间（`request_body_limit.go`）；编码前后均受同一上限约束。特殊限制：Codex Live 创建体 16 MiB；Responses WebSocket 单条消息 10 MiB、单连接输入总预算 16 MiB、全局输入预算 64 MiB；Mistral realtime 帧读写上限 10 MiB。模型列表响应也有上限（见 3.15）。
- **Accept-Encoding**：模型列表与所有普通转发请求要求客户端可接受 `identity` 响应（缺失视为可接受；显式 `identity` q>0 或 `*` q>0；显式 `identity;q=0` 或 `*;q=0` 且无正向 `identity` → `406 not_acceptable`）。网关向上游强制发送 `Accept-Encoding: identity`，下游响应不保留上游 `Content-Encoding`，转发前会剥离 hop-by-hop 头、凭据类头（`Authorization`、`X-Api-Key`、`X-Goog-Api-Key` 等）、调试点头和其他禁止头。

错误示例：

```json
{
  "code": "unsupported_content_encoding",
  "message": "Unsupported Content-Encoding."
}
```

```json
{
  "code": "invalid_content_encoding",
  "message": "Invalid encoded request body."
}
```

```json
{
  "code": "request_too_large",
  "message": "Request body is too large."
}
```

```json
{
  "code": "not_acceptable",
  "message": "The gateway can only return an identity-encoded response."
}
```

### 2.5 流式 SSE、响应表示与上游错误转换

- **流式识别**：请求体 `stream: true`（OpenAI/Anthropic/Mistral 等）、Gemini `:streamGenerateContent`、Responses `GET` 的 `stream=true` 查询、AudioSpeech `stream=true` 或 `stream_format:"sse"`、Responses WebSocket 每轮固定流式。流式请求走 `ForwardStream`。
- **提交边界与重试**：响应头在首个可提交内容/终态到达前处于“未提交”状态；在未提交阶段发生的可重试传输/上游错误可换候选重试。一旦向客户端提交（写出首字节/事件），后续失败不会切换候选，而是以流终止或协议错误事件结束。部分协议要求终态事件；流完整性由协议 dialect 校验。
- **SSE 透传与处理**：原生/转换后的流以 `text/event-stream`（或各协议规定格式）转发，SSE 事件的 `data:` JSON 可能被解析用于用量、脱敏还原、模型别名改写与错误分类；`data: <json>` 帧格式保持不变或按协议转换。OpenAI 兼容流可能以非 JSON 的终止帧 `data: [DONE]` 结束，客户端应先识别 `[DONE]` 再解析其他 `data:` 帧的 JSON。上游流式响应的 `Content-Encoding` 必须为 identity，否则视为 `upstream_protocol_error`；下游流式响应也使用 identity 表示。
- **请求/响应脱敏**：配置了请求脱敏规则时，外发请求体/文本/多部分 prompt 会被脱敏（可能使用不可逆或可还原占位符）；可还原占位符在响应中尝试恢复。请求脱敏失败 → `400 request_redaction_failed`；响应无法安全恢复/校验 → `502 response_redaction_failed`（流式可能中途终止）。
- **上游错误转换**：
  - 原生路由（`native`）的上游 HTTP 非 2xx 响应：若上游返回了错误体，则按原生错误体转发（经过凭据擦除、模型别名改写、头部清理与安全表示处理），协议结构仍由上游原生协议决定；若错误体为空，则按客户端协议生成原生错误信封。
  - 当错误由**转换路由**（`converted`）产生、或上游错误体为空时，网关按客户端协议生成原生错误信封（`encodeClientErrorBody`）：
    - Anthropic：`{"type":"error","error":{"type":"...","message":"..."}}`
    - Gemini（`gemini` 协议）：`{"error":{"code":<status>,"message":"...","status":"<code/type>"}}`
    - 其他协议（默认，含 OpenAI 系、Mistral、Embeddings、Decisions、Rerank、AudioSpeech 等）：`{"error":{"message":"...","type":"...","code":"..."}}`
    - 缺少 `type` 时按 hint 映射为 `authentication_error`、`rate_limit_error`、`model_not_found` 或 `api_error`。
  - 在提交前收到上游流式错误事件（首个 `error`/错误 payload）且不可重试时，转换为网关本地 429/502 原因（见 `providerErrorReason`）：hint=rate_limited → `429 upstream_rate_limited`（可能带 `Retry-After`），否则 `502 upstream_protocol_error`。

示例（Anthropic 原生错误形态，代表性）：

```json
{
  "type": "error",
  "error": {
    "type": "rate_limit_error",
    "message": "Rate limit exceeded"
  }
}
```

```json
{
  "error": {
    "code": 502,
    "message": "Upstream request failed",
    "status": "api_error"
  }
}
```

```json
{
  "error": {
    "message": "Upstream request failed",
    "type": "api_error",
    "code": "upstream_error"
  }
}
```

### 2.6 响应头、CORS、Request ID 与调试头

- **CORS 与响应头规则（仅 `/v1` 与 `/v1beta`）**：`DownstreamHeadersMiddleware` 仅对路径等于 `/v1` 或以 `/v1/` 开头、或等于 `/v1beta` 或以 `/v1beta/` 开头的请求生效；`/mistral/*`、`/user/balance`、`/health`、Web UI 等不应用该中间件。启用 CORS 时：
  - 仅当 `Origin` 精确匹配允许来源（或允许列表包含 `*`）且 `Access-Control-Request-Method` 命中允许方法、`Access-Control-Request-Headers` 合法且被允许时，才把请求视为 preflight；preflight 以 `204 No Content` 直接结束，不进入鉴权/路由。
  - 普通响应按配置补充 `Access-Control-Allow-Origin`、`Access-Control-Allow-Credentials`、`Access-Control-Expose-Headers` 与必要的 `Vary: Origin`。
  - 响应头规则可设置或删除响应头，在所有该路径响应（包括错误响应）写头前应用；CORS 头优先覆盖同名头。`/v1/responses` 的 `OPTIONS` 只有在未命中 CORS preflight 时才会走鉴权后再被本地拒绝为 404。
- **`X-GPTLoad-Request-ID`**：`newRequestID()` 使用 `crypto/rand` 生成 RFC 4122 UUID v4（小写十六进制，版本位 4、变体位 10xx）。在普通转发与模型列表的请求流程中生成并写入响应头（生成失败时省略并记录告警）；Mistral realtime 与 Codex Live 创建也会设置；余额接口、Responses WebSocket 握手及 Codex Live sideband/hangup 不设置该响应头（WebSocket 每轮会有内部 request ID 用于日志）。
- **`X-GPTLoad-Group` / `X-GPTLoad-Attempts`**：鉴权阶段初始化为空字符串与 `0`；普通 HTTP 转发与 Codex Live 创建在每次选择候选尝试时更新为选中分组名与尝试序号（包含候选准备失败计数）；余额、模型列表、Mistral realtime、Codex Live sideband/hangup 保持初始值。
- **`X-GPTLoad-Key`** 为保留头，网关不会向客户端发出，也必须从上游请求/响应中剥离；上游响应中的调试头、hop-by-hop 头、`set-cookie`、`set-cookie2`、凭据类头、来源隐私/代理/CDN 头等会被清理。转换路由只保留有限的安全响应头白名单（`cache-control`、`content-type`、`content-length`、`content-range`、`content-encoding`、`retry-after`、常见 request-id 等）。

### 2.7 费用额度（AccessKey Cost Limit）、RPM 与并发

#### 2.7.1 费用额度语义

费用额度针对 **AccessKey 预估成本**（`internal/accessquota`）：规则分为 `total`（不自动重置）与 `periodic`（周期窗口，最小 60 秒）。核心操作：

- `Check(accessKeyID, now)`：仅判断当前是否超限；**不启动周期窗口、不扣费**。若有未用过的周期规则，`Check` 看到的是非活跃/可用状态。
- `Admit(accessKeyID, now)`：再次判定；允许时为未启动的周期规则开启窗口并返回 `Ticket`（记录规则版本与窗口 generation）；周期窗口在首次被准入执行（`Admit`，发生在首个候选就绪、真正外发尝试之前）时开始，而非 `Check` 或鉴权时。若不允许则返回带阻塞规则列表的 `Decision`。
- `Complete(ticket, estimatedCostNanoUSD)`：在请求结束后把本次**预估成本**累加到所有匹配的 ticket 规则（规则/窗口已变更则跳过）。负成本按饱和处理并记录故障；溢出按饱和处理并记录故障。
- **没有预扣/预留**：`Check`/`Admit` 只比较已累计 `used` 与上限，不冻结未来成本；多个并发请求可能在同一时点都被允许，并在各自完成后才累加成本，因此存在并发超支窗口（直到 `Complete` 结算）。周期窗口的过期/重置只在 `Admit` 时惰性发生。
- 成本估算来自本次请求的 usage/价格表、价格倍率、自动选模决策与请求审计等（`recorder.estimatedCostNanoUSD()`）；未采集到 usage 或未定价时为 0 或按已有证据结算。注意 `Complete` 在请求正常/异常结束的 defer 中执行（前提是已 `Admit` 并获得 ticket）。

**各端点组 Check / Admit / Complete 矩阵**：

| 端点组 | 费用额度 Check | Admit | Complete | 说明 |
| --- | --- | --- | --- | --- |
| `GET /v1/user/balance`、`GET /user/balance` | 否 | 否 | 否 | 在通用额度检查前直接返回；仅做请求并发控制与鉴权；无 RPM |
| `GET /v1/models`、`GET /v1beta/models` | 是（RPM 之前） | 否 | 否 | 只做 `Check`，不开启周期窗口、不记账；RPM 在 `Check` 之后 |
| Responses WebSocket（每轮 `response.create`） | 是（RPM 之前） | 是（选定候选/准备载荷后，首次请求或首次自动选模/审计时） | 是（该轮结束） | 按**轮**计费与准入；连接本身不收单次费用；失败/取消也执行已准入轮次的 Complete |
| `GET /v1/audio/transcriptions/realtime` | 由 `Admit` 承担 | 是（并发检查后、RPM/origin 之前） | 是（客户端成功升级 101 后，连接结束时以成本 0 完成） | 未成功升级时不调用 Complete；窗口可能已由 Admit 开启但成本 0 |
| Codex Live 创建（`POST /v1/live`、`POST /v1/realtime/calls`） | 是 | 否 | 否 | **仅 Check**；不启动窗口、不记录成本；请求并发名额持有到通话结束 |
| Codex Live sideband / hangup | 否 | 否 | 否 | 复用创建时占用的并发/会话，不再做费用额度/RPM/并发准入 |
| 其余 `endpointForward`（含 `/v1/messages/count_tokens`、Gemini `:countTokens`、Images、Embeddings、Decisions、Rerank、Audio Speech、Mistral HTTP、Automodel 等） | 是（RPM 之前） | 是（首个候选就绪、准备外发前；自动选模/请求审计可能提前触发） | 是（请求结束的 defer） | 候选/校验失败且未 Admit 时不开启窗口、不扣费；Admit 后即使上游失败/取消也会以当次估算完成结算 |
| `POST /v1/alpha/search` | 否 | 否 | 否 | 该路径显式置空 `quotaAdmission`，不参与费用额度；RPM/并发仍生效 |

说明：

- 费用额度超限统一返回 `429 access_key_cost_limit_exceeded`，响应体是扩展结构（见 2.8 及示例），并仅在可恢复（有 `NextAvailableAtMS`）时附带 `Retry-After` 秒数。
- WebSocket 每轮超限不是 HTTP 429，而是 JSON `error` 事件帧（含 `status: 429`、`error.type: "usage_limit_reached"`、`data` 阻塞明细）。
- 费用额度在自动选模/请求审计进行额外决策调用时，可能提前通过 `admitAutoQuota` 触发一次 `Admit`；同一请求最多一个 ticket，后续业务尝试复用。
- 配置发布与检查/准入之间若快照发生变化，返回 `503 configuration_changed`（部分路径带 `Retry-After: 1`），避免用旧配置记账。
- 余额接口：若 AccessKey 存在 `total` 规则，则 `total`/`used`/`balance` 取自该规则的 nano-USD 转美元（`/1e9`）；否则回退到持久化累计预估成本读取器，此时 `used` 为累计值、`total` 与 `balance` 为 `0`。读取器缺失/查询失败返回 `503 usage_unavailable`；配置快照变化返回 `503 configuration_changed`。成功响应始终带 `Cache-Control: no-store`。

#### 2.7.2 RPM 与并发

- **RPM**：按 AccessKey 的内存滑动 1 分钟窗口计数；`RPMLimit <= 0` 视为不限；超限返回 `429 access_key_rate_limited` 并设置 `Retry-After`（向上取整秒，范围 1..60）。应用位置：普通转发/模型列表在费用额度 `Check` 之后；Codex Live 创建在费用额度 `Check` 之后；Mistral realtime 在费用额度 `Admit` 之后；Responses WebSocket 每轮在费用额度 `Check` 之后。余额接口不检查 RPM。
- **并发**：
  - 请求级：全局并发上限 + AccessKey 并发上限（AccessKey 未配置时用默认值）；超限 `429 concurrency_limit_exceeded`。余额、模型列表、普通转发、Mistral realtime、Codex Live 创建都会占用；Responses `cancel` 操作（`POST /v1/responses/:id/cancel`）特殊跳过请求级与分组级并发占用。Codex Live 创建的请求级并发持有到通话结束（挂断/过期/上游结束）；Responses WebSocket 按轮占用请求级并发，连接数另受 WebSocket 预算限制（默认全局 128、单 Key 32，超限 `503 websocket_connection_limit`）。
  - 分组级：每个分组可配置并发上限；候选尝试前获取，尝试结束立即释放（Responses cancel 跳过；Codex Live 创建获取后若成功建立会话会随通话持有到结束）；超限同样 `429 concurrency_limit_exceeded`。
  - 资源预算：Responses WebSocket 另有 lanes 32、active 16、pending 32、messages 10 MiB、input 16 MiB/连接、global input 64 MiB、responses 1024、首个请求 30 秒等限制；见 3.5。

#### 2.7.3 429 `access_key_cost_limit_exceeded` 扩展响应

普通本地错误形状为 `{ "code": "...", "message": "..." }`（`Content-Type: application/json; charset=utf-8`）。费用额度超限是唯一具有如下扩展体的 HTTP 错误：

- 顶层仍含 `code`、`message`；
- `error` 为客户端可识别的限额错误对象：`type: "usage_limit_reached"`、`code: "access_key_cost_limit_exceeded"`、`message`，可恢复且有下次可用时间时含 `resets_at`（**epoch 秒**，ceil(next_available_at_ms/1000)）；
- `data` 含 `recoverable`、`next_available_at_ms`（不可恢复或无时间时为 `null`）、`blocking_rules` 数组（规则 `id`、`kind`、`limit_usd`、`used_usd` 以及周期规则的 `period_seconds`、`window_ends_at_ms`；total 规则这两个字段省略）；
- 可恢复时设置 `Retry-After` 头（`ceil((next_available_at_ms-now)/1000)` 秒，最小 1）；不可恢复（total 规则阻塞）时不设置 `Retry-After`，`error.resets_at` 省略。

```json
{
  "code": "access_key_cost_limit_exceeded",
  "message": "Access key estimated cost limit exceeded: 5-minute limit (available again at 2026-01-01T00:00:00Z).",
  "error": {
    "type": "usage_limit_reached",
    "code": "access_key_cost_limit_exceeded",
    "message": "Access key estimated cost limit exceeded: 5-minute limit (available again at 2026-01-01T00:00:00Z).",
    "resets_at": 1767225600
  },
  "data": {
    "recoverable": true,
    "next_available_at_ms": 1767225600000,
    "blocking_rules": [
      {
        "id": 42,
        "kind": "periodic",
        "limit_usd": "0.000010000",
        "used_usd": "0.000010000",
        "period_seconds": 300,
        "window_ends_at_ms": 1767225600000
      }
    ]
  }
}
```

### 2.8 本地错误格式与错误码表

本地错误默认由 `writeReason` 输出：

```json
{
  "code": "invalid_protocol_request",
  "message": "Invalid protocol request."
}
```

#### `internal/gateway/reason.go` 中的错误码

| HTTP | code | message | 触发/说明 |
| --- | --- | --- | --- |
| 401 | `invalid_access_key` | `Invalid access key.` | 所有数据面鉴权失败（缺失/未知/禁用/过期/CIDR 不允许）统一返回 |
| 404 | `protocol_endpoint_not_found` | `Protocol endpoint not found.` | 数据面未知路径、路径校验失败、Responses 鉴权后本地拒绝（`OPTIONS`/`CONNECT`/`TRACE` 或含 `.`/`..` 的资源路径） |
| 405 | `method_not_allowed` | `Method not allowed.` | 已知数据面路径使用未声明方法（`Allow` 头列出允许方法） |
| 400 | `invalid_protocol_request` | `Invalid protocol request.` | JSON/协议字段/模型/路径解析失败、未知 Content-Type/协议约束不满足等 |
| 400 | `response_binding_not_found` | `Previous response ownership could not be located.` | `previous_response_id` 等续接绑定不在当前 AccessKey 名下 |
| 404 | `response_resource_not_found` | `Response resource could not be located.` | `/v1/responses/:id/...` 资源 ID 归属绑定缺失 |
| 400 | `model_required_by_filter` | `A model is required by the access key filter.` | AccessKey 配置了模型过滤但请求未解析出模型 |
| 400 | `advisor_model_unavailable` | `The advisor model must be provided by the selected group and allowed by the access key.` | advisor 工具声明的模型未被分组提供或未通过模型过滤 |
| 503 | `no_available_candidate` | `No available upstream candidate.` | 无满足协议/路由/过滤/健康条件的候选 |
| 429 | `upstream_rate_limited` | `Upstream rate limit exceeded.` | 上游限流（提交前 provider 错误或全部候选冷却）；冷却时间已知时带 `Retry-After` |
| 502 | `upstream_connect_failed` | `Could not connect to an upstream service.` | 默认传输失败 |
| 504 | `upstream_timeout` | `Upstream request timed out.` | 上游超时（`context.DeadlineExceeded`/网络超时） |
| 502 | `upstream_protocol_error` | `Upstream returned an unsupported response.` | 上游响应/流不符合协议、转换失败等 |
| 502 | `response_redaction_failed` | `Response content could not be restored safely.` | 响应脱敏还原/凭据残留校验失败 |
| 422 | `protocol_conversion_unsupported` | `No upstream target could preserve or convert the request.` | 没有候选能保留或转换该协议语义 |
| 413 | `request_too_large` | `Request body is too large.` | 编码后/解码后请求体或参数覆盖后超过上限 |
| 400 | `encrypted_content_recovery_exhausted` | `Upstream rejected the continuation context after the gateway rebuilt inline history and retried once. Resend with readable conversation history or start a new conversation.` | 加密续接上下文清理后同凭据重放一次仍被拒绝 |
| 415 | `unsupported_content_encoding` | `Unsupported Content-Encoding.` | 非 supported 的请求编码/多编码；响应附 `Accept-Encoding: identity, gzip, br, deflate, zstd` |
| 400 | `invalid_content_encoding` | `Invalid encoded request body.` | 压缩体为空/损坏/校验失败 |
| 406 | `not_acceptable` | `The gateway can only return an identity-encoded response.` | 客户端 `Accept-Encoding` 排斥 `identity` |
| 500 | `model_list_too_large` | `Model list is too large.` | 模型列表超过网关响应上限（含 Codex 目录 1 MiB 上限） |
| 429 | `access_key_rate_limited` | `Access key rate limit exceeded.` | RPM 超限；带 `Retry-After`（1..60 秒） |
| 429 | `access_key_cost_limit_exceeded` | `Access key cost limit exceeded.` | 费用额度超限；扩展响应体与可选 `Retry-After` 见 2.7.3 |
| 503 | `configuration_changed` | `Configuration changed; retry the request.` | 配置快照在鉴权/检查/准入/执行间改变；部分路径带 `Retry-After: 1` |
| 503 | `parameter_override_unavailable` | `No upstream candidate could apply the configured parameter overrides.` | 所有候选均无法应用分组参数覆盖 |

#### 其他网关本地错误码（补充）

| HTTP | code | 触发/说明 |
| --- | --- | --- |
| 429 | `concurrency_limit_exceeded` | 全局/密钥/分组并发超限（`concurrency.go`） |
| 403 | `request_audit_blocked` | 请求审查护栏命中拦截规则（`request_audit.go`） |
| 400 | `request_redaction_failed` | 请求脱敏失败（`request_redaction.go`） |
| 503 | `auto_model_unavailable` | 自动选模不可用/未启用 |
| 403 | `auto_model_target_forbidden` | 自动选模入口或回退目标不允许 |
| 400 | `auto_model_operation_unsupported` | 自动选模不支持当前操作 |
| 503 | `usage_unavailable` | 余额接口累计成本读取不可用 |
| 403 | `websocket_disabled` | 当前 AccessKey 无启用 Responses WebSocket 的分组，或连接/中断时组被关闭 |
| 503 | `websocket_connection_limit` | Responses WebSocket 连接总数或单 Key 连接数超限 |
| 400 | `websocket_stream_limit_reached` | 新建命名 `stream_id` 超过 lanes 上限 |
| 503 | `websocket_input_limit` | WebSocket 输入预算（单连接/全局）耗尽 |
| 400 | `websocket_capability_unavailable` | 选中上游不支持本轮所需的 WebSocket 能力 |
| 400 | `websocket_response_not_active` | `response.interrupt` 指向不存在或已结束的响应 |
| 426 | `websocket_upgrade_required` | `GET /v1/audio/transcriptions/realtime` 未携带 WebSocket 升级 |
| 403 | `websocket_origin_rejected` | Mistral realtime 的浏览器 Origin 不在允许范围 |
| 504 | `mistral_realtime_timeout` | Mistral realtime 建立上游握手超时/上下文取消 |
| 任意上游状态（默认 502） | `mistral_realtime_upstream_failed` | Mistral realtime 上游握手失败，保留上游 HTTP 状态 |
| 503 | `codex_live_unavailable` | Codex Live 未配置/会话数满/建连或 setup 失败 |
| 404 | `codex_live_session_not_found` | 通话不存在、不属于当前 Key、已附加或已终止 |
| 上游状态（403 专用码） | `codex_live_upstream_forbidden` / `codex_live_upstream_failed` | Codex Live 创建时上游拒绝/失败 |
| 上游状态或 502 | `codex_live_sideband_failed` | Codex Live sideband 上游控制连接失败 |
| 502 | `codex_live_hangup_failed` | Codex Live 挂断未被上游确认（可重试 hangup） |

> WebSocket 协议内的本地错误不走 HTTP `{code,message}`，而是 `{type:"error", stream_id?, status, error:{type,code,message,resets_at?}, data?}` 事件帧（见 3.5）。

---

## 3. 端点分组说明

以下按端点组使用统一模板：**方法与路径 → 协议/路由行为 → 鉴权 → 参数解析（请求体/查询/头）→ 示例请求 → 示例响应 → 错误与注意事项**。除特别说明外，“鉴权”均采用 2.1 的统一 AccessKey 鉴权，请求体/编码/大小限制遵循 2.4，配额/RPM/并发遵循 2.7。

### 3.1 余额查询

覆盖路由：`data.usage`（`GET /v1/user/balance`）、`data.usage.unversioned`（`GET /user/balance`）。

- **方法与路径**：仅 `GET`。两条路径语义相同；`/user/balance` 不在 `/v1` 命名空间，因此不应用 `/v1`/`/v1beta` 的 CORS/响应头规则中间件；`/v1/user/balance` 属于 `/v1/`，会应用该中间件（若响应头规则删除或覆盖 `Cache-Control`，会覆盖下方设置的 `no-store`）。
- **协议/路由行为**：解析为 `endpointUsage`，在 `Handle` 中**先于**请求 ID、费用额度、RPM、模型列表/转发分支处理；仅获取请求级并发名额后调用 `handleUsage`。成功头 `Cache-Control: no-store`。响应不套控制面 `{code,message,data}` 包裹，直接返回余额 DTO。
- **鉴权**：统一 AccessKey 鉴权（2.1），必需。
- **参数解析**：无请求体、无业务查询参数/头要求（`key` 查询密钥仍会被提取并剥离）；来源 IP CIDR/过期在鉴权中校验。响应字段：
  - `is_active`：固定 `true`（能通过鉴权即活跃）；
  - 存在 `total` 费用额度规则时：`total=limit/1e9`、`used=used/1e9`、`balance=remaining/1e9`；
  - 无 `total` 规则时：回退到持久化累计预估成本读取器，`used=累计成本/1e9`，`total=0`、`balance=0`。
- **示例请求**：

```bash
curl -sS "$BASE_URL/v1/user/balance" \
  -H "Authorization: Bearer $ACCESS_KEY"
```

- **示例响应**（存在 total 规则的代表性响应；无 total 规则时 `total` 与 `balance` 为 `0`）：

```json
{
  "is_active": true,
  "balance": 5.2,
  "used": 4.8,
  "total": 10
}
```

- **错误与注意事项**：
  - 401 `invalid_access_key`；429 `concurrency_limit_exceeded`（请求级并发）；503 `configuration_changed`、503 `usage_unavailable`。
  - 不做费用额度 `Check`/`Admit`/`Complete`，不检查 RPM，不生成 `X-GPTLoad-Request-ID`；`X-GPTLoad-Group`/`X-GPTLoad-Attempts` 保持初始化值。
  - `Cache-Control: no-store` 在查询前设置，错误响应同样保留；但当管理员配置的响应头规则删除或覆盖 `Cache-Control` 时，`/v1/user/balance` 上的该头会被中间件改写（见 2.6）。

### 3.2 OpenAI Chat Completions

覆盖路由：`data.openai.completions`（`POST /v1/chat/completions`）。

- **方法与路径**：仅 `POST /v1/chat/completions`。
- **协议/路由行为**：客户端协议 `openai-completions`，operation `chat_completion`。根据请求能力可能需要原生或转换路由；上游响应/流按客户端协议返回；模型名按 alias 改写；支持非流式与 `stream:true` SSE 流式。适用 `/v1` CORS/响应头规则。
- **鉴权**：统一 AccessKey；可用 `Authorization: Bearer`、`x-api-key`、`x-goog-api-key` 或 `?key=`。
- **参数解析**：JSON 对象；`model` 必需且为唯一小写字段（≤255 字节，无首尾空白）；`stream` 若存在须为唯一小写布尔；`messages` 等业务字段原样透传/由转换层处理。请求体支持 2.4 的内容编码。`Accept-Encoding` 必须接受 identity。费用额度标准 Check→Admit→Complete；RPM/并发标准生效。
- **示例请求**：

```bash
curl -sS "$BASE_URL/v1/chat/completions" \
  -H "Authorization: Bearer $ACCESS_KEY" \
  -H "Content-Type: application/json" \
  -d '{"model":"gpt-4o","messages":[{"role":"user","content":"Hello"}],"stream":false}'
```

- **示例响应**（非流式代表性 JSON；上游字段由 OpenAI 协议定义）：

```json
{
  "id": "chatcmpl_123",
  "object": "chat.completion",
  "created": 1767225600,
  "model": "gpt-4o",
  "choices": [
    {
      "index": 0,
      "message": {
        "role": "assistant",
        "content": "Hello!"
      },
      "finish_reason": "stop"
    }
  ],
  "usage": {
    "prompt_tokens": 9,
    "completion_tokens": 2,
    "total_tokens": 11
  }
}
```

流式请求（`stream:true`）返回 `text/event-stream`；除流结束时的终止标记 `data: [DONE]` 外，每个 `data:` 帧为一个合法 JSON chunk（客户端必须先识别 `[DONE]` 再解析其他帧），例如：

```json
{
  "id": "chatcmpl_123",
  "object": "chat.completion.chunk",
  "created": 1767225600,
  "model": "gpt-4o",
  "choices": [
    {
      "index": 0,
      "delta": {
        "content": "Hel"
      },
      "finish_reason": null
    }
  ]
}
```

- **错误与注意事项**：常见 400 `invalid_protocol_request`、401 `invalid_access_key`、406 `not_acceptable`、413 `request_too_large`、415 `unsupported_content_encoding`/400 `invalid_content_encoding`、429（`access_key_rate_limited`、`access_key_cost_limit_exceeded`、`concurrency_limit_exceeded`、`upstream_rate_limited`）、502/504 上游传输错误、503 `no_available_candidate`/`configuration_changed`/`parameter_override_unavailable`、422 `protocol_conversion_unsupported`。响应体字段受上游协议契约约束；网关可能重写 `model` 为对外别名或做协议转换。

### 3.3 Anthropic Messages

覆盖路由：`data.anthropic.messages`（`POST /v1/messages`）、`data.anthropic.count_tokens`（`POST /v1/messages/count_tokens`）。

- **方法与路径**：均仅 `POST`。`count_tokens` 路径单独注册。
- **协议/路由行为**：
  - `/v1/messages`：客户端协议 `anthropic`，operation `chat_completion`；支持原生/转换路由与 `stream:true` SSE；支持 Anthropic 原生头部（如 `anthropic-version`）透传。若请求声明 advisor 工具，强制原生路由。
  - `/v1/messages/count_tokens`：operation `count_tokens`，强制 `stream=false`、`ObserveUsage=false`、路由要求 `any`；不采集用量但对 endpointForward 仍执行费用额度 Check/Admit/Complete（估算成本通常为 0）、RPM 与并发。
  - 适用 `/v1` CORS/响应头规则；客户端协议过滤为 `anthropic`。
- **鉴权**：统一 AccessKey；Anthropic 客户端常用 `x-api-key`，也可用 `Authorization: Bearer` 等。
- **参数解析**：JSON 对象；`model` 必需且唯一小写（≤255 字节）；`stream` 若存在为唯一小写布尔；`messages` 等字段由 Anthropic 协议校验/透传。`/v1/messages/count_tokens` 的 `stream` 即使出现也为 false 语义（解析为非流式）。请求体编码/大小限制/`Accept-Encoding` 同 2.4。
- **示例请求**：

```bash
curl -sS "$BASE_URL/v1/messages" \
  -H "x-api-key: $ACCESS_KEY" \
  -H "anthropic-version: 2023-06-01" \
  -H "Content-Type: application/json" \
  -d '{"model":"claude-sonnet-4-5","max_tokens":128,"messages":[{"role":"user","content":"Hello"}]}'
```

```bash
curl -sS "$BASE_URL/v1/messages/count_tokens" \
  -H "x-api-key: $ACCESS_KEY" \
  -H "anthropic-version: 2023-06-01" \
  -H "Content-Type: application/json" \
  -d '{"model":"claude-sonnet-4-5","messages":[{"role":"user","content":"Hello"}]}'
```

- **示例响应**（`/v1/messages` 非流式代表性 JSON）：

```json
{
  "id": "msg_123",
  "type": "message",
  "role": "assistant",
  "model": "claude-sonnet-4-5",
  "content": [
    {
      "type": "text",
      "text": "Hello!"
    }
  ],
  "stop_reason": "end_turn",
  "usage": {
    "input_tokens": 10,
    "output_tokens": 2
  }
}
```

`/v1/messages/count_tokens` 代表性响应：

```json
{
  "input_tokens": 10
}
```

流式 `/v1/messages` 的每个 SSE `data:` 帧为事件 JSON，例如：

```json
{
  "type": "message_start",
  "message": {
    "id": "msg_123",
    "type": "message",
    "role": "assistant",
    "model": "claude-sonnet-4-5",
    "content": [],
    "usage": {
      "input_tokens": 10,
      "output_tokens": 0
    }
  }
}
```

- **错误与注意事项**：Anthropic 原生错误透传或按 2.5 生成 `{"type":"error","error":{...}}`；本地错误仍为 `{code,message}`（含 `response_binding_not_found` 等不适用于普通消息的通用码）。`advisor_model_unavailable` 在 advisor 模型未由分组提供或未通过过滤时出现；`/v1/messages/count_tokens` 的 `model_required_by_filter` 同 2.2。SSE 流必须满足 Anthropic 终态事件校验，不完整流按 `upstream_protocol_error` 处理。

### 3.4 Gemini 原生接口与 Gemini Decisions

覆盖路由：`data.gemini.generate`（`POST /v1beta/models/:model_action`）、`data.gemini.models`（`GET /v1beta/models`）、`data.gemini.decisions`（`POST /v1beta/decisions`）。

- **方法与路径**：
  - `POST /v1beta/models/:model_action`：`:model_action` 为单段 `<model>:<action>`；路径校验器先于鉴权，只接受 `:generateContent`、`:streamGenerateContent`、`:countTokens`、`:embedContent`、`:batchEmbedContents`，模型段非空且不含 `/`。其他路径（缺少动作、未知动作、空模型）在鉴权前直接 `404 protocol_endpoint_not_found`。
  - `GET /v1beta/models`：Gemini 模型列表（`endpointModels`）。
  - `POST /v1beta/decisions`：Gemini 原生 Decisions（`gemini-decisions`）。
- **协议/路由行为**：
  - `:generateContent` → `gemini`，operation `chat_completion`，非流式；`:streamGenerateContent` → `gemini`，operation `chat_completion`，流式响应（典型为 SSE，如 `?alt=sse`，或上游规定的流式 chunk，按上游协议透传/转换）；`:countTokens` → `gemini`，operation `count_tokens`，非流式、`ObserveUsage=false`、路由要求 `any`；`:embedContent` / `:batchEmbedContents` → 独立协议 `gemini-embeddings`，operation `embeddings_create`，强制原生路由、`ObserveUsage=true`、非流式。
  - `GET /v1beta/models`：`endpointModels`，路由解析协议为 `gemini`，按 Gemini 模型列表格式返回；列表模型来源协议为 `gemini`、`gemini-embeddings`、`gemini-decisions`，每个来源协议仍需通过 AccessKey 的 `protocols` 过滤后才展示。
  - `POST /v1beta/decisions`：operation `decisions_create`、原生路由、非流式、`ObserveUsage=true`；仅校验公共决策外形（POST/JSON/model/非 stream），`input`、`questions` 等字段由上游校验。
  - 全部适用 `/v1beta` CORS/响应头规则。
- **鉴权**：统一 AccessKey；Gemini 客户端常用 `x-goog-api-key` 或 `?key=`（`key` 参数转发前剥离）。协议过滤按解析后的具体协议 ID 匹配：生成/计数需允许 `gemini`，嵌入需允许 `gemini-embeddings`，Decisions 需允许 `gemini-decisions`。
- **参数解析**：
  - 生成/计数/嵌入：模型从路径读取；`:embedContent`/`:batchEmbedContents` 请求体必须为 JSON 对象（`content`/`requests` 等由 dialect 校验）；路径中的模型及 body 中的 `model`/子请求模型会被改写为上游模型 ID；响应中 embedding 响应不携带模型名（原样转发）。
  - `GET /v1beta/models`：无请求体；需 `Accept-Encoding` 可接受 identity；`endpointModels` 执行费用额度 `Check`（不 Admit/Complete）后再做 RPM，`Accept-Encoding` 检查在 RPM 之后，不生成转发 recorder。
  - `POST /v1beta/decisions`：JSON 对象、`model` 必需唯一小写（≤255 字节）、`stream` 必须为 false；`state`/`questions` 若由上游格式要求需由上游校验。
  - 请求体编码/大小限制/`Accept-Encoding` 同 2.4（`:streamGenerateContent` 支持 SSE 流式）。
- **示例请求**：

```bash
curl -sS "$BASE_URL/v1beta/models/gemini-2.5-flash:generateContent" \
  -H "x-goog-api-key: $ACCESS_KEY" \
  -H "Content-Type: application/json" \
  -d '{"contents":[{"role":"user","parts":[{"text":"Hello"}]}],"generationConfig":{"maxOutputTokens":64}}'
```

```bash
curl -sS "$BASE_URL/v1beta/models/gemini-embedding-001:embedContent" \
  -H "x-goog-api-key: $ACCESS_KEY" \
  -H "Content-Type: application/json" \
  -d '{"content":{"parts":[{"text":"Hello"}]}}'
```

```bash
curl -sS "$BASE_URL/v1beta/models?key=$ACCESS_KEY"
```

```bash
curl -sS "$BASE_URL/v1beta/decisions" \
  -H "x-goog-api-key: $ACCESS_KEY" \
  -H "Content-Type: application/json" \
  -d '{"model":"gemini-2.5-flash","input":"The user is asking for a summary.","questions":{"summary":{"type":"noul","instructions":"Is a summary requested?"}}}'
```

- **示例响应**：
  - `:generateContent` 代表性 JSON：

```json
{
  "candidates": [
    {
      "content": {
        "role": "model",
        "parts": [
          {
            "text": "Hello!"
          }
        ]
      },
      "finishReason": "STOP"
    }
  ],
  "usageMetadata": {
    "promptTokenCount": 7,
    "candidatesTokenCount": 2,
    "totalTokenCount": 9
  }
}
```

  - `:streamGenerateContent` 的流式 chunk（SSE `data:` 帧或上游流式 JSON chunk）以与上述响应相同的结构逐块返回。
  - `:embedContent` 代表性 JSON：

```json
{
  "embedding": {
    "values": [
      0.1,
      0.2
    ]
  }
}
```

  - `:batchEmbedContents` 代表性 JSON：

```json
{
  "embeddings": [
    {
      "values": [
        0.1,
        0.2
      ]
    }
  ]
}
```

  - `GET /v1beta/models` 代表性 JSON：

```json
{
  "models": [
    {
      "name": "models/gemini-2.5-flash"
    }
  ]
}
```

  - `POST /v1beta/decisions` 代表性 JSON：

```json
{
  "answers": {
    "summary": {
      "type": "noul",
      "noul": 0.99,
      "confidence": 0.99
    }
  },
  "usage": {
    "total_input_tokens": 3
  }
}
```

- **错误与注意事项**：
  - 路径校验失败（未知 action/空模型等）在鉴权前 `404 protocol_endpoint_not_found`（无鉴权）；方法错误 `405 method_not_allowed`。
  - `:embedContent` / `:batchEmbedContents` 在协议过滤不匹配时可能无候选或模型列表不可见；嵌入响应不会改写模型名。
  - Gemini 错误经转换/空体时转为 `{"error":{"code":...,"message":"...","status":"..."}}`；注意 `gemini-embeddings` 的本地转换错误落入默认 OpenAI 风格错误体。
  - `:countTokens` 与 `/v1beta/models` 不采集用量（模型列表仅 Check 不记账）；`/v1beta/decisions` 不校验 `questions` 的详细结构（与 `/v1/systemone` 不同）。

### 3.5 OpenAI Responses（HTTP 资源路径与 WebSocket）

覆盖路由：`data.openai.responses`（`/v1/responses`，9 个注册方法）与 `data.openai.responses.resource`（`/v1/responses/*resource_path`，9 个注册方法）。

- **方法与路径**：
  - 两个路由均注册 `GET, POST, PUT, PATCH, HEAD, OPTIONS, DELETE, CONNECT, TRACE`。
  - 鉴权后本地拒绝规则（`rejectResponsesAfterAuthentication`）：`OPTIONS`、`CONNECT`、`TRACE` 一律 `404 protocol_endpoint_not_found`；路径不在 `/v1/responses` 之下（精确为 `/v1/responses` 或前缀 `/v1/responses/`）或资源路径任一段为 `.` / `..` 时同样 `404 protocol_endpoint_not_found`。
  - 唯一例外：命中启用的 CORS preflight 的 `OPTIONS` 会在鉴权前被中间件以 `204` 直接响应（仅 `/v1` 路径，见 2.6）。
  - `GET /v1/responses` 满足 WebSocket 升级意图时进入 Responses WebSocket 模式：
    - 判定条件：方法 `GET`、路径精确 `/v1/responses`，且 `Upgrade`/`Connection` 头按逗号拆分含大小写不敏感 `websocket`，或存在任意以 `Sec-WebSocket-` 开头的头。资源路径/其他方法不会进入 WebSocket。
- **协议/路由行为（HTTP）**：
  - 客户端协议 `openai-responses`。operation 解析（`responsesOperation`）：
    - `POST /v1/responses` → `responses_create`；
    - `POST /v1/responses/compact` → `responses_compact`；
    - `POST /v1/responses/input_tokens` → `responses_input_tokens`；
    - `GET /v1/responses/:id` → `responses_retrieve`；
    - `DELETE /v1/responses/:id` → `responses_delete`；
    - `POST /v1/responses/:id/cancel` → `responses_cancel`；
    - `GET /v1/responses/:id/input_items` → `responses_input_items`；
    - 其他方法/子路径 → `responses_passthrough`。
  - 资源类操作（retrieve/delete/cancel/input_items/passthrough）强制原生路由；create 根据 body 中的 `conversation`、`prompt` 资源引用、`background:true`、输入/工具资源引用等决定是否需要原生路由及 Responses store 偏好；compact/input_tokens 使用 `any` 路由要求但同样校验 `previous_response_id` 归属。
  - 归属绑定（`response_bindings`）：
    - 请求 body 中 `previous_response_id`（create/compact/input_tokens）必须属于当前 AccessKey，否则 `400 response_binding_not_found`；绑定时会把候选凭据限制到原凭据/组。
    - 非 create/compact/input_tokens 的资源子路径必须带首段资源 ID（空资源 ID → `400 invalid_protocol_request`）；资源 ID 归属缺失 → `404 response_resource_not_found`；绑定限制候选到原凭据/组。
  - `responses_cancel` 特殊：跳过请求级并发占用、分组并发占用与请求审查（仍执行费用额度 Check/Admit/Complete、RPM、鉴权与绑定校验）。
  - 流式：`stream:true`（或 `GET` 的查询 `stream=true`，要求唯一且为 `true`/`false`）走 SSE；响应事件遵循 OpenAI Responses 流终态要求（`RequiresTerminalEvent`）；支持脱敏还原、模型名别名改写与事件级安全处理。
- **协议/路由行为（Responses WebSocket）**：
  - 握手条件：通过鉴权后检查 AccessKey 是否存在启用的 WebSocket 分组：组存在且启用、`ResponsesWebsocketEnabled`、解析目标 `ResponsesWebsocket.Native`、且通过 AccessKey 的 groups/protocols（`openai-responses`）过滤；否则 `403 websocket_disabled`。连接预算默认全局 128 / 单 Key 32，超限 `503 websocket_connection_limit`；握手超时使用下游写超时（默认 30 秒）。
  - Origin 校验：无 `Origin` 头允许（SDK/本地客户端常见）；配置启用 CORS 时按允许来源匹配，否则要求 `http`/`https` 且主机等于请求 `Host`、无 userinfo。
  - 升级后只接受 UTF-8 JSON 文本消息（非文本关闭码 1003；非 JSON 对象关闭码 1007；非法 `stream_id` 关闭码 1008；未在 30 秒内收到首个完整请求关闭码 1001）。单条消息 ≤ 10 MiB；单连接输入预算 16 MiB；全局输入预算 64 MiB；超限关闭 1013 或返回 `websocket_input_limit`。
  - 每轮消息：
    - `{"type":"response.create", ...}`，可选 `stream_id`（lane，1..256 字节，字符集 `[A-Za-z0-9_.-]`）；可选 `store`、`generate`、`background`、`previous_response_id`、`model`、`input` 等。`background:true` 非法；`store`/`generate` 必须为布尔且参数覆盖不得篡改这些控制字段；模型必需（≤255 字节）。
    - 每轮独立执行：绑定首次配置/候选、能力校验（Multiplex/StoredResponses/Prewarm/Continuation 等 `ResponsesWebsocket` 能力）、亲和/续接绑定、自动选模、费用额度 **Check（RPM 前）→ 候选准备后 Admit → 轮次结束 Complete**、RPM、请求级并发、分组并发、请求审查（取消类不适用）、SSRF/Origin 复核、模型/参数覆盖/脱敏与响应模型别名改写。
    - 支持轮次内 `{"type":"response.interrupt","response_id":"resp_...","stream_id":"..."}` 控制消息：必须在当前生成期间立即处理；校验 `response_id` 非空/≤4096/无首尾空白，非活跃响应返回 `websocket_response_not_active`，缺少能力返回 `websocket_capability_unavailable`，授权/配置失效返回相应错误并可能关闭连接。
    - 同一 `stream_id` 的轮次按 lane 串行；不同 lane 可并发（受 active 16、pending 32、lanes 32 限制）；命名 lane 超限返回 `websocket_stream_limit_reached`；绑定失效/配置变更时冻结/关闭连接并让客户端重连（关闭码 1013 `Reconnect to retry the request.`）。
    - 上游事件按 JSON 文本帧转发；事件 `stream_id` 若存在必须与轮次 lane 一致；终端事件（`response.completed`/`response.incomplete`/`response.failed`/`error`）与 `response.done` 按状态归一化处理；失败事件在未提交前可触发同连接重试或重连。
    - 本地/协议错误以 JSON 文本帧发送：`{"type":"error","stream_id":"...","status":<http status>,"error":{"type":"invalid_request_error|rate_limit_error|authentication_error|permission_error|server_error|usage_limit_reached","code":"...","message":"...","resets_at"?},"data"?:...}`。成本额度超限帧额外带 `error.type:"usage_limit_reached"` 与 `data`（同 2.7.3 的 blocking rules 结构）。
- **鉴权**：统一 AccessKey（HTTP 与 WebSocket 握手均需）；WebSocket 在配置更新、密钥过期/禁用/删除、CIDR/Origin 变化、分组关闭或凭据变更时主动关闭连接（策略违规关闭码 1008）或结束通话。
- **参数解析**：
  - JSON 公共规则（2.4）；Responses 额外：`model` 可省略（资源操作/透传等）；若提供则≤255 字节；`previous_response_id` 唯一小写，create/compact/input_tokens 解析并校验归属；`GET` 的 `stream` 查询必须唯一且为 `true`/`false`；资源路径首段为资源 ID。
  - 请求体编码/大小限制/`Accept-Encoding` 同 2.4；请求头 `Authorization`/`x-api-key` 等由鉴权处理；`anthropic-version` 对 Responses 无影响。
- **示例请求（HTTP）**：

```bash
curl -sS "$BASE_URL/v1/responses" \
  -H "Authorization: Bearer $ACCESS_KEY" \
  -H "Content-Type: application/json" \
  -d '{"model":"gpt-4o","input":"Hello","store":false}'
```

```bash
curl -sS "$BASE_URL/v1/responses/resp_123" \
  -H "Authorization: Bearer $ACCESS_KEY"
```

```bash
curl -sS -X POST "$BASE_URL/v1/responses/resp_123/cancel" \
  -H "Authorization: Bearer $ACCESS_KEY"
```

- **示例请求（WebSocket 文本帧）**：

```json
{
  "type": "response.create",
  "model": "gpt-4o",
  "input": "Hello",
  "stream_id": "lane-a"
}
```

- **示例响应（HTTP 非流式代表性 JSON）**：

```json
{
  "id": "resp_123",
  "object": "response",
  "created_at": 1767225600,
  "status": "completed",
  "model": "gpt-4o",
  "output": [
    {
      "type": "message",
      "role": "assistant",
      "content": [
        {
          "type": "output_text",
          "text": "Hello!"
        }
      ]
    }
  ],
  "usage": {
    "input_tokens": 9,
    "output_tokens": 2,
    "total_tokens": 11
  }
}
```

- **示例响应（SSE/WebSocket 事件 JSON，代表性）**：

```json
{
  "type": "response.output_text.delta",
  "stream_id": "lane-a",
  "response_id": "resp_123",
  "delta": "Hel"
}
```

```json
{
  "type": "response.completed",
  "stream_id": "lane-a",
  "response": {
    "id": "resp_123",
    "object": "response",
    "status": "completed",
    "model": "gpt-4o"
  }
}
```

- **示例错误（WebSocket 错误帧）**：

```json
{
  "type": "error",
  "stream_id": "lane-a",
  "status": 429,
  "error": {
    "type": "usage_limit_reached",
    "code": "access_key_cost_limit_exceeded",
    "message": "Access key cost limit exceeded.",
    "resets_at": 1767225600
  },
  "data": {
    "recoverable": true,
    "next_available_at_ms": 1767225600000,
    "blocking_rules": [
      {
        "id": 42,
        "kind": "periodic",
        "limit_usd": "0.000010000",
        "used_usd": "0.000010000",
        "period_seconds": 300,
        "window_ends_at_ms": 1767225600000
      }
    ]
  }
}
```

- **错误与注意事项**：
  - 本地 HTTP 错误：`protocol_endpoint_not_found` 404（含本地拒绝）、`response_binding_not_found` 400、`response_resource_not_found` 404、`invalid_protocol_request` 400、`websocket_disabled` 403、`websocket_connection_limit` 503、`websocket_capability_unavailable` 400、`websocket_input_limit` 503、`websocket_stream_limit_reached` 400、`websocket_response_not_active` 400、费用额度/RPM/并发/上游错误同 2.7/2.8。
  - 资源路径的 `GET` 不会触发 WebSocket 模式；只有精确 `/v1/responses` 的 `GET` 且带升级意图才进入。
  - `store:false` 等无状态请求不会登记 `response_bindings`；只有原生、上游托管存储且响应声明 `object:"response"`、非 `store:false` 的响应才会在 AccessKey 名下登记归属。续接/资源读取必须由同一 AccessKey 访问。
  - 流式事件/模型别名/用量/脱敏处理彼此叠加；WebSocket 每轮独立计费，连接初建不 Check/Admit/Complete，而是在首个 `response.create` 轮次执行。

### 3.6 OpenAI Images

覆盖路由：`data.openai.images.generations`（`POST /v1/images/generations`）、`data.openai.images.edits`（`POST /v1/images/edits`）。

- **方法与路径**：均仅 `POST`。
- **协议/路由行为**：客户端协议 `openai-images`；generations → `images_generate`，edits → `images_edit`；非幂等重放策略要求上游明确“处理前拒绝”才允许换候选。生成支持原生或转换路由（`RouteRequirementAny`），编辑强制原生路由；支持 JSON 与流式（按 dialect 能力）及 edits 的 `multipart/form-data`（图片二进制部分保留，文本 prompt 可脱敏）。响应表示按不透明/二进制安全检查（凭据残留检测）处理，不做普通文本模型别名改写（除非 JSON 响应含模型字段）。
- **鉴权**：统一 AccessKey。
- **参数解析**：generations/edits 的 JSON 需 `model` 唯一小写（≤255 字节）、`stream` 若存在唯一布尔；edits 支持 `multipart/form-data` 提取 `model`、`stream` 与 prompt/图片部分（文件/字段处理由 dialect 与安全规则约束）；实际业务字段透传/转换。编码/大小/`Accept-Encoding` 同 2.4；标准费用额度 Check/Admit/Complete、RPM、并发。
- **示例请求**：

```bash
curl -sS "$BASE_URL/v1/images/generations" \
  -H "Authorization: Bearer $ACCESS_KEY" \
  -H "Content-Type: application/json" \
  -d '{"model":"gpt-image-2","prompt":"A small red square","n":1,"size":"1024x1024"}'
```

```bash
curl -sS "$BASE_URL/v1/images/edits" \
  -H "Authorization: Bearer $ACCESS_KEY" \
  -F "model=gpt-image-2" \
  -F "prompt=Add a blue dot" \
  -F "image=@input.png"
```

- **示例响应**（代表性 JSON；`b64_json`/`url` 等由上游返回）：

```json
{
  "created": 1767225600,
  "model": "gpt-image-2",
  "data": [
    {
      "b64_json": "AA=="
    }
  ]
}
```

- **错误与注意事项**：不支持/非法 Content-Type 或结构 → 400 `invalid_protocol_request`；非幂等重试限制可能使上游失败直接返回错误体/本地 502/504 而非换号；图片响应可能较大，受执行层响应体上限约束；凭据残留校验失败 → 502 `upstream_protocol_error`/`response_redaction_failed` 类错误。

### 3.7 OpenAI Embeddings

覆盖路由：`data.openai.embeddings`（`POST /v1/embeddings`）。

- **方法与路径**：仅 `POST /v1/embeddings`。
- **协议/路由行为**：客户端协议 `openai-embeddings`，operation `embeddings_create`，`RouteRequirementAny`，`ObserveUsage=true`，非流式；可走原生或转换路由；响应 `model` 字段在 alias 改写需要时改写回对外名。
- **鉴权**：统一 AccessKey；协议过滤需允许 `openai-embeddings`。
- **参数解析**：JSON 对象；`model` 必需唯一小写；`input` 必需且校验（字符串/字符串数组等，禁止 null/混合/对象，且不接受大小写别名/重复 `input`）；`stream` 若出现必须为 false（`stream:true` 拒绝）；Content-Type 若提供必须 `application/json`。请求体编码/大小限制/`Accept-Encoding` 同 2.4；费用额度/RPM/并发标准生效。
- **示例请求**：

```bash
curl -sS "$BASE_URL/v1/embeddings" \
  -H "Authorization: Bearer $ACCESS_KEY" \
  -H "Content-Type: application/json" \
  -d '{"model":"text-embedding-3-small","input":"Hello"}'
```

- **示例响应**（代表性 JSON）：

```json
{
  "object": "list",
  "model": "text-embedding-3-small",
  "data": [
    {
      "object": "embedding",
      "index": 0,
      "embedding": [
        0.1,
        0.2
      ]
    }
  ],
  "usage": {
    "prompt_tokens": 1,
    "total_tokens": 1
  }
}
```

- **错误与注意事项**：`invalid_protocol_request` 400（模型缺失、input 非法、stream:true、Content-Type 非 JSON 等）；转换路由失败时按 OpenAI 风格错误体；非幂等操作重放安全限制同 2.3。

### 3.8 OpenAI Decisions 与 Jev Decisions

覆盖路由：`data.openai.decisions`（`POST /v1/decisions`）、`data.decisions`（`POST /v1/systemone`）。Gemini 原生 Decisions `POST /v1beta/decisions` 见 3.4。

- **方法与路径**：均仅 `POST`。
- **协议/路由行为**：
  - `POST /v1/decisions`：协议 `openai-decisions`，operation `decisions_create`，`RouteRequirementAny`（允许转换路由），非流式，`ObserveUsage=true`；只校验公共决策外形，不强制 `state`/`questions` 结构。
  - `POST /v1/systemone`：协议 `decisions`，operation `decisions_create`，强制原生路由，非流式，`ObserveUsage=true`；额外严格校验 `state` 为字符串/对象/数组，`questions` 为非空对象且每个问题类型/`criteria` 合法（`choice`/`score`/`noul` 等约束）。
  - 两者响应原样透传（除模型名 alias 改写/脱敏）；`Decisions` 无流式用量（`stream` 必须为 false）。
- **鉴权**：统一 AccessKey；协议过滤分别匹配 `openai-decisions` / `decisions`。
- **参数解析**：POST + 可选 Content-Type 必须 `application/json`；JSON 对象；`model` 必需唯一小写（≤255 字节）；`stream` 若出现须为 false；`/v1/systemone` 额外校验 state/questions；不支持压缩/未知编码以外的限制同 2.4。标准费用额度、RPM、并发。
- **示例请求**：

```bash
curl -sS "$BASE_URL/v1/systemone" \
  -H "Authorization: Bearer $ACCESS_KEY" \
  -H "Content-Type: application/json" \
  -d '{"model":"decision-model","state":"The user asks for a summary.","questions":{"should_summarize":{"type":"noul","instructions":"Decide whether a summary is requested."}}}'
```

```bash
curl -sS "$BASE_URL/v1/decisions" \
  -H "Authorization: Bearer $ACCESS_KEY" \
  -H "Content-Type: application/json" \
  -d '{"model":"decision-model","state":"The user asks for a summary.","questions":{"should_summarize":{"type":"noul","instructions":"Decide whether a summary is requested."}}}'
```

- **示例响应**（`/v1/systemone` 代表性 JSON）：

```json
{
  "id": "decision-1",
  "model": "decision-model",
  "answers": {
    "should_summarize": {
      "choice": "low"
    }
  },
  "usage": {
    "input_tokens": 7,
    "output_tokens": 1
  }
}
```

`/v1/decisions` 代表性响应：

```json
{
  "id": "dec-1",
  "model": "decision-model",
  "answers": [
    {
      "name": "should_summarize",
      "type": "predicate",
      "probability": 0.99
    }
  ]
}
```

- **错误与注意事项**：`/v1/systemone` 结构校验失败 → 400 `invalid_protocol_request`；`/v1/decisions` 仅公共外形校验，细粒度结构由上游决定；不支持流式；`protocol_conversion_unsupported` 可能出现在无可用原生/转换路线时；非幂等重放安全限制同 2.3。

### 3.9 Rerank

覆盖路由：`data.rerank`（`POST /v1/rerank`）。

- **方法与路径**：仅 `POST /v1/rerank`。
- **协议/路由行为**：协议 `rerank`，operation `rerank`，强制原生路由，非流式，`ObserveUsage=true`，非幂等重放安全限制；响应模型字段在 alias 需求下改写。
- **鉴权**：统一 AccessKey；协议过滤需 `rerank`。
- **参数解析**：POST + Content-Type 若提供必须 `application/json`；JSON 对象；`model` 必需唯一小写（≤255 字节）；`stream` 必须不存在或 false；必须提供非空字符串 `query` 与非空字符串数组 `documents`；`top_n` 若提供须为正整数（不允许 0/负/非整数）；`return_documents` 若提供须为布尔；关键字段必须小写且唯一。内容编码/大小/`Accept-Encoding` 同 2.4；费用额度/RPM/并发标准。
- **示例请求**：

```bash
curl -sS "$BASE_URL/v1/rerank" \
  -H "Authorization: Bearer $ACCESS_KEY" \
  -H "Content-Type: application/json" \
  -d '{"model":"rerank-model","query":"What is GPT-Load?","documents":["GPT-Load is a gateway.","The weather is sunny."],"top_n":2}'
```

- **示例响应**（代表性 JSON）：

```json
{
  "model": "rerank-model",
  "results": [
    {
      "index": 0,
      "relevance_score": 0.98,
      "document": {
        "text": "GPT-Load is a gateway."
      }
    }
  ],
  "usage": {
    "total_tokens": 12
  }
}
```

- **错误与注意事项**：字段校验失败 → 400 `invalid_protocol_request`；没有原生 rerank 候选时可能 422 `protocol_conversion_unsupported` 或 503 `no_available_candidate`；非幂等重放限制。

### 3.10 Audio Speech

覆盖路由：`data.audio.speech`（`POST /v1/audio/speech`）。

- **方法与路径**：仅 `POST /v1/audio/speech`。
- **协议/路由行为**：协议 `audio-speech`，operation `audio_speech`，强制原生路由，非幂等重放安全限制；`Stream` 由 `stream:true` 或 `stream_format:"sse"` 决定；响应为渠道原生音频格式，可能为二进制音频（如 `audio/mpeg`）或 SSE 事件流（`stream_format:"sse"`），不做通用 JSON 结构转换。
- **鉴权**：统一 AccessKey；协议过滤需 `audio-speech`。
- **参数解析**：Content-Type 若提供必须是 `application/json` 或 `*+json`；JSON 对象；`model` 必需唯一小写（≤255 字节）；`stream` 若存在须为唯一布尔；`stream_format` 若存在必须是唯一小写的 `audio` 或 `sse`；其余语音参数透传/由渠道协议处理。内容编码/大小/`Accept-Encoding` 同 2.4；标准费用额度/RPM/并发。
- **示例请求**：

```bash
curl -sS "$BASE_URL/v1/audio/speech" \
  -H "Authorization: Bearer $ACCESS_KEY" \
  -H "Content-Type: application/json" \
  -d '{"model":"gpt-4o-mini-tts","input":"Hello","voice":"alloy","response_format":"mp3"}' \
  --output speech.mp3
```

- **示例响应**：成功时响应体通常为上游音频二进制（非 JSON），`Content-Type` 由上游/渠道决定；当 `stream_format:"sse"` 时返回 SSE，`data:` 帧为代表事件 JSON，例如：

```json
{
  "type": "speech.audio.done",
  "usage": {
    "input_tokens": 3,
    "output_tokens": 8,
    "total_tokens": 11
  }
}
```

- **错误与注意事项**：非法 Content-Type/`stream_format`/模型/流式控制字段 → 400 `invalid_protocol_request`；如果音频流未达到协议终态事件会按流错误处理；二进制响应不做 JSON 解析但会做凭据残留检查；401/406/413/415/429/5xx 同通用规则。

### 3.11 Mistral 原生 HTTP 接口（含 Voices）

覆盖路由：`data.mistral.ocr`（`POST /v1/ocr`）、`data.mistral.fim`（`POST /v1/fim/completions`）、`data.mistral.audio.transcriptions`（`POST /v1/audio/transcriptions`）、`data.mistral.voices`（`GET`/`HEAD` `/mistral/v1/audio/voices`）、`data.mistral.voices.resource`（`GET`/`HEAD` `/mistral/v1/audio/voices/*resource_path`）、`data.mistral.voices.v2`（`GET`/`HEAD` `/mistral/v2/audio/voices`）、`data.mistral.voices.v2.resource`（`GET`/`HEAD` `/mistral/v2/audio/voices/*resource_path`）、`data.mistral.moderations`（`POST /v1/moderations`）、`data.mistral.chat.moderations`（`POST /v1/chat/moderations`）、`data.mistral.classifications`（`POST /v1/classifications`）。

- **方法与路径**：
  - 6 个模型 POST 接口：`/v1/ocr`、`/v1/fim/completions`、`/v1/audio/transcriptions`、`/v1/moderations`、`/v1/chat/moderations`、`/v1/classifications`。
  - Voices 仅 `GET`/`HEAD`：v1 根/资源、v2 根/资源。资源路径校验器在鉴权前执行：接受根路径或安全的相对子路径（无空段、`.`、`..`、重复 `//`）；非法路径 `404 protocol_endpoint_not_found`。
- **协议/路由行为**：协议均为 `mistral`；operation 对应 `mistral_ocr`、`mistral_fim`、`mistral_audio_transcription`、`mistral_moderation`、`mistral_chat_moderation`、`mistral_classification`、`mistral_voices`；全部强制原生路由；除 voices 外均要求模型且禁止 `stream`（`mistralAllowsStream` 恒 false）。Voices 不带模型，属于模型无关操作；上游目标路径映射会去掉 `/mistral` 前缀：v1 voices 的对外路径 `/mistral/v1/audio/voices...` 映射到渠道 base URL（已含 `/v1`）后的 `/audio/voices...`；v2 voices 映射到 `/v2/audio/voices...`（要求渠道 base URL 以 `/v1` 结尾，取其父路径后附加 `/v2/...`）；其他 `/v1/*` 路径映射到 base URL 已含 `/v1` 的相对路径。
- **鉴权**：统一 AccessKey；协议过滤需 `mistral`；`/mistral/*` 路径不应用 `/v1`/`/v1beta` 的 CORS/响应头规则中间件。
- **参数解析**：
  - 6 个 POST：JSON 或 `multipart/form-data`（audio transcriptions 常用 multipart）。JSON 必须为对象且含唯一非空 `model`（≤255 字节），`stream` 为 true 会在 `InspectRequest` 阶段被拒绝（Mistral 原生操作均不支持流式）；multipart 的 `model` 表单字段必须唯一、无文件名、非空且无首尾空白，超长（>256 字节）拒绝（multipart 不解析 `stream` 字段，按非流式处理）。`/v1/audio/transcriptions` 额外由 dialect 读取模型；请求体编码/大小限制/`Accept-Encoding` 同 2.4。
  - Voices：无请求体；`HEAD` 响应体不写出（保留/计算 Content-Length 语义）；不接受模型查询参数要求；鉴权/过滤/标准费用额度 Check/Admit/Complete（模型无关操作同样走 endpointForward 标准配额，成本通常 0）、RPM、并发。
  - 不支持普通转发以外的自定义查询转换；查询参数原样透传（`key` 已剥离）。
- **示例请求**：

```bash
curl -sS "$BASE_URL/v1/ocr" \
  -H "Authorization: Bearer $ACCESS_KEY" \
  -H "Content-Type: application/json" \
  -d '{"model":"mistral-ocr-latest","document":{"type":"document_url","document_url":"https://example.com/doc.pdf"}}'
```

```bash
curl -sS "$BASE_URL/v1/fim/completions" \
  -H "Authorization: Bearer $ACCESS_KEY" \
  -H "Content-Type: application/json" \
  -d '{"model":"codestral-latest","prompt":"func hello() {","suffix":"}"}'
```

```bash
curl -sS "$BASE_URL/v1/audio/transcriptions" \
  -H "Authorization: Bearer $ACCESS_KEY" \
  -F "model=voxtral-mini-latest" \
  -F "file=@audio.wav"
```

```bash
curl -sS "$BASE_URL/mistral/v1/audio/voices" \
  -H "Authorization: Bearer $ACCESS_KEY"
```

```bash
curl -sS "$BASE_URL/v1/moderations" \
  -H "Authorization: Bearer $ACCESS_KEY" \
  -H "Content-Type: application/json" \
  -d '{"model":"mistral-moderation-latest","input":"Hello"}'
```

```bash
curl -sS "$BASE_URL/v1/classifications" \
  -H "Authorization: Bearer $ACCESS_KEY" \
  -H "Content-Type: application/json" \
  -d '{"model":"shieldstral","input":"Hello","labels":["safe","unsafe"]}'
```

- **示例响应**（代表性 JSON；具体字段以 Mistral 上游协议为准）：
  - `/v1/ocr`：

```json
{
  "model": "mistral-ocr-latest",
  "pages": [
    {
      "index": 0,
      "markdown": "# Sample"
    }
  ],
  "usage_info": {
    "pages_processed": 1
  }
}
```

  - `/v1/fim/completions`：

```json
{
  "id": "cmpl_123",
  "object": "chat.completion",
  "model": "codestral-latest",
  "choices": [
    {
      "index": 0,
      "message": {
        "role": "assistant",
        "content": "  return 0;\n}"
      },
      "finish_reason": "stop"
    }
  ]
}
```

  - `/v1/audio/transcriptions`：

```json
{
  "model": "voxtral-mini-latest",
  "text": "Hello world"
}
```

  - Voices（`GET /mistral/v1/audio/voices` 或 `/mistral/v2/audio/voices`）：返回上游 voices 列表 JSON（结构由上游/版本决定）；`HEAD` 返回相同头状态但无响应体。

  - `/v1/moderations` / `/v1/chat/moderations`：

```json
{
  "id": "mod_123",
  "model": "mistral-moderation-latest",
  "results": [
    {
      "categories": {
        "violence": false
      },
      "category_scores": {
        "violence": 0.01
      }
    }
  ]
}
```

  - `/v1/classifications`：

```json
{
  "id": "cls_123",
  "model": "shieldstral",
  "results": [
    {
      "label": "safe",
      "score": 0.99
    }
  ]
}
```

- **错误与注意事项**：
  - 缺失/非法模型、`stream:true`、非法 Content-Type/结构 → 400 `invalid_protocol_request`；非法 voices 路径在鉴权前 404 `protocol_endpoint_not_found`。
  - Voices v2 需要渠道 base URL 以 `/v1` 结尾，否则上游 URL 构造失败（请求无法完成，按上游协议/请求错误处理）；无有效 Mistral 候选 → 503 `no_available_candidate`。
  - Mistral 响应中的模型名在 alias 需求下改写；请求/响应脱敏适用；二进制 transcription 响应大小受限制；非幂等重放安全限制适用于这些操作。

### 3.12 Mistral Realtime Transcription WebSocket

覆盖路由：`data.mistral.realtime`（`GET /v1/audio/transcriptions/realtime`）。

- **方法与路径**：仅 `GET /v1/audio/transcriptions/realtime`，且必须是 WebSocket 升级请求。
- **协议/路由行为**：
  - 网关只服务一次 WebSocket 握手：先完成鉴权、升级检查、模型校验、并发/费用额度/RPM/Origin 检查，再选择 Mistral 渠道候选并完成**上游 WebSocket 握手**；上游握手成功后升级客户端并双向透明转发 WebSocket 帧（不解析音频或转写事件）。同一连接固定一把上游凭据；握手失败才按健康决策换候选。
  - 上游 URL 由候选渠道 `base_url` 的 `https`/`http` 换成 `wss`/`ws`，路径为 `/v1/audio/transcriptions/realtime`；查询参数重新编码，把 `model` 替换为上游模型 ID，并删除 `api_key`、`key`；其余查询参数保留；向上游发送 `Authorization: Bearer <credential>`。
  - 查询模型路由要求原生 `mistral`，operation `mistral_realtime_transcription`；候选需为 Mistral 渠道且具有非空上游模型 ID；Mistral 渠道筛选/Codex Live 模式不适用。
  - 成功握手后客户端收到 `101 Switching Protocols`；上游握手失败时保留上游 HTTP 状态（默认 502）并以 `mistral_realtime_upstream_failed` 原因为错误；最终上游 429 在冷却时间已知时设置 `Retry-After`。
  - 费用额度：在并发检查后、RPM 前执行 `Admit`（成功则开启周期窗口）；客户端升级成功 101 后，连接结束 defer `Complete(ticket, 0)`；未升级成功则不会 Complete。RPM、请求级并发、分组并发在成功建立后持有；帧读 5 分钟超时、写 30 秒超时，读写上限 10 MiB。
- **鉴权**：统一 AccessKey（含 `?key=` 或 `Authorization`/`X-Api-Key`/`X-Goog-Api-Key`；查询 `key` 转发上游前已被剥离）。Origin 校验：无 `Origin` 允许（SDK 无 Origin）；启用 CORS 时按允许来源匹配，否则要求同 `Host` 的 `http`/`https` Origin，无 userinfo。Origin 不通过返回 `403 websocket_origin_rejected`。
- **参数解析**：
  - 必须先满足 `websocket.IsWebSocketUpgrade`，否则在模型检查前直接 `426 websocket_upgrade_required`。
  - 查询参数 `model` 必填：`Query().Get("model")` 非空、无首尾空白（`TrimSpace` 后相等）、长度 ≤255 字节；否则 `400 invalid_protocol_request`。
  - 查询中的其他参数原样转发（除 `api_key`/`key` 删除）；无请求体解析；Content-Encoding/Accept-Encoding/请求体大小限制不适用于该握手路由。
- **示例请求**：

```bash
curl --include --no-buffer \
  "$BASE_URL/v1/audio/transcriptions/realtime?model=voxtral-mini-transcribe-realtime-2602" \
  -H "Authorization: Bearer $ACCESS_KEY" \
  -H "Connection: Upgrade" \
  -H "Upgrade: websocket" \
  -H "Sec-WebSocket-Version: 13" \
  -H "Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ=="
```

- **示例响应**：成功时 HTTP `101 Switching Protocols`，随后为 WebSocket 帧（非 JSON 握手体）；以下为客户端可能发送的 JSON 控制帧示例（由上游协议处理）：

```json
{
  "type": "session.update",
  "session": {
    "audio": {
      "input": {
        "format": "pcm16"
      }
    }
  }
}
```

失败示例（HTTP 426 JSON 错误体）：

```json
{
  "code": "websocket_upgrade_required",
  "message": "WebSocket upgrade is required."
}
```

- **错误与注意事项**：401 `invalid_access_key`；426 `websocket_upgrade_required`；400 `invalid_protocol_request`；429 `access_key_cost_limit_exceeded`（扩展体，见 2.7.3）、`access_key_rate_limited`（`Retry-After`）、`concurrency_limit_exceeded`；403 `websocket_origin_rejected`；503 `configuration_changed`；503 `no_available_candidate`；504 `mistral_realtime_timeout`；上游状态 `mistral_realtime_upstream_failed`。注意该路由请求在鉴权后立即处理，不进入通用 `endpointForward` 分支（另有实时转写请求日志 recorder），`X-GPTLoad-Group`/`X-GPTLoad-Attempts` 保持初始值；该路径属于 `/v1/`，因此 `DownstreamHeadersMiddleware` 的 CORS/响应头规则仍会作用于握手响应，此外 Origin 还需通过上述 WebSocket Origin 校验。

### 3.13 Codex Search

覆盖路由：`data.codex.search`（`POST /v1/alpha/search`）。

- **方法与路径**：仅 `POST /v1/alpha/search`。
- **协议/路由行为**：客户端协议 `openai-responses`，operation `web_search`，强制原生路由 `RouteRequirementNative`；非流式（`stream` 必须为 false/缺失）；`ObserveUsage=false`，跳过分组参数覆盖（`operation == web_search` 时不应用参数覆盖），但请求脱敏、模型路由/别名、认证与上游调用照常；请求按 `web_search` 特殊亲和前缀（`codex-search\x00<id>`）。**该路径显式将 `quotaAdmission` 置空，完全不参与 AccessKey 费用额度的 Check/Admit/Complete**；RPM 与请求/分组并发仍生效。适用 `/v1` CORS/响应头规则。
- **鉴权**：统一 AccessKey；协议过滤需允许 `openai-responses`（模型过滤按请求 JSON 的 `model` 字段对外名匹配）。WebSocket 不适用。
- **参数解析**：JSON 对象、有效 UTF-8、单值；`model` 必需唯一小写（≤255 字节）；`stream` 若存在为唯一小写布尔且必须为 false；`id` 字段必需为非空字符串（用于亲和与上游搜索请求）；其他字段原样透传/由上游协议处理。请求体编码/大小限制/`Accept-Encoding` 同 2.4。
- **示例请求**：

```bash
curl -sS "$BASE_URL/v1/alpha/search" \
  -H "Authorization: Bearer $ACCESS_KEY" \
  -H "Content-Type: application/json" \
  -d '{"id":"search-1","model":"gpt-5-codex","query":"GPT-Load","stream":false}'
```

- **示例响应**（代表性 JSON；上游搜索响应结构由 Codex 上游协议决定）：

```json
{
  "id": "search-1",
  "model": "gpt-5-codex",
  "results": []
}
```

- **错误与注意事项**：`id` 缺失/空、模型缺失、`stream:true`、非 JSON 等 → 400 `invalid_protocol_request`；无原生 Codex search 候选 → 422 `protocol_conversion_unsupported` 或 503 `no_available_candidate`；`/v1/alpha/search` 是唯一显式禁用费用额度准入的转发路径；RPM/并发/上游错误码同通用规则。

### 3.14 Codex Live / Realtime

覆盖路由：`POST /v1/live`（创建 A）、`GET /v1/live/:call_id`（sideband A）、`POST /v1/live/:call_id/hangup`（hangup A）；`POST /v1/realtime/calls`（创建 B）、`GET /v1/realtime`（sideband，`call_id` 查询参数）、`GET /v1/realtime/calls/:call_id`（sideband C）、`POST /v1/realtime/calls/:call_id/hangup`（hangup B）。

#### 3.14.1 创建通话：`POST /v1/live`、`POST /v1/realtime/calls`

- **方法与路径**：均 `POST`；`/v1/realtime/calls` 与 `/v1/live` 语义相同，仅成功 `Location` 与后续 sideband/hangup 路径族不同。
- **协议/路由行为**：
  - 协议 `codex-live`，operation `live_call`，强制原生路由；候选需为 Codex 渠道且具备 live 原生路由/分组 `CodexLiveMode`（`off` 被调度器排除）；客户端模型来自 session 的 `model`（默认 `gpt-live-1-codex`），上游模型 ID 等于客户端模型，必须匹配候选；建连/媒体媒体模式（`direct`/`relay`）由组配置与 `CodexLiveConfig`（ICE/UDP/公网 IP 等）决定。
  - 创建成功后注册 `liveCallSession` 并返回 SDP answer：HTTP `201 Created`、`Content-Type: application/sdp`、`Location: /v1/live/<call_id>`（来自 `/v1/live`）或 `Location: /v1/realtime/calls/<call_id>`（来自 `/v1/realtime/calls`），响应体为 SDP answer 文本（非 JSON）；设置 `X-GPTLoad-Request-ID`（生成成功时），并更新 `X-GPTLoad-Group`/`X-GPTLoad-Attempts`。
  - 会话生命周期：默认上限 `CodexLive.MaxSessions`（默认 32），超限 `503 codex_live_unavailable`；建连 setup 超时 30 秒；请求级并发与成功后的分组并发在**通话整个生命周期**持有，直到挂断/上游结束/过期清理完成；会话最长 1 小时；控制连接（sideband）需在创建后 30 秒内接入，否则过期回收。上游创建失败按健康决策重试/刷新凭据；403 映射 `codex_live_upstream_forbidden`，其他失败保留上游状态为 `codex_live_upstream_failed`；失败建连清理。
  - **费用额度：仅 `Check`**（在并发检查后、RPM 前），不做 `Admit`/`Complete`；不记录成本。RPM 检查并带 `Retry-After`；并发超限 429 `concurrency_limit_exceeded`。
- **鉴权**：统一 AccessKey（2.1）；`?key=` 会被剥离。
- **参数解析**：
  - `Content-Type` 必须可解析，支持：
    - `application/sdp` 或 `text/plain`：请求体即 SDP offer 文本；
    - `application/json`：`{"sdp":"...","session":{...}}`，`session` 省略时默认为 `{}`；
    - `multipart/form-data`：必须带 boundary，表单字段可含 `sdp`（文本）与 `session`（JSON），其余字段忽略；字段读取上限 16 MiB。
  - 整个请求体上限 16 MiB（超过 → 400 `invalid_protocol_request` 在 parse 失败路径映射；读取错误/过大统一 `invalid_protocol_request`）。
  - SDP 必须非空（去空白后）；`session` 必须为 JSON 对象；`session.model` 若存在必须为非空字符串（代码仅检查 `TrimSpace(model) == ""` 非法，未要求首尾空白完全一致），默认 `gpt-live-1-codex`，长度 ≤255 字节；非法 → 400 `invalid_protocol_request`。
- **示例请求**：

```bash
curl -sS "$BASE_URL/v1/live" \
  -H "Authorization: Bearer $ACCESS_KEY" \
  -H "Content-Type: application/json" \
  -d '{"sdp":"v=0\r\no=- 0 0 IN IP4 127.0.0.1\r\ns=-\r\nt=0 0\r\n","session":{"model":"gpt-live-1-codex"}}'
```

- **示例响应**：成功为 HTTP 201 + SDP 文本响应体；头部示意（非 JSON 响应体，故以下为字段列表）：

| 响应头/状态 | 值 |
| --- | --- |
| HTTP 状态 | `201 Created` |
| `Content-Type` | `application/sdp` |
| `Location` | `/v1/live/<call_id>` 或 `/v1/realtime/calls/<call_id>` |
| `X-GPTLoad-Request-ID` | UUID v4（生成成功时） |
| `X-GPTLoad-Group` / `X-GPTLoad-Attempts` | 选中分组名 / 尝试序号 |

错误示例（400）：

```json
{
  "code": "invalid_protocol_request",
  "message": "Invalid protocol request."
}
```

- **错误与注意事项**：401 `invalid_access_key`；400 `invalid_protocol_request`；429 `concurrency_limit_exceeded`、`access_key_rate_limited`、`access_key_cost_limit_exceeded`（扩展体）；503 `codex_live_unavailable`、`no_available_candidate`、`configuration_changed`；上游状态 `codex_live_upstream_failed`/`codex_live_upstream_forbidden`。创建后必须按 `Location` 路径使用同一 AccessKey 建立 sideband；否则会话在 30 秒后过期。

#### 3.14.2 Sideband 控制 WebSocket：`GET /v1/live/:call_id`、`GET /v1/realtime`、`GET /v1/realtime/calls/:call_id`

- **方法与路径**：仅 `GET`。`/v1/live/:call_id` 从路径读取 call ID；`/v1/realtime/calls/:call_id` 从路径读取；`/v1/realtime` 从查询参数 `call_id` 读取（缺失/空则按不存在处理），并按不同 style（`live` / `realtime-query` / `realtime-calls`）向上游拨号。
- **协议/路由行为**：
  - 在内存 `liveSessions` 中 `claim` 通话：必须存在、属于当前 AccessKey、尚未 attached、未终止；否则 `404 codex_live_session_not_found`。
  - 校验实时授权 `liveCallAuthorized`：AccessKey 仍存在/active/未过期、来源 IP 满足 CIDR、当前配置仍把原组列为该模型的 CodexLive 候选、原凭据 ID+IdentityGeneration 仍活跃；失败则结束通话（`key_revoked`）并返回 404。
  - 以上游 sideband 拨号（透传客户端的 WebSocket 子协议）成功后，再以相同子协议升级客户端（Origin 校验同 `websocketOriginAllowed`）；任一侧失败返回 `codex_live_sideband_failed`（保留上游 4xx/5xx 状态，否则 502）或 WebSocket 握手错误。
  - 成功升级后双向转发 WebSocket 帧，单帧上限 256 KiB；上游控制连接上的文本事件 `session.closed` 视为整通通话结束（有非 null `error` 为 `upstream_session_error`，否则 `upstream_session_ended`）；单轮 `response.done` 不会结束通话。客户端断开后 30 秒重连窗口内可重新 claim；超时未重连结束通话。
  - 无新增费用额度 Check/Admit/Complete、RPM 或请求级/分组并发获取；沿用创建时占用的会话/并发名额；不设置 `X-GPTLoad-Request-ID`（保持鉴权初始化的 Group/Attempts 头）。
- **鉴权**：统一 AccessKey（2.1）；同时在 claim/授权检查中复核。
- **参数解析**：无请求体；`call_id` 路径参数或 `/v1/realtime?call_id=...` 查询参数；WebSocket 子协议通过 `Sec-WebSocket-Protocol` 透传给上游并在下游协商；Origin 按 Origin 规则校验。额外查询参数不影响路由（仅 `call_id` 用于 `/v1/realtime`），但查询 `key` 已被鉴权剥离。
- **示例请求**：

```bash
curl --include --no-buffer \
  "$BASE_URL/v1/live/$CALL_ID" \
  -H "Authorization: Bearer $ACCESS_KEY" \
  -H "Connection: Upgrade" \
  -H "Upgrade: websocket" \
  -H "Sec-WebSocket-Version: 13" \
  -H "Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ=="
```

```bash
curl --include --no-buffer \
  "$BASE_URL/v1/realtime?call_id=$CALL_ID" \
  -H "Authorization: Bearer $ACCESS_KEY" \
  -H "Connection: Upgrade" \
  -H "Upgrade: websocket" \
  -H "Sec-WebSocket-Version: 13" \
  -H "Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ=="
```

- **示例响应**：成功时 HTTP `101 Switching Protocols`，随后为双向 WebSocket 控制帧（上游事件 JSON 透传）；代表性帧：

```json
{
  "type": "session.closed",
  "error": null
}
```

- **错误与注意事项**：401 `invalid_access_key`；404 `codex_live_session_not_found`；上游状态/502 `codex_live_sideband_failed`；配置变更后授权失败也会以 404 或关闭连接处理；单帧 >256 KiB 会关闭转发；未在创建后 30 秒内接入会过期；连接重连需在断开后 30 秒内；通话最长 1 小时。

#### 3.14.3 挂断：`POST /v1/live/:call_id/hangup`、`POST /v1/realtime/calls/:call_id/hangup`

- **方法与路径**：均 `POST`，路径参数 `call_id`；`/v1/live/:call_id/hangup` 为兼容旧路径，`/v1/realtime/calls/:call_id/hangup` 为 realtime 路径。
- **协议/路由行为**：查找当前 AccessKey 名下通话（不存在或归属不符 `404 codex_live_session_not_found`），复核 `liveCallAuthorized`（失败结束通话并 404）；调用 `finishCall(call, "client_hangup")` 向上游发送挂断并等待确认。上游确认（或已由上游 `session.closed` 结束）后返回 `204 No Content`（空响应体）；未能确认返回 `502 codex_live_hangup_failed`（网关会按内部重试策略重试 hangup；调用方应按错误提示重试）。成功/失败均会释放通话持有的请求/分组并发（最终清理完成时）。无新增费用额度、RPM、并发准入；不设置 `X-GPTLoad-Request-ID`。
- **鉴权**：统一 AccessKey（2.1）。
- **参数解析**：路径参数 `call_id`；无请求体/查询业务参数（查询 `key` 被剥离）。
- **示例请求**：

```bash
curl -sS -X POST "$BASE_URL/v1/realtime/calls/$CALL_ID/hangup" \
  -H "Authorization: Bearer $ACCESS_KEY"
```

- **示例响应**：`204 No Content`（无响应体）。

错误示例（502）：

```json
{
  "code": "codex_live_hangup_failed",
  "message": "Codex live hangup was not confirmed; retry the hangup request."
}
```

- **错误与注意事项**：401 `invalid_access_key`；404 `codex_live_session_not_found`；502 `codex_live_hangup_failed`；重复挂断在会话已删除后返回 404（或并发清理中按不存在处理）；挂断失败期间会话仍占用名额且不能重新 sideband 接入。

### 3.15 模型列表

覆盖路由：`data.models`（`GET /v1/models`）。`GET /v1beta/models` 见 3.4。

- **方法与路径**：仅 `GET /v1/models`。
- **协议/路由行为**：`endpointModels`。协议/格式由 `anthropic-version` 请求头决定：
  - `anthropic-version` 去空白后非空 → `anthropic` 格式；
  - 否则 `openai-completions` 格式；若此时查询参数 `client_version` 非空 → 进入 Codex 客户端目录分支，返回 `{"models":[...]}` 并附加 `Cache-Control: private, no-store`。
  - 模型集合按可见性计算：对 OpenAI 格式聚合协议 `openai-completions`、`openai-responses`、`openai-images`、`openai-embeddings`、`openai-decisions`、`codex-live`、`rerank`、`decisions`、`audio-speech`；Anthropic 仅 `anthropic`；Gemini 聚合 `gemini`、`gemini-embeddings`、`gemini-decisions`；跳过 `NoModelRouteKey` 与 CodexLive 隐藏模型；再应用 AccessKey 的 `protocols`、`models`、`groups` 过滤，包含启用的自动模型条目（若入口模型被过滤允许且存在候选）；结果按字典序排序。OpenAI 格式在目录可用时为每个模型补充 `context_length`、`max_input_tokens`、`max_completion_tokens`（省略空值）；固定占位 `created=1735689600`、`owned_by="gpt-load"`、`object="model"`；Anthropic 固定 `created_at="2025-01-01T00:00:00Z"`、`display_name=id`、`type="model"`；Gemini 返回 `{"models":[{"name":"models/<id>"}]}`。
  - 费用额度：**在 RPM 之前执行 `Check`**，但**不 `Admit`/`Complete`**（不开启周期窗口、不记账）；若配置快照变化 → 503 `configuration_changed`。RPM 超限 429 `access_key_rate_limited`（`Retry-After`）；并发超限 429 `concurrency_limit_exceeded`。`Accept-Encoding` 必须在 RPM 之后接受 `identity`，否则 406 `not_acceptable`。不进行请求体解码/Content-Encoding 解析（无请求体）。
  - 响应头：`Content-Length`、`Content-Type: application/json; charset=utf-8`；Codex 分支额外 `Cache-Control: private, no-store`；无控制面包裹；生成 `X-GPTLoad-Request-ID`（若成功）；`X-GPTLoad-Group`/`Attempts` 为初始值。
- **鉴权**：统一 AccessKey（2.1）；支持查询 `key`（会剥离）。
- **参数解析**：
  - 查询：`client_version`（仅 OpenAI 格式且非空时触发 Codex 目录；版本号按 `x.y.z` 解析，仅影响目录项字段：≥0.159.2 省略 `base_instructions`，≥0.177.0 保留 `persistent` 推理级别；Codex 目录响应体上限为 `min(modelListLimit, 1 MiB)`，超限 500 `model_list_too_large`）；其他查询忽略。
  - 头：`anthropic-version` 非空选择 Anthropic 格式（优先于 `client_version`）；`Accept-Encoding` 必须接受 identity；`Authorization`/`X-Api-Key`/`X-Goog-Api-Key` 为鉴权载体。
  - 无请求体。
- **示例请求**：

```bash
curl -sS "$BASE_URL/v1/models" \
  -H "Authorization: Bearer $ACCESS_KEY"
```

```bash
curl -sS "$BASE_URL/v1/models" \
  -H "x-api-key: $ACCESS_KEY" \
  -H "anthropic-version: 2023-06-01"
```

```bash
curl -sS "$BASE_URL/v1/models?client_version=0.177.0" \
  -H "Authorization: Bearer $ACCESS_KEY"
```

- **示例响应**：
  - OpenAI 格式：

```json
{
  "object": "list",
  "data": [
    {
      "id": "gpt-4o",
      "object": "model",
      "created": 1735689600,
      "owned_by": "gpt-load",
      "context_length": 128000,
      "max_input_tokens": 128000,
      "max_completion_tokens": 16384
    }
  ]
}
```

  - Anthropic 格式：

```json
{
  "data": [
    {
      "type": "model",
      "id": "claude-sonnet-4-5",
      "display_name": "claude-sonnet-4-5",
      "created_at": "2025-01-01T00:00:00Z"
    }
  ],
  "has_more": false,
  "first_id": "claude-sonnet-4-5",
  "last_id": "claude-sonnet-4-5"
}
```

  - Gemini 格式（`GET /v1beta/models`）：

```json
{
  "models": [
    {
      "name": "models/gemini-2.5-flash"
    }
  ]
}
```

  - Codex 目录格式（`client_version` 非空；以下为无可见模型时的合法响应，实际元素由 `clientcatalog.Build` 生成）：

```json
{
  "models": []
}
```

- **错误与注意事项**：401 `invalid_access_key`；429 `concurrency_limit_exceeded`/`access_key_cost_limit_exceeded`/`access_key_rate_limited`；406 `not_acceptable`；500 `model_list_too_large`；503 `configuration_changed`；405 `method_not_allowed`（非 GET）；未知数据面路径 404 `protocol_endpoint_not_found`。模型列表只做费用额度 Check，不开启周期窗口、不记费；若 AccessKey 的 `models` 过滤非空但未配置任何模型候选，列表可为空数组而非错误。

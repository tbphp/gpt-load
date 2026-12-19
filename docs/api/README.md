# GPT-Load API 文档

本目录按领域整理了 GPT-Load 2.x 暴露的 HTTP API，内容以当前仓库源码中的路由声明、DTO、handler 与契约测试为准，涵盖：

- 管理面 `/api/...`：访问密钥、分组、凭据/订阅阶段、模型、模型价格、代理、监控、设置与系统接口。
- 数据面 `/v1...`、`/v1beta/...`、`/mistral/...`、`/user/balance` 等客户端协议入口。
- 系统端点 `GET /health`、OAuth 回调监听端口，以及 Web UI 页面/静态资源路由。

> 示例中的 `$AUTH_KEY`、`$ACCESS_KEY`、`sk-gl-...` 均为占位符，请勿在文档、日志或提交中写入真实凭据。

## 文档导航

| 文档 | 内容 |
| --- | --- |
| [common.md](common.md) | 通用约定：鉴权、响应包裹、错误码、严格 JSON/查询解析、分页、时间与金额、幂等、审计与缓存头 |
| [access-keys.md](access-keys.md) | 访问密钥 CRUD、费用额度规则、费用额度调整/重置、密钥轮换/揭示、RPM 查询 |
| [groups.md](groups.md) | 分组列表/选项/详情/设置/渠道/模型/发现/创建/删除 |
| [credentials.md](credentials.md) | 分组凭据管理、导入/连接/测试/下载/重置额度，以及 OAuth Credential Stages |
| [models-pricing-proxies.md](models-pricing-proxies.md) | 渠道目录、项目模型、客户端目录/profile、模型发现、模型价格、出站代理 |
| [monitoring-system.md](monitoring-system.md) | 登录会话、首页与统计、健康检查、请求日志、用量、路由检查、设置、系统信息与更新、modern 投影与 RPM |
| [data-plane.md](data-plane.md) | 数据面协议入口、AccessKey 鉴权载体、路由/转发/流式/WebSocket、本地错误与配额拦截 |
| [system-callbacks-web.md](system-callbacks-web.md) | `/health`、OAuth 回调监听器、Web UI 页面/静态资源/SPA fallback 与演示模式限制 |

## 快速开始

默认监听地址由 `HOST`、`PORT` 控制（示例：`http://127.0.0.1:3001`）。

### 管理面请求

管理面使用管理员密钥（来自 `AUTH_KEY` 或 `${DATA_DIR}/auth.key`）：

```bash
curl -sS "http://127.0.0.1:3001/api/access-keys?page=1&page_size=20" \
  -H "Authorization: Bearer $AUTH_KEY"
```

成功响应使用统一包裹：

```json
{
  "code": 0,
  "message": "Success",
  "data": {}
}
```

错误响应使用字符串错误码与本地化消息：

```json
{
  "code": "VALIDATION_FAILED",
  "message": "Input validation failed"
}
```

### 数据面请求

客户端使用访问密钥（AccessKey）调用数据面：

```bash
curl -sS "http://127.0.0.1:3001/v1/models" \
  -H "Authorization: Bearer $ACCESS_KEY"
```

数据面保留各上游协议的原生响应格式；网关本地错误使用 `{ "code": "...", "message": "..." }` 结构（费用额度超限等错误有扩展结构，见 [data-plane.md](data-plane.md)）。

## 路由覆盖索引

以下索引与源码路由声明对应，便于按路径查阅分册。每个分册内的对应章节提供参数解析、示例与注意事项。

### 控制面 `/api`（94 条声明）

| 方法 | 路径 | 详细文档 |
| --- | --- | --- |
| `GET` | `/api/proxies` | [models-pricing-proxies.md](models-pricing-proxies.md) |
| `POST` | `/api/proxies` | [models-pricing-proxies.md](models-pricing-proxies.md) |
| `PUT` | `/api/proxies/:id` | [models-pricing-proxies.md](models-pricing-proxies.md) |
| `POST` | `/api/proxies/:id/reveal` | [models-pricing-proxies.md](models-pricing-proxies.md) |
| `POST` | `/api/proxies/impact` | [models-pricing-proxies.md](models-pricing-proxies.md) |
| `POST` | `/api/proxies/batch` | [models-pricing-proxies.md](models-pricing-proxies.md) |
| `POST` | `/api/proxies/import` | [models-pricing-proxies.md](models-pricing-proxies.md) |
| `POST` | `/api/proxies/:id/test` | [models-pricing-proxies.md](models-pricing-proxies.md) |
| `PUT` | `/api/proxies/test-url` | [models-pricing-proxies.md](models-pricing-proxies.md) |
| `GET` | `/api/auth/session` | [monitoring-system.md](monitoring-system.md) |
| `POST` | `/api/credential-stages/authorizations` | [credentials.md](credentials.md) |
| `POST` | `/api/credential-stages/import` | [credentials.md](credentials.md) |
| `POST` | `/api/credential-stages/import-batch` | [credentials.md](credentials.md) |
| `GET` | `/api/credential-stages/:stage_id` | [credentials.md](credentials.md) |
| `POST` | `/api/credential-stages/:stage_id/oauth-callback` | [credentials.md](credentials.md) |
| `POST` | `/api/credential-stages/:stage_id/device-poll` | [credentials.md](credentials.md) |
| `DELETE` | `/api/credential-stages/:stage_id` | [credentials.md](credentials.md) |
| `GET` | `/api/channels` | [models-pricing-proxies.md](models-pricing-proxies.md) |
| `GET` | `/api/models` | [models-pricing-proxies.md](models-pricing-proxies.md) |
| `GET` | `/api/models/client-catalog` | [models-pricing-proxies.md](models-pricing-proxies.md) |
| `POST` | `/api/models/client-catalog/preview` | [models-pricing-proxies.md](models-pricing-proxies.md) |
| `PUT` | `/api/models/client-catalog` | [models-pricing-proxies.md](models-pricing-proxies.md) |
| `GET` | `/api/models/profile` | [models-pricing-proxies.md](models-pricing-proxies.md) |
| `PUT` | `/api/models/profile` | [models-pricing-proxies.md](models-pricing-proxies.md) |
| `POST` | `/api/models/discover` | [models-pricing-proxies.md](models-pricing-proxies.md) |
| `GET` | `/api/model-prices/:id` | [models-pricing-proxies.md](models-pricing-proxies.md) |
| `GET` | `/api/model-prices` | [models-pricing-proxies.md](models-pricing-proxies.md) |
| `GET` | `/api/model-prices/sources` | [models-pricing-proxies.md](models-pricing-proxies.md) |
| `POST` | `/api/model-prices/batch` | [models-pricing-proxies.md](models-pricing-proxies.md) |
| `POST` | `/api/model-prices/sync` | [models-pricing-proxies.md](models-pricing-proxies.md) |
| `PUT` | `/api/model-prices/:id` | [models-pricing-proxies.md](models-pricing-proxies.md) |
| `POST` | `/api/model-prices/:id/reset` | [models-pricing-proxies.md](models-pricing-proxies.md) |
| `DELETE` | `/api/model-prices/:id` | [models-pricing-proxies.md](models-pricing-proxies.md) |
| `GET` | `/api/home` | [monitoring-system.md](monitoring-system.md) |
| `GET` | `/api/home/subscription-accounts` | [monitoring-system.md](monitoring-system.md) |
| `GET` | `/api/home/statistics` | [monitoring-system.md](monitoring-system.md) |
| `GET` | `/api/health` | [monitoring-system.md](monitoring-system.md) |
| `GET` | `/api/logs` | [monitoring-system.md](monitoring-system.md) |
| `GET` | `/api/logs/:request_id` | [monitoring-system.md](monitoring-system.md) |
| `GET` | `/api/usage` | [monitoring-system.md](monitoring-system.md) |
| `POST` | `/api/route/inspect` | [monitoring-system.md](monitoring-system.md) |
| `GET` | `/api/settings` | [monitoring-system.md](monitoring-system.md) |
| `POST` | `/api/settings/request-redaction/validate` | [monitoring-system.md](monitoring-system.md) |
| `POST` | `/api/settings/request-redaction/preview` | [monitoring-system.md](monitoring-system.md) |
| `PUT` | `/api/settings` | [monitoring-system.md](monitoring-system.md) |
| `GET` | `/api/system/info` | [monitoring-system.md](monitoring-system.md) |
| `GET` | `/api/system/update` | [monitoring-system.md](monitoring-system.md) |
| `GET` | `/api/modern/groups` | [monitoring-system.md](monitoring-system.md) |
| `GET` | `/api/modern/access-keys` | [access-keys.md](access-keys.md) |
| `GET` | `/api/modern/groups/usage` | [monitoring-system.md](monitoring-system.md) |
| `GET` | `/api/modern/credentials/options` | [monitoring-system.md](monitoring-system.md) |
| `GET` | `/api/modern/groups/:group_id/credentials` | [monitoring-system.md](monitoring-system.md) |
| `GET` | `/api/modern/groups/:group_id/credentials/:credential_id` | [monitoring-system.md](monitoring-system.md) |
| `GET` | `/api/modern/groups/:group_id/credentials/:credential_id/rpm` | [monitoring-system.md](monitoring-system.md) |
| `GET` | `/api/access-keys/:id/rpm` | [access-keys.md](access-keys.md) |
| `GET` | `/api/groups` | [groups.md](groups.md) |
| `GET` | `/api/groups/options` | [groups.md](groups.md) |
| `GET` | `/api/groups/:group_id` | [groups.md](groups.md) |
| `GET` | `/api/groups/:group_id/settings` | [groups.md](groups.md) |
| `POST` | `/api/groups` | [groups.md](groups.md) |
| `PUT` | `/api/groups/:group_id/settings` | [groups.md](groups.md) |
| `PUT` | `/api/groups/:group_id/channel` | [groups.md](groups.md) |
| `PUT` | `/api/groups/:group_id`（已退役，固定 404） | [groups.md](groups.md) |
| `GET` | `/api/groups/:group_id/models` | [groups.md](groups.md) |
| `PUT` | `/api/groups/:group_id/models` | [groups.md](groups.md) |
| `DELETE` | `/api/groups/:group_id` | [groups.md](groups.md) |
| `POST` | `/api/groups/:group_id/models/discover` | [groups.md](groups.md) |
| `GET` | `/api/groups/:group_id/credentials` | [credentials.md](credentials.md) |
| `POST` | `/api/groups/:group_id/credentials/download-all` | [credentials.md](credentials.md) |
| `GET` | `/api/groups/:group_id/credentials/:credential_id` | [credentials.md](credentials.md) |
| `GET` | `/api/groups/:group_id/credentials/:credential_id/quota-history` | [credentials.md](credentials.md) |
| `POST` | `/api/groups/:group_id/credentials/:credential_id/observation-refresh` | [credentials.md](credentials.md) |
| `POST` | `/api/groups/:group_id/credentials/:credential_id/refresh` | [credentials.md](credentials.md) |
| `POST` | `/api/groups/:group_id/credentials/:credential_id/reset-credits/consume` | [credentials.md](credentials.md) |
| `POST` | `/api/groups/:group_id/credentials/:credential_id/reveal` | [credentials.md](credentials.md) |
| `POST` | `/api/groups/:group_id/credentials/:credential_id/download` | [credentials.md](credentials.md) |
| `PUT` | `/api/groups/:group_id/credentials/:credential_id` | [credentials.md](credentials.md) |
| `POST` | `/api/groups/:group_id/credentials/:credential_id/restore` | [credentials.md](credentials.md) |
| `POST` | `/api/groups/:group_id/credentials/:credential_id/test` | [credentials.md](credentials.md) |
| `POST` | `/api/groups/:group_id/credentials/:credential_id/test/restore` | [credentials.md](credentials.md) |
| `POST` | `/api/groups/:group_id/credentials/batch` | [credentials.md](credentials.md) |
| `DELETE` | `/api/groups/:group_id/credentials/:credential_id` | [credentials.md](credentials.md) |
| `POST` | `/api/groups/:group_id/credentials/import` | [credentials.md](credentials.md) |
| `POST` | `/api/groups/:group_id/credentials/connect/inspect` | [credentials.md](credentials.md) |
| `POST` | `/api/groups/:group_id/credentials/connect` | [credentials.md](credentials.md) |
| `POST` | `/api/access-keys` | [access-keys.md](access-keys.md) |
| `GET` | `/api/access-keys/options` | [access-keys.md](access-keys.md) |
| `POST` | `/api/access-keys/:id/reveal` | [access-keys.md](access-keys.md) |
| `POST` | `/api/access-keys/:id/rotate` | [access-keys.md](access-keys.md) |
| `GET` | `/api/access-keys` | [access-keys.md](access-keys.md) |
| `PUT` | `/api/access-keys/:id` | [access-keys.md](access-keys.md) |
| `POST` | `/api/access-keys/:id/cost-limits/adjust` | [access-keys.md](access-keys.md) |
| `POST` | `/api/access-keys/:id/cost-limits/reset` | [access-keys.md](access-keys.md) |
| `DELETE` | `/api/access-keys/:id` | [access-keys.md](access-keys.md) |

说明：`PUT /api/groups/:group_id`（`control.groups.retired-update`）仍注册在路由表中，但 handler 固定返回 `404 ROUTE_NOT_FOUND`，并非 `405`。

### 数据面（37 条声明）

| 方法 | 路径 | 协议/用途 | 详细文档 |
| --- | --- | --- | --- |
| `GET` | `/v1/user/balance` | 余额查询（旧路径） | [data-plane.md](data-plane.md) |
| `GET` | `/user/balance` | 余额查询 | [data-plane.md](data-plane.md) |
| `POST` | `/v1/chat/completions` | OpenAI Chat Completions | [data-plane.md](data-plane.md) |
| `POST` | `/v1/messages` | Anthropic Messages | [data-plane.md](data-plane.md) |
| `POST` | `/v1/messages/count_tokens` | Anthropic Token 计数 | [data-plane.md](data-plane.md) |
| `POST` | `/v1beta/models/:model_action` | Gemini 生成/计数/嵌入 | [data-plane.md](data-plane.md) |
| `GET` | `/v1beta/models` | Gemini 模型列表 | [data-plane.md](data-plane.md) |
| `POST` | `/v1beta/decisions` | Gemini Decisions | [data-plane.md](data-plane.md) |
| `GET` | `/v1/models` | OpenAI/Anthropic 模型列表 | [data-plane.md](data-plane.md) |
| `GET/POST/PUT/PATCH/HEAD/OPTIONS/DELETE/CONNECT/TRACE` | `/v1/responses` | OpenAI Responses（含 WebSocket 升级） | [data-plane.md](data-plane.md) |
| `GET/POST/PUT/PATCH/HEAD/OPTIONS/DELETE/CONNECT/TRACE` | `/v1/responses/*resource_path` | OpenAI Responses 资源路径 | [data-plane.md](data-plane.md) |
| `POST` | `/v1/images/generations` | OpenAI Images | [data-plane.md](data-plane.md) |
| `POST` | `/v1/images/edits` | OpenAI Images 编辑 | [data-plane.md](data-plane.md) |
| `POST` | `/v1/embeddings` | OpenAI Embeddings | [data-plane.md](data-plane.md) |
| `POST` | `/v1/decisions` | OpenAI Decisions | [data-plane.md](data-plane.md) |
| `POST` | `/v1/rerank` | Rerank | [data-plane.md](data-plane.md) |
| `POST` | `/v1/systemone` | Decisions | [data-plane.md](data-plane.md) |
| `POST` | `/v1/audio/speech` | Audio Speech | [data-plane.md](data-plane.md) |
| `POST` | `/v1/ocr` | Mistral OCR | [data-plane.md](data-plane.md) |
| `POST` | `/v1/fim/completions` | Mistral FIM | [data-plane.md](data-plane.md) |
| `POST` | `/v1/audio/transcriptions` | Mistral 语音转写 | [data-plane.md](data-plane.md) |
| `GET` | `/v1/audio/transcriptions/realtime` | Mistral 实时 WebSocket | [data-plane.md](data-plane.md) |
| `GET/HEAD` | `/mistral/v1/audio/voices` | Mistral Voices v1 | [data-plane.md](data-plane.md) |
| `GET/HEAD` | `/mistral/v1/audio/voices/*resource_path` | Mistral Voices v1 资源 | [data-plane.md](data-plane.md) |
| `GET/HEAD` | `/mistral/v2/audio/voices` | Mistral Voices v2 | [data-plane.md](data-plane.md) |
| `GET/HEAD` | `/mistral/v2/audio/voices/*resource_path` | Mistral Voices v2 资源 | [data-plane.md](data-plane.md) |
| `POST` | `/v1/moderations` | Mistral Moderations | [data-plane.md](data-plane.md) |
| `POST` | `/v1/chat/moderations` | Mistral Chat Moderations | [data-plane.md](data-plane.md) |
| `POST` | `/v1/classifications` | Mistral Classifications | [data-plane.md](data-plane.md) |
| `POST` | `/v1/alpha/search` | Codex Search（Responses 协议） | [data-plane.md](data-plane.md) |
| `POST` | `/v1/live` | Codex Live 创建 | [data-plane.md](data-plane.md) |
| `GET` | `/v1/live/:call_id` | Codex Live Sideband WebSocket | [data-plane.md](data-plane.md) |
| `POST` | `/v1/live/:call_id/hangup` | Codex Live 挂断（旧路径） | [data-plane.md](data-plane.md) |
| `POST` | `/v1/realtime/calls` | Codex Live 创建（realtime 路径） | [data-plane.md](data-plane.md) |
| `GET` | `/v1/realtime` | Codex Live Sideband | [data-plane.md](data-plane.md) |
| `GET` | `/v1/realtime/calls/:call_id` | Codex Live Sideband（realtime 路径） | [data-plane.md](data-plane.md) |
| `POST` | `/v1/realtime/calls/:call_id/hangup` | Codex Live 挂断 | [data-plane.md](data-plane.md) |

### 系统、回调与 Web UI

| 方法 | 路径/端口 | 说明 | 详细文档 |
| --- | --- | --- | --- |
| `GET` | `/health` | 无鉴权健康检查，直接返回状态与版本 | [system-callbacks-web.md](system-callbacks-web.md) |
| `GET` | `http://localhost:1455/auth/callback` | Codex OAuth 回调（固定端口） | [system-callbacks-web.md](system-callbacks-web.md) |
| `GET` | `http://localhost:54545/callback` | Claude OAuth 回调（固定端口） | [system-callbacks-web.md](system-callbacks-web.md) |
| `GET` | `http://localhost:51121/oauth-callback` | Antigravity OAuth 回调（固定端口） | [system-callbacks-web.md](system-callbacks-web.md) |
| `GET` | `http://127.0.0.1:17326/callback` | Devin OAuth 回调（固定端口） | [system-callbacks-web.md](system-callbacks-web.md) |
| `GET` | `/`、`/login`、`/import`、`/groups`、`/groups/:id`、`/access-keys`、`/monitor`、`/models`、`/proxies`、`/settings` | Classic 页面入口（均返回同一 HTML 入口） | [system-callbacks-web.md](system-callbacks-web.md) |
| `GET` | `/monitor/usage`、`/monitor/logs`、`/monitor/health`、`/monitor/inspector` | Modern 独有页面入口 | [system-callbacks-web.md](system-callbacks-web.md) |
| `GET` | `/favicon.svg`、`/theme-bootstrap.js`、`/assets/*filepath` | 内嵌静态资源 | [system-callbacks-web.md](system-callbacks-web.md) |
| `GET` | 其他 HTML 请求 | SPA fallback（返回 index，HTTP 404） | [system-callbacks-web.md](system-callbacks-web.md) |

## 文档维护约定

- 以源码路由表和 DTO 为唯一事实来源；接口行为变化时同步更新对应分册与索引。
- 示例仅使用占位密钥与合成数据，不包含真实 `AUTH_KEY`、`ENCRYPTION_KEY`、AccessKey 或上游凭据。
- 若文档与实现不一致，以源码、测试与可执行验证结果为准，并尽快修正文档。

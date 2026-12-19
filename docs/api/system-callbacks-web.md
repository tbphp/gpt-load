# 系统端点、OAuth 回调与 Web UI

本文档描述主 HTTP 服务上不属于数据面/控制面 JSON API 的系统端点：`GET /health`、固定端口的 OAuth 回调监听器、Web UI 页面与静态资源、SPA fallback，以及演示模式限制。内容依据：

- `internal/app/http_routes.go`、`internal/webui/http_routes.go`、`server.go`、`page_routes.go`、`page_routes.json`、`modern_page_routes.json`
- `internal/control/oauth_callback.go`、`server.go`、`credential_stages.go`、`strict_json.go`
- `internal/subscription/runtime/runtime.go`、`internal/subscription/providers/*`、`third_party/cpaembedded/embedded/*`
- `internal/demo/policy.go`、`demo.go`
- `internal/container/container.go`、`Dockerfile`、`docker-compose.yml`、`main.go`
- `web/src/frontends/modern/router.ts`、`web/README.md`

> 示例中的 `$BASE_URL`、`$ACCESS_KEY`、`$AUTH_KEY`、`state-one`、`authorization-code` 等均为占位符。

## 1. GET /health

- **方法与路径**：`GET /health`（系统模块 `system.health`，模式 `OwnerSystem`，鉴权策略 `none`）。
- **协议/路由行为**：直接返回进程状态与版本号；无控制面 `{code,message,data}` 包裹，不读配置快照之外的业务状态，不检查数据库/上游。响应为 `200 OK`、`Content-Type: application/json; charset=utf-8`，无 `Cache-Control` 特殊设置。字节码版本来自 `internal/platform/version.Version`（开发构建默认 `2.0.0-dev`，发布构建由 `-ldflags -X ...version.Version=<VERSION>` 注入）。
- **鉴权**：无需鉴权。
- **参数解析**：无请求体、无查询参数或自定义头要求；以 `/health` 为命名空间的未知路径（如 `/health/unknown`）由系统模块的 404 处理，返回 `404` 且响应体为空，**不会落入 Web SPA fallback**。非 `GET` 方法由路由注册表返回 `405`（`Allow: GET`，空响应体）。
- **示例请求**：

```bash
curl -sS "$BASE_URL/health"
```

- **示例响应**：

```json
{
  "status": "ok",
  "version": "2.0.0-dev"
}
```

- **错误与注意事项**：
  - `/health` 是 Docker Compose healthcheck 的探针路径（`wget --spider http://localhost:${PORT}/health`）。
  - 没有 `code`/`message` 包裹，不要按控制面/数据面错误格式解析。
  - `/health/*` 返回空 404，不是 SPA HTML；在演示模式下 `GET /health` 仍被放行。

## 2. OAuth 回调监听器（独立端口）

OAuth 回调不是 `/api` 下的 Gin 路由，也不是主 HTTP 服务的一部分。`internal/control/oauth_callback.go` 中的 `OAuthCallbackManager` 为每个需要本机浏览器 OAuth 的订阅渠道启动独立的 `http.Server`（`net.Listen("tcp", host:port)`），不经过 Gin 路由注册表、控制面鉴权、数据面鉴权、演示中间件或 i18n 中间件。

### 2.1 固定回调端点与端口

固定回调 URI 由各订阅驱动声明，并在编译订阅运行时按“固定 loopback HTTP 端点”校验：仅允许 `localhost` 或 `127.0.0.1`，必须为 `http`、带显式端口、路径非空、无查询/片段/userinfo、`RawQuery`/`ForceQuery` 为空且为规范小写形式。

| 驱动/渠道 | 固定回调 URI | 端口 | 固定路径 | 是否在 Dockerfile `EXPOSE` / Compose `ports` 发布 |
| --- | --- | --- | --- | --- |
| Codex | `http://localhost:1455/auth/callback` | 1455 | `/auth/callback` | 是 / 是 |
| Claude | `http://localhost:54545/callback` | 54545 | `/callback` | 是 / 是 |
| Antigravity | `http://localhost:51121/oauth-callback` | 51121 | `/oauth-callback` | 是 / 是 |
| Devin | `http://127.0.0.1:17326/callback` | 17326 | `/callback` | 否 / 否 |

说明：

- `Dockerfile` 中 `EXPOSE 3001 1455 54545 51121`；`docker-compose.yml` 发布 `1455`、`54545`、`51121` 三个回调端口，未发布 Devin 的 `17326`。`EXPOSE` 只是镜像元数据，实际容器内仍可绑定 17326；容器外无法通过 Compose 映射访问它，除非另行发布端口。
- 回调监听器只在需要时按需启动：`EnsureStarted(spec)` 在发起浏览器 OAuth 授权时调用（`handleBeginCredentialAuthorization`），并在启动时对仍处于 `pending_authorization` 且未过期的 Credential Stage 所属渠道恢复启动（`OAuthCallbackManager.Run`）；以 `RedirectURI` 为键保持幂等。监听失败仅记录告警日志，不会阻止使用手动回调回退接口。
- 不同驱动共享同一固定回调 URI 会在订阅运行时编译阶段报错；各驱动使用独立端口/路径，监听器彼此独立。

### 2.2 监听地址与容器发布

- 默认监听主机：`127.0.0.1`。
- 若主服务配置 `HOST` 为 `0.0.0.0` 或 `::`，且监听器尚未启动（在新服务器初始化时 `configureForServerHost` 调用），回调监听器改为绑定该通配主机字符串（`0.0.0.0` / `::`），以支持容器端口转发；其他 `HOST`（如具体网卡地址）不会改变回调监听主机，仍为 `127.0.0.1`。
- Docker Compose 在容器内设置 `HOST: 0.0.0.0`，因此容器内回调监听器绑定 `0.0.0.0`；宿主机发布地址为 `${OAUTH_CALLBACK_BIND_ADDRESS:-${HOST:-127.0.0.1}}`，默认仅绑定宿主机 `127.0.0.1`。`BIND_ADDRESS` 只影响主服务端口，不影响 OAuth 回调发布地址。
- 主服务 `PORT` 与回调端口互不冲突；同一宿主上多个默认 Compose 实例会因固定端口（1455/54545/51121）冲突，README 也提示了这一点。

### 2.3 回调监听器请求契约

四个固定端点的行为一致，仅 `spec.RedirectURI`（主机/端口/路径）不同。

- **方法与路径**：
  - 只接受 `GET`；非 `GET` 返回 `405 Method Not Allowed`，`Allow: GET`，响应体为 `http.Error` 文本（`Method not allowed\n`）。
  - 请求路径必须与驱动声明的固定路径精确相等；不相等返回 `404 Not Found`（`http.NotFound`，文本 `404 page not found\n`）。
  - 无论方法/路径/查询是否有效，响应都先写入统一安全响应头（见下）。监听器配置 `ReadHeaderTimeout: 10s`、`IdleTimeout: 30s`、`MaxHeaderBytes: 32 KiB`。
- **鉴权**：无 HTTP 鉴权；安全性依赖一次性 OAuth `state`（数据库中以 `encryption.Hash("oauth-state/v1|"+state)` 存储哈希）与固定回调端点的绑定。回调必须匹配一个未过期、状态为 `pending_authorization` 的 Credential Stage，且该 Stage 所属渠道的固定回调 URI 必须等于当前监听的驱动端点；跨驱动端点使用另一个驱动的 state 会被判定无效，且不会消耗原 Stage（仍保持 pending）。
- **参数解析（查询参数）**：
  - `state`：必须恰好出现 **一次**，且 `TrimSpace(state)` 非空；重复或空白 → 无效请求。
  - 两条互斥分支：
    1. **Provider 错误分支**：`error` 恰好出现一次且 `TrimSpace(error)` 非空、且不存在任何 `code` 参数值；`error_description` 最多出现一次（可选，值不参与后续处理/不回显）；满足则把 Stage 标记为失败（`access_denied` 对应 `authorization_denied`，其他为 `authorization_failed`）。
    2. **授权码分支**：`code` 恰好出现一次且 `TrimSpace(code)` 非空，且不存在任何 `error` 参数值（即使为空值也算存在）、不存在任何 `error_description` 参数值。满足则用 `state` 哈希查找 Stage 并执行 token 交换。
  - 其他参数（如 `iss`、`scope`）被忽略；重复 `state`/`code`/`error`、`state` 为空、`error` 为空、`error` 与 `code` 并存、`code` 带 `error_description` 等均判为无效请求。
  - 所有查询结果（成功/拒绝/无效/过期/交换失败）均返回 HTTP `200` 与 `text/html; charset=utf-8` 结果页；**不会**发送 `Location` 重定向。
- **响应头**（所有回调响应统一设置）：
  - `Cache-Control: no-store`
  - `Pragma: no-cache`
  - `Referrer-Policy: no-referrer`
  - `Content-Security-Policy: default-src 'none'; style-src 'unsafe-inline'; script-src 'sha256-<sha256(oauthResultScript) base64>'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'`
  - `X-Content-Type-Options: nosniff`
  - 结果页额外有 `Content-Type: text/html; charset=utf-8`、`Content-Language: zh-CN`。
- **响应体**：固定中文（`zh-CN`）结果页面，不根据 `Accept-Language` 切换；内联 CSS 与带 CSP 哈希的关闭/自动关闭脚本；结果可能包含：
  - 成功：标题“授权已完成”，状态“已完成”，如上游返回账号掩码则在页面显示已授权账号（HTML 转义），页面尝试 2 秒后自动关闭并提供“关闭并返回”按钮；
  - 拒绝：标题“授权未完成”，状态“已取消”；
  - 过期：标题“授权会话已过期”，状态“已过期”；
  - 交换失败：标题“换取凭据时失败”，状态“需要处理”，提示回调地址不能重复使用；
  - 无效请求：标题“无法识别这次授权”，状态“无效请求”。
  - 页面不包含授权码、`error_description` 或密钥；所有动态文本均经 HTML 转义。
- **示例请求**：

```bash
curl -sS "http://localhost:1455/auth/callback?state=state-one&code=authorization-code"
```

```bash
curl -sS "http://localhost:54545/callback?state=state-one&code=authorization-code"
```

```bash
curl -sS "http://localhost:51121/oauth-callback?state=state-one&code=authorization-code"
```

```bash
curl -sS "http://127.0.0.1:17326/callback?state=state-one&code=authorization-code"
```

Provider 拒绝示例：

```bash
curl -sS "http://localhost:1455/auth/callback?state=state-one&error=access_denied&error_description=User+denied+access"
```

- **示例响应**（结果页为 HTML，不是 JSON；以下为响应头与结果语义示意，响应体为中文 HTML 结果页）：

| 场景 | HTTP 状态 | 结果页标题/状态 | 对 Credential Stage 的影响 |
| --- | --- | --- | --- |
| 无效查询（重复/缺失/空白 state 等） | 200 | 无法识别这次授权 / 无效请求 | 不修改 Stage |
| 有效 `error` | 200 | 授权未完成 / 已取消 | Stage 置为 `failed`，错误码 `authorization_denied`（`access_denied`）或 `authorization_failed` |
| 有效 `code`，交换成功 | 200 | 授权已完成 / 已完成（可显示账号掩码） | Stage 置为 `ready`（保存加密凭据） |
| 有效 `code` 但 Stage 已过期 | 200 | 授权会话已过期 / 已过期 | 按过期处理（其他分支下过期 Stage 可能被归为无效请求） |
| state 无效/不匹配/跨端点 | 200 | 无法识别这次授权 / 无效请求 | 不修改 Stage（跨端点时原 pending Stage 保留） |
| token 交换失败 | 200 | 换取凭据时失败 / 需要处理 | 明确拒绝则 `failed`（`authorization_exchange_rejected`），否则 `outcome_unknown`；不能重复使用同一回调 |
| 非 GET 方法 | 405 | 纯文本 `Method not allowed` | 不处理 Stage |
| 路径不匹配 | 404 | 纯文本 `404 page not found` | 不处理 Stage |

- **错误与注意事项**：
  - 成功页的账户掩码来自完成结果（`Account.EmailMask`），若为空不显示账号区；结果页不回显 `code`/`error_description`/原始 state。
  - 同一 `state` 的 Stage 在有效 code 回调时会在事务中从 `pending_authorization` 原子切换为 `exchanging` 并清空 `oauth_state_hash`，因此重放同一回调不会再次交换；交换失败后页面文案明确提示“回调地址不能重复使用”。
  - 回调监听器与主 HTTP 服务独立，不应用 `/api` 鉴权/演示守卫；如果监听器未启动（端口占用等），只能使用 2.4 的手动回调回退。

### 2.4 手动回调回退：`POST /api/credential-stages/:stage_id/oauth-callback`

用于浏览器无法访问本机回调端口（远程开发/SSH 转发等）时，将完整回调 URL 粘贴回控制面完成同一套 state/code/error 处理。

- **方法与路径**：`POST /api/credential-stages/:stage_id/oauth-callback`（控制面路由名 `control.credential-stages.oauth-callback`，前缀 `/api`，`Auth: control`，带 mutation 审计包装）。`stage_id` 取自路径并 `TrimSpace`，为空返回授权状态无效错误。
- **协议/路由行为**：控制面鉴权后解析严格 JSON，调用 `CompleteCredentialAuthorizationCallback(ctx, stageID, callbackURL)`：从 Stage 所属渠道取得固定回调规范 `callbackSpec`，校验 URL 与查询参数，再复用与监听器相同的 `completeCredentialAuthorization`/`failCredentialAuthorization` 逻辑；不要求本地监听器已启动。成功与失败均以控制面 JSON 包裹返回；设置 `Cache-Control: no-store`、`Pragma: no-cache`（`setSecretResponseHeaders`）。
- **鉴权**：控制面鉴权（`internal/control/auth.go`）：`Authorization: Bearer <token>`，token 可为管理员 `AUTH_KEY`（admin）或配置的 AccessKey。**AccessKey 主体只能访问有限的只读 GET 路由白名单**（`/api/auth/session`、`/api/home`、`/api/home/statistics`、`/api/models`、`/api/usage`、`/api/logs`、`/api/logs/:request_id`）；本路由是 POST，AccessKey 主体会得到 `403 FORBIDDEN`。因此实际上需要管理员密钥。演示模式下该路由不在白名单，返回 `403 DEMO_RESTRICTED`（见第 4 节）。
- **参数解析**：
  - 请求体必须是严格 JSON 对象：最大 32 MiB；拒绝重复字段、未知字段、非对象、尾随多个 JSON 值；字段 `callback_url`（字符串）为完整回调 URL。
  - `callback_url` 校验（`parseManualOAuthCallbackURL`）：去空白后非空且长度 ≤16 KiB；必须为绝对 URL；scheme 必须为 `http`（大小写不敏感）；不得含 userinfo；不得含 fragment；hostname 必须与 `callbackSpec.RedirectURI` 的 hostname 大小写不敏感相等（即 Codex/Claude/Antigravity 必须为 `localhost`，Devin 必须为 `127.0.0.1`）；端口必须精确相等；转义后路径必须精确相等；查询参数按 2.3 的同一规则校验（`state` 一次非空 + 要么一次非空 `error` 无 `code` 且 `error_description` 至多一次，要么一次非空 `code` 无 `error`/`error_description`）。其他查询参数（如 `iss`）允许并忽略。
  - 校验失败返回 `400 VALIDATION_FAILED`（`ErrValidation` 映射到控制面 `bad_request` 文案）；无效/不匹配 state 等由 service 返回 `400 AUTHORIZATION_STATE_INVALID`（或过期 `410 STAGED_CREDENTIAL_EXPIRED`）；Stage 不存在返回 `404 NOT_FOUND`。
- **示例请求**：

```bash
curl -sS -X POST "$BASE_URL/api/credential-stages/$STAGE_ID/oauth-callback" \
  -H "Authorization: Bearer $AUTH_KEY" \
  -H "Content-Type: application/json" \
  -d '{"callback_url":"http://localhost:1455/auth/callback?state=state-one&code=authorization-code"}'
```

- **示例响应**（成功；`data` 为 `CredentialStageResult`，字段可能随 Stage 状态/渠道省略）：

```json
{
  "code": 0,
  "message": "Success",
  "data": {
    "stage_id": "stg_example",
    "status": "ready",
    "authorization_method": "browser_oauth",
    "account": {
      "email_mask": "u***@example.com",
      "expires_at_ms": 1767225600000
    },
    "expires_at_ms": 1767225600000
  }
}
```

- **错误示例**（回调 URL 不属于该 Stage 渠道的固定端点，或主机/端口/路径/查询不合法）：

```json
{
  "code": "VALIDATION_FAILED",
  "message": "Bad request"
}
```

- **错误与注意事项**：
  - 常见错误：401 `UNAUTHORIZED`（缺失/无效 Bearer）；403 `FORBIDDEN`（AccessKey 主体调用 POST）；403 `DEMO_RESTRICTED`（演示模式）；400 `INVALID_JSON`/`VALIDATION_FAILED`（严格 JSON 或 URL 校验失败）；400 `AUTHORIZATION_STATE_INVALID`（state 不匹配/已消耗/跨渠道）；410 `STAGED_CREDENTIAL_EXPIRED`（Stage 已过期）；404 `NOT_FOUND`（Stage 不存在）；502/409 等交换/Stage 状态类错误（如 `AUTHORIZATION_EXCHANGE_FAILED`、`STAGED_CREDENTIAL_CONSUMED` 等）。
  - 手动接口与监听器共用同一 Stage/state 消耗逻辑，因此二选一完成即可；重复完成会因状态已改变而失败。
  - 响应文案为控制面本地化消息（受 `Accept-Language` 影响，默认中文）；示例中的 `"Bad request"` 对应英文文案，`"Success"` 为成功文案。

## 3. Web UI 路由、静态资源与 SPA fallback

Web 模块（`OwnerWeb`、`AuthNone`）由内嵌前端 `internal/webui/dist` 提供，所有 Web 路由不需要鉴权，也不使用控制面响应包裹。服务端不执行页面级路由重定向，页面跳转由前端路由完成。

### 3.1 页面路由（经典 10 条 + 新版 4 条）

`page_routes.json` 与 `modern_page_routes.json` 在服务端合并后注册为显式 `GET` 路由（路由名 `web.page.<name>`）。每条路由均返回**同一个** `index.html`：

| 清单 | 路由名 | 路径（GET） |
| --- | --- | --- |
| classic | `home` | `/` |
| classic | `login` | `/login` |
| classic | `import` | `/import` |
| classic | `groups` | `/groups` |
| classic | `group-detail` | `/groups/:id` |
| classic | `access-keys` | `/access-keys` |
| classic | `monitor` | `/monitor` |
| classic | `models` | `/models` |
| classic | `proxies` | `/proxies` |
| classic | `settings` | `/settings` |
| modern | `monitor-usage` | `/monitor/usage` |
| modern | `monitor-logs` | `/monitor/logs` |
| modern | `monitor-health` | `/monitor/health` |
| modern | `monitor-inspector` | `/monitor/inspector` |

页面路由响应头（`serveIndex`）：

- HTTP `200 OK`；
- `Content-Type: text/html; charset=utf-8`；
- `Cache-Control: no-cache`；
- `Content-Security-Policy`（`indexCSP`）：`default-src 'self'; script-src 'self'; style-src 'self'; style-src-elem 'self' '<sha256-...>' '<sha256-...>'; style-src-attr 'unsafe-inline'; img-src 'self' data:; font-src 'self'; connect-src 'self'; object-src 'none'; base-uri 'self'; frame-ancestors 'none'; form-action 'self'`（两个 `style-src-elem` 哈希用于 Reka UI 视口样式；具体哈希见 `internal/webui/server.go`）；
- `X-Content-Type-Options: nosniff`；
- `X-Frame-Options: DENY`。

前端路由行为（服务端始终返回同一 index，以下跳转发生在浏览器中，依据 `web/src/frontends/modern/router.ts` 与 `web/README.md`）：

- 新版（默认界面）：`/monitor` 重定向到 `/monitor/usage`；`/monitor/inspector` 重定向到新版首页路由（带 hash `#route-inspector`），并将允许的查询参数 `protocol`、`external_model`、`access_key_id`、`run`、`view`、`q`、`page`、`page_size` 重命名映射为 `inspect_<key>`；`/import` 重定向到 `/groups?import=1`。旧版保留原有 `/monitor` 等页面行为，`/import` 仍为导入页。
- 页面清单校验（`page_routes.go`）：清单 `version` 必须为 `1`；`routes` 非空；路由名非空且无首尾空白；路径必须以 `/` 开头且除根路径外不能以 `/` 结尾；段只能为静态段（`^[A-Za-z0-9][A-Za-z0-9._~-]*$`，且不能是 `.`/`..`）或参数段（`^:[A-Za-z][A-Za-z0-9_]*$`）；拒绝未知字段、尾随 JSON 值、重复路由名、重复路径、重复“参数化形状”（如 `/groups/:id` 与 `/groups/:slug` 冲突）。两份清单在服务端合并后统一校验，失败会阻止 Web 模块初始化。
- 若构建产物缺失 `index.html`，`newServerWithPages` 使用内置的中文兜底 HTML（提示运行 `make build`），页面路由仍返回 200 与该兜底页。

### 3.2 静态资源

- **方法与路径**：均为 `GET`（Web 模块静态路由）：
  - `/favicon.svg` → `serveFavicon`：读取内嵌 `dist/favicon.svg`；`Content-Type: image/svg+xml`；`Cache-Control: no-cache`；`X-Content-Type-Options: nosniff`；缺失文件返回 `404`（空体）。
  - `/theme-bootstrap.js` → `serveThemeBootstrap`：读取内嵌 `dist/theme-bootstrap.js`；`Content-Type: text/javascript; charset=utf-8`；`Cache-Control: no-cache`；`X-Content-Type-Options: nosniff`；缺失返回 `404`（空体）。
  - `/assets/*filepath` → `serveAsset`：只读取内嵌 `dist/assets/<filepath>`。先取 `*filepath` 去掉前导 `/` 后执行 `path.Clean`；若结果为空、为 `.` 或以 `../` 开头，直接 `404`（防止路径逃逸）；读取失败（不存在/目录）返回 `404` 空体；`Content-Type` 按扩展名（`mime.TypeByExtension`），未知类型回退 `application/octet-stream`；`Cache-Control: public, max-age=31536000, immutable`；`X-Content-Type-Options: nosniff`。
- **鉴权**：无。
- **参数解析**：路径通配参数 `*filepath`（仅 `/assets/*`）；无请求体/查询参数要求。示例请求：

```bash
curl -sS "$BASE_URL/favicon.svg"
curl -sS "$BASE_URL/theme-bootstrap.js"
curl -sS "$BASE_URL/assets/index-abc123.js"
```

- **示例响应**：`/assets/index-abc123.js` 成功响应头示意（响应体为 JS 静态文件，非 JSON；JSON 仅用于下方错误示例）：

| 响应头 | 值 |
| --- | --- |
| HTTP 状态 | `200 OK` |
| `Content-Type` | `text/javascript`（或环境识别的同类 MIME） |
| `Cache-Control` | `public, max-age=31536000, immutable` |
| `X-Content-Type-Options` | `nosniff` |

- **错误与注意事项**：缺失文件/非法资源路径返回 `404` 且响应体为空（不是 JSON）；HEAD 未单独注册（这些路由仅声明 GET）；静态资源命名空间（`/assets`、`/favicon.svg`、`/theme-bootstrap.js`）下的未知路径归属于 Web 模块，不会回退到 SPA 页面；构建时 `index.html` 必须通过 `make build`/Docker web-builder 生成。

### 3.3 SPA fallback（未知页面的浏览器导航）

- **方法与路径**：任意的未匹配 `GET` 路径（且不属于任何已归属命名空间）。
- **协议/路由行为**：由 Web 模块注册的唯一全局 `Fallback`（`web.spa-not-found`）处理。匹配函数 `isBrowserNavigation`：请求方法必须为 `GET`，且 `Accept` 头解析后包含至少一个可接受的 `text/html` 或 `application/xhtml+xml`（解析媒体类型与可选 `q`，要求 `0 < q <= 1`；`q=0`、非法媒体类型/参数不计）。匹配时返回与显式页面相同的 index HTML，但 HTTP 状态码为 **`404 Not Found`**，并带与页面路由相同的 `Cache-Control: no-cache`、CSP、`X-Content-Type-Options: nosniff`、`X-Frame-Options: DENY`。不匹配时返回普通 `404`（空响应体）。
- **鉴权**：无。
- **参数解析**：无业务参数；仅检查方法、路径匹配与 `Accept` 头。示例请求：

```bash
curl -sS -i "$BASE_URL/unknown-page" -H "Accept: text/html,application/xhtml+xml;q=0.9"
```

- **示例响应**：`HTTP/1.1 404 Not Found`、`Content-Type: text/html; charset=utf-8`、`Cache-Control: no-cache`，响应体为与页面路由相同的 `index.html`（HTML 非 JSON）。
- **错误与注意事项**：
  - **命名空间优先级高于 fallback**：`/health`、`/api`、`/v1`、`/v1beta`、`/mistral`、`/assets`、`/favicon.svg`、`/theme-bootstrap.js` 均有明确模块命名空间归属；这些前缀下的未知路径分别返回所属模块的 404（`/api/*` 为控制面 JSON 错误 `ROUTE_NOT_FOUND`；`/v1/*`、`/v1beta/*`、`/mistral/*` 为数据面 `404 protocol_endpoint_not_found`；`/health/*` 为系统模块空 404；`/assets/*` 缺失资源为 Web 404 空体），绝不会落到 SPA HTML。
  - 非 GET（如 `POST /unknown`）、无 `Accept: text/html` 的客户端（如 Chrome DevTools 探测 `/.well-known/appspecific/com.chrome.devtools.json`）以及 `Accept: text/html;q=0` 都返回普通 404，而非 index。
  - 显式页面路由如 `/groups` 仅匹配精确形状；`GET /groups/unknown/path` 在浏览器导航 `Accept` 下会命中 fallback 并返回 404 index；非 HTML Accept 下返回普通 404。
  - 演示模式下 fallback 不是显式 `web.Routes` 路由，守卫按 `Method + FullPath` 查找时不会放行，会在到达 fallback 前返回 `403 DEMO_RESTRICTED`（见第 4 节）。

## 4. 演示模式限制（`gpt-load demo`）

演示模式由独立命令入口 `gpt-load demo`（`main.go` → `internal/demo.Run`）启动：要求 `DATABASE_DSN` 为空，使用新的临时 SQLite 数据目录，固定管理密钥 `gpt-load-demo`，初始化演示分组/访问密钥/合成请求日志；每 **30 分钟**（`resetInterval = 30 * time.Minute`）关闭当前实例、删除临时目录并重新创建一套全新演示数据。默认监听 `127.0.0.1:3001`（可用 `HOST`/`PORT` 覆盖）。

演示实例在 Gin 引擎上追加全局守卫中间件（`i18n.Middleware()` 之后、路由之前，`internal/demo/policy.go`）：

- **放行范围**：
  - `GET /health`；
  - Web 模块 `web.HTTPModule().Routes` 中的全部显式路由（各页面 GET、`/favicon.svg`、`/theme-bootstrap.js`、`/assets/*filepath`）；
  - `allowedRoutes` 白名单中的 `/api` 路由（仅经过确认不访问外部网络的只读或演示数据修改操作，例如 `/api/auth/session`、`/api/channels`、`/api/home*`、`/api/models*`、`/api/model-prices*`、`/api/groups*`、`/api/access-keys*`、`/api/proxies*`、`/api/settings`、`PUT /api/settings`、`POST /api/settings/request-redaction/validate`、`POST /api/route/inspect`、`/api/logs*`、`/api/usage`、`/api/system/info` 及部分 `/api/modern/*` 查询路由；具体集合见 `internal/demo/policy.go`）。
- **拒绝范围**：按请求 `Method + FullPath` 匹配；所有数据面路由（`/v1/*`、`/v1beta/*`、`/mistral/*`、`/user/balance`）、上游调用/授权/导入/测试/同步类控制面路由（如 `/api/credential-stages/authorizations`、`/api/credential-stages/:stage_id/oauth-callback`、`/api/models/discover`、`/api/groups/:id/credentials/.../test|refresh`、`/api/proxies/:id/test`、`/api/model-prices/sync`、`/api/system/update` 等）、非白名单 `/api` 路由，以及不在显式白名单内的未知路径/SPA fallback 请求，均返回 `403`：
  - 响应体为控制面错误格式 `{ "code": "DEMO_RESTRICTED", "message": "<本地化文案>" }`，文案 ID 为 `demo.restricted`（例如 en-US 为 `This action is unavailable in the demo. Upstream requests, authorization, and network probes are disabled.`，默认中文为 `演示环境不支持此操作；真实上游调用、授权和网络探测已关闭`）。
  - 每个经由主 HTTP 服务器的响应（包括放行与拒绝）都带响应头 `X-GPT-Load-Demo-Reset-At: <resetAt.UnixMilli()>`，表示下一次重置时间的 Unix 毫秒时间戳；非演示实例不设置该头。
- **鉴权**：演示守卫在路由与鉴权之前执行，因此被拦截的数据面/控制面请求不会返回 401/404 等，而是直接 403 `DEMO_RESTRICTED`；放行到控制面的请求随后仍按正常控制面鉴权（演示固定管理员密钥 `gpt-load-demo`）。
- **参数解析**：无请求体/查询解析；仅依据方法与路由匹配后的完整路径模板（`c.FullPath()`）。
- **示例请求与响应**：

```bash
curl -sS -i "$BASE_URL/health"
```

```json
{
  "status": "ok",
  "version": "2.0.0-dev"
}
```

```bash
curl -sS -X POST "$BASE_URL/v1/chat/completions" \
  -H "Authorization: Bearer $ACCESS_KEY" \
  -H "Content-Type: application/json" \
  -d '{"model":"gpt-4.1","messages":[{"role":"user","content":"Hello"}]}'
```

```json
{
  "code": "DEMO_RESTRICTED",
  "message": "This action is unavailable in the demo. Upstream requests, authorization, and network probes are disabled."
}
```

- **错误与注意事项**：
  - 演示守卫作用于主 HTTP 服务；OAuth 回调监听器是独立 `http.Server`，不经过该守卫且不返回 `X-GPT-Load-Demo-Reset-At` 头；但演示模式下发起授权与手动回调路由均被拦截，正常流程不会启动新的回调监听器。
  - 演示数据在 30 分钟重置时整体丢弃并重建；`X-GPT-Load-Demo-Reset-At` 可帮助客户端判断刷新时间。
  - 演示模式的响应错误文案受 `Accept-Language` 影响；响应结构固定为 `{code,message}`。

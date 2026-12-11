# 贡献指南 / Contributing

感谢你愿意为 GPT-Load 出一份力。本文是参与贡献需要遵守的约定；使用 coding agent 时，也请让它以本文为准。

Thanks for helping improve GPT-Load. This document lists the rules for contributing; if you use a coding agent, have it follow this document as well.

## 开始之前 / Before you start

- **安全漏洞不要提 issue**，请使用 [私有漏洞报告](https://github.com/tbphp/gpt-load/security/advisories/new)，详见 [SECURITY.md](SECURITY.md)。
- 使用类问题请先查阅[官方文档](https://gpt-load.com/docs)或到 [Telegram 群](https://t.me/+GHpy5SwEllg3MTUx)交流，不要开 issue。
- 较大的改动请先开 issue 讨论方向，避免完成后才发现方案不合适。

- **Never open a public issue for a vulnerability** — use [private vulnerability reporting](https://github.com/tbphp/gpt-load/security/advisories/new); see [SECURITY.md](SECURITY.md).
- For usage questions, check the [official docs](https://gpt-load.com/docs) or the [Telegram group](https://t.me/+GHpy5SwEllg3MTUx) first.
- For substantial changes, open an issue to discuss the approach before writing code.

## 版本线 / Release lines

`2.x` 与 `1.x` 是两套不兼容的实现，数据不互通。

- **2.x 开发基于 `main` 分支**，PR 也提交到 `main`。
- `1.x` 处于维护状态，只接受安全和严重缺陷修复。

`2.x` and `1.x` are incompatible implementations and do not share data. Base 2.x work on the **`main` branch** and target your PR at `main`. The `1.x` line is in maintenance and only takes security and critical bug fixes.

## 本地开发 / Local development

需要 Go（版本以 `go.mod` 为准）和 Node.js + pnpm（通过 corepack 调用）。

Requires Go (see `go.mod`) and Node.js with pnpm (invoked through corepack).

```bash
make dev     # 构建管理 UI 并以 race 检测运行 / build the web UI and run with race detection
make build   # 构建 UI 与二进制 / build the UI and the binary
make test    # 运行 Go 单元测试 / run Go unit tests
make check   # 完整验收门禁 / the full acceptance gate
```

`make check` 覆盖 gofmt、`go mod tidy -diff`、`go vet`、前端 lint / format / type-check / build、Go 构建、全量单元测试与 `git diff --check`。`make release` / `make release-simulate` 是维护者的发版工具，依赖维护者本机环境，贡献者不需要运行（说明见 [`scripts/README.md`](scripts/README.md)）。

`make check` covers gofmt, `go mod tidy -diff`, `go vet`, web lint / format / type-check / build, the Go build and unit tests, and `git diff --check`. `make release` / `make release-simulate` are maintainer release tools that depend on the maintainer's local setup; contributors do not need to run them (see [`scripts/README.md`](scripts/README.md)).

`third_party/cpaembedded` 是独立 Go module，**不在 `make check` 覆盖范围内**。改动该目录时请额外执行：

`third_party/cpaembedded` is a separate Go module and is **not covered by `make check`**. When changing it, also run:

```bash
cd third_party/cpaembedded
go mod tidy -diff
go vet ./...
```

该 module 的 race 测试由 CI 负责，按仓库约定不在本地运行。

Race tests for that module run in CI; per repository convention they are not run locally.

## 提交 PR / Submitting a pull request

1. 从 `main` 切出分支，保持改动聚焦，不要夹带无关重构或格式化。
2. 修复缺陷或改变行为时，优先补一个能复现问题的测试。
3. 提交前跑一次 `make check`；无法运行时在 PR 里说明原因和未验证范围。
4. 按 `.github/pull_request_template.md` 填写，如实勾选自查清单。
5. **README 默认不改。** 新增客户端协议时，在三份 README（`README.md`、`README_CN.md`、`README_JP.md`）的协议表各加一行；其他 README 改动先在 PR 里说明，经维护者同意后再改，且只改表格或列表条目。功能说明写在 PR 正文里。

1. Branch from `main`, keep the change focused, and avoid unrelated refactors or reformatting.
2. For bug fixes and behavior changes, add a test that reproduces the problem first.
3. Run `make check` before submitting; if you cannot, say why and what remains unverified.
4. Fill in `.github/pull_request_template.md` honestly, including the checklist.
5. **Leave the READMEs unchanged by default.** When adding a client protocol, add one row to the protocol table in each of the three READMEs (`README.md`, `README_CN.md`, `README_JP.md`). Propose any other README change in the PR and make it only after a maintainer agrees, touching table or list entries only. Describe features in the PR description instead.

## Commit 规范 / Commit convention

格式为 `<type>(scope): <summary>`，`scope` 可选。常用 type：`feat`、`fix`、`refactor`、`docs`、`test`、`chore`。

Format: `<type>(scope): <summary>`, with an optional scope. Common types: `feat`, `fix`, `refactor`, `docs`, `test`, `chore`.

```text
fix(subscription): 避免临时刷新失败锁死凭据
feat(gateway): 支持 OpenAI Embeddings API
```

## 代码风格 / Code style

- UTF-8、LF 换行、文件末尾保留换行；`.go` 与 `Makefile` 用 Tab，其余用 2 空格。权威配置见 `.editorconfig`。
- Go 使用 gofmt 格式；import 分组顺序为 stdlib → 第三方 → `gpt-load/internal/...`。
- 代码标识符使用英文，注释优先使用简体中文。
- 对外错误消息走 `internal/platform/i18n`，不要在 handler 里硬编码用户可见文案。

- UTF-8, LF endings, trailing newline; Tabs in `.go` and `Makefile`, 2 spaces elsewhere. `.editorconfig` is authoritative.
- Go code is gofmt-formatted; imports are grouped stdlib → third-party → `gpt-load/internal/...`.
- Identifiers are in English; comments are preferably written in Simplified Chinese.
- User-facing error messages go through `internal/platform/i18n`, never hardcoded in handlers.

## 依赖与安全 / Dependencies and security

- **新增依赖需要先在 issue 或 PR 中说明理由**，并注意其许可证是否兼容。
- 提交、日志、测试数据和截图中不得包含 `AUTH_KEY`、`ENCRYPTION_KEY`、上游密钥或任何真实凭据。

- **New dependencies need justification** in an issue or PR, along with license compatibility.
- Never include `AUTH_KEY`, `ENCRYPTION_KEY`, upstream keys, or any real credential in commits, logs, fixtures, or screenshots.

## 行为准则 / Code of conduct

参与本项目即表示你同意遵守 [行为准则](CODE_OF_CONDUCT.md)。

By participating, you agree to abide by the [Code of Conduct](CODE_OF_CONDUCT.md).

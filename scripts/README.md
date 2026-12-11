# 维护者发版验收 / Maintainer release acceptance

本地 `make release` 是维护者在 PR 合并后使用的交互式发版入口。它从最新 `origin/main` 建立隔离工作区，执行三数据库新装与旧版升级、Compose、流式请求、新旧管理界面主要页面，以及 `gpt-load/mini` 隔离副本和一次真实上游请求。全部通过后才建议 tag；输入 `yes` 确认后推送，现有 Release workflow 随 tag 按原配置运行，手动工具不等待其完成，也不重复执行 `make check`。调用者工作区和本地 `main` 不会被切换或改写；若本地发版工具代码已落后于远端，则先停止并提示更新工具。

在 PR 合并前，可从已提交且干净的当前分支运行 `make release-simulate`。它以当前 `HEAD` 运行同一套验收（包含 mini 真实上游请求），保存报告和截图，结束时不进入 tag 输入或推送。未提交的改动不会进入隔离工作区，因此模拟模式会直接拒绝脏工作区。Playwright 依赖和测试独立放在 `scripts/release-e2e/`，不改变常规前端安装与 CI/Release 门禁。

该命令需要 Docker、GitHub CLI、Go、Node/corepack，以及维护者本机已配置的 DBX `gpt-load/mini`、`gpt-load/pg` 和 `gpt-load-mini-test-db` 辅助脚本。真实数据仅复制到带归属标记的临时 PostgreSQL 库；本机报告位于 `~/.cache/gpt-load/release-acceptance/`，不得上传其中的日志或浏览器 trace。失败时先核对报告与远端 tag 状态，不要强制改写 tag。

`make release` is an interactive maintainer command used after PRs have merged. It accepts the latest `origin/main` in an isolated worktree and checks three database drivers, upgrades from the previous release, Compose, streaming, both management interfaces, and an isolated copy of the maintainer's `gpt-load/mini` data with one live upstream request. It suggests a tag only after all checks pass; pushing requires an explicit `yes`. The existing Release workflow runs after the tag push; this tool neither waits for it nor repeats `make check`. The caller's checkout and local `main` are left untouched.

Before merging a PR, you can run `make release-simulate` from a clean branch with a committed `HEAD`. It runs the same acceptance checks, including the live upstream request, and saves the report and screenshots without prompting for or pushing a tag. It rejects uncommitted changes because the isolated worktree cannot include them. Playwright dependencies and tests live independently under `scripts/release-e2e/`, leaving regular web installs and CI/Release gates unchanged.

The command requires Docker, GitHub CLI, Go, Node/corepack, and the maintainer's configured DBX connections and `gpt-load-mini-test-db` helper. Local reports under `~/.cache/gpt-load/release-acceptance/` can contain sensitive diagnostics and browser traces; do not upload them. If it fails, inspect the report and remote tag state before retrying.

发版工具的 Python 测试在仓库根目录运行 / Run the release tool's Python tests from the repository root:

```bash
python3 -m unittest discover -s scripts -p 'test_release_*.py'
```

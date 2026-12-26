# codex-go-gate

[English](README.md) · [版本](https://github.com/TerryWang727/codex-go-gate/releases) · [MITNC-1.1](LICENSE)

一套命令用于本地开发、Codex 验收和 GitHub Actions。改动公共包时，自动找出直接或间接引用它的包，包括只在测试里引用它的包。合并前可运行全量检查。

## 安装和使用

需要 Go 1.23 及以上版本和 `gofmt`。增量模式还需要 Git。工具仅依赖 Go 标准库，可独立运行，无需 API Key。

下载并解压 [v0.3.0 源码包](https://github.com/TerryWang727/codex-go-gate/archive/refs/tags/v0.3.0.zip)。

```sh
# 在解压后的模块根目录执行
go install .
export PATH="$(go env GOPATH)/bin:$PATH"

# 在目标项目 go.mod 所在目录执行
codex-go-gate doctor
codex-go-gate check --changed
codex-go-gate check --changed --base origin/main
codex-go-gate check --lint --race --min-cover 100
codex-go-gate check --json --timeout 5m
```

如果设置了 `GOBIN`，请将它加入 PATH。测试会执行项目代码，Go 可能下载依赖，请在可信项目中运行。

使用 `--lint` 前，将 [golangci-lint v2.16.0](https://github.com/golangci/golangci-lint/releases/tag/v2.16.0) 加入 PATH，用 `codex-go-gate doctor` 检查路径。独立 CLI 按需开启，Codex 技能和生成的 CI 工作流默认启用。

## 检查规则

依次运行 `gofmt -l`、`go vet`、可选的 Lint、`go test -count=1`。首项失败即停止。格式检查只列出问题文件。可用 `--race` 启用竞态检测，需要受支持的平台及 C 编译器。

- 在当前源码中，`--race` 同时为依赖分析、vet、Lint 启用 `race` 构建标签。`check --changed --race` 会检查仅在竞态模式下引用变更包的测试。若项目包含 `//go:build !race` 文件，还需去掉 `--race` 再检查一次。
- `--lint` 对选中的包运行 `golangci-lint run`，沿用项目配置，只读加载模块，关闭自动修复。发现问题或找不到工具时，`lint` 阶段失败并返回 1。
- `--min-cover 100` 要求选中包的已覆盖语句占比至少为 100%，按语句总数加权。默认值为 100%，显式指定 `--min-cover 0` 可关闭。设置正数后，空覆盖率数据也会失败。
- `--changed` 要求模块根目录与 Git 根目录一致。默认比较工作区与 HEAD，包括暂存、未暂存和未被忽略的新文件。检查以磁盘内容为准。指定 `--base` 时从共同祖先开始比较。
- 删除、重命名、非 Go 变更或无法映射的目录触发全量检查。基准分支不存在或依赖图解析失败会报错。增量模式无法追踪所有运行时依赖，合并前请运行全量检查。
- 每次检查一个模块。全量格式检查跳过嵌套模块、vendor、testdata、符号链接，以及名称以点或下划线开头的文件和目录。
- 默认总超时 10 分钟。Go 命令采用 `-mod=readonly`，清空环境里的 `GOFLAGS`，避免本机测试过滤条件导致漏测。依赖特定构建标签或 vendor 模式的项目需额外检查。

## 变更记忆

```sh
codex-go-gate check --changed --lint --memory
# 修复后再次运行
codex-go-gate check --json --changed --lint --memory
codex-go-gate memory --json
```

记忆默认关闭，`--memory` 需配合 `--changed` 使用。每次重新执行检查，在同一 Git 工作树内，按变更路径、目标包、基准参数、Lint 开关、竞态开关和覆盖率门槛匹配最近一次记录。v0.2.0 的历史记录按未启用 Lint 处理。即使回退到全量检查，仍用原始变更路径匹配。同一工作树内可以跨分支、跨提交匹配，只说明检查范围相同。

例如上次测试失败，本次通过，JSON 中 `memory.transition` 为 `recovered`，`memory.previous.failed_step` 为 `test`。其他状态包括首次检查 `first`、连续通过 `still_passing`、连续失败 `still_failing` 和从通过转为失败 `regressed`。

`memory` 按时间倒序显示最近 50 次记录，包含 UTC 时间、匹配字段、结果和失败环节。跳过、取消和范围分析错误不写入记录。记忆不保存源码、命令输出或测试日志，不上传到仓库。

记录保存在 `git rev-parse --absolute-git-dir` 指向的目录内，文件名为 `codex-go-gate-memory-v1.json`。需要清空时，确认没有检查运行后仅删除此文件。写入时使用独占锁和原子替换。记录损坏或锁被占用时保留原记录并报错。若检查本身失败，退出码仍为 1。若检查通过但记忆写入失败，退出码为 2。

## 接入 Codex 和 CI

```sh
codex-go-gate init --dry-run --ci
codex-go-gate init --ci
```

`init` 创建 `.agents/skills/go-gate/SKILL.md`。在 Codex CLI 中输入「$go-gate 检查本次变更，交付前跑全量」。沙箱中需要可写的临时 `GOCACHE` 和可执行的门禁命令。

`--ci` 额外创建 `.github/workflows/go-gate.yml`，适用于根目录有 go.mod 的项目。提交后自动校验并安装固定版本的 golangci-lint，检查 push 和 PR，语句覆盖率最低为 100%。需要阻止失败合并时，在 GitHub 仓库规则中将此检查设为必需。重复安装会跳过相同文件，冲突或符号链接会阻止安装，不修改 `AGENTS.md`。升级时请对照仓库中的模板合并本地改动。

## 结果

| 退出码 | 含义 |
| --- | --- |
| 0 | 通过，或没有变更而跳过 |
| 1 | 检查失败 |
| 2 | 参数、模块、安装或范围分析错误 |

自动化时把 `--json` 放在 `check` 后的首位。读取 `status` 区分 `pass`、`skipped`、`fail`、`error`。输出包含检查范围、各阶段耗时和命令日志末尾最多 64 KiB，分享前请检查日志内容。

## 许可证

当前源码采用 [MIT + No Capture 许可证（MITNC-1.1）](LICENSE)，属于源码可用许可。第 2 条根据行为界定授权排除范围。

v0.1.0、v0.1.1、v0.2.0、v0.3.0 的 Git 标签已切换至 MITNC-1.1。每个版本仅更新许可证和中英文 README。此前按 MIT 分发的副本仍适用原条款。
Go 代理可能仍提供旧副本。按版本号下载也可能出现[校验错误](https://go.dev/doc/modules/publishing)。要安装新版，请解压 GitHub 源码包后执行 `go install .`。

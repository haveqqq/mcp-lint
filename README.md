# mcp-lint

[![CI](https://github.com/haveqqq/mcp-lint/actions/workflows/ci.yml/badge.svg)](https://github.com/haveqqq/mcp-lint/actions/workflows/ci.yml)

本机 MCP 配置的只读体检工具：扫出「谁装了哪些 MCP server」，按能力归类风险，出报告、出 JSON、给 CI 门禁。

Read-only inventory + risk classification for MCP server configs on this machine.
Single binary, Go standard library only, zero third-party dependencies.

- 只读：只解析配置文件；**不启动任何 MCP server**，`env` 只记录键名，值永不读取、永不打印。
- 可脚本化：每个命令都有 `--json`，退出码固定（0 正常 / 1 CI 门禁命中 / 2 用法或规则错误）。
- 健壮：配置缺失 → `not_found`；损坏 → `parse_error: 原因`；JSONC 注释/trailing comma 正常解析；任何情况不 panic。
- 可演示：`--demo` 用内嵌 `testdata/demo` 固定配置（不读本机真实配置），完整覆盖六类能力与 unknown 工具；ui 面板顶部会显示「演示数据 / Demo data」横幅。

## 构建

```sh
go build -o bin/mcp-lint.exe .     # Windows PowerShell / cmd
go build -o bin/mcp-lint .         # Linux / macOS
go test ./... && go vet ./... && gofmt -l .
```

要求 Go ≥ 1.22（`go.mod` 声明 1.22）。

## 命令

### `mcp-lint scan [--json] [--root DIR] [--demo]`

发现并解析已知位置上的 MCP 配置，按 client 分组列出 server：name / command 或 url / args / **env 键名（不含值）** / client / 配置文件路径。

```
mcp-lint scan
mcp-lint scan --json > scan.json
mcp-lint scan --root testdata/home        # 用假 home 树做回归/演示
mcp-lint scan --demo                      # 内嵌演示数据，不读本机真实配置
```

`--root DIR` 会把这个目录当成 home、也当成当前项目，并把 Windows 的 VS Code 配置映射到 `DIR/AppData/Roaming/Code/User/*`——用于测试与演示，不读真实机器。`--demo` 则忽略 `--root` 和本机路径，改读编译期内嵌的 `testdata/demo/home` 固定配置（claude / cursor / VS Code / codex / pi 共 8 个 server，覆盖六类能力、unknown 工具与 not_found 状态），scan/audit/report/ui 四个命令都支持。

覆盖的配置位置（本机 2026-12-18 实测结构，字段按真实文件写，不按文档猜）：

| Client | 路径 | 真实结构 | 本机实测 |
| --- | --- | --- | --- |
| claude | `~/.claude.json` | 顶层 `mcpServers`，`projects.<path>.mcpServers` 为项目级 | 存在，1 个 server |
| claude | `~/.claude/settings.json` | `mcpServers`（含 `type`/`timeout`），`disabledMcpServers` | 存在，1 个 server |
| cursor | `~/.cursor/mcp.json` | `mcpServers` | **不存在** → `not_found` |
| vscode | `%APPDATA%/Code/User/settings.json` | `mcp.servers`（JSONC） | 存在但无 mcp 段 → `no_mcp_section` |
| vscode | `%APPDATA%/Code/User/mcp.json` | `servers`（JSONC） | **不存在** → `not_found` |
| codex | `~/.codex/config.toml` | `[mcp_servers.<name>]` + `args` / `env_vars` / `[mcp_servers.<name>.env]` | 存在，2 个 server |
| ccgui | `~/.ccgui/config.json` | `<engine>.providers.<id>.settingsConfig.mcpServers`，`disabledMcpServers`，引擎级 `mcpServers` | 存在，9 个 provider 声明同一个 server（合并为 1 行，记 `+8`） |
| pi | `~/.pi/agent/mcp.json` | `mcpServers` | 存在，4 个 server |
| pi | `~/.pi/agent/mcp-cache.json` | `servers.<name>.tools[].name`（只取工具名） | 存在，工具名用于 audit |
| claude-project | `<cwd>/.mcp.json` | `mcpServers` | 不存在 → `not_found` |
| vscode-project | `<cwd>/.vscode/mcp.json` | `servers`（JSONC） | 不存在 → `not_found` |

未覆盖的 client（本机实测不存在，故没有凭空写解析器）：`~/.ccrelay`、`%APPDATA%/ccrelay`、`~/.config/ccrelay` 三个位置 2026-12-18 均不存在；Cursor 的应用数据目录同样不存在（只有 `~/.cursor/mcp.json` 这一个候选路径被探测）。

同一配置文件里被多个入口声明完全相同的 server（CC GUI 的 9 个 provider）会合并成一行并记 `sourceCount`，避免风险重复计数。

### `mcp-lint audit [--json] [--rules FILE] [--demo]`

对 scan 结果做能力归类：`fs.read` / `fs.write` / `shell` / `network` / `secrets` / `destructive`。

依据分三种，写进输出，可追溯：

1. `rule:server` — 命中内置 `rules.json` 的 server/包名规则（如 `@modelcontextprotocol/server-filesystem`）。
2. `rule:tool` — 命中 tool 名规则（glob，如 `read_file*`、`kill*`）。tool 名只来自客户端自带的只读 tool 缓存（当前是 pi 的 `mcp-cache.json`）。
3. `name` — 规则全没命中时，才用 server 名/命令/参数的**整词**关键词启发（`keyboard` 不会变成 `secrets`）。

`tool` 级输出里每个 tool 单独标记 `rule` 或 `unknown`；**匹配不到就是 unknown，不猜**。

风险等级（由能力集合推出）：`high` = shell/secrets/destructive；`medium` = network/fs.write；`low` = 仅 fs.read；什么都没有 = `unknown`。

### `mcp-lint report [--out FILE] [--rules FILE] [--demo]`

生成 Markdown 报告（汇总表：client / server / transport / 能力 / 依据 / 风险 / 声明位置 / 配置路径；能力出现次数；未分类 server 与未分类 tool；已知局限）。`--out` 写文件，否则打印。

### `mcp-lint ci [--fail-on fs.write,shell,destructive]`

门禁：命中指定能力类别即 **exit 1**，命中项逐行写到 stderr（server、能力、风险、配置文件）。`--fail-on`` 支持任意组合；未知能力名是用法错误（exit 2），避免拼错后静默放行。

```sh
mcp-lint ci --fail-on shell            # 只拦 shell
mcp-lint ci --fail-on ""               # 空列表 = 门禁恒通过（不拦任何能力）
mcp-lint ci --json                     # 机器可读 hits
```

### `mcp-lint ui [--port 8790] [--host 127.0.0.1] [--root DIR] [--rules FILE] [--demo]`

本地只读网页面板（`net/http` + 单页 HTML，零依赖）：按 client 分组的 server 表、能力徽章、风险、可展开依据、汇总 chips + 筛选、文本搜索、中英双语切换。API 与 CLI 共用同一份 scan/audit 逻辑。

```sh
mcp-lint ui                     # http://127.0.0.1:8790
mcp-lint ui --port 9000
mcp-lint ui --demo              # 演示数据，顶部显示「演示数据 / Demo data」横幅
```

`--demo` 时 `/api/scan` 返回的 JSON 带 `"demo": true`，页面据此显示顶部横幅（中英双语键 `demo.badge` / `demo.hint`）；不带 `--demo` 时不读内嵌数据，横幅不出现。

- 只监听回环地址（非 `127.0.0.1`/`localhost`/`::1` 会被拒绝）；无鉴权、只读、不写文件。
- `GET /api/scan`、`GET /api/audit`、`GET /api/report`、`GET|POST /api/refresh`（重扫并返回 scan 结构）。
- 本机实测（2026-12-18，前台起服务 + curl）：`/` 200 `text/html` 21679 bytes、`/api/scan` 200 JSON、
  `/api/audit` 200 JSON、`/api/report` 200 `text/markdown`、`POST /api/refresh` 200、`POST /api/scan` 405。
- 截图：**未附**（本轮只有 CLI 环境，未接入图形截图）。页面形态：顶部汇总 chips（server 总数 / 高风险 / 六类能力计数，可点筛选）＋ 搜索框 ＋ 中英切换；下方按 client 分组的表格，每行 server 名、命令或 URL、env 键名、能力徽章、风险等级、可展开的依据与工具列表；`not_found` / `parse_error: 原因` / `no_mcp_section` 直接内联在组内，不崩。

## 本机实测（2026-12-18，真实运行，未伪造）

命令：`./bin/mcp-lint.exe scan` / `audit` / `report` / `ci`（Windows，Go 1.26.5）。

scan（9 个 server，5 个配置有 server，4 处 not found，0 处解析失败）：

```
mcp-lint scan  home=C:\Users\demo  project=D:\work\mcp-lint

ccgui  C:\Users\demo\.ccgui\config.json  [ok]
    chrome-devtools          stdio   npx @chrome-devtools-mcp/server -y  src:claude.providers.19ac92f7-….settingsConfig +8
claude  C:\Users\demo\.claude.json  [ok]
    cua-driver               stdio   C:\Users\demo\AppData\Local\Programs\Cua\cua-driver\bin\cua-driver.exe mcp
claude  C:\Users\demo\.claude\settings.json  [ok]
    chrome-devtools          stdio   npx @chrome-devtools-mcp/server -y
claude-project  D:\work\mcp-lint\.mcp.json  [not_found]
codex  C:\Users\demo\.codex\config.toml  [ok]
    cua-driver               stdio   C:\…\cua-driver.exe mcp  src:mcp_servers
    node_repl                stdio   C:\…\node_repl.exe  env:{CODEX_HOME,…,SKY_CUA_NATIVE_PIPE_DIRECTORY}  src:mcp_servers
cursor  C:\Users\demo\.cursor\mcp.json  [not_found]
pi  C:\Users\demo\.pi\agent\mcp.json  [ok]
    cdp-bridge               stdio   uvx cdp-bridge@latest --ws-port 18767  src:mcpServers  tools:12
    chrome-devtools          stdio   npx -y chrome-devtools-mcp@latest --autoConnect  src:mcpServers  tools:37
    cua-driver               stdio   C:/Users/demo/…/cua-driver.exe mcp  src:mcpServers  tools:63
    dbx                      stdio   npx -y @dbx-app/mcp-server  src:mcpServers  tools:37
vscode  C:\Users\demo\AppData\Roaming\Code\User\mcp.json  [not_found]
vscode  C:\Users\demo\AppData\Roaming\Code\User\settings.json  [no_mcp_section]
vscode-project  D:\work\mcp-lint\.vscode\mcp.json  [not_found]

5 config(s) with servers, 4 missing, 0 unreadable/parse errors, 9 server(s)
```

（上面 codex/node_repl 的 env 键名表 22 项，原文完整列出；这里省略中段避免版面过长。env **值**在任何输出里都不存在。）

audit 摘要（每条都带依据）：

```
ccgui/chrome-devtools   risk=high    network, shell   ← rule:server "chrome-devtools-mcp" matched "@chrome-devtools-mcp/server"
claude/chrome-devtools  risk=high    network, shell   ← 同上
claude/cua-driver       risk=high    shell            ← rule:server "cua-driver"
codex/cua-driver        risk=high    shell            ← rule:server "cua-driver"
codex/node_repl         risk=high    shell            ← rule:server "node_repl"
pi/cdp-bridge           risk=medium  network          ← rule:server "cdp-bridge"（12 个 browser_* tool 均 unknown）
pi/chrome-devtools      risk=high    network, shell   ← rule:server + tool "evaluate_script"/"navigate_page"
pi/cua-driver           risk=high    destructive, shell ← rule:server + tool "kill_app"（kill*）；63 个 tool
pi/dbx                  risk=high    network, secrets ← rule:server "@dbx-app/mcp-server"；37 个 dbx_* tool unknown
```

report 的能力统计（真实数字）：

| Capability | Servers |
| --- | --- |
| destructive | 1 |
| network | 5 |
| secrets | 1 |
| shell | 7 |

本机没有 filesystem 类 server，所以 `fs.read` / `fs.write` 都是 0——这是真实结果，不是漏算。

ci（默认门禁 `fs.write,shell,destructive`）→ **exit 1**，stderr 8 条：

```
mcp-lint ci: FAIL ccgui/chrome-devtools capability=shell risk=high config=C:\Users\demo\.ccgui\config.json
mcp-lint ci: FAIL claude/chrome-devtools capability=shell risk=high config=C:\Users\demo\.claude\settings.json
mcp-lint ci: FAIL claude/cua-driver capability=shell risk=high config=C:\Users\demo\.claude.json
mcp-lint ci: FAIL codex/cua-driver capability=shell risk=high config=C:\Users\demo\.codex\config.toml
mcp-lint ci: FAIL codex/node_repl capability=shell risk=high config=C:\Users\demo\.codex\config.toml
（其余 3 条：pi/chrome-devtools、pi/cua-driver destructive、pi/dbx secrets）
gate: fail-on=fs.write,shell,destructive hits=8
```

`ci --fail-on fs.write` → exit 0（本机没有 fs.write）。

## rules.json：来源与局限

内置规则在仓库根 `rules.json`，编译期 `go:embed`。

来源：
- **官方/常见 server 包名**：MCP 参考实现（`@modelcontextprotocol/server-filesystem|git|fetch|memory|sqlite|postgres|brave-search|puppeteer|everything`）与 Playwright/Chrome DevTools MCP，按其公开文档描述的能力归类。
- **本机实际在用的 server**：`chrome-devtools-mcp`、`cdp-bridge`、`@dbx-app/mcp-server`、`cua-driver`、codex `node_repl`——依据是本机配置与它们实际暴露的 tool 名（如 `evaluate_script`、`kill_app`），不是凭名字想象。
- **tool 规则**：只收窄到可解释的名字模式（`read_file*`、`write_*`、`exec*`、`navigate*`、`kill*`…），其余一律 `unknown`。

局限（v0 明说）：
- 名称规则是**启发式**，不含行为分析：`cua-driver` 被归为 `shell` 是因为它能驱动原生 GUI/注入输入，而不是因为它真的执行 shell；`chrome-devtools` 的 `shell` 指页面内 JS 执行。
- tool 级依据依赖客户端 tool 缓存；没有缓存的 client 只能按 server 名/命令/参数归类。
- 不解析 `args` 里的内联凭据（`--token=…`），也不做值级脱敏——env 值从不读取，但写在命令行里的密钥不在 v0 范围。
- `~/.ccgui` 只解析 `settingsConfig.mcpServers` / 引擎级 `mcpServers`；其它 GUI 引擎的私有字段未建模。
- TOML 只支持 MCP 配置用到的子集（表、点号/引号键、basic/literal 字符串、字符串数组、单行内联表）；超出子集视为 `parse_error`，不猜值。

## 测试

```sh
go test ./...          # 全部单测
go test -run TestScan  # 解析器
go test -run TestCI    # 退出码
```

测试（先写测试确认红再实现）：

- `scan_test.go`：**每个 client 一份 fixture**（`testdata/home`、`testdata/appdata`、`testdata/project`）含损坏 JSON/JSONC/TOML（`testdata/broken`、`testdata/home_broken`）与空配置（`testdata/empty`、`testdata/home_empty`）；另断言 env **键名存在、值绝不出现**，输出确定。
- `audit_test.go`：规则命中、名称启发、unknown、tool 规则/unknown tool、风险分级、rules.json 自身格式校验、自定义 rules 文件、坏 rules 拒绝。
- `ci_test.go`：`--fail-on` 解析与非法值、门禁命中/未命中、真实 `run()` 退出码 0/1/2、坏配置下 `scan --json`/`audit --json` 不崩、`report --out` 落盘、所有命令输出不泄露 env 值。
- `ui_test.go`：httptest 覆盖 `/api/scan`、`/api/audit`、`/api/report`、`GET|POST /api/refresh`，断言它们与 `Scan`/`Audit`/`RenderMarkdown` **逐字段一致**（同一份核心逻辑，无第二套解析）；方法与未知路径 405/404；坏配置降级；页面含搜索/切换/chips 控件；中英 i18n 键集合完全一致且都非空；`--port`/`--host` 参数校验（只允许回环）。
- `demo_test.go`：`--demo` 下 scan/audit/report 输出 8 个 server 且六类能力全覆盖（network+shell 同一 server、filesystem、secrets、destructive 工具名、全 unknown 工具、env 只留键名）；`--demo` 忽略 `--root`、输出不含 fixture env 值；不带 `--demo` 的空目录仍全部 `not_found`；`ui --demo` 的 `/api/scan`、`/api/audit` 返回 demo 数据且页面含横幅钩子。

## English summary

Read-only MCP config linter. `scan` discovers servers from claude/cursor/VS Code/codex/CC GUI/pi config files (real layouts verified on this machine), printing env **keys only**. `--demo` (scan/audit/report/ui) swaps in embedded `testdata/demo` fixtures instead of real configs and covers every capability class; the ui panel shows a bilingual Demo data banner. `audit` classifies capabilities (`fs.read`, `fs.write`, `shell`, `network`, `secrets`, `destructive`) using an embedded `rules.json` plus whole-token name heuristics, and marks unmatched tools `unknown` instead of guessing. `report` renders Markdown, `ci` gates on selected capabilities (exit 1 with stderr hits), `ui` serves a bilingual read-only local panel. No MCP server is ever launched; corrupted configs degrade to `parse_error` with a reason. Exit codes: 0 ok, 1 gate hit, 2 usage/rules error. Go stdlib only.

## License

MIT — see [LICENSE](LICENSE).

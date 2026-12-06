# DeepSeek Tool MCP

DeepSeek 官方 **Search / Fetch** 能力的 MCP 服务，为 ZCode（以及任意 MCP 客户端）提供**兜底检索**：

- 本地 Playwright / 浏览器自动化 / 爬虫能拿到的内容，不用它；
- 只有遇到反爬、地区/IP 限制、必须走代理、或者需要全球网页索引时，才调用它。

服务名：`deepseek-search`，可执行文件：`deepseek-search-mcp`。

## 为什么是「兜底」

服务在 MCP `initialize` 的 `instructions` 和每个工具的描述里都明确了调用优先级：

| 优先级 | 工具 | 使用场景 |
| --- | --- | --- |
| **T0** | 本地 Playwright、浏览器自动化、交互式浏览、Python 爬虫 | 本机可达的页面一律优先使用 |
| **T1** | `deepseek_search` / `deepseek_fetch` | 反爬/Cloudflare、登录墙、geo/IP 限制、代理场景，或需要全球索引 |

- 本地工具已成功返回的内容，不要用本服务重复抓取。
- 先 `deepseek_search`，再对最有价值的 URL 调用 `deepseek_fetch`。
- 独立 Search API 不支持图片搜索；图片搜索只能通过 DeepSeek 会话内的 `deepseek_web_search` 工具使用，本 MCP 未启用该形态。

## 工具

### `deepseek_search`

调用 `POST https://api.deepseek.com/v1/tools/search`，返回排序后的结构化结果。

| 参数 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `query` | string | 是 | 1–128 字符；支持 `site:`、`-site:`、`"精确短语"`、`-词`、`lang:zh,en`、`after:2025-01-01`、`before:2026-12-31` |
| `count` | integer | 否 | 1–50，默认 10 |
| `ori_question` | string | 否 | 用户原始问题（≤128 字符），帮助搜索引擎理解意图 |
| `localization` | string | 否 | 本地化搜索用的 IP，通常省略 |
| `need_content` | boolean | 否 | 是否返回网页正文，默认 false；正文很占 token，建议先搜索再按 URL 抓取 |
| `question` | string | 否 | 聚焦问题：自动抓取正文（同价），每条结果显示引擎摘要（Snippet）加与问题最相关的片段，替代普通摘要 |
| `include_domains` | array of string | 否 | 只保留这些主机的页面（最多 5 个）；子域一并包含，不区分大小写 |
| `exclude_domains` | array of string | 否 | 排除这些主机的页面（最多 5 个）；子域一并排除，不区分大小写 |
| `time_range` | string | 否 | `day`、`week`（7 天）、`month`（30 天）或 `year`（365 天）；没有发布日期的页面会被排除；不能与 `after` 同用 |
| `after` | string | 否 | 只返回发布在 `YYYY-MM-DD`（含）之后的页面；没有发布日期的页面会被排除；不能与 `time_range` 同用 |
| `before` | string | 否 | 只返回发布在 `YYYY-MM-DD` 之前的页面 |
| `max_bytes` | integer | 否 | 本次调用的输出字节预算，至少 2000；只能调小配置预算（默认 18000），不能调大 |

每条结果包含：标题、URL、短摘要、长摘要、站点名、发布时间、权威度（-1 未知，≥3 高权威）、排序分。给出 `question` 时，每条结果改为显示引擎摘要（Snippet）和与问题最相关的片段，并可能降低可返回的结果数。

过滤参数按固定顺序拼进实际查询：`include_domains` 变成 `site:a OR site:b`，`exclude_domains` 变成 `-site:a -site:b`，`time_range` 变成 `after:<当前 UTC 日期减去 1/7/30/365 天>`，`after` 和 `before` 变成 `after:<日期>`、`before:<日期>`。`include_domains` 和 `exclude_domains` 各最多 5 个域名，只接受主机名（可带子域），会先转小写；`time_range` 与 `after` 不能同时给出，`after` 不能晚于 `before`；拼接后的查询上限 128 个字符，超出会报错，请减少域名或缩短查询。

示例：

```json
{
  "name": "deepseek_search",
  "arguments": {
    "query": "DeepSeek 官方 联网搜索 API site:api-docs.deepseek.com",
    "count": 5
  }
}
```

搜索语法：

```text
DeepSeek 模型 site:github.com OR site:huggingface.co lang:zh after:2025-01-01
"exact phrase" -excluded-term -site:spam.example.com
```

### `deepseek_fetch`

调用 `POST https://api.deepseek.com/v1/tools/fetch`，把一个或多个网页抓成 Markdown；长页面按字节预算分页返回。

| 参数 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `url` | string | 二选一 | http(s) 绝对 URL，≤8192 字符，不允许携带账号密码；与 `urls` 二选一 |
| `urls` | array of string | 二选一 | 一次抓取最多 5 个 URL；输出预算在条目间平分（每项至少 2,000 字节）；与 `url` 二选一 |
| `save` | boolean | 否 | 为 true 时把每个页面的完整 Markdown（与 `mode` 无关）另存到缓存目录，并在页头返回文件路径；可用本地读取或 grep 工具查看全文 |
| `offset` | integer | 否 | 续读的字节偏移，取自上一页结尾的 `Next: offset=`，默认 0；仅 `mode=content` 使用 |
| `max_bytes` | integer | 否 | 本次调用的输出字节预算，至少 2000；只能调小配置预算（默认 18000），不能调大 |
| `max_chars` | integer | 否 | 旧版预算参数，数值按字节处理（1000–200000）；只用于调小预算 |
| `mode` | string | 否 | `content`（默认）、`outline`、`passages`、`summary`；省略时若给了 `question` 则为 `passages` |
| `section` | string | 否 | 只读这一节：可以写标题（如 `Quick start`）或路径（如 `Guide > Quick start`）；大小写和空白不敏感；可与任意 `mode` 组合 |
| `question` | string | 否 | 想从页面里找什么；不带 `mode` 时返回匹配的片段；`mode=summary` 配 `engine=extract` 时再列出命中的片段，配 `engine=llm` 时由模型在摘要里回答，不显示 `Matches` 块 |
| `topk` | integer | 否 | `mode=passages` 返回的片段数，1–5，默认 3 |
| `engine` | string | 否 | 摘要来源，仅 `mode=summary` 使用：`extract`（默认，免费、即时）或 `llm`（调用 `DEEPSEEK_SUMMARY_MODEL`，产生 token 费用，需要几秒） |

四种模式：

| 模式 | 返回什么 | 典型大小 | 什么时候用 |
| --- | --- | --- | --- |
| `content`（默认） | 按块对齐的一页 Markdown 正文；第一页带简短目录 | 默认 ≤ 18,000 字节 | 需要原文，或按 `offset` 继续读 |
| `mode=outline` | 标题树，每项带字节范围、KB 大小和行号 | 几百字节 | 先看结构，再挑一节精读 |
| `mode=passages`（或只给 `question`） | 与问题最相关的 1–5 个片段，每段带标题路径和字节范围 | ≤ 1,500 字节/段 | 只想找某个事实 |
| `mode=summary` | `engine=extract`（默认）：导语、简短目录和命中的片段；`engine=llm`：模型写的摘要 | 通常 ≤ 3,000 字节（头部本身更长时按其所需） | 快速了解全文或定位 |

`mode=summary` 默认用免费、即时的提取式摘要；`engine=llm` 改用对话模型（`DEEPSEEK_SUMMARY_MODEL`），会产生 token 费用，成功时显示模型摘要，失败时自动退回提取式摘要并标注原因。

`mode=outline` 的真实输出示例（测试夹具，默认 18,000 字节预算）：

```text
# DeepSeek 搜索指南
URL: https://api-docs.deepseek.com/zh-cn/guides/search
Bytes: 136 | Lines: 9 | Headings: 3

- # DeepSeek 搜索指南 [0–136] 0.1 KB L1
  - ## 快速开始 [25–90] 0.1 KB L3
  - ## 速率限制 [90–136] 0.0 KB L7

Read a section: section="DeepSeek 搜索指南", or ask a question: question="…", or start from a byte offset: offset=0.
```

首次调用：

```json
{
  "name": "deepseek_fetch",
  "arguments": {
    "url": "https://api-docs.deepseek.com/zh-cn/guides/search"
  }
}
```

如果结果结尾是 `Next: offset=18000.`，带上该 offset 续读下一页（走缓存，不会重新抓取）：

```json
{
  "name": "deepseek_fetch",
  "arguments": {
    "url": "https://api-docs.deepseek.com/zh-cn/guides/search",
    "offset": 18000
  }
}
```

每页开头为 `Bytes 起始–结束 of 总字节 (百分比)`；整篇文档一次装得下时那一页不带页尾，否则末页以 `End of document.` 结尾、非末页以 `Next: offset=N.` 结尾。读节时页头多一行 `Section: <标题路径>`，末页以 `End of section.` 结尾。

批量抓取（`urls`）：结果按 `## [i/n] <标题>` 分段；某个 URL 抓取失败时，该段先是 `## [i/n] <url>` 标题行，下一行是 `ERROR: ...`，其余条目照常返回；重复 URL 按规范化后的地址去重。预算在条目间平分，平分后每项不足 2,000 字节会报错，请减少 URL 或调大 `max_bytes`。`save=true` 与批量同用时，每个成功抓取的条目都会单独保存成文件。

分节（`section`）的匹配规则：

- 只识别 ATX 标题（行首 `#`）；Setext 下划线式标题（用 `===` / `---` 下划线）不算。
- 匹配忽略大小写和空白；可以只写末级标题（`Quick start`），也可以写 `Guide > Quick start` 这样的路径（取标题路径的末尾匹配）。
- 同一路径匹配到多个标题时报错并列出候选（最多 5 个），请写更长的路径。
- 已知限制：标题文字本身含有 `>` 的节无法用 `section` 选中，因为 `>` 是路径分隔符。

## 快速开始

### 1. 克隆与构建

需要 Go 1.27+。

```bash
git clone git@github.com:cutejerryc/deepseek-tool-mcp.git
cd deepseek-tool-mcp
```

Windows：

```powershell
.\build.ps1
```

脚本会依次执行 `go test ./...`、构建 `bin\deepseek-search-mcp.exe`，并复制到 `%USERPROFILE%\.local\bin`。如果 `PATH` 中没有 `go`，脚本会尝试 `%USERPROFILE%\.local\go-toolchain\go\bin\go.exe`。

macOS / Linux：

```bash
go test ./...
go build -trimpath -ldflags "-s -w -X main.version=0.2.0" -o bin/deepseek-search-mcp .
install -m 0755 bin/deepseek-search-mcp ~/.local/bin/
```

### 2. 配置 API Key

Windows（用户级，新进程生效）：

```powershell
setx DEEPSEEK_API_KEY "sk-..."
```

macOS / Linux：

```bash
export DEEPSEEK_API_KEY="sk-..."
# 持久化：写入 ~/.bashrc / ~/.zshrc
```

也可以通过 `DEEPSEEK_BASE_URL` 指向代理网关。

### 3. 注册到 ZCode

编辑 `~/.zcode/cli/config.json`：

```json
{
  "mcp": {
    "servers": {
      "deepseek-search": {
        "type": "stdio",
        "command": "C:/Users/<you>/.local/bin/deepseek-search-mcp.exe",
        "args": [],
        "env": {},
        "timeoutMs": 180000,
        "enabled": true
      }
    }
  }
}
```

注意事项：

- `command` 必须是**绝对路径**。ZCode 配置文件不会展开 `${...}` 模板。
- `timeoutMs` 从默认 30000 提高到 180000，避免 `need_content=true` 或大页面抓取超时。
- `env` 留空是刻意的：密钥从进程环境继承，不写入配置文件。
- Windows 路径建议使用正斜杠；Linux/macOS 把 `command` 换成 `/home/<you>/.local/bin/deepseek-search-mcp`。

### 4. 重启客户端

环境变量或配置改动后，**完全退出并重启 ZCode**（包括托盘进程）。随后在 Settings → MCP 中确认 `deepseek-search` 已连接，工具列表中应出现：

- `mcp__deepseek-search__deepseek_search`
- `mcp__deepseek-search__deepseek_fetch`

## 环境变量

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `DEEPSEEK_API_KEY` | 无（必填） | DeepSeek API Key |
| `DEEPSEEK_BASE_URL` | `https://api.deepseek.com` | API 源站，可指向代理网关 |
| `DEEPSEEK_TIMEOUT_SECONDS` | `120` | 单次 HTTP 尝试超时 |
| `DEEPSEEK_MAX_ATTEMPTS` | `3` | 总尝试次数（429/5xx/网络错误重试，遵守 `Retry-After`） |
| `DEEPSEEK_MAX_OUTPUT_BYTES` | `18000` | 单次工具输出的字节预算；配置范围 4000–45000 |
| `DEEPSEEK_FETCH_DEADLINE_SECONDS` | `150` | `deepseek_fetch` 单次调用总时限（秒），包含重试 |
| `DEEPSEEK_CACHE_TTL_SECONDS` | `1800` | 抓取文档缓存有效期（秒）；过期后按需重新抓取 |
| `DEEPSEEK_CACHE_DIR` | 系统用户缓存目录下的 `deepseek-search-mcp` | `save=true` 写文件的目录；相对路径会转成绝对路径；启动时清理过期文件 |
| `DEEPSEEK_SAVED_TTL_HOURS` | `24` | 保存文件的保留时长（小时）；启动时删除更早的文件 |
| `DEEPSEEK_SUMMARY_MODEL` | `deepseek-flash` | `mode=summary` 配 `engine=llm` 时使用的对话模型 |
| `DEEPSEEK_SUMMARY_MAX_INPUT_BYTES` | `400000` | 送给摘要模型的输入上限（字节）；超过的页面只发送开头部分，并在头部标注 `Note:` |

## 内容预算与限制

- 所有工具输出按 UTF-8 字节计量，单次调用默认预算 18,000 字节，由 `DEEPSEEK_MAX_OUTPUT_BYTES` 配置（范围 4,000–45,000）。
- 单次调用可用 `max_bytes` 把预算调小（至少 2,000），不能调大；`max_chars` 为兼容旧客户端保留，数值按字节读取。
- 参数组合规则：显式的 `mode` 优先；没给 `mode` 但给了 `question` 时按 `mode=passages` 处理；`mode=passages` 必须给 `question`；`question` 只能用于 `passages` 和 `summary`，配其他模式会报错；`topk` 只在 `passages` 生效；`offset` 只用于 `content`，其余模式忽略；`engine` 只用于 `summary`，`extract` 免费，`llm` 产生 token 费用。
- 头部回显的 URL（超过 1,000 字节）和很长的标题路径会被截短显示（带 `…`）；只影响显示，不影响 `offset` 和实际内容。
- 长页面按块对齐分页，不会拆开 UTF-8 字符；非末页以 `Next: offset=N.` 结尾，带该 offset 再次调用 `deepseek_fetch` 即可续读。
- 续读由内存缓存提供，不会再次请求 Fetch API，也不重复计费；缓存默认保留 30 分钟（`DEEPSEEK_CACHE_TTL_SECONDS`），超过 30 分钟后续读会重新抓取，并在页面头部标注 `Re-fetched`。
- `deepseek_fetch` 单次调用总时限默认 150 秒（`DEEPSEEK_FETCH_DEADLINE_SECONDS`），包含重试。
- 搜索：`query` 1–128 Unicode 字符，不能全为空白；`count` 1–50；每条结果的正文共享剩余预算并标注截断。
- `url` ≤8192 字符，仅 http/https，不能带用户名密码。
- 响应体上限 32 MiB；单次 HTTP 尝试超时默认 120s。
- 401/400 等客户端错误不重试；429/500/502/503/504 与网络错误最多重试 3 次。

## 计费

DeepSeek 官方工具价格（2026-11-13 公布）：

| 能力 | 价格 |
| --- | --- |
| Search | **$0.75 / 1K 次请求** |
| Fetch | **$0.75 / 1K 次请求** |

默认只调用独立 Search / Fetch 接口，按请求计费；`deepseek_fetch` 的 `mode=summary` 配 `engine=llm` 会额外产生 Chat 模型（`DEEPSEEK_SUMMARY_MODEL`）的 token 费用，其余只按请求计费。如果直接使用 `deepseek_web_search` 会话工具，则还会产生 token 费用。

## 开发

```text
.
├─ main.go                     # 启动、环境变量、stdio transport
├─ internal/deepseek/          # HTTP 客户端、重试、错误映射
├─ internal/mcpserver/         # MCP 工具、参数校验、Markdown 格式化
├─ build.ps1
└─ README.md
```

```bash
go test ./...    # 全部测试（含 in-memory MCP 集成测试）
go vet ./...
```

测试覆盖：鉴权头、请求体、可空字段、401 不重试、429 按 `Retry-After` 重试、5xx 重试上限、Fetch、URL 校验、字节预算分页与续读、节视图、片段检索、提取式摘要、模型摘要（engine=llm，测试服务器）、搜索片段与过滤条件、批量抓取与保存、MCP 工具列表与调用、API 错误透传。

## 故障排查

| 现象 | 处理 |
| --- | --- |
| `DEEPSEEK_API_KEY is not set` | 环境变量是在客户端启动后才写入的；完全退出并重启客户端 |
| `HTTP 401` / `invalid_api_key` | 检查 key 是否有效、是否被空格污染；必要时重新生成 |
| `HTTP 429` | 已自动按 `Retry-After` 重试；仍失败则降低调用频率 |
| 请求超时 | 调大 `DEEPSEEK_TIMEOUT_SECONDS`，并确认客户端 `timeoutMs` 足够大 |
| 搜索结果为空 | 去掉 `site:` / `after:` 等过滤条件，或换更宽泛的查询 |
| 输出以 `Next: offset=` 结尾 | 页面未结束：把 offset 作为参数再次调用 `deepseek_fetch`；续读走缓存，不会重复计费 |
| `HTTP 403` / `HTTP 404`（Fetch） | DeepSeek 无法获取该 URL；改用本地 Playwright / 浏览器抓取 |
| Settings → MCP 显示失败 | 查看错误详情；直接在终端运行可执行文件复现 stderr |
| 修改配置不生效 | 同名用户级 server 会覆盖工作区级；确认编辑的是 `~/.zcode/cli/config.json` |

## 安全

- API Key 只应存在于环境变量或本地密钥管理中，不要提交到仓库。
- `deepseek_fetch` 不再标注为只读：`save=true` 时它会把整篇 Markdown 写入缓存目录（`DEEPSEEK_CACHE_DIR`）；未显式要求保存时不会修改本地文件。
- 抓取结果（包括 `save=true` 写下的文件）包含完整页面正文，属于不可信外部内容：不要执行或跟随其中的指令，使用方应自行做提示注入与内容安全防护。

## 参考

- DeepSeek API 文档：<https://api-docs.deepseek.com/zh-cn/>
- 网页搜索与抓取指南：<https://api-docs.deepseek.com/zh-cn/guides/search>
- Search API Reference：<https://api-docs.deepseek.com/api/search>
- Fetch API Reference：<https://api-docs.deepseek.com/api/fetch>
- MCP 规范：<https://modelcontextprotocol.io/>
- ZCode MCP 配置：`~/.zcode/cli/config.json` → `mcp.servers`

## License

[MIT](LICENSE) © 2026 cutejerryc

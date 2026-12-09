# JumpBoard

内网跳板机的端口转发桌面工具（产品名 JumpBoard）：Go 自研转发引擎 + mygo 原生界面。不用 nginx、不用 Electron，维护 TCP/UDP 转发与 HTTP/HTTPS 反代。

**Go 单二进制 + 原生界面**：没有 Electron，没有 Chromium，没有 Node，没有前端构建。界面由 [mygo](https://github.com/egoist/mygo) 用 GPU 直接绘制（macOS 用 Metal，Windows 用 Direct3D 11），中英文都支持，亮色/暗色两套主题。

| | 旧版（Electron） | 现在 |
|---|---|---|
| 体积 | 160 MB 目录 | mac 34 MB（含 Intel + Apple silicon）/ Windows 17 MB |
| 运行时 | Node + Chromium | 无 |
| 转发内核 | 内置 nginx 二进制 | **Go 自己实现**，不需要任何外部程序 |
| 平台 | mac arm64 / win x64 | mac 通用 / win x64 |

旧版说明见 [docs/README-electron-legacy.md](docs/README-electron-legacy.md)。Electron/Node 壳的源码已从仓库删除，不再参与构建；留下的说明索引在 [legacy/README.md](legacy/README.md)。

## 功能

- **TCP / UDP 端口转发**与 **HTTP / HTTPS 反向代理**
- **自带转发引擎**：TCP/UDP 转发与 HTTP/HTTPS 反代都由 Go 直接实现，不依赖 nginx，也不用另装任何东西；退出即关端口
- **绿色便携**：数据在程序旁的 `data/` 目录，拷走即用
- **配置快照与回滚**：每次成功应用存一份，可回看、可回滚
- **健康检查**：定时探测上游可达性，表格里直接看状态
- **IP 白名单**：allow/deny 注入到每个 server 块；开着但没配置 IP 时拒绝应用，不会把自己锁在外面
- **模板**：内置 13 个（MySQL / Redis / MongoDB / PostgreSQL / MQTT / RDP / SSH / WebSocket / Web…），可自建
- **导入导出**：备份全量配置；导入时逐条消毒，恶意备份无法注入 nginx 指令
- **亮色 / 暗色主题**：默认跟随系统
- **AI 配置**（可选）：用一句话描述要开的映射，模型给出草稿，你确认后才会保存

## 快速开始

需要 Go 1.27 或更新版本。打包还需要 Bun 或 Node 22.6+：mygo 用它们求值 `mygo.config.ts`。

```sh
make build      # 产出 mac 通用包与 Windows exe
make test       # 单元 + 界面 e2e + 真实转发测试（Go 引擎直连）
make shots      # 无窗口渲染所有页面截图（亮/暗）
```

单平台：

```sh
go tool mygo build -platform darwin/universal   # 或 windows/amd64
```

产物在 `build/<platform>/`：

| 平台 | 文件 |
|---|---|
| macOS | `JumpBoard.app`、`jumpboard-1.2.0.dmg`、`install.sh` |
| Windows | `JumpBoard.exe`、`icon.png`、`icon.svg` |

## 分发（未签名版）

GitHub Releases 提供免构建的安装包（mac 通用 / Windows x64）。产物**没有代码签名**：macOS 是 ad hoc 签名、未公证，Windows 无签名，所以换一台机器首次打开会被系统拦，属预期而非损坏：

- **macOS**：装进 `/Applications` 后终端跑一次 `xattr -cr /Applications/JumpBoard.app`（提示「已损坏，建议移到废纸篓」也是这个原因）；或系统设置 → 隐私与安全性 → 「仍要打开」。
- **Windows**：SmartScreen 弹「已保护你的电脑」→ 点「更多信息」→ 「仍要运行」。

应用内自动更新换上的新版本同样未公证，首次打开可能再拦一次，处理方式相同。签名 / 公证 / 自动更新的细节见 [docs/release-and-updates.md](docs/release-and-updates.md)。

## 数据在哪

数据跟着程序走，方便整个目录拷贝迁移：

| 场景 | 数据目录 |
|---|---|
| Windows 绿色版 | `<exe 目录>/data` |
| macOS | `<JumpBoard.app 的父目录>/data`（不写进 .app，升级不丢） |
| 开发 / 测试 | 工作目录下的 `data`；设了 `JUMPBOARD_DATA_ROOT` 则用它（`NGJ_DATA_ROOT` 仅兼容旧脚本） |

如果程序目录不可写（例如装在 `/Applications` 且当前用户不是管理员），会自动回落到用户目录，并在设置页显示实际位置。

目录内容：

```
data/
├── data.db              SQLite：映射、快照、日志、白名单、设置
├── logs/access.log      引擎写的访问日志
├── nginx-conf/nginx.conf  当前规则对应的标准配置（可导出到真 nginx）
└── templates/custom/    自定义模板
```

旧版（Electron）的 `data/data.db` 可以直接被读取，schema 完全一致，无需迁移。

## AI 配置（可选）

在 **设置 → AI 配置** 里填接口地址（任何 OpenAI 兼容的服务，包括本地网关）、模型名和 API Key。

- Key 存在系统凭据库（macOS 钥匙串 / Windows 凭据管理器），**不进数据库、不进导出文件**
- 只在你说「AI 建映射」时，把你输入的那句话发出去；当前映射列表不会被上传
- **AI 只生成草稿**：草稿填进普通表单，保存时走和手填完全一样的校验；应用时引擎先校验端口与上游可达性，失败不影响正在跑的规则
- 没配置时，映射页不会出现 AI 入口

## 开发

从 [架构导航](OVERVIEW.md) 阅读启动、应用动作和界面职责；[重构说明](docs/architecture-refactor.md) 记录参考依据、迁移边界和验证方式。

```
main.go                     嵌入资源并调用 app.Run
internal/model/             纯类型与校验（端口、IP/CIDR、proxy_pass、注入字符）
internal/store/             SQLite：schema 与原 Electron 版一致 + 各表读写
internal/engine/            转发引擎：TCP/UDP 转发、HTTP/HTTPS 反代、白名单、访问日志
internal/nginx/             nginx.conf 生成与解析（导出、快照回滚），含 golden 测试
internal/services/          健康检查、日志尾部读取、模板、导入导出、操作日志
internal/app/               应用状态、动作、mygo 界面与托盘：按功能拆成 x.go + ui_x.go
internal/ai/                OpenAI 兼容客户端 + 草稿校验
e2e/                        端到端测试（界面 / 真实转发 / AI / 数据）
cmd/shots/                  无窗口渲染截图
resources/                  应用图标
```

### 测试

完整门禁包含格式、声明等价、依赖方向、vet、构建和包串行测试：

```sh
bash scripts/verify-architecture.sh
# 只核对声明和依赖，不跑业务测试
bash scripts/verify-architecture.sh --structure-only
# 较慢的竞态检测，按包串行，单包超时四十分钟
go test ./... -p 1 -race -count=1 -timeout 40m
```

`archcheck` 默认与重构前的 `d682ec0` 比较，适用于本轮纯移动验收。以后主动改变业务声明时，用 `ARCH_BASE=<已确认的基线提交>` 指定对应基线；不要把当前工作区直接设为基线来绕过差异。

以下保留定向快捷入口；`test-ui`、`test-engine` 使用测试名白名单，不能替代完整门禁：

```sh
make test-ui       # 选定的界面与 e2e 测试
make test-engine   # 选定的真实转发测试
make cover         # 覆盖率
```

**界面测试用 `ui.Tester` 而不是真实窗口**：屏幕锁定时真实窗口不出帧（`Update` 和 `CapturePage` 都无效），依赖它的测试会静默失败。

Windows 上 Mica 材质不等于设计稿里的精确 Sidebar token；若要对齐像素级侧栏色需另决策。当前保持开启 Mica，不关闭。

### 转发引擎

规则由 `internal/engine` 在本进程里执行：

| 规则 | 实现 |
|---|---|
| TCP 转发 | `net.Listen` + 双向 `io.Copy`，半关闭透传 |
| UDP 转发 | 每个客户端地址一个上游 socket，按空闲超时回收 |
| HTTP / HTTPS 反代 | `httputil.ReverseProxy`，`FlushInterval=-1` 即 nginx 的 `proxy_buffering off` |
| HTTPS | `crypto/tls`，按 SNI 选证书，支持通配符 |
| server_name / location | 按 Host 精确或通配匹配，按路径前缀最长匹配，未知 Host 落到默认规则 |
| IP 白名单 | CIDR 匹配，未命中返回 403 |
| 访问日志 | `data/logs/access.log` |

带来的好处：应用一次是**事务性的**（先开新端口，全部成功才关旧的），没有配置文件、没有 `nginx -t`、没有回滚逻辑，退出时端口立刻释放。

**与 nginx 的兼容**：映射依然可以写成一份标准 `nginx.conf`——每次应用都会写到 `data/nginx-conf/nginx.conf`，设置页也能导出到你选的位置；快照回滚读的就是这份文件。映射的 `额外指令` 里，引擎看得懂的（`proxy_timeout`、`proxy_read_timeout`、`proxy_connect_timeout`、`proxy_http_version`、`proxy_buffering`、`proxy_set_header`）会生效，其余的会在应用时以警告列出，而不是悄悄忽略。

## License

MIT

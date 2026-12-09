# JumpBoard 架构导航

本文描述当前实现。模块组织参照 [mygo-music](https://github.com/egoist/mygo-music)：状态、视图与桌面集成在 `internal/app` 一个包内，按功能切成 `x.go` 与 `ui_x.go`；领域包不依赖界面。App 仍拥有共享状态与锁，拆文件不等于解耦。

JumpBoard 是一个 Go 进程：mygo 绘制桌面界面，Go 引擎执行转发，SQLite 保存规则与历史。`internal/nginx` 负责配置交换与快照格式，不是转发运行时。

## 启动与运行链路

```mermaid
flowchart TD
    main[main.go：嵌入资源并调用 app.Run] --> app[app：状态、视图、托盘与装配]
    app --> engine[engine：进程内转发]
    app --> store[store：SQLite]
    app --> services[services：检查、日志、模板、传输]
    app --> ai[ai：兼容客户端与响应解析]
    app --> nginx[nginx：配置生成与解析]
    app --> serial[serial：串口]
    services --> store
    services --> nginx
    engine --> model[model：类型与校验]
    store --> model
    ai --> model
    nginx --> model
```

图展示主要调用方向；完整的当前包依赖以 `go list` 为准。

1. `main.go` 只保留 `go:embed` 资源与 `app.Run(app.Options{...})`。
2. `app.Run` 设置语言和单实例锁，解析路径，调用 `New` 建立应用状态。
3. `New` 打开并初始化数据库，创建引擎、健康检查器、采样器和文件监听器，加载状态并尝试恢复转发。
4. `app.Run` 注入剪贴板、原生对话框、主题、通知、更新等桌面能力，创建窗口、托盘和菜单。
5. 用户操作由界面调用应用动作。后台动作通过忙碌保护协调；完成后重新加载状态，通知窗口绘制。
6. 真实退出调用 `App.Close`。关闭窗口隐藏到托盘，与退出进程不是同一件事。

## 源码导航

| 路径 | 负责什么 | 从哪里开始读 |
|---|---|---|
| `main.go` | 嵌入内置模板与图标，调用 `app.Run` | `main` |
| `internal/app/` | 应用状态、规则操作、mygo 界面、托盘与菜单、`Run` 装配 | `Run`、`App`、`New`、`View.draw` |
| `internal/app/icons/` | 界面图标资源 | `icons` |
| `internal/engine/` | TCP/UDP、HTTP/HTTPS、白名单、运行指标 | `Local.Apply`、`Local.Check` |
| `internal/store/` | SQLite schema、查询、写入与事务 | `Open`、`mappings.go`、`settings.go` |
| `internal/model/` | 规则类型、协议和字段校验 | `model.go`、`validate.go` |
| `internal/nginx/` | nginx 配置生成、解析、丢弃指令报告 | `confgen.go`、`parse.go` |
| `internal/services/` | 健康检查、模板、日志、配置导入导出 | `health.go`、`transfer.go` |
| `internal/ai/` | 请求、流式响应、草稿与建议解析 | `ai.go`、`chat.go`、`stream.go` |
| `internal/serial/` | 串口与平台实现 | `serial.go` |
| `internal/paths/` | 便携数据目录选择 | `Resolve` |
| `cmd/shots/` | 软件渲染截图 | `main.go` |
| `e2e/` | 跨应用、界面、引擎的集成测试 | 按功能选择测试 |

## 应用与界面文件导航

`internal/app/app.go` 保留核心类型与 `New` 组合入口。按修改目的进入：

| 职责 | 文件 |
|---|---|
| 入口与桌面装配 | `run.go`、`tray.go`、`menu.go`、`flyout.go` |
| 关闭资源、后台登记与忙碌保护 | `lifecycle.go`、`tasks.go` |
| 通知、状态、撤销、缓存读值与脏标记 | `feedback.go`、`state.go` |
| 运行 Spec、端口默认值 | `spec.go` |
| 表单动作、校验与转换 | `form_actions.go`、`form.go` |
| 设置、规则 CRUD 与批量操作 | `settings.go`、`mapping_actions.go` |
| Apply、预检、启停和诊断失败入口 | `engine_actions.go` |
| 快照、导入导出、日志与健康检查 | `history.go`、`transfer.go`、`logs.go`、`health.go` |
| 页面、模板选择和确认框 | `navigation.go` |

视图按区域切分：`ui_main.go` 保留 View 状态、绘制入口与页面分派；侧栏在 `ui_sidebar.go`，映射页的组合、单元格、详情、筛选和选择分别在 `ui_mappings_page.go`、`ui_mapping_cells.go`、`ui_mapping_detail.go`、`ui_mapping_filters.go`、`ui_mapping_selection.go`；`ui_page_header.go`、`ui_pages.go`、`ui_dialogs.go`、`ui_chat*.go` 保持既有职责，`ui_kit.go` 是界面原语。

## 三条需要一起阅读的业务路径

### 保存与应用

- 表单：`formDialog` → `SaveForm` → 字段校验、端口检查、Store 写入、脏标记。
- 应用：`SaveFormAndApply` 或 `Apply` → 构造 `engine.Spec` → `Local.Apply` → 刷新运行状态与快照。
- **保存只入库；应用配置才让编辑后的规则生效。** 不要用拆分文件的机会合并这两个动作。
- 监听端口留空时，HTTP/HTTPS 的有效端口由 `EffectiveListenPort` 计算；TCP/UDP 的零端口规则不会进入运行配置。

### 后台动作与退出

- `RunBackground` 委托 `RunAction`；有名动作和未命名动作共用忙碌保护。
- `trackBackground` 在锁下登记任务，关闭开始后拒绝新登记。
- 忙碌拒绝提示与忙碌判定在同一把锁下记录。通知完成后才减少任务计数。
- `Close` 当前顺序：注册清理 → 停健康检查/监听/采样/配置观察 → 停引擎 → 取消聊天并设置关闭标记 → 等后台任务 → 关数据库。
- 这是当前代码的顺序，不能把它误写成“关闭一开始就设置关闭标记”。改变顺序需要单独复现和验证。

### AI 会话

- `internal/app/ai_chat.go` 持有会话、请求代次、流式片段和待确认草稿。
- `ai` 负责请求与响应处理；`store/ai_chat.go` 负责持久化；`ui_chat*.go` 负责显示与确认。
- AI 结果必须经过既有草稿校验和用户确认，不能直接应用规则。旧请求的结果不得覆盖新的会话状态。

## 验证入口与证据范围

```sh
# 完整门禁：格式、声明等价、依赖方向、vet/build、包串行测试
bash scripts/verify-architecture.sh

# 可单独运行完整测试，避免 app 与 e2e 共用固定端口相互干扰
go test ./... -p 1 -count=1

go vet ./...
go build ./...

# 属性测试示例：不把失败样本写进工作区
go test ./internal/app/ -run TestProp -count=1 -rapid.nofailfile

# 竞态检测可能较慢，仍按包串行执行
go test ./... -p 1 -race -count=1 -timeout 40m
```

- 单元与属性测试位于对应包中；跨模块用例位于 `e2e/`。
- `make test-ui`、`make test-engine` 当前使用测试名白名单，不能当成涵盖所有新增属性的完整门禁。完整检查用上面的 `go test ./...`。
- `make test-race` 已设置四十分钟超时，但当前未指定包串行；在本机共用固定端口的测试条件下，采用上面显式包含 `-p 1` 的命令。
- 软件测试器可证明布局、可见范围和交互结果，不等同于真实窗口、原生材质或其他操作系统实跑。
- 历史缺陷属性必须在真实修复前行为上以断言失败见红。签名适配要记录；编译错误不算见红，变异测试另行记账。
- 通过随机检查不构成形式化证明；竞态检测未报告问题也不代表穷尽所有调度。

## 文档怎么读

- [README](README.md)：使用、安装、数据位置与开发命令。
- 本文：当前架构和源码入口。
- [重构说明](docs/architecture-refactor.md)：职责归位与 mygo-music 对齐的范围、行为约束与验收。
- [发布与更新](docs/release-and-updates.md)：分发、签名与自动更新。
- `docs/plans/`、`docs/specs/`：历史方案；可能涉及已经移除的 Electron 或 nginx 运行时，不能当成当前架构。

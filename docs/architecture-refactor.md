# JumpBoard 架构重构设计

状态：第一阶段（appt/UI 文件职责归位）已完成并推送；第二阶段按 mygo-music 合并包结构，见下节。当前导航见 [OVERVIEW](../OVERVIEW.md)。

## 第二次对齐：mygo-music（当前结构）

用户要求按 [mygo-music](https://github.com/egoist/mygo-music)（读取版本 `916e356`）的模块组织重构。对齐结果：

- `internal/appt`、`internal/ui`、`internal/native` 合并为 `internal/app`：状态、视图与桌面集成同包，视图文件按功能命名为 `ui_*.go`，对应参考仓库的 `x.go` + `ui_x.go` 约定；图标在 `internal/app/icons`。
- `main.go` 只保留 `go:embed` 资源与 `app.Run(app.Options{...})`，装配逻辑在 `internal/app/run.go`。
- 领域包（engine、store、nginx、ai、services、serial、model、paths）保持不变，且不反向依赖 `internal/app`。
- `App` 与 `View` 仍是两个类型，共享状态、锁与 `Snapshot` 读值不变；合并包不等于解耦。
- 验收：声明等价门禁按基线三包并集比较；20 场景、40 个无障碍树与截图产物与上一轮逐字节相同；整包测试、竞态检测与证据位置见 `.artideck/sdd/mygo-alignment/`（本地证据，不提交）。

## 目标与约束

用户要求：先推送已验收改动，再参考自己的 ZCode/Paseo 项目重构架构和文档。已验收批次已推送到 `test/property-tests`，基线提交为 `d682ec0`。

本设计的判断：JumpBoard 已经有清楚的包级依赖方向，首要问题是职责堆积在少数文件中。先把阅读、修改和验证的归属理清，再决定哪些状态需要独立模块。单纯把代码分成更多文件不等于完成模块解耦；第一阶段只承诺建立职责归属和防止意外行为变化的门禁。

完成的标准：

- 新维护者能从当前架构导航找到启动、保存、应用、后台任务和退出的责任位置。
- 每个迁移批次围绕一个职责，保持既有方法、调用顺序、锁、错误、持久化格式和 UI 结果。
- 既有属性、集成测试与架构检查能阻止行为或依赖方向回退。
- 文档区分当前实现、目标和历史方案，不把未完成设计写成现状。

保持 Go + mygo、单进程转发、SQLite schema、原版 UI 视觉、数据目录和导入导出格式。不增加插件系统、配置开关、第三方依赖，不改凭据存储。不以“代码减半”或“快一百倍”作为本轮未经测量的承诺。

## 参考依据

本机参考仓库实际是 **paseo-plugin-zcode（ZCode for Paseo）**，读取版本 `2be4210`。本次没有把另一个独立 Paseo 仓库当作参考，也没有修改参考仓库。

| 参考位置 | 实际做法 | JumpBoard 的采用方式 |
|---|---|---|
| `index.server.ts`、`server/plugin.ts` | 入口转出实现，集中组合注册 | `main.go` 保持桌面组合入口；不把业务规则搬进启动代码 |
| `server/provider/`、`accounts/`、`usage/` | 按职责归属组织实现与测试 | 对应用动作、任务、反馈、运行配置和界面分组；不照搬目录名字 |
| `server/usage/quota.ts`、`report.ts` | 解析规则与网络编排分别放置 | 保留 model/ai/nginx 的纯处理职责，避免 UI 直接接管持久化与转发 |
| `server/accounts/request.ts` | 异步结果检查发起时状态 | 保留 JumpBoard 已有聊天请求代次；本轮不新增通用状态代次框架 |
| `test/launch.test.ts`、README 开发章节 | 测试约束导入方向，统一列验证入口及局限 | 增加本仓架构门禁，文档记录完整测试与真实窗口验证的区别 |
| `OVERVIEW.md` | 链路、数据流和源码导航 | 根目录提供当前导航；重构目标另放设计文档 |

参考项目的清理回调目前为空，不能用作 JumpBoard 的生命周期模板。ACP、Node 启动器、桥补丁和账户额度业务不适用于本项目。

## 当前问题与证据

基线规模：`appt/app.go` 795 行，`appt/actions.go` 1292 行，`appt/ai_chat.go` 1317 行，`ui/view.go` 1603 行。行数用于定位阅读负担，不是验收阈值。

- `appt/app.go` 同时声明状态与桌面 hook、启动和关闭资源、读取规则状态、构造运行配置、通知窗口、运行后台动作。
- `appt/actions.go` 同时处理表单、设置、规则 CRUD、引擎控制、历史、白名单、导入导出、日志和健康检查。
- `ui/view.go` 同时包含 View 状态、页面分派、侧栏、表格、单元格、详情、筛选和批量工具条。
- README 有源码导航，但大量历史计划仍描述 Electron/nginx 运行时。`make test-ui`、`make test-engine` 使用测试名白名单，新增属性可能没有被选中。

`go list` 核实的主要方向：`ui/native → appt → engine/store/services/ai/nginx/model/paths`；`services → store/nginx/model`；`engine/store/ai/nginx → model`。UI 还使用 `ai/model/serial`。当前没有为了拆分而必须解决的包循环。

## 目标职责

```mermaid
flowchart TD
    desktop[桌面组合 main + native] --> application[应用 appt]
    view[呈现 ui] --> application
    application --> forwarding[转发 engine]
    application --> persistence[持久化 store]
    application --> integration[服务 services / AI ai]
    application --> exchange[配置交换 nginx]
    forwarding --> domain[规则 model]
    persistence --> domain
    exchange --> domain
```

`App` 在第一阶段仍是应用入口和共享状态所有者，避免同时变更大量调用方。拆文件后仍共享原来的 mutex 和资源，不新建转发型接口。后续只有当状态、生命周期和调用方能一起迁移时，才提出独立模块；其批准和验收另行处理。

## 第一批：appt 职责归位

只在 `internal/appt` 内移动声明和函数，不改签名、字段归属、初始化顺序或函数体。已有 `form.go` 保留表单类型、转换与校验，不与表单动作文件混写。

| 目标文件 | 从当前文件迁入的职责 |
|---|---|
| `app.go` | 保留 App、核心公开类型与 New 组合构造 |
| `lifecycle.go` | OnClose、runClosers、Close |
| `tasks.go` | RunBackground、RunAction、trackBackground、runBackground、refusedText、BusyAction |
| `feedback.go` | 窗口/桌面通知、状态与撤销操作、Info/Fail、Status/ClearStatusSoon |
| `state.go` | Reload、Snapshot、规则状态、吞吐读值、Copied、脏标记 |
| `spec.go` | Spec、spec、EffectiveListenPort |
| `form_actions.go` | 打开/关闭/更新表单、模板入口、SaveForm、SaveFormAndApply、上游提示 |
| `settings.go` | 主题、主机名、白名单总开关及条目增删启停、日志读取、流量显示、开机自启设置 |
| `mapping_actions.go` | 单条/批量启停与删除、排序、克隆、复制 |
| `engine_actions.go` | Apply、TestConfig、StartEngine、StopEngine、失败端口与警告读取辅助 |
| `history.go` | 快照查看、RollbackSnapshot |
| `transfer.go` | 文件读写、备份和 nginx 导入导出、拖入文件、丢弃指令报告、Wipe |
| `logs.go` | 应用/访问日志读取、导出、清空 |
| `health.go` | CheckNow 与健康状态文案 |
| `navigation.go` | Page/SetPage、模板选择器状态、ConfViewOpen/SetConfViewOpen 与确认框动作 |

迁移后，`actions.go` 若没有剩余职责，先保留为仅含 package 声明的过渡文件；是否移除在该批验收后单独说明，避免未经确认删除文件。已有 `ai*.go`、`workspaces.go`、`throughput.go`、`confwatch.go` 的行为本批不改。

文件名如与现有文件冲突，必须先核对其职责并合并计划；不得覆盖既有内容。测试第一批不机械改名或搬目录，保持历史证据可追溯。

## 第二批：ui 阅读路径归位

第一批验收后才进入。保持所有绘制函数的构建顺序与调用位置，保留 `View` 的现有状态字段、元素标识和主题值。

- `view.go`：View、NewView、draw、body、快捷键与页面入口。
- `sidebar.go`：侧栏和引擎状态底栏。
- `mappings_page.go`：映射页布局与表格组合。
- `mapping_cells.go`：协议、名称、转发地址、健康状态及行操作。
- `mapping_detail.go`：详情与吞吐显示。
- `mapping_filters.go`：搜索、场景/分组筛选、纯筛选辅助。
- `mapping_selection.go`：选择、批量工具条、空结果显示。

已有 `page_header.go`、`view_shell.go`、`chat*.go`、`dialogs.go` 等独立职责保留。`pages.go` 和 `dialogs.go` 不在同一批继续拆，以免扩大视觉回归范围。

## 第三批：从职责归位到模块改进

先复盘前两批的修改触点与测试成本，再提出具体接口设计。候选是后台任务与资源生命周期，以及应用状态快照。当前没有批准或实现：

- 不把 App 的所有字段包一层 getter 后宣称解耦。
- 不为单一实现新增 Repository、Service 或事件总线。
- 不调整 Close 的停资源顺序来迎合参考项目。
- 不把八返回值 Snapshot 全仓替换与文件归位混在一批。

如当前属性发现新生产反例，先给最小复现与影响，再按既有规则等用户决定是否修。

## 必须保持的行为

1. 保存只入库；应用才切换运行规则。HTTP/HTTPS 留空端口规则仍用有效默认端口，TCP/UDP 零端口不启动转发。
2. Apply 的失败回滚与未变 web forwarder 复用、预检地址探测、运行状态报告均保持。
3. 忙碌保护只启动被接受的动作；拒绝有说明；首任务的最终结果不会被迟到的拒绝覆盖。
4. 后台计数、锁范围、通知完成与退出等待的关系不变；数据库关闭发生在既有等待之后。
5. 场景/会话隔离、聊天代次、凭据不外泄、历史快照和草稿确认流程保持。
6. UI 几何、可访问名称、禁用/聚焦行为、亮暗主题和 toast 可见范围保持。
7. 用户未提交的 CHANGELOG.md 和工具产物保持原样，不进入重构提交；构建配置在用户单独授权后由 mygo.json 迁到 mygo.config.ts。

## 验证与回滚

每批开始记录基线与 git 状态；包按顺序运行，appt/e2e 不并发争用固定端口。

第一批已提供统一验证入口 `bash scripts/verify-architecture.sh`：格式检查（`gofmt -l internal scripts/archcheck`，输出非空即失败）、比较器自检、声明等价、导入方向、`go vet ./...`、`go build ./...`、`go test ./... -p 1 -count=1 -timeout 10m`；`--structure-only` 只做格式与结构部分。脚本以退出码传播失败，不得用 `grep` 或管道末端成功掩盖测试失败。较慢的竞态检查是明确的独立调用：`go test ./internal/appt/ -race -count=1 -timeout 40m`；UI 迁移后对应跑 `./internal/ui/`。不在默认快速检查里悄悄跑长检查。

文件移动需要额外机械验证：

- 用 Go AST 按声明标识比较移动前后函数、类型、常量、变量；除 package/import 与源位置外，不应有语义声明变化。方法按接收者和方法名识别。比较器必须保留字面量、标签和语句结构，并拒绝声明丢失或重复。
- 用导入图检查固定底层包不能反向依赖 appt/ui/native；允许现有 services→store/nginx，不假装已全面纯化。
- UI 批次以相同数据、尺寸、主题比较软件测试器的节点矩形与截图；真实桌面另列验证状态。

重构不新增业务功能，既有测试与声明等价验证优先，不为每次函数移动编造一条“历史 bug”属性。验证期间出现已知端口占用或旧失败时保留原始输出，与基线对照，不静默跳过。

每批代码独立审查，最多三轮，第二轮起只审新增内容。完成后报告实际运行范围。提交、推送另行确认；本次推送授权已经用于 d682ec0 及之前的已验收批次，不扩展到新重构。

回滚以各批独立提交为单位。保持数据格式不变，因此不需要数据迁移或删除用户数据。未提交阶段按明确文件和预先保存的副本回退，不使用整仓 reset/clean。

## 文档交付

- `OVERVIEW.md`：当前结构、主链路、源码导航、测试入口和局限。
- 本文：参考依据、目标、分批范围、行为约束和验收。
- README 的开发章节在实现落地后增加导航链接，并按真实结果更新描述，不保留已经失效的行数对比。
- 历史 plans/specs 保留，用文档入口说明其历史属性；不批量删除、移动或重写历史记录。
- 架构设计的本地查看页与本文保持同一批准范围。工具产物不进入 Git，仓库中的 Markdown 是可版本管理的完整记录。

## 本轮批准范围

用户已批准连续完成第一批 appt、第二批 ui、架构检查和文档，不在两批之间等待确认。第三批模块接口改变仍是后续候选，本轮不新增抽象或改变生命周期。代码保持未提交、未推送。

## 实现与验收记录

- appt：14 个职责文件承接 `app.go`、`actions.go` 中的实现，`app.go` 保留核心类型与 `New`，`actions.go` 保留 package 声明。关联声明注释随代码移动，两条过时的跨职责分组注释未保留。
- `scripts/archcheck`：比较 appt/ui 整包声明、接收者、函数体、字面量、标签、平台构建约束与包级 import 绑定；检测缺失、增加、重复和变更。自检覆盖纯移动通过、常量/标签/接收者/导入绑定/构建约束变化失败。
- `bash scripts/verify-architecture.sh`：统一格式、比较器自检、声明/依赖门禁、vet、构建、完整包串行测试；`--structure-only` 只做格式和结构检查。默认基线固定为本轮重构前的 `d682ec0`，后续业务修改须显式用 `ARCH_BASE` 选定对应基线。
- 比较器不把测试源码当成生产声明，也不承诺证明 Go 程序语义等价。移动源文件没有带初始化副作用的包级变量或 init 函数；完整构建、测试和 UI 对照仍独立执行。
- UI 对照：960×640 与 1200×760、亮暗两主题下普通映射、选择、详情、日志、设置共 20 个场景，迁移前后完整可访问节点数据与截图 40 对逐字节一致，未使用容差或排除节点。
- 完整串行测试：14 个有测试的包通过（appt 102.971 秒、ui 82.670 秒），唯一失败是 e2e 的 `TestAIChatReviewShowsEveryRefusal`（`ai_chat_drafts_test.go:390`），与本机 kiri 进程占用 `*:443` 有关；用基线 `d682ec0` 的 `git archive` 副本复跑该用例得到同一行同一文案失败，确认不是文件移动引入。
- 竞态检测：`internal/appt` 379.822 秒、`internal/ui` 1293.347 秒，均为退出码 0、没有 `DATA RACE`。检测未报告竞态不等于证明不存在竞态。
- 整体独立审查为一次静态审查，提出的文档过期、占位、台账路径与比较器别名绑定盲点已修正；`gofmt` 覆盖 `internal` 与 `scripts/archcheck`、导入方向只扫 `internal`、`internal/ui/icons` 不在声明比较内，是本轮记录的已知取舍。

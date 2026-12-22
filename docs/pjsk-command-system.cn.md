# Haruki-Cloud PJSK 指令系统设计

> 最后更新：2026-12-17
>
> 本文档描述的是当前已落地的主模型。若后续实现发生变化，应以代码和本文档同步更新后的内容为准。
>
> 当前代码入口（`internal/pjsk/handler` 在调用方一律以 `pjskhandler` 别名导入）：
>
> 1. 主协议为 `POST /api/v2/bot/:botId/pjsk/<path>`；`/internal/pjsk/*` 兼容路由已移除。
> 2. 命令注册表是 `internal/commandregistry` 的 `*Registry` 值（前缀 Trie + 精确查找表 + Bot route 表）。PJSK 的全部命令由 `pjskhandler.NewCommandRegistry()` 构建（`internal/pjsk/handler/sekai_registry.go`，反射收集 `sekaiHandlers` 上返回 `HarukiSekaiCommandHandler` 的方法）；进程内共用的那一份通过 `pjskhandler.Commands()`（`sync.OnceValue` 惰性构建一次，之后只读）取得。测试可以调用 `NewCommandRegistry()` 或 `commandregistry.New()` 自建独立的注册表。
> 3. handler 解析结果是 `pjskhandler.CommandRequest`（`internal/pjsk/handler/command_request.go`），由 `makeCommandRequest(...)` / `makeCommandRequestWithParams(...)` 构造；handler 拿到的上下文类型是 `HarrukiSekaiHandlerContext`。
> 4. 统一执行入口是 `(*pjskhandler.Runtime).Execute(...)`（`internal/pjsk/handler/command_executor.go`），按 handler 绑定的执行函数分发；`Runtime` 由 `internal/server` 以 `pjskhandler.NewRuntime(app)`（`internal/pjsk/handler/wire.go`）每进程构建一次，放进 `BotRouteDeps.Commands` 交给 Bot 路由，之后只读。
> 5. `/<区服>` 指令前缀（如 `/jpsk`、`/CN查卡`）统一由 `region.CutCommandPrefix`（`internal/pjsk/region/region.go`）解析，Bot API、命令 handler 与生日提醒解析共用同一个实现。

## 1. 核心结论

PJSK 指令系统的主链路应当是“端点中心”模型，而不是“云端全局重新选路”模型。

也就是说：

1. 云端负责下发命令规则。
2. 客户端负责基于规则做前缀树匹配。
3. 客户端命中后，按 `path` 调用对应的 Bot 端点，并上传 `matched_command`。
4. 云端只校验 `matched_command` 是否属于当前端点。
5. 当前端点对应的 handler 再根据原始文本做详细解析。
6. 解析成功后进入统一执行链路。
7. 如果 `matched_command` 与端点不一致，或原文无法被该 handler 继续处理，则返回错误。

## 2. 主链路

当前目标主链路如下：

```text
Haruki-Cloud 下发 command_manifests
  -> Haruki-ZeroBot 构建本地前缀树
  -> 本地匹配到 command_module + command_path + matched_command
  -> 请求 /api/v2/bot/:botId/<module>/<path>
  -> 上传 BotCommandRequest body
  -> 端点校验 matched_command -> handler.path
  -> 命中 handler 后在该 handler 内解析原文参数
  -> 调用统一执行链路
  -> 返回 PNG 或文本
```

当前 PJSK 这批端点中，`command_module` 固定为 `pjsk`，因此实际请求路径仍然是：

`/api/v2/bot/:botId/pjsk/<path>`

这个模型下，客户端决定“请求哪个候选端点”，云端端点决定“这个候选端点是否真的成立”。

## 3. 各层职责

### 3.1 命令规则层

涉及：

- `internal/pjsk/handler/`
- `api/bot/pjsk/seed.go`
- `api/bot/pjsk/handler.go`
- `command_manifests`

职责：

1. 定义可对外暴露的 Bot 业务端点。
2. 为每个端点维护命令前缀集合。
3. 生成给客户端使用的 manifest。

这里的 `path` 是客户端命中后要请求的端点路径，不是云端内部 render target。

当前实现中，manifest 的命令前缀来源于 `pjskhandler.Commands().ListBotRoutes()`，即 `internal/pjsk/handler` 中带 `Path` 的 handler（`api/bot/pjsk/seed.go` 的 `commandManifestRoutes()` 再追加生日提醒等特殊 route）。

当前代码已经开始按这个目标收口：

1. `internal/pjsk/handler` 成为 `path` 的唯一事实来源
2. `api/bot/pjsk` 已改为消费 handler registry
3. manifest 与 Bot HTTP 路由注册都由同一份 route 数据派生

### 3.2 客户端命中层

这一层不在 `Haruki-Cloud` 仓库内实现，但它决定了云端接口边界。

职责：

1. 拉取 `GET /api/v2/bot/:botId/command/manifests`
2. 构建本地前缀树
3. 命中对应 `command_path`
4. 请求对应 Bot 端点

客户端只做“候选端点选择”，不做最终业务解释。

### 3.3 Bot 端点层

涉及：

- `api/bot/pjsk/handler.go`

职责：

1. 校验 Bot session
2. 从 `BotCommandRequest` 恢复 OneBot 消息段
3. 通过 `pjskhandler.BuildContext(ctx, event)` 构造 `*PjskHandlerContext`，提取纯文本参数与 `at` 列表
4. 校验 `matched_command` 是否属于当前端点
5. 使用对应 handler 在当前端点语义范围内解析原文
6. 提取当前端点所需参数
7. 若 `matched_command` 或原文不成立，返回 `400`
8. 若解析成立，调用后续处理链路

关键点是：

Bot 端点不应该再把“请求发到哪个端点”这个问题重新交给一个全局路由器决定。

### 3.3.1 消息段与 `@` 信息

当前 Bot 入口对 `BotCommandRequest` 的处理方式是：

1. 优先从请求体读取 OneBot `message` 段数组
2. Noise 模式下使用 `MsgPack` 解码
3. 明文模式下使用 `JSON` 解码
4. `pjskhandler.BuildContext(...)` 从消息段中提取纯文本参数与 `at` 列表，写入 `PjskHandlerContext`
5. 参数解析失败或指令失败时，错误回复只来自文案目录（`internal/i18n`）。除非请求显式设置 `enableParamEcho: true`，否则回复不回显用户输入（查询词、参数值、名称、别名、未注册的指令、从指令里解析出的 ID 和数字），使用对应消息的 `_no_echo` 形式；开启后显示带回显的形式（用户输入截断到 30 个字）

当前 `at` 信息只识别 OneBot `at` 段中的 `qq` 字段。

### 3.3.2 通用账号指定参数

当前 `sekai` handler 通用支持三类账号指定参数：

1. `u[i]`，例如 `u1`
2. 游戏 UID，例如 `12345678901234`
3. `@qq`，包括文本中的 `@123456789` 和消息段中的 `at.qq`

这些参数由 `Extractor.ExtractUid` 统一提取，并写入 `HarrukiSekaiHandlerContext.uidArg`（handler 通过 `UIDArg()` 读取）。

默认情况下：

1. `HarukiSekaiCommandHandler.ParseUIDArg` 为 `nil` 时视为开启
2. 提取顺序为 `u[i] -> uid -> @qq`
3. 若消息段中存在真实 `at.qq`，会作为最终账号选择器覆盖文本解析结果

绑定、解绑、主账号等需要自行解释 `u1` / UID 的命令，会显式关闭这层通用提取。

### 3.3.3 区服前缀

触发词开头的 `/<区服>`（`/jpsk`、`/cn查卡` 等，大小写不敏感）由 `region.CutCommandPrefix(trigger, allowed...)` 解析：

1. `HarukiSekaiCommandHandler.Handle` 在构造 `HarrukiSekaiHandlerContext` 前调用它，命中时写入 `Region()` 并标记 `HasExplicitRegion()`，同时从触发词中去掉区服代码（`/jpsk` -> `/sk`）
2. `allowed` 为该 handler 的 `Regions`；未命中时取 `Regions[0]` 作为默认区服
3. Bot API（`api/bot/pjsk/handler.go` 的 `explicitRegionFromCommandText`）对 `matched_command` 与消息原文用同一个函数判断是否显式指定了区服，所以两边认定的“显式区服前缀”一致；命中后（或请求体 `server` 非空且命令本身未显式指定区服时）调用 `CommandRequest.ApplyExplicitRegion`，由 handler 负责把区服同步进绑定 / 资料设置命令的参数

### 3.4 参数解析层

涉及：

- `internal/pjsk/parser/extractor.go`
- `internal/pjsk/parser/command_parser.go`
- `internal/pjsk/parser/event_parser.go`
- `internal/pjsk/parser/types.go` / `utils.go`
- 各 render 模块内的类型化解析器（如 `render/card/parser.go`、`render/music/parser.go`）

职责：

1. 提供通用提取能力，例如区服、角色、属性、稀有度、年份、难度
2. 提供面向具体业务域的类型化解析器
3. 为具体端点服务，而不是替端点决定目标模块
4. `Extractor.ExtractUid` 用于提取 `u[i]`、游戏 UID、`@qq`

这些解析器是应该保留的。

### 3.5 执行与渲染层

涉及：

- `internal/pjsk/handler/`
- `internal/pjsk/render/`

职责：

1. 接收已经提取好的业务参数
2. 调用对应 controller / render runtime
3. 返回统一的执行结果，而不是让上游自己猜测返回类型

这一层不负责前缀树命中，也不负责 Bot 业务端点选路。

补充说明：

- 截至 2026-04-09，`internal/pjsk/render/` 仍保留为代码内部执行层。
- 但 `/internal/pjsk/*` 兼容 HTTP 路由已经移除，不再是运行时协议的一部分。

需要额外明确：

1. `internal/pjsk/handler` 中各 handler 的解析函数（`HarukiSekaiCommandHandler` 的 `handleFunc`，签名 `func(HarrukiSekaiHandlerContext) (*CommandRequest, error)`）只负责解析原文并产出 `makeCommandRequest(...)` 或 `makeCommandRequestWithParams(...)`
2. handler 不应在自身内部直接完成绑定、解绑、默认绑定切换等业务执行
3. 文本型结果与图片型结果都必须经过 `Runtime.Execute(...)`

## 4. 不存在全局选路器

代码中没有“输入原文后直接给出 module + mode”的全局选路器，Bot 主协议也不依赖这类组件。端点由客户端按 manifest 选定，云端只在该端点范围内校验与解析。

## 5. 命令注册表（`commandregistry.Registry`）的定位

`internal/commandregistry` 的 `Registry` 不负责“拿到原文后为 Bot 主链路重新选路”，但它仍然是当前协议中的关键组件。PJSK 使用的实例由 `pjskhandler.Commands()` 返回。

当前职责：

1. 作为命令注册表，维护 `command -> handler -> path`（`Register(module, handler)`）
2. 通过 `ListBotRoutes()` 导出 Bot route，供 HTTP 路由注册与 manifest seed 共用
3. 在 Bot 端点收到 `matched_command` 后，用 `Lookup(matched_command)` 定位对应 handler（忽略大小写与命令分隔符）
4. 用 `Match(message)` 对原文做前缀匹配，仅用于纠正与回退：原文命中一个以 `matched_command` 为前缀、更长更具体的命令时改用该命令及其 path（记录 `bot command matched route corrected` 日志）；`matched_command` 未注册或未开放给 Bot API 时回退到原文命中的 handler，此时它必须属于当前 endpoint path，否则返回 `400`
5. 由命中的 handler 对原文继续做详细解析

也就是说：

注册表的 Trie 仍然保留，但不再承担“替客户端决定访问哪个端点”的职责。

## 6. 端点应如何解析原文

以 `card/detail` 为例，目标行为应是：

1. 客户端命中 `card/detail`
2. 请求 `/api/v2/bot/:botId/pjsk/card/detail`
3. 客户端上传 `BotCommandRequest`，其中包含 `matched_command` 与 `message`
4. 云端先检查这个 `matched_command` 是否属于 `card/detail`
5. 命中该 path 的 handler 后，再按当前 handler 规则解析 `message` 中的原始命令
6. 若 `matched_command` 不属于该 path，则返回 `400`
7. 若 handler 成功产出最终 render 参数，则继续处理

也就是说，端点内部解析仍然由当前 path 绑定的 handler 负责，而不是再把原文交给一个全局路由器重新决定端点。

## 7. `command_manifests` 的正确含义

`command_manifests` 当前的正确含义是：

1. 客户端前缀树规则表
2. 客户端候选端点选择表
3. Bot 业务端点元数据表

它不是：

1. 云端最终 render target 表
2. 云端内部 parser 的替代物
3. 客户端最终语义裁决结果

## 8. 当前应保留的内容

下面这些内容符合目标模型，应保留：

1. `/api/v2/bot/:botId/pjsk/*` 直达型端点
2. `command_manifests` 及其 seed 机制
3. `internal/pjsk/handler` 中带 `GetPath()` 的命令注册体系
4. `internal/pjsk/parser` 中的通用提取器和类型化解析器
5. render runtime 与模块化渲染路由

需要特别说明：

`route_table.go` 已从主链路中移除。

当前 Bot 路径定义应只从 handler registry 推导，而不是再维护第二份静态路径表。

## 9. 当前应降级为非主链路的内容

下面这些内容不应再被文档写成客户端主链路：

1. 云端先用全局选路器决定 module + mode，再进入 Bot 端点
2. 云端根据原文重新全局决定目标端点
3. 客户端直接调用 `/internal/pjsk/render`
4. 客户端直接调用 `/internal/pjsk/command`

补充：

截至 2026-04-09，上述 `/internal/pjsk/*` 路由已被实际移除，不再只是“降级为非主链路”。

## 10. `path` 定义合并状态

这项合并已经完成，当前代码状态如下。

### 10.1 当前唯一事实来源

当前 Bot 路由元数据的唯一事实来源是：

`command -> handler -> path`

也就是说：

1. 每个对外暴露的 Bot handler 直接在自身定义处声明 `Path`
2. `internal/pjsk/handler` registry 聚合同一路径下的命令集合
3. Bot HTTP 路由注册使用 `pjskhandler.Commands().ListBotRoutes()`
4. manifest seed 也使用同一份 route 数据（`api/bot/pjsk/seed.go`）

`api/bot/pjsk/route_table.go` 已不存在。

### 10.2 当前分层

当前职责划分已经落地为：

1. `internal/pjsk/handler/*`
   - 定义命令
   - 定义 `Path`
   - 负责详细解析
2. `internal/pjsk/handler` registry
   - 聚合 `path -> commands -> module -> method`
   - 提供给 Bot API 与 manifest seed 使用
3. `api/bot/pjsk/*`
   - 只负责 HTTP 暴露
   - 不再维护第二份静态路径表
4. `command_manifests`
   - 从 handler registry 同步生成

### 10.3 当前效果

当前实现已经满足：

1. `path` 只在 handler 定义侧声明一次
2. handler registry 能完整导出 Bot route 列表
3. Bot HTTP 路由注册使用 handler registry
4. manifest seed 使用 handler registry
5. `matched_command -> handler.path` 校验仍然成立

### 10.4 需要继续注意的点

虽然 `route_table.go` 已删除，但仍需继续注意：

1. 新增命令时必须显式写好 `Path`
2. 多义 handler 的 path 归属要继续保持稳定
3. 文档不能再用“静态 route_table”描述当前 Bot 路由来源

## 11. 账号绑定命令修正规则

本节用于修正 `profile` 中账号绑定相关命令的实现边界。

### 11.1 基本原则

账号绑定相关命令虽然最终只返回文本，但它们仍然属于标准 PJSK 命令执行链路的一部分。

因此必须满足：

1. `ProfileBindHandle`
2. `ProfileUnbindHandle`
3. `ProfileSetMainHandle`
4. `ProfileClearDefaultBindingHandle`

这几类 handler 的返回值都应与其他 handler 保持一致，统一返回 `*CommandRequest`。

禁止再采用下面这种做法：

1. handler 内部直接调用绑定 service
2. handler 直接拼接文本结果
3. Bot API 根据 handler 返回 `string` 特判出站

### 11.2 正确链路

账号绑定命令的目标链路应为：

```text
Bot 端点
  -> handler 校验 matched_command 是否属于当前 path
  -> handler 解析原文
  -> handler 返回 *CommandRequest
  -> Runtime.Execute(...)
  -> profile 执行分发
  -> 返回 onebot11.Message
  -> Bot API 直接输出 OneBot11 JSON 响应
```

也就是说：

1. handler 负责“命令解释”
2. `Runtime.Execute` 负责“命令执行”
3. Bot API 负责“HTTP 出站”

三者不能混在一起。

### 11.3 `CommandRequest` 侧的要求

绑定相关 handler 应新增并使用明确的 `Mode`，例如：

1. `profile-bind`
2. `profile-bind-list`
3. `profile-unbind`
4. `profile-default-set`
5. `profile-default-clear`

其中：

1. 原始输入中的 UID、`uN`、是否显式指定区服等信息，应由 handler 解析后写入 `Params`
2. `Query` 仍可保留原始剩余参数，但不能把真正的业务执行放在 handler 内完成

### 11.4 `Runtime.Execute` 返回值

当前代码状态是：

```go
func (rt *Runtime) Execute(ctx context.Context, resolved *CommandRequest) (message onebot11.Message, err error)
```

当前约定如下：

1. 图片类 `execute*` 在 `internal/pjsk/handler` 内完成渲染并转换为 `onebot11.Image(url)`（字节结果经 `ImageCache.StoreAndGetURL(...)` 取得 URL，已有公开 URL 的结果直接使用）
2. 文本类 `execute*` 直接返回 `onebot11.Text(text)`；回复里有只能在开启参数回显时出现的用户输入（目前是还没有审核的别名原文）时，返回 `onebot11.LocalizedText(msg)`，由 `api/bot/pjsk` 按不回显和回显各渲染一次（共享结果同时带两种回复）
3. 没有单独的结果类型枚举；图片/文本区分只存在于各 `execute*` 内部，不作为 API 对外契约
4. Bot API 不根据结果类型分支出站

### 11.5 Bot API 的正确职责

`api/bot/pjsk/handler.go`（`resolveBotCommand` 与 `makeBotHandler`）当前的做法是：

1. 调用 handler，拿到 `*pjskhandler.CommandRequest`
2. 调用 `Runtime.Execute(...)`
3. 直接输出 `Runtime.Execute(...)` 返回的 `onebot11.Message`

当前实现还补充了几个关键约束：

1. `pjskhandler.BuildContext(ctx, event)` 只负责从消息段提取 `ArgText` 与 `at` 列表
2. 真正的命令匹配由 `selectBotCommandMatch` 完成：`pjskhandler.Commands().Lookup(matched_command)` 定位请求体 `matched_command` 对应的 handler，`pjskhandler.Commands().Match(ctx.GetArgs())` 只用于纠正与回退（见第 5 节）；除纠正情形外，最终 handler 的 path 必须与当前 endpoint path 一致
3. API 层不按 handler 返回类型（字符串、结果类型字段等）做业务分流

### 11.6 `profile` 执行分发要求

`internal/pjsk/handler/profile_family.go` 中的 `executeProfile(...)`（`profileFamily` 的方法，持有具体的 `*accountdata.BindingService`）同时支持：

1. 传统资料卡类图片模式
2. 账号绑定相关文本模式

也就是说，绑定 service 的实际调用位置在 `executeProfile(...)` 对应分发中，或其继续调用的 profile 执行层中，而不是在 `profile_family.go` 的 handler 解析函数内。

### 11.7 验收标准

账号绑定链路的正确状态为：

1. binding 相关 handler 与其他 handler 一样，只返回 `*CommandRequest`，并使用稳定的 `CommandRequest.Mode`
2. Bot API 不根据 handler 返回 `string` 做特殊分支
3. `Runtime.Execute(...)` 是图片命令和文本命令的统一执行入口，并直接返回 `onebot11.Message`
4. Bot API 直接输出 `Runtime.Execute(...)` 结果，不以结果类型字段为外部协议

## 12. Alias 模块命令

当前歌曲别名已经从 `music` 模块内的占位逻辑独立出来，并与角色别名一起收口到 `ModuleAlias` 文本执行链路。

### 12.1 当前命令路径

| 功能 | Path | 说明 |
|------|------|------|
| 歌曲别名查询 | `alias/music` | 仅查询已审核通过的别名 |
| 添加歌曲别名 | `alias/music/add` | 提交审核申请，不直接写入正式别名表 |
| 删除歌曲别名 | `alias/music/del` | 仅管理员可用，只删除已审核别名 |
| 角色别名查询 | `alias/character` | 仅查询已审核通过的别名 |
| 添加角色别名 | `alias/character/add` | 提交审核申请，不直接写入正式别名表 |
| 删除角色别名 | `alias/character/del` | 仅管理员可用，只删除已审核别名 |
| 待审核列表 | `alias/pending` | 仅管理员可用，返回全部已支持类型 |
| 通过别名审核 | `alias/approve` | 仅管理员可用，支持批量 |
| 拒绝别名审核 | `alias/reject` | 仅管理员可用，支持单条或批量，原因可选 |
| 批量拒绝别名审核 | `alias/batch-reject` | 仅管理员可用，空格分隔的参数全部视为审核 ID，事务内全部拒绝 |
| 全局解封 | `admin/back` | 仅显式配置的全局管理员可用，清理全局封禁状态 |

对应用户指令当前包括：

1. 歌曲：`/music alias`、`/music alias add`、`/music alias del`
2. 角色：`/chara alias`、`/chara alias add`、`/chara alias del`
3. 审核：`/待审核别名`、`/同意别名 ...`、`/拒绝别名 ...`、`/批量拒绝别名 ...`
4. 全局管理：`/back QQ号`

### 12.2 解析与执行边界

当前别名链路按下面顺序工作：

```text
internal/pjsk/handler/alias_family.go
  -> makeCommandRequestWithParams(..., ModuleAlias, mode, params)
  -> (*aliasFamily).executeAlias(...)
  -> alias.ExecuteCommand(...)
  -> alias.Service
```

也就是说：

1. `alias_family.go` 中的 handler 只负责命令格式检查和参数提取
2. `executeAlias(...)`（`aliasFamily` 的方法，持有具体的 `*alias.Service`）把 `ModuleAlias` 交给 `alias.ExecuteCommand(...)` 文本执行器（别名查询在可渲染时改为图片）
3. `alias.Service` 负责歌曲/角色解析、冲突检查、审核权限和数据库写入

全进程只有一个 `alias.Service`：`internal/server/init_services.go` 先建好 identity resolver，再构造带 resolver 的实例，通过 `renderapp.Config.Aliases` 传入 `renderapp.New`。handler 的别名命令与角色解析、music controller 的歌曲解析用的都是这一个实例。每次已提交的批准或删除都会依次通知它的变更监听器：一个清理公开接口的 `hdb:pjsk:alias` 缓存，另一个重新加载已审核角色别名并替换卡面检索的角色昵称（默认昵称优先），所以新批准的角色别名不用重启就能用于卡面检索，删除后也会立即失效。不处理别名命令的节点（例如只读节点）会在每次 masterdata 缓存重置时重新加载。

### 12.3 目标定位规则

不同类型的目标按各自顺序解析：

1. 歌曲：歌曲 ID -> 曲名（精确匹配）-> 已审核别名（精确匹配）
2. 角色：角色 ID -> 角色名（精确匹配）-> 已审核别名（精确匹配）

如果命中多个目标，则要求调用方改用对应 ID。

### 12.4 审核与删除规则

当前别名审核采用“两阶段”模型：

1. 用户提交 `/music alias add` 或 `/chara alias add`
2. 每个别名单独写入 `pending_alias`
3. 管理员使用 `/待审核别名` 查看全部待审记录
4. 管理员使用 `/同意别名 ...` 或 `/拒绝别名 ...` 完成审核

当前规则还包括：

1. 查询只能读取正式 `alias` 表中的已审核别名
2. 提交时会拒绝与已有曲名或角色名重复的别名
3. 提交时会拒绝与已审核别名重复的别名
4. 提交时会拒绝与待审核别名重复的别名
5. 删除命令只允许删除正式 `alias` 表中的已审核别名
6. 删除命令当前支持歌曲别名与角色别名，且仅审核管理员可用
7. 审核管理员身份通过 `(platform, user_id) -> haruki_user_id -> alias_admins` 校验
8. 批量拒绝会先校验全部审核 ID，再在同一事务内写入拒绝记录并删除待审记录
9. `/back` 仅允许 `moderation.admin_qq_ids` 中的 QQ 使用；全局封禁同时覆盖用户命令、Bot 登录、Bot 会话校验和 Bot 请求

## 13. 绑定可见性（隐私设置）

每个绑定账号对其他人的每种暴露方式各有一个开关（`user_bindings` 的 `uid_visible`、`sk_visible`、`profile_visible`、`arrest_visible`，迁移见 `database-schemas.cn.md` 6.4）。抓包数据和烤森数据另有 `suite_visible`、`mysekai_visible`，它们连本人的查询也会挡住，不属于 `/隐藏全部`。

| 功能 | Path | Mode | 指令（含别名） |
|------|------|------|------|
| 隐藏/显示游戏 UID | `profile/visibility/hide`、`profile/visibility/show` | `profile-hide-id`、`profile-show-id` | `/隐藏id` `/隐藏ID` `/隐藏uid` `/pjsk隐藏id` `/pjsk hide id`；`/显示id` `/展示id` `/显示uid` `/pjsk显示id` `/pjsk展示id` `/pjsk show id` |
| 隐藏/显示活动排名 | `profile/sk/hide`、`profile/sk/show` | `profile-hide-sk`、`profile-show-sk` | `/隐藏sk` `/pjsk隐藏sk` `/pjsk hide sk`；`/显示sk` `/展示sk` `/pjsk显示sk` `/pjsk展示sk` `/pjsk show sk`（`sk` 也可写 `SK`） |
| 隐藏/显示个人信息 | `profile/info/hide`、`profile/info/show` | `profile-hide-info`、`profile-show-info` | `/隐藏个人信息` `/pjsk隐藏个人信息` `/pjsk hide profile`；`/显示个人信息` `/展示个人信息` `/pjsk显示个人信息` `/pjsk展示个人信息` `/pjsk show profile` |
| 隐藏/显示逮捕信息 | `profile/arrest/hide`、`profile/arrest/show` | `profile-hide-arrest`、`profile-show-arrest` | `/隐藏逮捕` `/pjsk隐藏逮捕` `/pjsk hide arrest`；`/显示逮捕` `/展示逮捕` `/pjsk显示逮捕` `/pjsk展示逮捕` `/pjsk show arrest` |
| 一次隐藏/显示以上四项 | `profile/visibility/hide-all`、`profile/visibility/show-all` | `profile-hide-all`、`profile-show-all` | `/隐藏全部` `/pjsk隐藏全部` `/pjsk hide all`；`/显示全部` `/展示全部` `/pjsk显示全部` `/pjsk展示全部` `/pjsk show all` |
| 查看全部可见性设置 | `profile/visibility/status` | `profile-visibility` | `/隐私设置` `/可见性设置` `/pjsk隐私设置` `/pjsk privacy` |

所有指令都可加 `u序号` 选择自己的绑定，也可加区服前缀（`/jp隐藏sk`）。修改类指令的回复先写改了什么，再列出全部六项设置。

执行时的检查点：

| 暴露方式 | 检查位置 | 隐藏时 |
|------|------|------|
| 游戏 UID | `ResolvedGameTarget.UIDVisible` → 个人信息卡片和其他图片的 `IsHideUID`、`AccountLabel`、`/逮捕`、`/注册时间`、`/抓包状态` 等的 UID 打码 | 打码，不拒绝 |
| 活动排名 | `resolveTrackerTargetUser`（`/sk @群友` 等查榜指令） | 别人查询时回复“该用户已隐藏活动排名” |
| 个人信息 | `targetResolver.gameTarget(..., accountdata.ExposureProfile)`：个人信息、自定义个人信息、组卡、烤森和其他用抓包数据生成的 @群友 查询 | “该用户已隐藏个人信息” |
| 逮捕信息 | `targetResolver.gameTarget(..., accountdata.ExposureArrest)`（`/逮捕 @群友`） | “该用户已隐藏逮捕信息” |

本人的查询不受这四项影响（UID 仍按设置打码）。

## 14. 相关文档

- [架构说明](architecture.cn.md)
- [公开 Bot v2 API](public-bot-v2-api.cn.md)
- [数据库 Schema](database-schemas.cn.md)

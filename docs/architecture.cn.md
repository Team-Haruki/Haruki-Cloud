# Haruki-Cloud 项目架构文档

> 最后更新：2026-12-17（v2.1）
>
> 2026-09-14 补充（Phase-2 存储抽象）：
> 1. 新增 `internal/storage`（`Store` 接口：`Get/Put/Stat/Delete/List/ListDir`，`fs` 与 `s3` 两个后端，
>    五个固定槽位 `assets` / `user_upload` / `static` / `cache` / `image_cache`）与
>    `internal/core/urlhost`（按 Drawing 节点选择公开 image-cache / assets 主机）。
> 2. 渲染缓存索引迁往 PostgreSQL（`image_cache_entries` + `render_cache_index`）；Drawing 以
>    ArtifactRef 回传已上传的对象，Cloud 只输出 URL。旧的 `internal/cache/drawingcache`（SQLite +
>    `/cache` API）、Cloud 侧渲染缓存写入与谱面静态缓存已在门控删除任务（T16）中移除，见
>    `docs/storage-migration.cn.md`。
> 3. 新增图片缓存 GC（`image_cache.gc_*`，默认关闭、开启后默认 dry-run）与 `/ic/*` 301 开关
>    （`image_cache.legacy_redirect.enabled`）。
>
> 2026-08-26 补充：
> 1. Go 升级至 1.27；`bytedance/sonic` 已移除，JSON 统一走 `internal/jsonutil`
>    （`encoding/json/v2` 引擎 + v1 兼容语义）。
> 2. Bot 自助注册链路（`/bot/send-mail`、`/bot/register`、SMTP、Turnstile）已
>    移除；Bot 账号由运维通过 `scripts/provision_bot` 手动开通，公开端点仅剩
>    登录/注销。统计上报移至 `/internal/bot/statistics/record/:botID`（内部鉴权）。
> 3. `BotCommandRequest` 新增可选字段 `event_time`/`event_id`（事件时间去重）与
>    `timestamp`/`nonce`（Noise 通道重放保护，默认强制校验；仅
>    `haruki_bot.allow_requests_without_nonce=true` 时放宽）。
> 4. `internal/` 新增 `cache/drawingcache`（绘图缓存，已于 2026-09 Phase-2 T16 删除）、`cluster`（节点只读模式）、
>    `jsonutil`、`observability/commandtrace`、`core/upstream`；`internal/pjsk/`
>    新增 `filteralias`、`subscription`；render 新增 `costume`、`inventory` 模块。
>
> 2026-04-18 补充：
> 1. `internal/pjsk/handler/sekai/` 子包已扁平化至 `internal/pjsk/handler/`；所有 `bridge_*.go` 分发文件已删除，执行逻辑合并进各命令文件。
> 2. `internal/pjsk/onebot11/` 已上移至 `internal/onebot11/`（通用工具包，不专属 pjsk）。
> 3. 新增统一命令注册表（现为 `internal/commandregistry/`：`registry.go` + `bot_route.go`）。
> 4. `internal/pjsk/parser/global_resolver.go` 已删除。
>
> 2026-04-09 补充：
> 1. `api/legacy/pjsk/` 已从仓库与运行时移除。
> 2. PJSK Bot 主协议已经收口到 `POST /api/v2/bot/:botId/pjsk/<path>`。
> 3. `internal/pjsk/render/deck/deck_cgo/` 历史目录已从仓库移除，deck recommend 运行时仅保留 HTTP 外部服务。
> 4. `internal/pjsk/render/snapshot/` 已由 `render/userdata/` 重命名，快照来源统一走 Toolbox（生产不回落本地）。

---

## 1. 项目概览

**Haruki-Cloud** 是 HarukiBot 生态的核心后端服务，负责：

- 为 Bot 提供 **指令解析 → 执行 → 返回 OneBot11 消息** 的完整链路
- 管理 Project SEKAI（プロジェクトセカイ）和 CHUNITHM 两个音游的查询数据
- 提供 Bot 注册/鉴权/会话管理

**技术栈：**

| 组件 | 技术 |
|------|------|
| HTTP 框架 | Fiber v3 |
| ORM | Ent (entgo.io) |
| 数据库 | PostgreSQL / MySQL / SQLite |
| 缓存 | Redis |
| 认证 | JWT (golang-jwt/v5) + Noise NK（AuthV3，无共享密钥） |
| JSON | `encoding/json/v2`（经 `internal/jsonutil` 统一封装，保持 v1 兼容语义） |
| Go 版本 | 1.27 |

---

## 2. 目录结构总览

```
Haruki-Cloud/
├── main.go                       # ── 进程入口：默认 API 角色；`haruki-server events`（或 HARUKI_ROLE=events）启动 events 角色；`haruki-server migrate` 只做迁移后退出 ──
│
├── cmd/                          # ── 一次性 CLI 工具 ──
│   ├── trust-signer/             #   离线 Ed25519 签名工具（keyset / manifest / release）
│   ├── asset-index/              #   资源清单引导 / 手动发布（需先暂停该区服的更新任务）
│   ├── image-cache-reconcile/    #   渲染缓存索引与对象核对（--repair 只移除索引引用）
│   ├── importer/main.go          #   旧数据迁移工具（历史数据导入）
│   └── extractor/main.go         #   Schema 提取工具
│
├── api/                          # ── API 层（路由 + Handler） ──
│   ├── helper.go                 #   通用响应构建、InternalAuth（内部 API 鉴权）、WithCacheOptions
│   ├── struct.go                 #   通用结构体、错误常量
│   ├── bot_session_middleware.go  #   BotSessionVerifier（JWT+Redis 会话校验）
│   ├── groupguard/               #   群组管理端点
│   ├── public/                   #   公开端点（无鉴权）
│   │   ├── pjsk/                 #     PJSK 别名查询 → /api/v2/public/pjsk/alias/*
│   │   └── chunithm/             #     CHUNITHM 别名 + 曲目查询 → /api/v2/public/chunithm/*
│   └── bot/                      #   Bot 专属端点
│       ├── auth/                 #     Bot 注册/登录/会话验证/统计
│       └── pjsk/                 #     Bot 指令端点（由 handler registry 动态注册）→ /api/v2/bot/:botId/pjsk/*
│
├── internal/                     # ── 内部业务逻辑（不对外暴露） ──
│   ├── archtest/                 #   分层守护测试（go list 导入图、import 别名、handler 装配、选举位置、config.Cfg 读取位置、context 根，见 §2.1）
│   ├── bot/apps/                 #   机器人应用核对（bot_app 表）：QQ 官方机器人 off / log-only / enforce，Discord 和 Telegram 始终强制
│   ├── bot/election/             #   Bot 多实例响应选举与请求守卫（Redis 脚本、key、roster、共享结果编码；双跑期间冻结的契约见 ContractParts）
│   ├── cluster/                  #   只读写保护（EnsureWritable）；node.read_only 只在 internal/server 读取后注入
│   ├── commandregistry/          #   统一命令注册表（Registry 值：trie + bot route；PJSK 命令表见 pjsk/handler.Commands()）
│   ├── core/crypto/              #   Noise NK 协议加密工具（含多 key 密钥环）
│   ├── core/urlhost/             #   按节点选择公开主机（image_cache.hosts / assets_base_urls）
│   ├── core/trustsign/           #   Ed25519 分离载荷签名契约（keyset / manifest / release）
│   ├── core/upstream/            #   上游连接池 / Transport；WithConnTrace / ConnTrace.NeverProcessed 判断目标是否收到请求（deck、Drawing 的重发依据）
│   ├── core/upstreamerr/         #   上游错误分类（跨仓库错误约定 + 契约测试）
│   ├── i18n/                     #   全部用户文案：locales/<语言>/*.toml 目录 + help/*.md 帮助文档（见 docs/i18n.md）
│   ├── identity/                 #   平台用户身份解析
│   ├── jsonutil/                 #   JSON 门面（json/v2 引擎 + v1 兼容语义）
│   ├── middleware/secure/        #   安全中间件
│   ├── observability/commandtrace/ # 命令执行追踪
│   ├── realtime/                 #   实时事件网关（SSE 推送、事件入库、重投、过期流关闭、GC；见 §5.7）
│   ├── onebot11/                 #   OneBot11 协议工具（消息段、CQ 码、错误）
│   ├── storage/                  #   文件读写抽象：Store 接口、fs / s3（Garage）后端、槽位配置
│   └── pjsk/                     #   PJSK 核心子系统
│       ├── accountdata/          #     账号绑定与 Profile 服务
│       ├── alias/                #     别名系统
│       ├── chartstyle/           #     谱面风格工具
│       ├── displaytime/          #     时间展示工具
│       ├── drawing/              #     Drawing API 客户端、C13 指令头、ArtifactRef、渲染缓存
│       ├── eventutil/            #     活动时间窗；SelectCurrentOrNext 是默认活动选择（deck 用排名开放窗口，sk 用到 closedAt 的窗口）
│       ├── filteralias/          #     属性/筛选关键词别名表；NormalizeUnit / IsUnit 是唯一的团体名规范化
│       ├── handler/              #     PJSK 命令表（Commands()）、端点归属、执行桥接
│       ├── meta/                 #     元数据工具
│       ├── parser/               #     指令解析与提取能力
│       ├── region/               #     区服类型定义；Parse 只接受 jp/en/tw/kr/cn；CutCommandPrefix 是唯一的 /<区服> 前缀解析；MasterdataRepoDir 是唯一的区服 -> masterdata 仓库目录映射
│       ├── requestbuilder/       #     请求构建器
│       ├── sekai/                #     上游 Sekai/Toolbox/Tracker HTTP 客户端（import 别名 sekaiapi；路径参数校验 path_params.go；ProfileCache 由 App.SekaiProfiles 持有）
│       ├── subscription/         #     订阅推送（MySekai 生日等）；旧 HMES 关闭通知经注入的 HMESClient（App.HMES）
│       └── render/               #     渲染与执行子系统
│
├── config/                       # ── 配置 ──
│   └── config.go                 #   YAML 配置加载，18 个顶级配置项
│
├── database/                     # ── 数据库层（Ent 自动生成） ──
│   ├── bot/                      #   Bot 用户、统计、Command Manifest
│   ├── censor/                   #   ⚠ 审核记录（API 层已删除，DB 表仍保留）
│   ├── chunithm/                 #   CHUNITHM 主库 + 曲目库
│   ├── pjsk/                     #   PJSK 别名、卡片、活动等
│   ├── sekai/                    #   Sekai 全量 Masterdata（511+ 文件）
│   └── users/                    #   通用用户表
│
├── ent/                          # ── Ent Schema 定义 ──
│   ├── bot/schema/               #   Bot 相关表定义
│   ├── censor/schema/            #   审核相关表定义
│   ├── chunithm/                 #   CHUNITHM 表定义
│   ├── pjsk/schema/              #   PJSK 表定义
│   ├── sekai/schema/             #   Sekai Masterdata 表定义
│   └── users/schema/             #   用户表定义
│
├── utils/                        # ── 工具库 ──
│   ├── redis/                    #   Redis 缓存管理
│   ├── imagecache/               #   图片缓存（image_cache 槽位、PG 索引、GC）
│   ├── logger/                   #   日志
│   ├── censor/                   #   内容审核客户端（百度文本；腾讯 IMS 图片审核按字节哈希缓存、fail closed）
│   └── usererror/                #   面向用户的错误类型
│
├── data/                         # ── 静态数据（结构定义等） ──
├── deploy/                       # ── 部署相关文件 ──
├── scripts/                      # ── 运维脚本（provision_bot 等） ──
├── version/                      # ── 版本信息 ──
│
├── docs/                         # ── 文档 ──
├── integration/                  # ── 集成测试 ──
│
├── go.mod / go.sum               #   Go 模块定义
└── haruki-cloud.example.yaml     #   配置文件模板
```

### 2.1 分层规则

`internal/archtest` 的 `TestLayerImportRules` 在 `go test ./...` 中运行：用 `go list -json ./...` 读取模块内全部包的导入图（含 `_test.go` 的导入），违反以下规则即失败。路径按模块内相对路径匹配，规则对该目录及其全部子包生效。

| 规则 | 禁止的导入 |
|------|-----------|
| `internal/**` 不依赖传输层 | `api/**` |
| `internal/pjsk/render/**` 不依赖上层 | `internal/pjsk/handler/**`、`api/**`、`internal/server/**` |
| `internal/pjsk/handler/**`、`internal/pjsk/requestbuilder/**` 经注入的服务与 `render/provider` 读数据，不直接用生成的数据库客户端 | `database/**` |
| `internal/pjsk/requestbuilder/**` 只接收显式依赖（`provider.RegionSet`、具体的控制器与服务），不依赖 render 组合根 | `internal/pjsk/render/app` |
| `api/**` 只接收注入的依赖（`BotRouteDeps` 等），不依赖 render 组合根 | `internal/pjsk/render/app` |
| 生成的 `database/**` 不依赖 PJSK 领域 | `internal/pjsk/**` |
| `internal/core/**` 是通用基础层 | `internal/pjsk/**`、`api/**` |

例外只能写进测试里的 `allowedEdges`，每条注明原因，并区分 prod（非测试文件）与 test（测试文件）。当前例外：

- `internal/server` → `api/**`（prod 与 test）：进程启动包负责挂载 api 路由组并注入依赖，是唯一位于 api 之上的 internal 包。
- `internal/pjsk/handler`、`internal/pjsk/requestbuilder` → `database/sekai/**`（仅 test）：测试用 `enttest` 建内存主数据库，作为 DB provider 的数据源。
- `internal/pjsk/handler`、`internal/pjsk/requestbuilder` → `database/pjsk/enttest`（仅 test）：测试建内存 pjsk 库，供绑定服务、用户设置与别名服务使用。
- `internal/pjsk/handler` → `database/users/enttest`（仅 test）：测试建内存 users 库，供身份解析与封禁服务使用。
- `api/bot/pjsk` → `internal/pjsk/render/app`（仅 test）：路由测试构造 `App` 字面量，并按 `internal/server` 的方式转成 `BotRouteDeps`。

`internal/pjsk/handler` 与 `internal/pjsk/requestbuilder` 的非测试代码不 import 任何 `database/*` 包。

不再被任何导入使用的例外也会让测试失败，需要同步删除。`ent/` schema 与 `database/` 不得 import 应用包的更严格约束由 `ent/persistence_layering_test.go` 检查。

同包的 `TestPinnedImportAliases` 用 `go/parser` 解析模块内全部手写 `.go` 文件（跳过生成文件）的 import，`internal/pjsk/sekai` 只要不是以 `sekaiapi` 别名导入（含不写别名）即失败。

同包的 `config_test.go` 把进程级配置限制在启动边缘：文件对 `haruki-cloud/config` 的导入名上的 `<name>.Cfg` 选择器只能出现在 `internal/server/**`、`config/**`、`cmd/**` 下（生产与测试文件一致，无例外名单）。其余代码通过构造参数、选项结构体或路由配置接收配置值：内部 API 鉴权是 `internal/server` 构建一次的 `api.InternalAuth`；Bot 会话 / 凭据签名密钥与 AuthV3 会话 TTL 经 `BotAuthOptions` / `BotRouteOptions` 传入（会话校验走 `api.BotSessionVerifier`）；`backend.api_cache_ttl` 作为公开路由缓存配置的 `FallbackTTL` 传入。

同包的 `election_test.go` 把 Bot 响应选举留在 `internal/bot/election`：`api/**` 下（生产与测试文件）不得引用 go-redis 的 `NewScript`，也不得在包级变量里持有 `*redis.Script`；`api/bot/pjsk` 不得声明名字含 `election` 或 `requestguard`（不区分大小写）的结构体类型（接口可以）。

同包的 `context_roots_test.go` 守护 context 根：范围是 `api/**` 与 `internal/**` 下的非测试手写文件（不含负责进程启动与关闭的 `internal/server/**` 和 `internal/archtest/**`）。`context.TODO` 一律失败；`context.Background`（调用或作为函数值）只在以下情况放行：结构性的 nil 归一化（在条件含 `<expr> == nil` 比较的 `if` 体内写 `x = context.Background()` 或 `return context.Background()`，或者唯一返回值为 `context.Context` 的函数最后一条顶层语句 `return context.Background()`）；位于允许名单里的测试辅助包（`internal/storage/storagetest`、`internal/testutil`）；或者 (文件, 函数) 在 `contextRootAllowlist` 中，带原因与精确次数。名单条目分为：生命周期根（进程级组件或其 `Close`）、共享工作（服务多个请求的 singleflight / 批量工作：素材探测、3D 预览抓取与注册表、组卡引擎就绪、SK 预测刷新、DB 批量索引）、选举与请求守卫清理、无 ctx 参数的接口适配（`PjskDeckRecommender.Recommend`、`provider.MySekai.LoadList` / `LoadMapByID`、`accountdata.FastVerificationProvider`）以及 realtime 旧版转发。次数不符、条目失效或扫描为空都会失败，匹配规则由内联源码样例固定。请求路径一律传递调用方的 ctx；属于单个请求但需脱离取消的工作用 `context.WithoutCancel(ctx)` 加自身超时。

同包的 `wiring_test.go` 守护 handler 装配：`internal/pjsk/handler` 与 `internal/pjsk/requestbuilder` 的非测试手写文件中，只有允许名单里的 `handler/wire.go` 可以 import `internal/pjsk/render/app`（名单条目不再 import 或一个文件都没扫到也会失败）；在 `wire.go` 内，`renderapp` 限定的标识符只能出现在 `NewRuntime` 的参数列表与函数体的局部表达式里，不能出现在结构体字段、函数返回值、函数字面量签名、包级声明或其他函数中。

---

## 3. 配置系统

配置通过 `haruki-cloud.yaml` 加载，顶级结构如下：

```yaml
profile: "dev"             # 部署环境: production / beta / temp / dev
                           # 影响 log_level / api_cache_ttl 默认值、recover stack trace 可见性
                           # production 强制关闭 allow_insecure_internal_api
                           # 可通过 HARUKI_PROFILE 环境变量覆盖；值非法时启动失败
                           # 加载顺序：YAML → 确定 profile（HARUKI_PROFILE 优先）→ 填 profile 默认值
                           #   → 其余 env 覆盖 → 最后执行 production 强制项

node:                      # 集群节点身份
  name: ""
  role: ""
  read_only: false         # true 时拒绝修改用户数据；只由 internal/server 读取后注入各服务（cluster.EnsureWritable 判定）

backend:                   # 服务基础配置
  host: "0.0.0.0"
  port: 6666
  accept_authorization: "" # 内部 API 鉴权令牌
  accept_user_agent: ""    # 内部 API User-Agent 过滤
  allow_insecure_internal_api: false # 仅 dev/beta 时可开启；production 下强制关闭（env 也无法重新打开）
  access_log_probes: false           # true 时成功的 /readyz 探测也写访问日志；失败的探测总会记录
  alias_api_cache_ttl: "12h"         # 公开别名查询缓存（高于约 6h 的爬取间隔）；审核通过/删除别名时立即清除对应 key
  alias_api_not_found_cache_ttl: "10m" # 公开别名查询 404 的缓存时间；负值不缓存；超过 10m 按 10m 计
  read_timeout: "30s"                # 主监听读完整个请求的上限；不写或 "0s" = 默认 30s，负值不限（时长须写成带单位的字符串，裸整数无法解析）
  write_timeout: "120s"              # 写响应的上限（handler 返回后才开始计时，长渲染不受影响）；不写或 "0s" = 默认 120s；events.embedded=true 时不设（SSE 长连接）
  idle_timeout: "180s"               # keep-alive 空闲上限；不写或 "0s" = 默认 180s（高于 Caddy 上游 2m 空闲超时）

redis:                     # Redis 连接；连接池统计见诊断监听 /debug/vars 的 redis_pools
  addr: "localhost:6379"

pjsk:                      # PJSK 数据库
  db_url: "..."
  pool: {}                 # 连接池（每个 ent 客户端和 sekai 原生池都有）：max_open / max_idle（缺省等于 max_open）/ conn_max_lifetime 30m / conn_max_idle_time 5m；默认 max_open：pjsk 10、users 8、bot 10、censor 4、chunithm 各 4、sekai 16（另有每区服 provider_pool 3）。五区服时单进程最多 79 个连接（含 image_cache 索引池 8，由 `pjsk_render.image_cache.pg_max_open` 设定，其余参数同样取上述缺省值，统计项名为 `image_cache`），远低于与 tracker 共用的 PG max_connections 200；统计见诊断监听 /debug/vars 的 db_pools
pjsk_render:               # 渲染引擎配置
  drawing:
    base_url: ""           # Drawing API 地址
    timeout: 30
  asset_dirs: {}           # 公开素材主机 assets_base_urls（必填）；primary 已弃用（E1）
  storage: {}              # 五个存储槽位（fs / s3），缺省时从旧目录派生
  asset_probe: {}          # 无本地素材根时按 assets 槽位选路径（startapp/ondemand、大小写）；positive_ttl 6h / listing_ttl 30m / negative_ttl 5m / timeout 3s；warm_prefixes 为空时默认预热各区服 startapp/thumbnail/chara、startapp/home/banner、ondemand/event（["none"] 关闭），并每 warm_interval（默认 listing_ttl 的 3/4）刷新；单请求探测上限 request_budget 5s / request_max_store_calls 128 / request_concurrency 8，超限回退首个候选路径
  image_cache: {}          # pg_url、hosts、render_index.*、gc_*、legacy_redirect
  drawing_artifact: {}     # Artifact 模式放量白名单
  local_masterdata: {}     # legacy/dev 本地 Masterdata fallback；生产默认关闭。所有 master 读取（含库存道具表、自定义名片资源、MySekai 大门皮肤/自定义谱面标签、JP musicCategories）都先走 DB，只有开启 enabled+allow_fallback（或 allow_leaks）且某张表为空/不可用时才读本地 JSON
  masterdata_registry: {}  # url / poll_interval / settle_delays：轮询 master registry 的 /v1/master/{region}/current，contentHash（缺省时 ETag）变化时立即重置该区服 DB provider 缓存，并在 settle_delays（默认 5m、15m）后再重置以等待 DB ingest 落库；每轮同时读取 sekai 库 master_ingest_version，ingest hash 变化即重置，hash 未变的重置会被跳过；url 为空时依次取 deck_recommend.registry_url、music_meta.base_url（source=registry）
  sk_forecast: {}          # local_base_url（本地预测服务，留空不用）/ proxy_url（只用于第三方来源）/ cache_path
                           # 33Kit 的榜线和 5v5 胜率分别用 thirty_three_kit_url 和 thirty_three_kit_cheerful_url 指定完整 URL
                           # 其他来源用 moesekai_base_url、snowy_legacy_base_url、sekarun_base_url，所有来源地址留空时均使用内置默认值
  mysekai_fixture_friendcodes: {} # MySekai 家具卡片上的第三方好友码来源（归 MySekai Controller 所有，无包级状态）：disabled / url / label / ttl（默认 3h）/ failure_ttl（默认 5m：抓取失败后在此期间不再重试，继续用上次成功的索引）/ timeout（默认 10s）

sekai:                     # Sekai Masterdata 数据库
  db_url: "..."
  pool: {}                 # 主 ent 客户端（默认 16）；provider_pool 为每区服 render provider 原始行存储的原生池，MySekai master 表也经它读取
  remote_sync: {}          # 可选：从远程维护的 PostgreSQL masterdata DB 定期同步到本地库（pg_dump + 单事务 pg_restore）；后台每次同步成功后重置 render 全部区服的 masterdata 缓存并后台重新加载索引，失败时保留缓存

chunithm:                  # CHUNITHM（两个独立数据库）
  music_db_url: "..."
  binding_db_url: "..."

haruki_bot:                # Bot 管理数据库 + Bot 通道配置
  db_url: "..."
  credential_sign_token: ""  # JWT 签名密钥（登录凭据）
  session_sign_token: ""     # JWT 签名密钥（会话令牌）
  internal_api_token: ""     # 内部 API 回退令牌
  auth_v3_session_ttl: "1h"  # AuthV3 session 有效期，限定 [1m, 30d]
  noise_private_key: ""      # Noise NK 服务端私钥（legacy 单 key，key_id 为 default，必配其一）
  noise_keys: []             # 轮换用附加 key：[{key_id, private_key}]，全部可解密
  manifest_signing_key: ""   # 在线 Ed25519 seed（hex），签 command manifest；由 keyset 授权
  manifest_signing_key_id: ""
  trust_keyset_path: ""      # 离线签名的 keyset 文件，原样服务于 GET /api/v3/trust/keyset
  response_election_window: 0 # 多 bot 响应选举窗口
  response_election_roster: false
  qqbot_app_check_mode: ""   # QQ 官方机器人的 AppID 核对：off | log-only | enforce；空 = log-only
  qqbot_app_check_log_only_bots: [] # enforce 时仍只记日志的 bot_id
  allow_requests_without_nonce: false # 默认强制 timestamp/nonce；true 仅作应急回退
  request_nonce_window: 0

users_db:                  # 通用用户数据库（身份、绑定与全局封禁）
  db_url: "..."

moderation:                # 高权限全局管理命令
  admin_qq_ids: []         # 可执行 /back 的 QQ 白名单；空列表默认拒绝全部

censor:                    # 内容审核（百度/腾讯凭据 + censor DB）；只有未配置腾讯 secret_id/secret_key 时才不做图片审核（背景直接保存）
  censor_db_url: "..."     # 图片审核结果按送审字节的 SHA-256 缓存在 image_mod_verdict（7 天）；IMS 出错/超时时拒绝上传（fail closed）。配置了腾讯凭据但 censor DB 未配置/连不上/建表失败时，启动记 censor_unavailable 错误，所有背景上传以 profile.bg.moderation_unavailable 拒绝（不计违规、不保存）

toolbox:                   # Toolbox 外部服务
  base_url: ""
  timeout: "5s"            # 单次请求（含响应体）超时，0 为默认 5s（HARUKI_TOOLBOX_TIMEOUT）；retry 同 sekai_api.retry

hmes:                      # public_base_url：下发给 Client 的 SSE 基址（经 renderapp.Config.HMES 注入）；internal_base_url / internal_token：仍在使用，并行期向旧网关发送关闭通知，旧网关下线后留空
  public_base_url: ""

events:                    # 实时事件角色（SSE 网关）；字段说明见 haruki-cloud.example.yaml
  embedded: false          # true 时把路由挂到主应用（开发、集成测试、应急）
  port: 7911
  internal_base_url: ""    # API 角色关闭流时调用的 events 角色地址
  ingest_token_sha256: ""  # Toolbox 投递令牌的 SHA-256（专用令牌，不复用共享内部令牌）

sekai_api:                 # 上游 Sekai API 客户端
  base_url: ""
  backup_base_url: ""      # 备用入口节点（HARUKI_SEKAI_API_BACKUP_BASE_URL），只在未配置 targets 时生效：目标为 base_url 加这个备用目标
  targets: []              # name / base_url / concurrency / backup；backup: true 为备用目标，故障转移规则见下文“Sekai API 入口故障转移”
  retry: {}                # 重试策略（toolbox / tracker 同结构）：默认 max_retries 4、wait 1s、max_wait 2s、不设 budget、mode transient（即 3.7.18 及之前的行为）；任何 5xx 与传输错误（含客户端超时）都会重试，调用方取消不重试，SekaiAPI 明确回答游戏维护中的 503（`Server under maintenance`）也不重试，其他 503 照常重试；本次重试可能抽到的最长退避（`min(max_wait, wait × 2^(n-1))`，n 为刚失败的第几次尝试；resty 在其上半区间带 jitter 取值）会越过调用方期限时不再重试，直接返回上游的答复；budget 为正时，下一次尝试可能晚于首个请求开始后 budget 才发出就不再重试；max_retries 为负关闭；mode: connect（可选，env HARUKI_*_RETRY_MODE）只重试未能连上上游的失败（拨号失败、连接被拒、未知主机、收到响应前连接被重置或 EOF）以及首次请求的 502/504（只重试一次），503（维护）、其他 5xx 与连接建立后的超时都不重试；未知 mode 启动失败
  profile_cache:           # 公开 profile 进程内缓存（TTL 为 backend.api_cache_ttl，<= 0 整体关闭）；0 取默认，时长取负值关闭对应功能（max_entries <= 0 例外：仍取默认 4096）
    max_entries: 4096      # LRU 容量（失败条目也计入）（HARUKI_SEKAI_API_PROFILE_CACHE_MAX_ENTRIES）
    not_found_ttl: "30m"   # 缓存 404（玩家不存在）（HARUKI_SEKAI_API_PROFILE_CACHE_NOT_FOUND_TTL）
    failure_ttl: "2m"      # 缓存传输失败 / 超时 / 5xx（含 503 维护），不超过 api_cache_ttl（HARUKI_SEKAI_API_PROFILE_CACHE_FAILURE_TTL）
    soft_deadline: "1.5s"  # 有快照兜底的调用方最多等待这么久（HARUKI_SEKAI_API_PROFILE_CACHE_SOFT_DEADLINE）

tracker:                   # SK Tracker 客户端
  base_url: ""

diagnostics:               # 可选的运维诊断监听（独立于公网 Fiber 服务的 net/http 明文端口）
  listen_addr: ""          # 例如 "127.0.0.1:6060"；空则关闭。提供 /debug/pprof/*、/debug/vars、/debug/runtime（堆、next GC、GOMEMLIMIT、GOGC、GC CPU 占比、goroutine 数）
  allow_non_loopback: false # 无鉴权；非 loopback 地址会被拒绝启动（记 ERROR，主服务照常运行），除非显式置 true
```

`diagnostics` 的环境变量为 `HARUKI_DIAGNOSTICS_LISTEN_ADDR` / `HARUKI_DIAGNOSTICS_ALLOW_NON_LOOPBACK`。生产上在 `cloud.env` 里设 `HARUKI_DIAGNOSTICS_LISTEN_ADDR=127.0.0.1:6060`，然后 `docker exec haruki-cloud-v3 wget -qO- http://127.0.0.1:6060/debug/runtime`，或经 SSH 隧道用 `go tool pprof http://127.0.0.1:6060/debug/pprof/profile`。诊断监听随主服务一起优雅关闭。仓库内 `docker-compose.yml` 默认即为 `127.0.0.1:6060`（推荐的生产设置，设为空字符串可关闭）；`/debug/vars` 另含 `db_pools`（各连接池的 open / in_use / idle / wait_count / max_idle_closed 等）、`access_log_probes_suppressed`、`image_cache_gc`（图片缓存 GC 的累计回收计数与字节）、`drawing_backup`（发往 Drawing 备用节点的尝试、其中的故障转移与不缓存次数）、`log_writers` 与 `redis_pools`（共享 Redis 客户端 `main` 的 go-redis 连接池：`pool_size` / `total_conns` / `idle_conns` / `stale_conns` / `pending_requests` 与累计的 `hits` / `misses` / `timeouts` / `unusable` / `wait_count` / `wait_duration_ms`）与 `command_log_retention`（command_logs 保留期任务的运行次数与删除行数）。

**异步日志写出。** 主日志、指令日志与单独文件的访问日志各经一个有界队列（`utils/logger.AsyncWriter`，容量 4096）写出，请求 goroutine 不做终端/文件 I/O。写出 goroutine 把队列里已经排着的记录按原顺序合成一次写（最多 64 条、64 KiB；单条超过 64 KiB 单独写），不为凑批等待，所以空闲时每条记录仍立即写出；一次写失败按一次 `write_errors` 计。队列满时同步写到 stderr（溢出，不丢记录）。关闭时先排空队列再返回（有 5 秒上限）。`/debug/vars` 的 `log_writers` 按 `main` / `command` / `access` 给出 `queued` / `capacity`（当前队列深度）、`writes` / `records_written`（批量效果）、`overflowed`、`overflow_wait_ms`（写日志的请求在溢出写上累计阻塞的时间）、`dropped` 与 `write_errors`；出现丢弃、溢出或写失败时另由 stderr 的 `async_log_sink_health` 记录汇报这些计数及队列深度。

`docker-compose.yml` 还为 Cloud 容器设置 `sysctls: net.ipv4.tcp_slow_start_after_idle: "0"`：bridge 网络的容器有独立的 network namespace，不继承宿主机的该值；默认值 1 会让空闲超过一个 RTO 的长连接回到 10 个报文段的拥塞窗口，约 300 KB 的图片 PUT 或组卡 userdata 上传因此多耗约 5 个 RTT。修改需要重建容器。

仓库内 compose 模板不带任何默认密码：`POSTGRES_PASSWORD`、各库的 `{DB}_DB_PASSWORD` 与 `REDIS_PASSWORD` 都以 `${VAR:?}` 引用，`.env` 缺任何一项时 `docker compose` 直接报错；Redis 始终以 `--requirepass` 启动（经 `docker-entrypoint.sh` 降权到 redis 用户），健康检查用 `REDISCLI_AUTH`。Cloud 与 events 两个容器经 `env_file: .env` 透传未在 `environment:` 中列出的 `HARUKI_*` 设置，但 `environment:` 显式把 `POSTGRES_PASSWORD` 置空，postgres 超级用户密码不会进入应用容器（应用只拿各库自己的账号）。`docker-compose.override.yml` 会被自动合并，它把 5432 / 6379 只绑定到 `127.0.0.1`。`HARUKI_PJSK_RENDER_SK_FORECAST_LOCAL_BASE_URL` 不再带默认地址，留空即不使用本地 SK 预测服务。

---

## 4. 鉴权体系

项目中存在 **三套鉴权机制**，适用于不同场景：

### 4.1 InternalAuth — 内部服务间调用

```
适用路径：/internal/bot/*（以及未来其他内部服务路由）
检查项：
  - Authorization 头 == config.backend.accept_authorization
    - 若未配置 `backend.accept_authorization`，则回退到 `haruki_bot.internal_api_token`，并按 `Bearer <token>` 组装
  - User-Agent 头包含 config.backend.accept_user_agent
默认行为：
  - 当 Authorization 与 User-Agent 两种约束都未配置时，默认拒绝访问
  - 只有显式设置 `backend.allow_insecure_internal_api=true` 时，才允许“无内部鉴权”放行
实现：api/helper.go（`api.NewInternalAuth` 在启动时由 internal/server 按配置构建一次，
      `Middleware()` 挂到各内部路由组，`Authorization()` 供 Cloud 角色间调用）
```

### 4.2 Bot 会话鉴权 — Bot 客户端直调

会话校验规则只有一套（`api.BotSessionVerifier.VerifyToken`，签名密钥由 `BotRouteOptions.SessionSignToken` 注入）：JWT 签名有效且未过期、
JWT `bot_id` claim == URL `:botId`、Redis (`hdb:bot:session:<botId>`) 中 token 一致。
token 的携带方式按路由分两种：

```
POST /api/v2/bot/:botId/pjsk/*      （Noise 之内）
  token 位于请求体顶层字段 session_token，服务端在 Noise 解密后读取；
  拒绝响应同样经 Noise 加密返回（MsgPack 信封）。
  实现：api/bot/pjsk/session_payload.go

GET  /api/v2/bot/:botId/command/manifests （无请求体，不在 Noise 之内）
  请求头：
    - X-Haruki-Bot-Id            → Bot 数字 ID，必须 == URL :botId
    - X-Haruki-Bot-Session-Token → JWT 会话令牌
  实现：api/bot_session_middleware.go（BotSessionVerifier.Middleware）
```

Noise 通道内的回复由 `internal/middleware/secure` 加密；加密失败时（例如回复超过单条
Noise 消息的 65535 字节上限）丢弃 handler 写入的明文响应体及描述它的头，只返回带通用
状态文本的 500，明文回复不会落到加密通道上。

#### 机器人应用核对

**QQ 官方机器人。** 它的用户和群没有 QQ 号，只有 QID：`<64 位十六进制>_<AppID>`，由客户端上报。
会话校验只能证明 `bot_id`，所以 `platform=qqbot` 的指令请求还要核对（`verifyRegisteredApp`，
在会话与封禁校验之后、去重和选举之前）：

1. `self_id` 是 AppID，在 Bot 数据库的 `bot_app` 表里登记给当前 `bot_id`，并且已启用；
2. `platform_user_id` 是 QID，后缀等于 `self_id`；群聊的 `platform_group_id` 同样；
3. 指令里提到的其他用户（例如 @群友）也必须属于这个 AppID。核对通过的 AppID 以 `chatapp.Scope`
   随请求传递，`identity.Resolver` 和 `HarukiToolboxClient` 在用平台身份取数据之前调用
   `chatapp.CheckIdentity`。新增“用平台身份取数据”的入口时也必须调用它。指令执行使用分离的
   上下文，`runBotResponseElection` 会把 Scope 重新放进去。

`haruki_bot.qqbot_app_check_mode`：`off` 不核对；`log-only`（默认）只写日志
`official bot request failed the app check`（含 `bot_id`、AppID 和原因，不含用户和群，同一情况每小时一条），
请求照常执行；`enforce` 以 HTTP 200 回复“这个机器人还没有登记，请联系 Bot 管理员”。
切到 `enforce` 之前，先登记日志里出现的 AppID。个别机器人需要放宽时，把它的 `bot_id` 加进
`qqbot_app_check_log_only_bots`。登记表缓存 30 秒；读取失败时继续用上一次的结果，从未读到过时
`enforce` 会暂时拒绝请求。生日监听的推送渲染被拒绝时不回复，ack 不核对。

**Discord 和 Telegram。** 只有本服务自己运营的机器人。两个平台的用户 ID 对所有机器人都一样，而且是公开的，
从 ID 看不出是谁报上来的，所以规则更严，和 `qqbot_app_check_mode`、`qqbot_app_check_log_only_bots` 无关：

1. `platform` 必须正好是 `discord` 或 `telegram`；`self_id`（Discord 应用 ID、Telegram 机器人的用户 ID）
   必须在 `bot_app` 里登记给当前 `bot_id` 并启用，否则拒绝；
2. 用户 ID 和群 ID 必须是数字，Telegram 群 ID 可以是负数；
3. `chatapp.CheckIdentity` 只在核对通过的同平台请求里放行这两个平台的身份。没有 Scope 的后台任务、
   其他平台的请求都会被拒绝，并写一条警告日志。

登记表读取失败时，这两个平台最多沿用上一次的结果 5 分钟，之后拒绝请求，直到读取恢复。这样停用的应用不会一直有效。
登记这两个平台的应用之前，先打开 `toolbox.connections_enabled`：它们的用户只能用短码授权，回复会引导用户发送 `/关联`。

不同平台的号码可能相同，例如 Telegram 用户 ID 和 QQ 号。凡是按用户存取的键都要带上平台。

### 4.3 无鉴权 — 公开接口

```
适用路径：/api/v2/public/pjsk/alias/*,  /api/v2/public/chunithm/*,
          /api/v3/bot/:bot_id/auth, /api/v3/bot/:bot_id/logout
```

公开查询的 Redis 缓存（`api.WithCacheOptions` / `api.CacheQuery`）键为
`<namespace>:<路由模板小写>:query=<sha256|none>`，例如
`hdb:pjsk:alias:/api/v2/public/pjsk/alias/:alias_type/:alias_type_id:query=…`。
哈希只覆盖各路由显式列出、已校验并规范化的参数（`CacheOptions.KeyParams`，如
`alias_type`、`alias_type_id`、`alias`、`music_id`、`version`），请求中的其他
query 参数、路径大小写、末尾斜杠和数字前导零都不会产生新键。失效方用
`api.BuildCacheKey` 按同一路由模板重建键（PJSK 别名见
`api/public/pjsk/alias_cache.go`）。否定结果（`CacheableStatusError` 404、
`EmptyResult` 空列表）只按 `NotFoundTTL` 缓存，且不超过
`config.MaxAPINegativeCacheTTL`（10m）；未设置则不缓存。200 响应按路由的 `TTL`
缓存，未设置时用注入的 `FallbackTTL`（`backend.api_cache_ttl`）；两者都不为正时
不写缓存（绝不写入无过期的键）。CHUNITHM
`difficulty-info` 请求的版本不存在时返回最新版本，该结果按曲目 ID 缓存，
不按请求的版本字符串缓存。

---

## 5. API 端点完整列表

### 5.1 Bot 会话管理（公开，无鉴权）

| 方法 | 路径 | 说明 |
|------|------|------|
| POST | `/api/v3/bot/:bot_id/auth` | AuthV3 登录（Noise NK 通道，客户端只需预置服务端公钥 → 返回短期 session） |
| DELETE | `/api/v3/bot/:bot_id/logout` | 注销当前会话（携带 `X-Haruki-Bot-Session-Token`） |

本线 Cloud 没有明文或共享密钥的登录路径；旧的 `/api/v2/bot/:bot_id/auth`（共享 AES-256-GCM）
只存在于 2.11.x 旧 Cloud，双跑期结束后随旧 Cloud 一起下线。

AuthV3 契约（请求体 Noise NK Message 1，响应体 Message 2，payload 均为 MsgPack）：

| 方向 | 字段 | 说明 |
|------|------|------|
| 请求 | `bot_id`, `credential`, `timestamp` | 与 V2 相同；timestamp 窗口 ±300s |
| 请求 | `nonce` | 16 字节随机数的 hex（32 字符），按 bot_id + nonce 一次性消费；已消费的 nonce 保留 605s（2 倍窗口加 5s 余量：新鲜度按整秒判断且边界值也接受），时间戳偏向未来的请求在整个有效期内都无法重放 |
| 请求 | `method`, `path` | 必须等于实际 HTTP 方法与路径，防止密文搬到其他接口 |
| 请求 | `client_version`, `build_id` | 按构建许可策略判定，未放行或已撤销的构建会被拒绝登录（log-only 模式只记录）；已签发会话在中间件中复查撤销，见 [build-policy.cn.md](build-policy.cn.md) |
| 请求 | `build_proof` | 可选，32 字节。策略为该构建启用构建证明时核对，见 [build-policy.cn.md](build-policy.cn.md)“构建证明” |
| 请求 | `noise_key_id` | 握手所用服务端公钥 ID；为空不校验，非空必须与实际匹配 |
| 响应 | `session_token`, `expires_at`, `session_id` | session 有效期由 `auth_v3_session_ttl` 决定，默认 1h |
| 响应 | `echo_nonce`, `server_time`, `accepted_build_id` | 回显与服务端时间 |

服务端可配置多把 Noise 静态密钥（`noise_private_key` + `noise_keys`），每把有 key_id。
客户端可通过 `X-Haruki-Noise-Key-Id` 请求头提示所用公钥；缺省时服务端依次尝试全部密钥。
响应头 `X-Haruki-Noise-Key-Id` 回传实际匹配的 key_id。auth 限流为每个来源 IP 对每个 bot_id
每分钟 10 次（按 IP + bot_id 计数，其他地址的垃圾登录不会耗尽 bot 自己的配额）。bot 不存在、
credential 无效、credential 属于其他 bot、credential 不匹配一律返回同一条 400 `认证失败`，
不暴露 bot_id 是否存在；具体原因只记在安全事件的 `reason` 里。登录与注销的请求体上限为 64 KiB。
开启 `security.auth_ip_ban.enabled` 后（默认关闭），同一来源地址登录失败过多会被自动禁止登录（默认 10 分钟内 10 次封 6 小时），被封地址在
Noise 握手之前收到明文 429 和 `Retry-After`，见 [build-policy.cn.md](build-policy.cn.md)
“登录失败自动封禁”。

#### 信任密钥集与签名（trustsign）

| 方法 | 路径 | 说明 |
|------|------|------|
| GET | `/api/v3/trust/keyset` | 离线签名的信任密钥集，Cloud 原样转发 `haruki_bot.trust_keyset_path` 指向的文件 |

签名契约（`internal/core/trustsign`，与客户端共享）：只签原始字节、分离载荷、域分隔。

```
签名输入 = domain || 0x00 || payload
Envelope = { alg:"ed25519", domain, key_id, encoding:"json"|"msgpack",
             payload:<base64 原始字节>, signature:<base64> }
domain ∈ { "haruki-cloud/keyset/v1", "haruki-cloud/manifest/v1", "haruki-cloud/release/v1" }
```

客户端先用对应公钥验签 `payload` 原始字节，再按 `encoding` 解码。两级密钥：

1. **离线根密钥**（仅运维持有，`cmd/trust-signer keygen`）签发 keyset 文档
   （`trustsign.KeysetDocument`：version / issued_at / expires_at / noise_keys /
   manifest_signing_keys / release_signing_keys / endpoints / minimum_client_version）。
   客户端内置根公钥，校验签名、版本递增与有效期。
2. **在线 manifest 签名密钥**（`haruki_bot.manifest_signing_key` + `_id`）由 keyset 授权，
   Cloud 用它签 command manifest。配置后 manifest 响应的 `data` 变为上述 Envelope，
   `payload` 为 `ManifestResponse` 的 JSON 字节。
3. **发布密钥**（`release_signing_keys`，带 `not_after`）由 keyset 授权，签客户端构建
   策略（`haruki-cloud/release/v1`）。只有 Cloud 验它：配置了
   `build_policy_root_public_key` 时，用根公钥验 `trust_keyset_path` 的 keyset，再按信封
   `key_id` 选发布密钥；`key_id` 不在 keyset 里则回退到根直签。详见
   [build-policy.cn.md](build-policy.cn.md)。

> Bot 自助注册链路（send-mail / register / SMTP 验证码 / Turnstile）已移除；
> Bot 账号由运维通过 `scripts/provision_bot` 手动开通。

### 5.2 Bot 指令端点（Bot 会话鉴权）

当前 Bot 端点由 `internal/pjsk/handler` registry 动态派生，标准协议如下：

1. `GET /api/v2/bot/:botId/command/manifests`
2. `POST /api/v2/bot/:botId/pjsk/<path>`

其中：

1. Manifest 端点始终为 `GET + JSON`，会话走请求头 `X-Haruki-Bot-Id` /
   `X-Haruki-Bot-Session-Token`；配置了 manifest 签名密钥时 `data` 为签名 Envelope
   - 每一项除了触发前缀和路径，还有几个可选字段，旧客户端会忽略。只给 Discord 和 Telegram 的指令菜单用的三个字段
     同时出现：`menu_name`（Telegram 用的英文名，在清单内唯一，**不是**触发词，客户端收到后换成 `menu_command`）、
     `menu_command`（`command_prefixes` 里的一个，去掉斜杠就是 Discord 的指令名）、`menu_description`（取帮助文档的
     标题和第一句，最多 100 个字符）。名单在 `internal/pjsk/handler/command_menu.go`，没有列出的指令仍可以发文字使用
   - `private_reply` 为 true 表示回复只给发指令的人看（`/关联`、`/取消关联`）；平台在群里做不到时，由客户端请用户私聊
2. PJSK Bot 业务端点为 `POST`，请求体为 `Noise NK + MsgPack(BotCommandRequest)`
   （生产必配 Noise 密钥；未配置时仅测试用 JSON 明文）
3. 会话 token 在请求体顶层字段 `session_token` 里随密文传输，不再放请求头；
   `/pjsk` 下所有 POST（含 birthday-monitor 的 render / ack）都必须携带
4. `BotCommandRequest.enableParamEcho` 默认为 `false`：错误回复（参数错误、找不到、
   匹配到多个、用法提示等）只来自文案目录，且不回显用户输入（查询词、参数值、名称、
   别名、未注册的指令、从指令里解析出的数字）；还没有审核的别名原文在回复提交者时
   也只在开启回显时出现（只有别名审核管理员能收到的审核回复总是显示原文）。客户端只有显式传 `true` 时才回显。
   带回显的消息都有一条不回显的同名 `_no_echo` 消息（约定见 `docs/i18n.md`）。共享执行
   的结果同时带两种回复，由实际投递的 bot 按自己的设置选择
5. `BotCommandRequest.server` 非空时必须是 `region.Parse` 接受的区服（jp/en/tw/kr/cn），
   否则在请求边界直接返回 400（指令路由与生日监听路由相同）；字段原样参与去重与重放键
6. `BotCommandRequest` 另有五个可选字段：
   - `event_time` / `event_id`：平台事件时间戳（OneBot time）用于事件级去重——
     同一条消息被多个 bot 观测到时时间一致，已消费的响应选举保留 120s，可区分
     重复投递（同时间 → 拒绝）与用户重发（更新时间 → 新选举）；未带该字段的请求
     沿用旧的 3s 宽限
   - `timestamp` / `nonce`：Noise 通道的按次投递重放保护（窗口校验 + SET NX
     单次 nonce，nonce 保留 2 倍窗口加 5s 余量）；默认强制，仅 `haruki_bot.allow_requests_without_nonce=true` 时放宽
   - `render_region`：运行机器人的人希望在哪里出图（`cn` / `overseas` / `auto`），不认识的
     值当作 `auto`。它只是意愿，不参与去重；`pjsk_render.overseas` 没有启用时一律在国内出图。
     用到抓包数据的图，只有工具箱在**每次**读取的回答里都带
     `X-Haruki-Abroad-Render: allowed` 才会送到海外，否则这个请求之后的图都留在国内
     （`internal/pjsk/drawsite`）。玩家上传了背景的名片和 3D 服装图固定在国内。海外失败、
     超时由国内接手，国内失败不会改送海外。海外存储里的图从存入算起不到 3 天就删除，
     再次用到也不延长（`imagecache.AgeLimit`，按对象的修改时间列出，不依赖索引）；
     没有这项清理时海外链路不启用。直接发素材链接的回复（单张卡面、单个表情）在这样的请求里
     用 `overseas.assets_base_urls`，没配置就用国内的素材域名。封闭平台的图在国内画时，
     Drawing 只返回图片、不存，由 Cloud 存进 `overseas.china_store`（单独的库和桶，同样不到
     3 天删除）；这个库不可用时这些图发不出去，不会改存进普通图床
7. 生日监听的三个路由（`mysekai/birthday-monitor` 订阅/取消、`/render`、`/ack`）不走
   指令注册表，由各自的 handler 补齐与注册表指令相同的守卫：
   - 重放保护：订阅/取消与普通指令一致（`replayGuard.allow`，受
     `allow_requests_without_nonce` 控制）；render / ack 由 Client 推送时发出，目前不带
     `timestamp`/`nonce`，只在带了时校验（`allowIfPresent`）。被拒的请求与去重一样返回空 OK
   - 用户封禁：订阅/取消按 MySekai 功能检查（`Runtime.RequesterBanReply`，与
     `execute_prelude.go` 共用），帮助不受限；render 对被封禁用户返回空消息（不推送、不确认，
     事件重投后作废）；ack 不检查
   - 国服烤森策略：订阅时按解析出的账号区服套用 `pjsk.allow_cn_mysekai`
     （由 internal/server 读取后注入 `renderapp.Config.AllowCNMySekai`，
     `Runtime.MySekaiRegionAllowed` / `MySekaiRegionPolicy` 只读 App 配置），未放行的国服账号不建订阅，回复与其他烤森指令共用
     三次提醒（`Runtime.RejectCNMySekaiReply`）；render 遇到未放行的国服事件返回空消息；
     取消与 ack 不受限，旧的国服订阅仍可取消
   - 结果归类：订阅/取消失败时与注册表指令一样区分（`recordBirthdayMonitorFailure`）：
     用户自己能处理的（账号未验证、参数写错等）和国服烤森策略的拒绝记为 `rejected`，其余记为 `error`，日志都带原因

代表性端点包括：

| 方法 | 路径 | 说明 |
|------|------|------|
| GET | `/api/v2/bot/:botId/command/manifests` | 读取 command manifest；未配置 bot DB 时返回不可用响应。响应（含签名 envelope）在进程内缓存，每 30s 重读一次表，payload 不变时不重新签名；带强 `ETag`，客户端发 `If-None-Match` 命中时返回空 body 的 304 |
| POST | `/api/v2/bot/:botId/pjsk/card/detail` | 卡面详情 |
| POST | `/api/v2/bot/:botId/pjsk/card/list` | 查卡列表 |
| POST | `/api/v2/bot/:botId/pjsk/music` | 歌曲详情类路径之一 |
| POST | `/api/v2/bot/:botId/pjsk/event` | 活动详情类路径之一 |
| POST | `/api/v2/bot/:botId/pjsk/profile/bind` | 账号绑定 / 绑定列表 |
| POST | `/api/v2/bot/:botId/pjsk/profile/unbind` | 账号解绑 |
| POST | `/api/v2/bot/:botId/pjsk/profile/link` | `/关联`（`toolbox.connections_enabled` 打开时才注册） |
| POST | `/api/v2/bot/:botId/pjsk/profile/unlink` | `/取消关联`（同上） |
| POST | `/api/v2/bot/:botId/pjsk/profile/default` | 设置默认绑定 |
| POST | `/api/v2/bot/:botId/pjsk/profile/default/clear` | 取消默认绑定 |

需要特别说明：

1. 实际可用路径以运行时 handler registry 和 manifest 数据为准
2. Bot 端点执行结果不再只限于图片，也可能返回文本

### 5.3 PJSK 内部兼容渲染端点

截至 2026-04-09：

- `/internal/pjsk/*` 已从仓库与运行时中移除
- 当前不存在活跃的 PJSK 内部兼容 render/command HTTP 路由
- `internal/pjsk/render/` 仍保留为代码内部执行层，而不是外部可调用协议

### 5.4 PJSK 公开端点（无鉴权）

| 方法 | 路径 | 说明 |
|------|------|------|
| GET | `/api/v2/public/pjsk/alias/:alias_type/by-alias` | 别名 → ID 查询 |
| GET | `/api/v2/public/pjsk/alias/:alias_type/:alias_type_id` | ID → 别名列表 |

### 5.5 CHUNITHM 端点（无鉴权）

| 方法 | 路径 | 说明 |
|------|------|------|
| GET | `/api/v2/public/chunithm/alias/music-id` | 别名 → 曲目 ID |
| GET | `/api/v2/public/chunithm/alias/:music_id` | 曲目 ID → 别名列表 |
| GET | `/api/v2/public/chunithm/music/all-music` | 全部曲目 |
| GET | `/api/v2/public/chunithm/music/:music_id/difficulty-info` | 难度信息 |
| GET | `/api/v2/public/chunithm/music/:music_id/basic-info` | 基本信息 |
| GET | `/api/v2/public/chunithm/music/:music_id/chart-data` | 谱面数据 |
| POST | `/api/v2/public/chunithm/music/query-batch` | 批量查询 |

### 5.6 内部端点（InternalAuth 鉴权）

| 方法 | 路径 | 说明 |
|------|------|------|
| POST | `/internal/bot/verify-session` | 验证 bot_id + session_token（同样复查构建策略的会话内撤销，被撤销时返回 `valid: false`） |
| POST | `/internal/bot/statistics/record/:botID` | 统计数据上报 |
| GET | `/internal/bot/auth-bans` | 登录失败自动封禁：当前封禁；`?ip=` 查看单个地址（见 `docs/build-policy.cn.md`） |
| DELETE | `/internal/bot/auth-bans?ip=<地址>` | 解封并清空该地址的计数 |
| POST | `/api/internal/group-guard/binding/check` | 群成员绑定检查 |
| POST | `/api/internal/group-guard/binding/check-batch` | 群成员绑定批量检查（一次最多 100 个用户；在请求 context 下最多 8 个 Toolbox 查询并行，整批 30 秒上限，首个失败取消其余查询） |

### 5.7 实时事件（events 角色）

events 角色与 API 角色是同一镜像的两个进程（`haruki-server events`），只打开 PJSK 数据库，不做迁移、不启动 Redis 和渲染运行时；`events.embedded=true` 时同样的路由挂在主应用上。只有 API 角色（`database.auto_migrate` 开启时）或 migrate 角色执行（只增不改的）迁移，所以先部署 API 角色或先跑一次 `haruki-server migrate`，再部署 events 角色。

| 方法 | 路径 | 鉴权 | 说明 |
|------|------|------|------|
| GET | `/healthz` | 无 | 存活探针 |
| GET | `/sse` | 订阅令牌 | Client 的 SSE 流；参数 `subscription_id`、`subscription_version`（也接受 `version`）、`token` |
| POST | `/internal/events` | 专用投递令牌（裸值或 `Bearer `） | Toolbox 投递事件 `{event_id, subscription_id, subscription_version, payload_ref, empty_result}` |
| POST | `/internal/subscriptions/:id/close` | 共享内部令牌 | 关闭某订阅版本的全部流（`subscription_version` 放在查询参数或 JSON 正文） |

- **状态码约定**：缺参数 400；订阅令牌无效（不存在、未生效、已过期、版本不符）401，Client 收到后永久停止重连；其他失败（数据库不可用、只读节点、连接数达到上限、正在关闭）一律 503。投递时订阅已失效返回 409，Toolbox 不重试。
- **事件流**：每帧 `event: birthday_monitor_update`，`id:` 为 `realtime_events.id`，`data:` 为单行 JSON（字段名与旧网关相同）；连接开头发送 `retry:`，每 15 秒发送注释心跳。先按 `id` 重放未确认、未作废的事件（`Last-Event-ID` 之后），再推送实时事件。重放时跳过 `replay_grace`（默认 20 秒）内刚投递过的事件，避免 Client 渲染中途重连导致重复推送；这些事件未确认时由 90 秒重投补发。
- **作废策略**：默认 `latest`，新事件作废同一订阅版本中更早的未确认事件；`all` 最多保留 `replay_max` 条。
- **确认与重投**：Client 渲染并发送后调用 `/birthday-monitor/ack`，API 角色先写 `acked_at`，再通知 Toolbox 删除载荷（Toolbox 失败只记日志）。已投递超过 90 秒仍未确认的事件在在线连接上重投，投递 3 次后作废。
- **订阅变更**：更新或取消订阅时，API 角色作废旧版本的未确认事件，并通知 events 角色（及并行期的旧网关）关闭旧版本的流；events 角色每 15 秒也会检查在线订阅，关闭已失效的流。
- **连接上限**：全局 `max_conns`（默认 5000，超出 503）；同一订阅版本最多 3 条，第 4 条连接会关闭最早的一条。
- **并行运行**：设置 `events.legacy_forward_url` 后，每条新入库的事件同时原样转发给旧网关（尽力而为）。

---

## 6. 核心数据流

### 6.1 Bot 指令执行流程

```
Bot 客户端
  │
  ├─ 启动时: GET /api/v2/bot/:botId/command/manifests
  │          下载指令前缀→端点映射表，本地缓存
  │
  ├─ 用户发送指令 "/卡面 1001"
  │
  ├─ Bot 本地用前缀匹配到端点 /pjsk/card/detail
  │
  └─ POST /api/v2/bot/:botId/pjsk/card/detail
       Body:
         Noise NK + MsgPack(BotCommandRequest)
         （session_token / timestamp / nonce 均在密文内）
       │
       ▼ verifyBotSessionFromPayload（api.BotSessionVerifier）
       │
       ▼ parseBotRequest()  ←── MsgPack / JSON 解码 → 校验 server（非空时须为五区服之一，否则 400）→ 恢复消息段
       │
       ▼ replay 校验（replay.go：timestamp/nonce 窗口）
       │
       ▼ election.Coordinate(...)  [internal/bot/election；BotCommandRequest 映射为 election.Request]
       │  多 bot 同群时只有当选的执行者执行，其余请求按选举结果复用共享结果或返回空回复；以下步骤在执行者内运行
       │
       ▼ BuildContext()   ←── 从消息段提取纯文本参数 + at 列表
       │
       ▼ pjskhandler.Commands().Match(ctx.GetArgs())
       │
       ▼ 校验 registry 命中结果 == matched_command，且 handler.path == 当前端点
       │
       ▼ handler.Handle(...)
       │  → CommandRequest{Module:Card, Mode:"card-detail", Query:"1001"}
       │  → CommandRequest.ApplyExplicitRegion(region)  （显式区服改写，含 ProfileMode 参数）
       │
       ▼ rt.Execute(ctx, resolved)  [command_executor.go；rt = BotRouteDeps.Commands，由 internal/server 以 handler.NewRuntime(renderApp) 构建一次]
       │  → rt.prepare：请求账号作用域 → 请求者时区 → 封禁检查 → 默认区服 → 快照请求缓存 → 强制渲染 → RequestContext
       │  → 注册表条目经 bindFamily 选出命令族，调用 (*xFamily).executeY(rc)
       │  → 返回 onebot11.Message
       │
       ▼ CommandRequest.ResponseDependsOnExecutor() 决定结果能否在 bot 之间共享，再编码为 election.Result
       │
       └─ 200 OK, JSON 包装的 OneBot11 message segments
```

**请求账号作用域。** `rt.prepare` 一开始（`WithRequesterTimeZone` 内，生日订阅路由同样经过它）以 `accountdata.WithRequestAccounts` 在 ctx 上开一个请求级账号作用域。作用域内每个 IM 身份的 `AccountView`（users 行含封禁字段、全部绑定及其游戏账号、默认绑定）只读一次，user_preferences 每个 Haruki 用户只读一次；时区、封禁检查（`BanService.CheckBan` 直接用作用域里的 users 行）、默认区服、目标解析、`RequestContext.GetBinding` 与快照绑定解析（`ResolveUserBinding` / `ResolveUserBindingBySelector` / `List` / `UserSettingsStore.Get`）共用它，解析规则不变（先取该范围的默认绑定，否则按 `buildBindingList` 顺序取该区服第一个绑定；限时封禁在读取时判断是否过期；首次使用的身份照常 `ResolveOrCreate` 建行）。每次读取都构造新值（`Bg` 等指针是调用方自己的副本）。`accountdata` 内的写入（绑定、解绑、默认绑定、交换、可见性、验证、背景、用户设置、`Kill` / `Back`）在写入期间绕过作用域直接读库，结束后清空作用域，同一请求后续读取会看到写入结果；`pjsk_cn_mysekai_attempts` 的 CAS 路径不经作用域。没有作用域时（公开 API、后台任务）每次调用照旧读库。命令 trace 中 `account.view_load` / `account.view_hit` 与 `account.settings_load` / `account.settings_hit` 记录加载与命中。

**Bot 主人封禁缓存。** `/pjsk/*` 与 `/command/manifests` 前的主人守卫调用 `BanService.BotOwnerBanned(ctx, botID, owner)`：按 bot_id 缓存（主人平台 / QQ、全局封禁状态含到期时间），TTL 30 秒，同一 bot 的并发查询经 singleflight 合并，最多约 2k 条；限时封禁在读取时判断到期；本进程的 `Kill` / `Back` 立即丢弃该主人的条目，`BanService.BotChanged(botID)` 丢弃该 bot 的条目（两者都以代次防止进行中的查询写回旧值）；等待中的请求在自身 ctx 取消时立即返回 `ctx.Err()`（共享查询继续并写入缓存），ctx 已取消的请求不发起查询。登录与 `/internal/bot/verify-session` 本身要读 bot 行，仍用不缓存的 `IsGloballyBanned`，并通过 `BotAuthOptions.BotRows` 调用 `BotChanged`：登录凭据校验通过或 bot 不存在时、verify-session 发现 bot 不存在时，丢弃该 bot 缓存的主人，因此重新分配的 bot 登录后立即按新主人判断。bot 不存在或查询失败不缓存。仍存在的跨进程滞后（最多 30 秒）：其它节点上的 `Kill` / `Back`、`scripts/provision_bot`（独立进程，创建 / 改绑 / 重置 bot）和手工 SQL 删除 bot 都无法通知本进程，期间已删除的 bot 仍可凭有效 session 通过主人守卫（而非 401 `bot_session_invalid`），改绑到新主人但尚未重新登录的 bot_id 仍按旧主人的封禁状态判断。trace 记录 `owner_ban.cache_hit` / `owner_ban.cache_load`。

`api/bot/pjsk` 只做会话校验、解码、命令匹配与 replay 校验，然后转发：响应选举、请求守卫与共享结果编码在 `internal/bot/election`，命令级规则（显式区服改写 `ApplyExplicitRegion`、回复是否依赖执行者 `ResponseDependsOnExecutor`）是 handler 中 `CommandRequest` 的方法。生日订阅路由使用 `BotRouteDeps.Birthday` 中由 `internal/server` 每进程构建一次的订阅服务（Toolbox 版与纯 DB 版）与 HMES 公开地址。

### 6.2 当前 PJSK 执行流程说明

当前 PJSK 已不再通过 `/internal/pjsk/*` 暴露内部兼容渲染路由。

现状是：

1. Bot 端点直接进入 `handler.Runtime.Execute -> 命令族执行器 -> render/snapshot`
2. 渲染控制器仍然存在，但仅作为代码内部执行层
3. 图片命令最终通过 Drawing API + ImageCache 返回 OneBot11 `image` segment

**上游路径参数。** Sekai API、Tracker、Toolbox 客户端在发请求之前校验所有进入 URL 路径的值：server 必须通过 `region.Parse`（jp/en/tw/kr/cn），游戏用户 ID 与订阅 ID 必须是纯数字，Toolbox 的生日事件 ID 只允许字母、数字、`-`、`_`，来自快照的图片/谱面子路径逐段 `url.PathEscape` 并拒绝空段、`.`、`..`。不合格的值不发请求，返回 `ErrInvalidPathParam`（分类为对应服务的 `rejected`）；`GetUserProfile` 的非数字用户 ID 直接返回 `ErrUserNotFound`。

#### 请求耗时日志

`internal/observability/commandtrace` 将固定名称的计时聚合到请求 context。访问日志开启时，共用 Fiber 入口创建 trace，并在既有 `http_request` 日志的 `operation_stats` 中输出各环节的 `count`、`total_ms`、`max_ms`；因此 CHUNITHM 和 PJSK 的公开查询也能关联 Redis、数据库与响应编码耗时。Bot 指令继续输出 `bot_command` 汇总，并复用同一 trace；关联两种日志应使用 `request_id`，不能将它们当成两次执行相加。

Bot 的 `phase_stats` 表示互不重叠的顶层阶段，可与 `server_duration_ms` 比较；`operation_stats` 是包含子操作的诊断计时，并行或嵌套的总值不能相加作为请求总耗时。`http_request` 的 `duration_scope=fiber_handler` 到响应体设置结束，不包含 Bot 下载图片、平台发图或客户端接收完成的时间。`response.body_set` 仅测 Fiber 响应体设置，`drawing.http` 是上游请求完整往返，不是 Drawing 的纯绘制时间。

主要诊断层次如下（仅经过相应路径时出现）：

| 环节 | operation 前缀或名称 |
|---|---|
| 请求与指令解析 | `request.*`、`command.context_build`、`command.match`、`command.parse` |
| Bot 响应选举 | `response_election.redis_join`、`response_election.window_wait`、`response_election.result_wait`、`response_election.redis_decide`、`response_election.decide_skipped`（执行者窗口结束后等待自身发布、不轮询 decide 的时长）、`response_election.local_wakeup`（同进程本地唤醒次数）、`response_election.result_deserialize` |
| 运行时与绑定 | `runtime.*`、`binding.*`、`target.resolve` |
| 用户快照 | `snapshot.*`、`toolbox.http`、`toolbox.decompress`、`toolbox.cache_miss_*`、`toolbox.negative_cache_hit`、`toolbox.frame*`、`mysekai.snapshot_*` |
| 数据库与主数据等待 | `db.query`、`db.mutate`、`masterdata.cachefill_*`、`mysekai.provider_*`、`mysekai.masterdata_unavailable`（MySekai 某张 DB 表本次请求未能读到） |
| 卡组与歌曲数据准备 | `deck.userdata_*`、`deck.music_meta_lookup`、`music.achievement_*`、`music.detail_*`（歌曲详情载荷构建的分段：`resolve_source`、`query_parse`、`search`、`base_build`、`aliases`、`length`、`bpm`、`leaderboard`，均为包含式计时） |
| 资源读取 | `asset.store_get`、`asset.read_file`、`asset.store_stat`、`asset.stat`、`asset.store_directory_wait` |
| 绘图与图片结果 | `drawing.*`、`image.result_url`、`image.result_bytes`、`image.*` |
| 公开查询缓存与响应 | `api.cache_*`、`api.data_fetch`、`response.*` |

Bot 的共享执行会给内部操作添加 `command.shared.operation.` 前缀；内部阶段以 `command.shared.phase.` 进入 operations，它们同样是包含式诊断数据，不能再加到外层 `phase_stats`。上表列出的是加前缀之前的名称。

缓存命中、未命中、绕过、共享等待与取消等固定事件也聚合为 operation；这类事件的 `count` 有意义，耗时为零。原始快照的缓存命中只在 Toolbox 鉴权成功并确认版本未变后记录。快照共享构建、绘图和图片下载使用独立 trace，完成后才把操作统计合入仍在等待的请求；取消的等待者不接收后续完成统计。`cachefill.Group` 保留同步等待约定：每个调用者记录 `masterdata.cachefill_wait`，内部查询与解码归首发请求，其他等待者不重复记录内部工作；取消也须等待这一同步调用结束。计时名称不包含账号、查询内容、缓存键、SQL 或资源路径，也不为每次子操作单独写日志。

### 6.3 图片缓存与图片结果

渲染缓存基础键由 `internal/pjsk/drawing` 的 `cache_helpers.go`、`cache_hash.go`、`cache_rules.go` 计算，原有算法由 `cache_key_golden_test.go` 固定。启用 `drawing_cache_versions.enabled` 后，在基础键外加入请求引用的素材分片 revision 与 Drawing 节点集合的 renderer epoch，独立形成新版本键；关闭时保留原键。

**索引与对象。** 渲染索引在 PostgreSQL：`image_cache_entries`（按内容 hash 去重，记录 `cdn_path`、`storage_backend`（`garage` / `legacy_disk`）、`media_type`、`last_referenced_at`）与 `render_cache_index`（`request_key` → `content_hash`，带 `ttl_seconds` / `expires_at`）。DDL 只由 Cloud 执行（`image_cache.render_index.ddl_enabled`），Drawing 不执行 DDL，遵循事务锁与上传意图协议。对象存放在 `image_cache` 槽位（生产为 Garage 的 `image-cache` 桶，`root=""`）；启用完整生命周期 schema 的新内容写入使用带随机 generation 的对象 key：Drawing 为 `pjsk/api/<api_path>/<sha256>-<generation>.<ext>`，Cloud 为 `pjsk/<sha256>-<generation>.<ext>`；去重始终按 PG 中的内容 hash 与已记录 `cdn_path`，兼容旧路径，两者共用同一表与桶。无 PG 或旧 schema 的兼容模式保留确定性 key 与存在性探测，不能开启物理 GC。只针对 Drawing 产物的运维工具必须使用前缀 `pjsk/api/`。

**请求路径。** `drawing_artifact.endpoints` 白名单内的端点发送完整 C13 指令头（`X-Haruki-Artifact: 1`、`X-Haruki-Cache-Key`、`-Key-Version`、`-TTL`、`-Group`、`-Api-Path`、`-User-Id`、`-Store`）；Drawing 返回 ArtifactRef（含 `node_name`），Cloud 用 `urlhost` 优先选该节点的公开主机输出 URL，不读取图片字节。Drawing 仍可能返回 `image/*` 字节（`Cache-Store: 0`、写入降级、未升级的 Drawing），这是永久分支。`render_index.lookup_enabled` 打开后命中直接来自 PG，命中续期（`TouchRender`）按 `touch_interval` 限流。Cloud 不再持久化渲染字节：未进入白名单的端点（以及上述字节分支）只进入进程内暂存缓存，没有索引行即视为未命中；`/cache`、`/cache/stats` 与 SQLite 绘图缓存均已删除。谱面（`/api/pjsk/chart`）不再使用 `image_cache.charts_uri` 静态缓存，而是走同一渲染路径，渲染规则 TTL 为 7 天（该规则只影响 TTL，不改变缓存键）。

**不存储路径。** `drawing_artifact.no_store_paths`（按整段前缀匹配，只作用于已在 `endpoints` 白名单内的路径；缺省为 `api/pjsk/deck`、`api/pjsk/event/planner`、`api/pjsk/sk` 以及 mysekai 的 `map`/`resource`/`talk-list`/`music-record`/`door-upgrade`，显式 `[]` 关闭）用于复用率接近零的按用户渲染：Cloud 跳过 pending 缓存与 `render_cache_index` 查询，指令头带 `X-Haruki-Cache-Store: 0`，Drawing 直接返回字节、不上传 Garage 也不写索引；返回的字节与其他字节结果一样经 image cache 存储后以 URL 发给 bot，绝不以 `base64://` 内联：bot v2 响应是单条 Noise 消息（上限 65535 字节），内联图片必然加密失败（3.7.3 事故）。这类结果也不进入进程内缓存：Drawing 对缺素材图同样回 `Cache-Store: 0`，Cloud 无法区分“主动不存”和“缺素材不可缓存”。

**缺素材占位图。** Drawing 渲染时若有素材缺失，会画问号占位图，并在 `Cache-Store: 0` 之外回 `X-Haruki-Render-Missing-Assets: <数量>`（只在数量大于 0 时发送；store-ref 的 ArtifactRef 另带 `missing_assets`）。渲染缓存键只由请求决定，素材到位后键不变，所以这类结果不能按规则 TTL 缓存，更不能进 `render_cache_index`（命中会续期）。缺省（`drawing_cache.placeholder_ttl` 为 0 或负数）Cloud 不缓存这类结果，进程内缓存和索引都不进，所有端点（含 7 天 TTL 的长缓存端点）都一样，与没有该头的旧 Drawing 行为相同：素材到位后的第一次请求就得到正确图片。`placeholder_ttl` 设为正数时，这类结果只放进进程内缓存（索引模式下是单独的 placeholder 缓存，上限 256 条 / 64 MiB），寿命固定为该值与端点 TTL 的较小值，命中不续期；到期后的下一次请求重新渲染。不存储路径无论如何都不缓存。每次收到带该头的结果都记一条 Info 日志（`metric=drawing_placeholder_render`，带 `upstream_path`、`api_path`、`node`、`missing_assets`）和 trace 操作 `drawing.placeholder_render`；启用短期缓存时命中记 `drawing.cache_placeholder_hit`。缓存路径上，Drawing 对这类结果回字节，不上传 Garage、不写索引，所以即使启用短期缓存也只是进程内字节，不会留下孤立对象或悬空索引行；字节发给 bot 前经 image cache 按内容哈希存储，重复发送同一张图只复用同一行和对象，之后由 GC 照常回收。store-ref 路径不变：Drawing 照旧上传，Cloud 记 `image_cache_entries` 行，不进任何渲染缓存。已经在 `render_cache_index` 里的问号图无法按内容识别（占位图合成在整页里，整图哈希和大小都不特殊）。Drawing 只为没有缺素材的渲染写索引行，所以索引里只可能残留计数遗漏的占位图；发现时用 `--force`（强制刷新）重渲染，Drawing（cache-ref 时为 Cloud）以 upsert 覆盖该行，或按 `api_path` 与 `created_at` 时间窗删除对应行。

**Store-ref（节点本地上传、返回引用）。** `drawing_artifact.store_ref`（`enabled` 默认关闭；`paths` 按整段前缀匹配，缺省等于生效的 `no_store_paths` 加不缓存端点 `api/pjsk/event/detail`，显式 `[]` 关闭，显式列表整体替换缺省值）只作用于本来就带 `X-Haruki-Cache-Store: 0` 的渲染，即不存储路径，以及不缓存端点 `api/pjsk/event/detail`（缺省包含）、`api/pjsk/misc/alias-list`（需显式列入）；存储路径（`Cache-Store: 1`）永不受影响。

这类请求额外带 `X-Haruki-Artifact-Mode: store-ref`。之所以用独立头，是因为旧 Drawing 对 `X-Haruki-Artifact` 的未知值回 400，对未知头则忽略并回 `Cache-Store: 0` 字节。

新 Drawing 的处理：
- 计算 sha256，按 Cloud 自己的 key 布局 `pjsk/<sha256>-<generation>.<ext>` 上传到 `image-cache` 桶。
- 不访问 PG。
- 返回 `index_written: false` 的 ArtifactRef。`node_name` 为接受 PUT 的 Garage 网关（Drawing `storage.writer_node`）。
- 响应头带 `X-Haruki-Artifact-Mode: store-ref` 与 `Cache-Store: 0`。

Cloud 的处理：
- 校验 ref：`bucket` 必须等于 Cloud `image_cache` 槽位的 S3 bucket，`storage_backend` 为 garage，key 必须是该 hash 的 Cloud 布局，且无索引行。
- 校验不通过时不写行，WARN `drawing_store_ref_rejected` 计数（`StoreRefRejectedCount`，trace 事件 `drawing.store_ref_rejected`），并对同一节点不带 store-ref 头重新请求一次渲染，取回字节后走原 PUT。ref 本身不带字节；直接报错会把 Drawing 配置错误变成用户可见失败，重渲染只多花一次渲染。JSON 本身不合法时仍按坏 ref 报渲染错误。
- 槽位不是 S3（本地或未配置）时 bucket 为空，store-ref 自动关闭。
- 用 `imagecache.PGStore.AdoptObject` 写与自己上传时相同的 `image_cache_entries` 行：同一内容锁、查找、插入，`writer_node`/`written_at` 照填，另把 `retention_class` 记为 `store_ref`：这类链接只需活到 bot 取图，GC 在最后一次引用 `gc_store_ref_retention`（默认 72 小时）后回收，而不是 `gc_object_retention_days`。
- 该 hash 已有其他路径的行时，保留原行并改用原路径，只刷新 `last_referenced_at`、不缩短原行的保留期，把 Drawing 的副本登记进上传意图队列，由 GC 在宽限期后删除。同一内容同时被缓存渲染（`render_cache_index` 行）或默认保留的写入持有时，按最长的持有者保留，规则见 `docs/storage-migration.cn.md` §3.2 阶段 3。
- ref 不进入暂存缓存与 `render_cache_index`。handler 按 `FreshWriterNode` 语义优先选写入节点主机输出 URL，不读字节、不做 `image.store`。

写行失败时仍发送 URL，并以 ERROR `drawing_store_ref_unindexed` 记录 hash 与路径；这类对象不受 GC 管理。行写入使用脱离调用方取消的独立 10 秒期限，尽量避免请求取消留下无行对象。

回退：Drawing 回 `X-Haruki-Artifact-Degraded: 1` 字节，或旧 Drawing 回普通 `Cache-Store: 0` 字节时，走原来的 image cache PUT。`image_cache` 为本地目录时 store-ref 自动关闭。

计时：
- `drawing.http` 的 `response_bytes` 可直接对比字节与 ref 的响应体积。
- `image.ref_index` 统计写行，含 `image.content_lock`、`image.lookup`、`image.index`。
- `drawing.store_ref`、`drawing.store_ref_degraded`、`drawing.store_ref_unsupported`、`image.ref_duplicate`、`image.ref_index_error` 为计数事件。

**Cache-ref（存储路径的索引改由 Cloud 写）。** `drawing_artifact.cache_ref`（`enabled` 默认关闭；`paths` 按整段前缀匹配，缺省为全部 artifact 端点，显式 `[]` 关闭；不存储路径永不受影响）作用于带 `X-Haruki-Cache-Store: 1` 的渲染，额外发送 `X-Haruki-Artifact-Mode: cache-ref`。Drawing 按 store-ref 的方式上传（`pjsk/<sha256>-<generation>.<ext>`），不访问 PG，回 `index_written: false` 的 ArtifactRef 与 `X-Haruki-Artifact-Mode: cache-ref`；Cloud 校验 ref（bucket、garage、Cloud 布局、`cache_key` 等于本次请求键、`missing_assets` 为 0、响应没有 `Cache-Store: 0`），再用 `imagecache.PGStore.AdoptRender` 在同一内容锁事务里写 `image_cache_entries` 行与 `render_cache_index` 行。索引行的键、`api_path`、`user_id`、`group_name`、`key_version`、`ttl_seconds`（与发给 Drawing 的值相同，上限 30 天）全部取自 Cloud 自己的指令，不取 ref；`expires_at` 由数据库按 `now()` 计算，与 Drawing 自己写入时的 upsert 相同，命中续期与 GC 不变。该 hash 已有 garage 行时保留原行与路径，索引行指向它，副本进上传意图队列；已有 `legacy_disk` 行时升级为新对象，与 Drawing 的写入一致。之后与 Drawing 写入的 ref 一样进入暂存缓存。cache-ref 对象与 Cloud 自己的写入同一布局，不在 `pjsk/api/` 前缀下。

缺素材、缺字体与渲染器纪元不符的渲染，Drawing 仍先按 `store0` 回字节（`Cache-Store: 0` 与 `X-Haruki-Render-Missing-Assets`），不上传、不写行，占位图规则与 `placeholder_ttl` 都不变。回退：旧 Drawing 忽略该值，自己写两行并回 `index_written: true` 的 ref（trace `drawing.cache_ref_unsupported`）；上传失败回 `X-Haruki-Artifact-Degraded: 1` 字节（`drawing.cache_ref_degraded`），与 artifact 模式降级相同。ref 不可用时不写行，WARN `drawing_cache_ref_rejected`（trace `drawing.cache_ref_rejected`），对同一请求去掉该模式再渲染一次，由 Drawing 自己写索引。写行失败时仍发送 URL，ERROR `drawing_cache_ref_unindexed`（trace `image.render_index_error`），这次渲染不进索引、对象不受 GC 管理。需要远端 S3 `image_cache` 槽位与 `render_index.lookup_enabled`，否则自动关闭。计时：`image.render_index` 统计写行（含 `image.content_lock`、`image.lookup`、`image.index`），`drawing.cache_ref` 为计数事件；Drawing 侧对应 `/render-stats` 的 `artifacts.cache_ref`。

**节点故障转移。** 配置了多个 `drawing_targets` 时，一次渲染请求如果在目标节点上失败，且能证明该节点没有收到完整请求，就换一个节点重发一次同样的请求（只重发一次，请求上下文已取消或到期时不重发）。这类失败包括：没有拿到连接（拨号失败、连接被拒、DNS 或 TLS 握手失败），或请求还没写完连接就断开且没有收到任何响应字节。拿到连接后的超时、请求已完整发出后的断开，以及任何 HTTP 响应（包括 5xx 和 503）都不重发，因为节点可能已经处理了请求。失败的节点在 30 秒内被后续请求跳过（全部节点都在冷却时仍照常选一个），节点一旦有响应就恢复。第一个节点没有收到请求，所以不会写入任何对象；产物 key 按内容 hash 计算，重发也不会重复发布。trace 计数事件为 `drawing.failover`，`drawing.http` 每次尝试各计一次，WARN 日志 `drawing request failed` 带 `target`、`backup`、`connection_failure`、`failover` 字段。

**Drawing 备用节点。** `drawing_targets[].backup: true`（只有 YAML，没有环境变量）把节点标为备用。选节点按层级：不在冷却中的主节点 → 不在冷却中的备用节点 → 冷却中的主节点 → 冷却中的备用节点，本次请求已试过的节点排除；同一层内按最少在途、轮转起点。因此备用节点只在全部主节点都已在本次请求中失败或处于 30 秒冷却时才接请求：主节点拒绝连接时，同一次渲染按上面的故障转移规则改发备用节点（仍只重发一次，5xx 不转移）；主节点忙（`concurrency` 已满）时排队等主节点，不溢出到备用节点；冷却结束后流量立即回到主节点。全部节点都是备用时按主节点处理。备用节点照常参与 `cache_versions` 的身份轮询（renderer epoch 与 zstd 协商），请求时带上它自己的 `X-Haruki-Renderer-Epoch`，但它的 epoch 不并入缓存键的 renderer 部分，也不影响“身份已知、可以缓存”的判断：备用节点停机或时有时无既不会关掉全部缓存，也不会让所有键随之变化。代价是备用节点的渲染只有在它的 epoch 与某个主节点相同时才缓存，否则（或其 epoch 未知）这次请求带 `X-Haruki-Cache-Store: 0`，结果照常发出、不进缓存（trace `drawing.backup_uncacheable`）。每次发往备用节点的尝试记 trace `drawing.backup_used`；`/debug/vars` 的 `drawing_backup` 累计 `requests`（发往备用节点的尝试）、`failovers`（其中由同一请求内故障转移而来的）与 `uncacheable`。

**Sekai API 公开 profile 缓存。** `sekaiapi.ProfileCache` 由 `App.SekaiProfiles` 持有，键为 `region:userID`，按 LRU（`container/list`）淘汰，容量 `sekai_api.profile_cache.max_entries`（默认 4096），总字节另有 128 MiB 上限。并发查询同一个键共用一次上游请求（singleflight）；这次请求与调用方解耦，上限为 `config.HTTPClientTimeout`（10 秒），调用方放弃不会中止它。成功的 profile 缓存 `backend.api_cache_ttl`，缓存的是上游原始响应体（客户端已解码一次以确认是合法 profile，解码失败按坏响应返回且不缓存），不再把解码结果重新编码；每个调用方从这份字节各自解码出独立的响应；失败也会缓存：404（`ErrUserNotFound`）缓存 `not_found_ttl`（默认 30 分钟），传输失败、超时、5xx（含 503 维护）缓存 `failure_ttl`（默认 2 分钟，且不超过 `backend.api_cache_ttl`，失败不会比成功的 profile 留得更久；404 是稳定答复，`not_found_ttl` 不受此限），期间同一个键直接返回同一个错误值，调用方的判断与首次失败时一致；其他错误（4xx、解码失败）、调用方自身的取消，以及请求未发出上游就失败的情况（本地目标池排队到期、没有健康目标，`acquireTarget` 用 `requestNotSentError` 标记）不缓存，避免本地突发把正常用户的 profile 一并判为失败。查询选项 `sekaiapi.WithSoftDeadline(d)` 让调用方最多等待 d：到期返回 `sekaiapi.ErrProfileSoftTimeout`，共享请求在后台继续并写入缓存，下一条指令即可命中。`sekaiapi.WithSoftDeadlineAfterSibling(done, grace)` 用于与另一次请求并发的查询：软期限到期后仍等到 done 关闭再加 grace 才放弃。handler 中只有能用 suite 快照兜底的调用方使用软期限（`sekaiProfileFetcher.fetchWithFallback` / `fetchWait`，期限取 `ProfileCache.SoftDeadline()`，即 `soft_deadline`，默认 1.5 秒）：`RequestContext.GetPublicProfileResponse`（个人信息头卡、组卡等的记忆化 profile）、`publicProfiles.musicProfiles`、组卡的 `resolveDeckPublicProfileForTarget`。profile 与 suite 快照并发获取时（`warmSuiteAndPublicProfile`、组卡的 `resolveRenderProfileSnapshotAndPublic`），软期限额外等到快照完成后 200 毫秒（`profileSiblingGrace`）：命令本来就要等快照，提前放弃 profile 省不下时间。组卡带 `use_current_deck` 时 profile 不用软期限、等完整请求：当前队伍只有实时 profile 才有，快照里的可能已过期；`GetPublicProfileResponse` 软超时后 `resolveProfiles` 不再为同一账号重新请求 profile，直接走快照。MySekai 图片的 profile 与烤森数据并发预取（`sekaiProfileFetcher.prefetch`），只用来画个人信息卡片：软期限到期，或请求超时、游戏数据服务不可用时，改用 suite 快照画卡片，并在卡片上写明原因（`resolveMySekaiProfile`，文案 `profile.image.suite_after_*`，trace 操作 `mysekai.profile_from_suite`）；没有可用的 suite 数据（未上传或已隐藏）时继续等待完整请求，失败照常报错；查无此人、维护等其他失败不兜底。需要实时 profile 且没有兜底的调用方（`/profile`、自定义名片、arrest）仍等待完整请求（`sekaiProfileFetcher.fetch`）。trace 操作：`sekai.profile_cache_lookup`、`sekai.profile_cache_wait`、`sekai.profile_fetch`、`sekai.profile_decode`、`sekai.profile_cache_shared`，以及 `sekai.profile_neg_hit`（命中失败缓存）与 `sekai.profile_soft_timeout`（软期限到期、调用方走兜底）。为评估 stale-while-revalidate，缓存另有一份只存元数据的影子 LRU（每个键最近一次成功抓取的时间，不存 body；最多 4096 个键、6 小时内有效，过期键在查询时丢弃）：它不随缓存条目过期、淘汰或被失败条目覆盖而消失，每次未命中时若影子里有 6 小时内的成功抓取，按其年龄记 `sekai.profile_stale_available.lt5m` / `.lt30m` / `.lt1h` / `.lt6h`（trace 操作只有计数与耗时，年龄分桶写在名字里）。影子只用于统计，从不返回旧数据。

**Toolbox 赞助头像框。** `playerframe.ToolboxPreferences`（`App` 组合根构建，由 profile 控制器持有）在确定账号的真实区服与 UID 后向 Toolbox `/api/private/game-frame/{server}/{uid}` 查询用户选择的头像框，键为 `server:uid`（不按请求者 QQ），最多 2048 条。同一账号的并发查询共用一次请求（singleflight）；该请求与调用方解耦（只保留日志属性），上限 1.5 秒，单个等待者取消不影响其他等待者。有头像框的答复缓存 `pjsk_render.sponsor_frame.cache_ttl`（默认 60 秒，也是更换、解绑、封禁、账号转移生效的最长延迟），无头像框（404 或 `frame: null`）缓存 `not_found_ttl`（默认 30 秒，不应超过 `cache_ttl`），失败（传输错误、超时、其他状态码、解码失败）只缓存 10 秒且不超过 `not_found_ttl`；失败时回落运营配置或游戏内头像框，不影响出图。env `HARUKI_PJSK_RENDER_SPONSOR_FRAME_{CACHE_TTL,NOT_FOUND_TTL}`。trace：`toolbox.frame`（调用方等待查询的时间，含共享等待）、`toolbox.frame_shared`、`toolbox.frame_cache_hit`、`toolbox.frame_wait_canceled`。

**上游 HTTP 客户端日志。** Sekai / Toolbox / Tracker 的 resty 客户端不使用 resty 自带的日志行（它们以 `Get "http://.../api/tw/<游戏 ID>/profile": ...` 的形式带出请求 URL 与玩家 ID）：`restyLogAdapter` 丢弃含 URL 的 Warnf / Errorf 与全部 Debugf，其余（客户端配置类警告）以结构化字段 `resty_message` 输出。请求失败由 OnError / 重试钩子记录 `resty request failed` / `resty request retry`，字段 `error_type` 为剥掉 `*resty.ResponseError` 与 `*url.Error` 包装后的内层错误类型，另带 `timeout`（超时）与 `no_route`（未能连上上游，同故障转移的判定）。

**Sekai API 入口故障转移。** `sekai_api` 有两个及以上目标时（`targets`，或 `base_url` 加 `backup_base_url`），客户端按目标名被动记录健康状态：一次调用明确无法到达该目标（拨号失败，包括 2 秒的连接超时；连接被拒；收到任何响应之前连接被重置或 EOF）时，该目标在 30 秒内被后续调用跳过，之后重新可选，一次成功的响应立即恢复。备用目标（`backup: true`）只在没有健康的非备用目标时才接流量；健康的非备用目标之间仍按最少在途、轮转、`concurrency` 分配。GET 遇到这类失败立即换下一个目标（每个目标每次调用最多试一次），还有其他目标可试时不在同一 URL 上重试这类失败，最后一个目标保留完整的 `retry` 策略；5xx 的同 URL 重试不变。连接建立之后的超时（等待响应、单次 5 秒超时、调用方期限）不标记下线、不转移，照旧在同一 URL 重试：游戏区服慢时备用入口转发主入口同样慢，多一跳没有意义。已接受的边界情况：请求写进一个已池化、但对端已静默失联的连接时只会超时，这一次不标记下线；重试会新建连接，命中连接超时后再标记下线并转移。Sekai API 客户端的连接（拨号）超时为 2 秒，其他传输参数不变。POST 不会在别的目标上重发（同一 URL 上仍按 `retry` 策略重试），但同样会标记目标下线。任何 HTTP 响应（包括 5xx 和表示游戏维护的 503）都不会标记下线或触发转移，因为备用入口在主入口存活时只是转发主入口，答复相同。全部目标都下线时仍按非备用优先的顺序尝试。调用方取消或到期不算目标故障。只有一个目标时行为与以前完全相同（不记录健康状态）。`upstream.Pool` 的组卡服务不受影响；Drawing 有自己的备用节点规则（见“Drawing 备用节点”）。trace 计数事件为 `sekai.failover`；目标下线时记一条 WARN `sekai api target marked down`，恢复时记一条 INFO `sekai api target recovered`，都只带目标名（`target`），不带 URL 或令牌。

**GC。** `utils/imagecache.GC` 由应用生命周期管理，`gc_enabled` 默认关闭，`gc_dry_run` 默认开启。过期渲染索引的 DELETE 原子复核选取时的过期条件，避免删除已续期的行。物理对象回收另外受 `gc_object_delete_enabled` 控制，只有所有 Cloud 与 Drawing 写入者采用同一生命周期协议后才能开启。内容写入与回收按内容 hash 使用 PostgreSQL 事务锁；回收先提交索引退役与持久 outbox，再在新事务中复核引用并删除旧 generation 对象。删除失败的债务保存在数据库，重启后继续处理。保留策略有三层：按时间，未被渲染索引引用、`last_referenced_at` 早于 `gc_object_retention_days`（默认 30 天）的 garage 行；store-ref 行（`retention_class = 'store_ref'`，即不缓存的按用户渲染）用更短的 `gc_store_ref_retention`（默认 72 小时，最小 1 小时），同一内容另有更长持有者时按最长的保留；按容量，`gc_max_total_bytes`（默认 0 不设上限）超出时，再按最久未引用优先回收未被引用、且早于 `gc_size_cap_min_age`（默认 24 小时，最小 2 小时；客户端每小时最多刷新一次 `last_referenced_at`，实际保护时长为该值减 1 小时）的行。三层都不碰被 `render_cache_index` 引用的行与 `legacy_disk` 行。渲染规则全部是有限 TTL（原先永久缓存的卡牌详情、卡牌一览、帮助、别名列表、MySekai 家具一览与详情改为 7 天，命中续期）；旧版本写下的永不过期渲染行（`expires_at IS NULL`）在 `last_used_at` 早于 `gc_object_retention_days` 后由 GC 在周期最后一步删除，其内容下一周期再回收，因为每次 Drawing 发布都会换掉键里的 renderer epoch，旧一代的行不会再被命中。每周期汇总日志带 `retired_bytes` 等字节数，累计指标见 `/debug/vars` 的 `image_cache_gc`（细节见 `docs/storage-migration.cn.md` §3.2）。随机 generation key 使超时后晚到的旧 DELETE 无法命中新写入的对象。上传前独立提交意图记录，上传与索引成功后消费；进程崩溃或索引失败留下的意图可在期限后回收。

`cmd/image-cache-reconcile` 分页检查索引指向的对象，默认只检查；`--repair` 仅移除已确认缺失对象的索引引用，供后续请求重画，不删除对象。该工具使用只读 schema 探测，不执行 DDL；只接受无本地目录覆盖、bucket 根路径的显式 S3 槽位，避免检查错误存储目标。正常图片缓存命中仍保持零 HEAD/GET。

**旧路由 `/ic/*`（E3）。** 默认仍由 `static.New(image_cache.dir)` 原样提供文件；`image_cache.legacy_redirect.enabled` 且配置了图片主机时改为 301 到同一 key 的主机 URL（非法 key 返回 404，重定向本身 `Cache-Control: public, max-age=86400`）。开启后至少保留 30 天。

**字节与暂存。** 渲染缓存只在 `render_index.lookup_enabled` 打开且索引可用时启用；`ImageResult` 要么携带字节，要么携带 ArtifactRef（只有字节消费者调用 `Bytes(ctx)` 时才从 `image_cache` 槽位或主机读回）。暂存缓存最多 128 项、64 MiB，有效期不超过 120 秒与业务 TTL；新 ArtifactRef 暂存节点提示，即使 Drawing 已写入索引也保留到该期限。索引保存短期有效的 writer node 提示，使其他 Cloud 实例优先访问刚写入的节点。Drawing 响应明确 `Cache-Store: 0` 时不进入持久或暂存缓存。

Bot 命令和生日推送使用控制器的 `Render*Image` 与 Drawing 客户端的 `Generate*Image` 入口，将 `ImageResult` 保留到消息构建阶段；多图结果逐张选择公开 URL。控制器与 Drawing 客户端只提供 `ImageResult` 入口（另有不发请求的 `Build*Request` 载荷构建方法；只做“检查 Drawing 客户端 → 在 `payload.build` trace 下构建载荷 → 交给 `Generate*Image`”的 `Render*Image` 统一经 `common.RenderImage` 实现），需要字节的调用方自行调用 `Bytes(ctx)`。没有可用公开主机时也会读取字节，沿用图片存储回退。活动详情与别名列表继续不缓存（启用 store-ref 且未写 `store_ref.paths` 时活动详情的 `Generate*Image` 入口返回 store-ref，别名列表需列入 `store_ref.paths`）。

命令计时中，`drawing.http` 是 Drawing 请求的完整往返；`drawing.artifact_fetch` 单独统计引用转为字节时的等待与下载，`drawing.artifact_store` 与 `drawing.artifact_public` 分别统计对象存储读取和公开主机读取。共享下载的内部操作会并入各等待请求的 trace，因此这些操作时长可能重叠，不能直接相加作为总耗时。直接返回图片引用的路径没有图片下载操作。

绘图缓存键准备对已规范化请求一次完成复制和字段清理，忽略字段的子树不参与复制；保留的 map/slice 与渲染请求分离，允许后续渲染准备修改原请求。标准 JSON 子树使用与 hashstructure FormatV2 相同的 FNV-1、数值表示和集合/序列组合规则直接计算哈希，特殊类型回退到原实现；关闭显式版本协议时，外围键结构和版本保持不变，已有持久缓存键继续兼容。请求 JSON 规范化和时间/时区处理仍沿用原入口。

对象存储路径选择会按完整、有序的候选序列缓存成功结果，使用有界 LRU（最多 65,536 项、键与结果字符串共 16 MiB）。后续候选已经命中时，不再为前面的缺失路径重复列目录。成功选择从本次查找开始计时，最多保留 `min(listing_ttl, positive_ttl)`（默认 30 分钟），命中不会续期；到期重新按原优先顺序查找。`ClearResolutionCache` 同时清除选择结果，并阻止清理前的在途查询回填。全部候选缺失或查询出错不写入这层缓存，仍沿用既有负缓存/错误重试周期。更高优先级的新资源在选择缓存有效期内可能暂时不可见，可通过清缓存立即更新。`asset.store_selection_cache_hit/miss` 记录这层缓存的命中情况。

### 6.3.1 资源清单、并发与后台持久化

`render/assets` 的候选解析与 `AssetReader.StatResult` 共享 found / missing / unknown 元数据、目录缓存和 singleflight。活动、卡牌、扭蛋、歌曲与虚拟 Live 的列表先筛选展示范围，再以最多 8 个 worker 预热纯资源查询；DB 与业务构建仍按原顺序执行。背包直接传递有序图片候选，商店工具与材料先过滤再构建图标。

`storage.Set` 持有跨槽位的 I/O runtime。`storage.io` 默认最多 16 个在途请求、每 origin 8 个、后台 2 个；后台扫描不会占满前台容量。排队可取消，单次节点尝试按剩余总预算分配时间，429/5xx 有界退避，分页检测重复 token 与页数上限。`storage.*` operation 记录逻辑操作、排队、尝试、分页、连接复用、TTFB、body 与字节数；后台无指令 trace 的操作也进入进程统计，每五分钟记录变化量。并发操作的累计耗时不是用户等待时间。

Asset-Updater 在完整区域上传和谱面同步成功后、区域任务锁内发布 `indexes/assets/v1/<region>/current.json`。指针引用带 SHA-256 的不可变分片和 BPM 索引，发布前重新核对完整 inventory；取消、部分失败或数据不完整不会推进指针。Cloud 的 `asset_index` 定期读取指针，完整验证后原子安装索引并清空旧解析缓存。进程首次加载时若有区域读取失败，已读到的区域先暂存不发布，每 5 秒只重试失败的区域，最长 3 分钟；超时后才发布已加载的子集。修订号是全部已加载区域的摘要，发布子集会让 Drawing 和渲染缓存先切到一个临时修订号、补齐后再切一次。索引保留精确大小写；未就绪、损坏或过期时回退到有限存储查询，不能据此认定资源不存在。`cmd/asset-index` 提供人工引导工具，默认仅扫描；`--publish` 前须暂停该区域更新任务。

`drawing_cache_versions.enabled` 要求 `drawing_artifact.endpoints` 包含 `"*"`；配置加载与启动会拒绝部分启用，避免字节模式跳过资源版本。开启后 Cloud 定期查询各 Drawing 节点的 `/cache/identity`。请求携带 `X-Haruki-Asset-Revision` 与所选节点的 `X-Haruki-Renderer-Epoch`；Drawing 按请求资源版本隔离文件镜像与解析缓存，并在实际 epoch 不匹配或缺素材时返回不可缓存结果。节点身份未知/过期时 Cloud 绕过缓存；稳定的异构节点可以有不同 epoch。滚动发布期间可以使用当前池中任一节点生成的图片，节点集合 epoch 更新后缓存键随之改变，可见性受配置的轮询周期约束。

BPM 查询优先读发布端生成的区域索引，不在线下载整批 SUS。没有有效索引时，同谱面请求合并、读取有界并发，结果按区域资源版本隔离；不把临时读取或解析错误记成不存在。

用户背景修改采用账户 revision CAS 与持久清理队列；先提交数据库状态，旧图再由主写节点回收。上传分两步：`ProfileBGStore.PrepareProfileBackground` 只下载一次（SSRF 防护、大小与像素上限，重新编码为 JPEG），`StoreProfileBackgroundTracked` 存储的正是这份字节；两步之间 `BindingService` 把同一份字节以 base64 `FileContent` 送腾讯 IMS（`censor.Service.CensorImageContent`，结果按字节 SHA-256 缓存在 `image_mod_verdict`，见 database-schemas.cn.md）。审核 fail closed：IMS 出错、超时或无结论时拒绝上传并提示重试，不计违规次数；配置了腾讯 IMS 凭据（`censor.tencent_secret_id`/`tencent_secret_key`）而 censor 服务没能建起来（censor DB 未配置、连接失败或建表失败）时，服务器给 `BindingService` 设 `SetImageModerationRequired(true)`，上传在下载前就以 `profile.bg.moderation_unavailable` 拒绝，同样不计违规、不保存；只有没配置腾讯凭据时才不做图片审核。IMS 不接受的图片（超过 7 MiB、边长或长宽比超限）在本地直接拒绝。违规累计 3 次后不再允许上传。预测与房屋统计的可重建 JSON 缓存采用单 worker 合并后台写入，应用关闭时有界 flush。`cache_persistence_namespace` 应为每个同时运行的 Cloud 实例指定不同的稳定名称，缺省使用主机名加进程 ID，避免多个进程覆盖同一 key；首次读取可兼容旧共享 key，写入只落新命名空间。

### 6.4 Toolbox 快照缓存

Toolbox 在内容变化时推进 `upload_time`，Cloud 沿用该值标识版本。原始数据缓存按区服、数据类型、游戏账号和 Suite 字段集共享；每个独立请求仍携带自己的平台身份向 Toolbox 发起条件读取，只有鉴权成功并确认版本未变后才复用数据。读取失败不会返回缓存中的私有数据。

原始 JSON 在接收时成为内部不可变 payload，并保存一次解析的 `upload_time`。Toolbox 以 zstd 返回的响应体，原始数据缓存保存收到的压缩字节（`sekaiapi.PrivateDataBody.Packed`，约为解码后大小的 1/8～1/10），不再保存解码后的 JSON；未压缩的响应体按原样保存。命中压缩条目时只在真正需要 JSON 时解码（已构建 Snapshot 命中时不解码），同一 payload 在一条命令内最多解码一次，trace 记 `snapshot.raw_cache_decompress`；解码失败的条目被移除，本条命令随即替换请求缓存中的结果、不带 `upload_time` 重新完整读取一次（trace 记 `snapshot.raw_cache_corrupt_refetch`），命令照常出图。请求缓存和构建缓存查询共享该 payload，热命中不再复制完整 JSON 或重新扫描时间戳。对外返回可修改字节的接口仍返回独立副本；Snapshot 工厂将输入 JSON 视为只读，现有模型访问器的复制约定保持不变。

需要 MySekai 的解析在读取 Suite 之前就开始读取 MySekai（`mySekaiFetch`），两次 Toolbox 往返重叠。只有一种情况 MySekai 读取依赖 Suite：有可重新校验的已构建 Snapshot、且原始数据缓存里没有该账号的 MySekai 条目时，MySekai 要带上已构建 Snapshot 的 `upload_time` 做条件读取，而这只在 Suite 版本未变时成立；此时 MySekai 读取等 Suite 结果再发出，Suite 失败则不发。结果与顺序读取一致：Suite 失败（含空 Suite）时返回 Suite 的错误，并发 MySekai 读取的失败只记 debug 日志，WARN 仍每条命令一条；Suite 成功后才返回 MySekai 的错误。因此 Suite 失败而 MySekai 读取不依赖它时，MySekai 请求仍会发出（其结果照常进入原始数据缓存、请求缓存与拒绝缓存），解析在两者都结束后才返回。

构建缓存按区服、游戏账号、Suite 字段集与版本以及是否需要 MySekai 和其版本保存 Snapshot。同一键的并发构建通过 singleflight 合并，合并范围不包括绑定查询和 Toolbox 鉴权。等待者可独立取消；共享构建使用独立的 30 秒超时上下文，构建错误不进入缓存。需要 music meta 或缺少有效源版本时仍直接构建。

两层缓存都按空闲 TTL 保留：原始数据条目在写入和经 Toolbox 确认未变（304）后被使用时刷新，构建缓存在写入和 `Get` 命中时刷新；读取失败不刷新。每次使用都经过条件读取校验，TTL 与容量只影响内存。边界由 `pjsk_render.user_snapshot.private_data_cache` 与 `built_cache` 配置（`max_bytes` / `max_entries` / `idle_ttl`，零或负值取默认；env `HARUKI_PJSK_RENDER_USER_SNAPSHOT_{PRIVATE_DATA,BUILT}_CACHE_{MAX_BYTES,MAX_ENTRIES,IDLE_TTL}`）：原始数据默认 384 MiB（按保存的压缩字节计）/ 50 000 条 / 6 小时，构建缓存默认 512 MiB（按源 JSON 1.3 倍估算）/ 2048 条 / 6 小时。原始数据缓存未命中时 trace 记录原因：`toolbox.cache_miss_new`（从未缓存或原因已遗忘）、`toolbox.cache_miss_expired`（空闲过期）、`toolbox.cache_miss_evicted`（容量淘汰）、`toolbox.cache_miss_corrupt`（压缩条目解码失败被移除），原因按键记忆，上限同 `max_entries`；每次写入在 debug 日志 `toolbox private data cached` 中带 `cache_entries` / `cache_bytes` / `cache_decoded_bytes`。

Toolbox 对私有数据读取的拒绝答复（`ErrAccountBindingNotFound`、`ErrInvalidPlatformUser`、`ErrAccountOwnerBanned`）由 `snapshot.PrivateDataDenialCache` 短暂复用（`pjsk_render.user_snapshot.negative_cache_ttl`，默认 20 秒，负值关闭，env `HARUKI_PJSK_RENDER_USER_SNAPSHOT_NEGATIVE_CACHE_TTL`），Suite 快照与 MySekai 载荷两条路径共用。键是完整请求身份：请求者平台与平台用户 ID、区服、数据类型、游戏账号、字段集与 profile，从不只按游戏账号——Toolbox 先校验请求者授权再判断数据是否存在，一个请求者得到的答复不能用于另一个请求者。`ErrGameDataNotFound`（未上传数据）不缓存：用户上传后会立即重试。传输错误、超时、其他上游错误与本地错误也不缓存。命中时不发请求，trace 记 `toolbox.negative_cache_hit`。读取失败的 WARN `toolbox private data fetch failed` 每次真实读取只记一次，带 `error_kind`（上游分类如 `data_not_uploaded` / `access_denied`，或 `canceled` / `deadline` / `local`）；同一命令复用请求缓存里已失败的结果、或命中拒绝缓存时降为 debug。

已构建的 Snapshot 在多个请求间共享，派生视图只计算一次：`RawValue` 第一次调用时扫描一遍原始 JSON，建立顶层字段到原字节片段的索引（不复制、不解码），之后按 key 直接取值并只复制该字段。只读取不修改的调用方（MySekai 时间检查与解码、曲目成就的嵌套回退、Deck 上传）通过 `snapshot.RawBytesView` 借用共享字节，不再复制整份文档；需要可修改副本时仍用 `RawBytes`。养成"队长次数"的调试摘要只在 debug 日志开启时才读取原始 JSON。MySekai 控制器的整份解码按请求只做一次：`WithSnapshot` / `WithMySekaiData` 为该文档挂上一个请求级备忘（由 `WithContext`、按区服派生的克隆共享，不跨请求），同一请求里的多个 builder（如总览先建地图载荷、资源图再读同一文档）复用第一次成功的解码结果，`mysekai.snapshot_decode_reused` 记录复用次数；解码失败不记忆，下次照常重试。解码结果在 builder 之间共享，builder 只读不改（测试对全部 builder 前后的结构做哈希校验）。

商店、对话列表和大门升级通过 `ResolveOptions.SuiteFields` 选择已核对的 Suite 顶层字段；其他命令读取完整 Suite，MySekai 始终完整读取。字段集排序去重，并包含身份和 `upload_time`，参与请求缓存和共享构建键。普通 Suite + MySekai JSON 以 `RawMessage` 按字段合并，保留既有覆盖和空数组规则；Extended JSON、数组导出及重复键文档仍使用原规范化路径。

### 6.5 卡牌全集与 Deck 上传缓存

数据库卡牌 provider 按区服持有一份内存卡牌索引（全集，按 release_at、game_id 排序，只保留每种参数类型的最大值），所有卡牌查询都由它回答：`Filter` 的事件卡、角色、稀有度、属性、发布年份条件在内存中按原 SQL 谓词的语义过滤，团体、技能、供给类型条件照旧在内存判断；`GetByID` 在索引已加载时直接给出肯定或否定答案；`GetByCharacterAndSeq` 在索引中按角色取第 seq 张。事件卡、卡牌供给、角色、技能等筛选所依赖的小表也各自整表加载一次。索引冷加载通过 singleflight 合并，同时填充单卡缓存。`Filter` 和 `GetByCharacterAndSeq` 对外返回独立的卡牌头副本，`CardParameters` 与索引共享且只读（`common.ShareCardParameters`，容量已截断，调用方 append 会重新分配）；`common` 包的静态测试扫描全部非测试代码，禁止原地修改卡牌参数元素。需要可写副本时用 `common.CloneCard`。

事件 provider 同样整表加载活动、事件卡关联、活动加成和 World Link 章节（`GetPublishedEventIDs` 直接取自同一活动索引，只含 DB 中的活动，不含本地泄露文件里的活动；本地 provider 返回 nil，表示所有列出的活动都算已发布）；活动记录用的 `GetRankingRecords`（带 `ranking_announce_at` 与排名奖励 JSON，JP 约 1.6 MB）每次调用读一次 DB、不常驻内存。`GetBanEvents`（第 N 箱活）由按区服构建的横幅角色索引回答：一次批量读取相关活动卡、卡牌供给和加成角色团体，算出每个箱活的横幅角色（最小 ID 的非 festival 卡），冷加载约 6 次查询，之后零查询。任一查询失败则整个索引不缓存，下次调用重新加载。卡牌的 3D 服装按卡一次关联查询加一次批量服装查询，查询出错时不写缓存。

数据库 provider 的所有整表索引（卡牌、技能、卡牌剧情、供给、事件卡、活动横幅、World Link 章节、曲目难度、曲目分类、限时曲目、虚拟演唱会、称号对应活动、生日称号角色表，以及教育系统的挑战奖励、区域道具、角色等级与阶级、羁绊、角色样式、大门等级、商店道具等）没有时间 TTL：加载后一直服务，只在主数据变化时失效（ResetMasterdataCache，由 registry 轮询、ingest 版本和 `sekai.remote_sync` 同步成功驱动）；generation 检查阻止重置前的旧加载覆盖新缓存。冷加载是一次与请求解耦的共享加载（`dbMasterIndex` / `cachefill.Group`，30 秒超时）：查询期间不持有缓存锁，请求取消不会中断共享加载，加载失败不写缓存。经 `dbMasterIndex` 加载的索引（含表情贴纸全表）在等待时监听请求 ctx，取消的请求立即返回。资源宝箱、领队任务、World Link 章节排名奖励仍经 `cachefill.Group`（带失败退避和本地文件回退）：加载同样与请求解耦，但等待中的调用方即使已取消也要等共享加载结束或超时才返回；跨越重置的加载结果被丢弃并重新加载。本地主数据文件（legacy/dev）按文件名和 generation 合并读取，读文件时同样不持锁。

registry 轮询循环每轮先读 sekai 库的 `master_ingest_version`（ingest 服务写入，状态为 ok 的 contentHash）：第一次观察到的 hash 记为缓存当前所持版本（第一次观察时 hash 未知，例如 Cloud 在 ingest 进行中启动，则记为未知，之后第一次读到 hash 即重置）；此后 hash 变化即重置该区服（`ingest_changed`）。registry 指针变化触发的立即重置和 settle 跟进重置在执行前都比较该 hash，与缓存所持版本相同则跳过（日志 `masterdata cache reset skipped`）；hash 未知（无原始连接池、表不存在、ingest 非 ok 状态）时按原逻辑重置。每次重置后会在后台异步重新加载该区服的索引。

升级曲目难度读取端前，在主数据源库和所有读取库先补齐 `musicdifficulties.is_plus`（可空布尔值），用新映射重新导入曲目难度。启用 `sekai.remote_sync` 时，发布快照前在源库逐区服核对谱面和 `musicDifficulties.json` 的 `isPlus`，恢复后在目标库再核对一次。缺列的快照会使查询失败，未回填的快照会把带加号的谱面当作普通等级。旧服源文件未提供该字段时可保留空值。回滚到旧快照前先退回兼容旧表的读取端。

`sekai.remote_sync` 调用 pg_dump / pg_restore 时，连接串里的密码不进 argv（argv 经 ps 和 `/proc/<pid>/cmdline` 对本机其他用户可见）：去掉 password 后的连接串经 `--dbname` 传入，密码写进一个仅在该命令运行期间存在的 0600 临时 passfile，并通过 `PGPASSFILE` 交给子进程（同时清除继承的 `PGPASSWORD`）；连接串本身不含密码时子进程原样继承环境。后台循环在 render runtime 构建之后启动（初始同步仍在 Sekai 客户端初始化之前执行），每次 pg_restore 成功后调用 `App.ResetMasterdataCaches`：无条件重置每个区服的 provider 缓存（含 MySekai 经 provider 读取的 DB 表）以及 MySekai 的 registry/本地文件缓存、库存控制器的整表缓存（日志 reason 为 `remote_sync`），并在后台重新加载索引；registry 轮询循环运行时，该次重置读到的 ingest hash 会记为缓存所持版本，轮询不会对同一变化再重置一次。未配置 registry URL 的节点也依靠这条路径刷新缓存。

HTTP 监听建立后（fiber OnListen 钩子），各区服的卡牌索引和相关小表在后台预热，预热不阻塞就绪，并发上限为 2 个区服，与重置后的重新加载共用同一个名额。

发往 deck-service 的 userdata 只含它读取的顶层字段（`internal/pjsk/render/deck/remote_userdata_payload.go` 的 `deckUserdataKeys`，对应 deck-service `UserData::loadFromJson` 与 npm 包的 `USER_DATA_KEYS`）：`userAreas`、`userCards`、`userChallengeLiveSoloDecks`、`userCharacters`、`userDecks`、`userGamedata`、`userHonors`、`userMysekaiCanvases`、`userMysekaiFixtureGameCharacterPerformanceBonuses`、`userMysekaiGates`；`userGamedata` 只保留引擎解析的 `userId`、`deck`、`customProfileId`、`rank`、`exp`、`totalExp`、`coin`、`virtualCoin`。`upload_time`、`now`、曲目成绩、任务、MySekai 采集地图等其余字段不再上传，因此只有组卡相关内容变化时 hash 才变化。投影按固定键序写出，值保留原始字节，取自 Snapshot 共享的顶层成员索引（`snapshot.RawTopLevelView`，每个缓存 Snapshot 只扫描一次），trace 记录 `deck.userdata_project`，debug 日志 `deck userdata projected` 带 `snapshot_bytes` / `userdata_bytes`。deck-service 改动 `loadFromJson` 时须同步该列表及其测试夹具。

带筛卡、满配、固定卡、区域道具等级或当前编队选项的组卡请求，需要在用户数据上修改后再上传：`CloneRawUserData` 按类型深拷贝（共享缓存中的 Snapshot 不被修改），最终字节在上述投影上只替换 `userCards`、`userAreas`、`userHonors` 三个顶层字段，其余字段保留原始字节；被替换的数组只按元素解码一层，未变化的卡牌复用原对象，变化的元素以类型字段覆盖原对象，模型未知的元素字段照旧保留。`userProfileHonors` 只在类型模型上修改，供绘图请求使用，不上传。无需修改时直接上传投影。

Deck 的每个远端目标状态持有独立 userdata 缓存，以最终上传字节的 SHA-256 为键，仅保存远端 hash。每个目标最多 256 项，单个 hash 最多 4 KiB；缓存不保留用户数据或压缩包。TTL 30 分钟按空闲计算（与 deck-service 的空闲 TTL 一致，每次命中刷新）；空闲超过 TTL 的条目仍保留 hash 并先用它请求 `/recommend`（其他 Cloud 进程可能让 deck-service 一直持有该 hash），deck-service 答复 hash 丢失时再重新上传。同目标同内容上传通过 singleflight 合并，只有发起上传的请求压缩数据（直接读取调用方的字节，发起请求在上传结束前不返回）。更改满配或筛卡预设导致最终字节变化时会重新上传。trace 计数：`deck.userdata_cache_hit`（未过期命中）、`deck.userdata_miss_new`（无条目，需上传）、`deck.userdata_miss_expired`（条目已空闲过期，先试旧 hash）、`deck.userdata_remote_miss`（deck-service 答复 hash 丢失，随后重新上传）。

远端报告 userdata_hash 丢失时，只失效本次使用的缓存条目，重新上传并重试一次；再次失败保留原有旧协议回退。旧请求的延迟失败不会删除新上传条目。上传使用受超时约束的上下文，并关联发起请求的取消；发起请求取消后等 HTTP 清理完成再释放并发名额，其他仍有效的等待者可在自己的请求下重试上传，普通等待者可独立取消。

**算法选择。** 用户参数里的算法（`deck_extractor.go` 的 `deckAlgorithmForField`）与配置 `default_algs` 都经 `helpers.go` 的 `normalizeRecommendAlgorithm` 归一为 `dfs`、`ga`（`sa` 同义）、`dfs_ga`、`rl`、`xbb` 或 `all`，未知值丢弃；图片上的简称为 DFS / GA / DGA / RL / XBB，`all` 模式下多个算法得到同一卡组时简称按字母序以 `+` 连接。`xbb` 是引擎 0.6.0（deck-service 0.8.0）起的精确分支定界搜索，覆盖 score / power / skill / bonus / mysekai 目标与全部 live 类型，因此不像 `dfs` 那样在 skill 目标下改写为 `dfs_ga`。**默认算法**：未指定算法时，所有组卡类型（活动含 World Link 章节与终章、挑战 live 含 26 角色全量、无活动、MySekai、活动规划）都只发一个 `xbb` 请求（`recommend_execution.go` 的 `defaultRecommendAlgorithm`），与 `default_algs` 无关；唯一例外是 `bonus` 类型或 bonus 目标，一律收敛为单个 `dfs` 请求（引擎的 `target_bonus_list` 只接受 DFS）。**显式指定**：非活动类型按用户选择执行；`all` 按 `default_algs` 展开（还有其他算法时其中的 `dfs` 不参与展开；配置缺省与未配置时为 `[xbb]`，生产配置若仍列旧算法须同步改为 `[xbb]`）；MySekai 显式 `rl` 时追加 `ga`、`dfs_ga` 作后备，展开结果含 `rl` 时使用调优过的 GA 参数。活动组卡（`event`，`applyEventRecommendAlgorithmPolicy`）始终只发一个请求：未指定、`all` 与 `xbb` 都跑 `xbb`，显式 `dfs` / `ga` / `dfs_ga` / `rl` 跑 `rl`（保留活动组卡降级为 RL 的负载保护）。

**重试、故障转移与熔断。** 对 deck-service 的每个 POST 只在两种情况下在同一目标上重发：目标根本没有收到请求（`upstream.ConnTrace.NeverProcessed`：没拿到连接，即拨号失败、连接被拒、DNS 或 TLS 握手失败；或请求还没写完连接就断开且没有收到任何响应字节），最多 `max_retries` 次；以及 502/504 网关答复，只重发一次。客户端超时（`timeout`，默认 75s）、调用方期限、503、500 等其他 5xx、读响应体失败都不重发：目标可能仍在计算，重发只会叠加负载。重发间隔从 `retry_wait_time` 开始逐次翻倍，最多 8 倍，并在上半区间随机取值（jitter）；退避会越过调用方期限时不再重发，直接返回本次答复。`max_retries` 不写为 3，为负关闭重试。配置了多个目标、且还有本命令尚未试过的其他目标可能接手时（失败数低于跳过阈值、熔断冷却已过或到了健康探测时间；判断本身不发探测），一条组卡命令在目标上遇到上述“未收到请求”的失败，不在该目标上重发，而是释放名额、换一个本命令尚未试过的目标从就绪检查开始重做（每个目标每条命令最多一次），trace 计数事件为 `deck.failover`，WARN 日志 `deck target unreachable; trying another target` 只带目标名。没有其他目标可能接手时（例如另一个目标刚失败、正被跳过），该目标保留完整的同目标重试。若转移后实际没有目标接手（探测失败或其他目标在此期间失败），命令回到上一个目标、不再转移、带完整重试重做一次；同理，命令加入了由可转移命令发起的共享就绪或 userdata 上传任务、因此拿到的是跳过了重试的失败时，也在该目标上带完整重试重做一次。熔断按 HTTP 尝试计数：每次传输失败或 5xx（重新预热类答复除外）发生时立即计入该目标的连续失败数，命令层不再重复计数；未经过 HTTP 尝试的命令失败（就绪失败、批次结果里的错误等）仍按命令计一次。因失败被跳过的目标（失败数达到跳过阈值、熔断冷却未过）每 10 秒至多做一次健康探测（`GET /health`，3 秒超时）：还有其他健康目标时探测在后台进行（每个目标同时最多一个，脱离请求的取消与 trace、随 App 生命周期结束，trace 计数 `deck.target_probe_background`），命令不等探测、立即改用健康目标，探测成功后该目标对后续命令重新可用；没有其他健康目标时命令仍同步探测，成功即使用该目标。

**就绪探测。** Cloud 重启后每个目标都被视为未就绪；推送 masterdata / music metas 之前，先在就绪 singleflight 内 `GET /state/masterdata`（5 秒超时）：目标报告的 `musicMetas[region]`（旧版 deck-service 只有 registry 区服的 `regions[region].musicMetasDigest`）等于本地 music metas 的 SHA-256 时跳过推送（trace 记 `deck.ready_music_metas_current`）；registry 模式下目标已加载的 `contentHash` 与 Cloud 已知值相同（或 Cloud 尚未轮询到）时视为 masterdata 就绪并采纳该 hash（`deck.ready_masterdata_current`）。目标从 registry 加载了该区服、且报告了它自己拉到的 music metas（`regions[region]` 同时有 `contentHash` 和 `musicMetasDigest`）时，该区服的 music metas 由目标自己跟 registry 保持最新，Cloud 不再推送自己的副本（包括按文件路径的 metas）：Cloud 的副本按自己更慢的周期刷新，可能落后于 registry，推过去会把目标回退到旧版本。此时 Cloud 改为调用一次不带 `content_hash` 的 `POST /update/masterdata/registry`，让目标立即对 registry 做条件复查（trace 记 `deck.ready_music_metas_registry`）；复查失败只记日志，目标保留现有 metas，按自己的刷新周期追上。其余情况下，探测失败、字段缺失、按文件路径推送的 metas 一律照旧推送。本地 music metas 的 SHA-256 取自加载器（`meta.Loader.GetWithDigest`，每代数据安装时算一次，与返回的字节同代），不在每条命令上对整份 metas 重算；只有加载器没有数据、回落到快照的 music metas 时才按请求计算。

**zstd 内容编码。** `internal/httpcoding` 按目标 origin 记录对方是否在响应里声明 `Accept-Encoding: zstd`（RFC 7694）：只有声明过的 deck-service / Drawing 节点才会收到 `Content-Encoding: zstd` 的 JSON 请求体（≥ 4 KiB，压缩后更小才发送）；对方回 415 时立即以 identity 重发，并在 10 分钟内不再对该节点压缩。`application/octet-stream` 的 deck 协议已在应用层 zstd，不重复编码。对 deck-service 的请求同时带 `Accept-Encoding: zstd`，响应按 `Content-Encoding` 在原有字节上限内解码；Drawing 响应是图片或小 JSON，不请求压缩。声明来自任意响应（deck 的 `/health`、`/state/masterdata`，Drawing 的 `/cache/identity` 轮询），所以首个大请求之前通常已经学到。

### 6.6 Bot 开通/登录流程

```
1. 运维执行 scripts/provision_bot  →  创建 Bot 账号 → 下发 JWT credential
2. POST /api/v3/bot/:bot_id/auth   →  secure 中间件 Noise NK 握手解密 → method/path/nonce/时间窗校验
                                    → JWT credential 验证 → 生成短期 session → 存 Redis
                                    → 同一握手加密返回（客户端预置公钥，二进制内无共享密钥）
3. DELETE /api/v3/bot/:bot_id/logout →  校验 session header → 删除 Redis 会话
```

---

## 7. 数据库架构

项目使用 **6 个独立数据库**，每个由 Ent ORM 管理：

| 数据库 | 目录 | 主要表 | 用途 |
|--------|------|--------|------|
| **Sekai** | `database/sekai/` | 511+ 实体表 | 游戏 Masterdata（卡片、曲目、活动等） |
| **PJSK** | `database/pjsk/` | alias, card, event, gacha 等 | 别名系统 + 查询索引 |
| **Bot** | `database/bot/` | user, daily/hourly_requests, requests_ranking | Bot 账号 + 统计 |
| **Users** | `database/users/` | user | 通用用户管理（API 层未使用，DB 保留） |
| **Censor** | `database/censor/` | namelog, result, shortbio, image_mod_verdict | 内容审核（API 层已删除；昵称/简介/背景图审核仍读写这些表） |
| **Chunithm** | `database/chunithm/` | maindb, music | CHUNITHM 曲目数据 |

Schema 定义在 `ent/<module>/schema/` 下，通过 `go generate` 自动生成 `database/<module>/` 的 CRUD 代码。

---

## 8. internal/pjsk — 核心子系统详解

### 8.1 parser — 指令解析器

```
internal/pjsk/parser/
├── extractor.go          # Extractor：从文本中提取区服、角色、稀有度、属性、年份、uidArg 等
├── event_parser.go       # EventParser + EventQueryInfo
├── command_parser.go     # 其他命令解析辅助
├── utils.go              # isNumeric 等工具函数
├── types.go              # 共享类型定义
└── parser_test.go        # 测试（聚焦 Extractor）
```

> 历史上曾存在 `parser.go` (`CardParser`/`CardQueryInfo`)，已在 R38 删除。`global_resolver.go`（兼容型全局解析器）也已在后续 handler 重构中删除。card 查询解析统一走 `internal/pjsk/render/card/parser.go`。

### 8.2 handler — 指令处理

```
internal/commandregistry/         # 统一命令注册表（Registry 值，无包级状态）
├── registry.go                   # Trie、命令匹配（Match / Lookup）、参数截取
└── bot_route.go                  # Bot route 类型与 ListBotRoutes

internal/onebot11/                # OneBot11 协议工具（已从 pjsk 上移）
├── segment.go                    # 消息段类型与构造器
└── parse.go                      # CQ 码解析

internal/pjsk/handler/            # PJSK 功能命令（已扁平化，无子包）
├── handler.go                    # CommandHandler 接口（在 commandregistry 的基础上加 Handle）
├── sekai_registry.go             # NewCommandRegistry / Commands()、区服前缀与开关参数解析
├── command_executor.go           # 执行器绑定（bindRequestExecutor）与 Runtime.Execute（帮助 → prepare → 执行器）
├── command_request.go            # 类型化命令输入
├── command_request_region.go     # CommandRequest.ApplyExplicitRegion（显式区服改写）与 ResponseDependsOnExecutor（回复是否依赖执行者）
├── execute_prelude.go            # Runtime.prepare：统一执行前置（请求账号作用域、时区、封禁检查、区服默认值、快照请求缓存、强制渲染、构建 RequestContext）
├── execution_helpers.go          # 执行辅助函数（mergeParams）
├── wire.go                       # NewRuntime：由 *renderapp.App 装配 Runtime 的共享请求服务与命令族；handler 与 requestbuilder 中唯一 import render/app 的非测试文件
├── command_runtime.go            # Runtime / requestServices / commandFamilies 与 bindFamily
├── services_*.go                 # 共享请求服务（images 出图、help 帮助、mysekai_gate 国服烤森策略、targets 绑定/目标/默认区服、preferences 时区/谱面样式/SK 样式/难度、sekai_profiles SekaiAPI 个人信息抓取、snapshots 请求快照链与头像框、public_profiles 公开个人信息名片、characters 角色/World Link/角色名解析）
├── *_family.go                   # 命令族（alias、card、costume、education、gacha、inventory、misc、moderation、music（含 chart.go 谱面预览）、mysekai（mysekai_family.go 与 mysekai.go、mysekai_convert.go、mysekai_housing.go、profile_info_panel.go 的执行器：烤森各指令、合成表、家园评比、个人信息面板与 Suite 信息面板，两者互相分发；mysekai_data.go 为该族私有的 mysekaiData，解析烤森渲染上下文；`Runtime.RenderMySekaiMap` 供生日监听渲染地图）、profile（profile_family.go 与 profile_settings.go、profile_bg.go、profile_custom_profile_card.go、arrest.go 的执行器：资料卡、绑定、设置、背景、自定义资料卡、逮捕、抓包状态）、score、sk（sk_family.go 与 sk.go 的冲榜执行器）、stamp、vlive；deck、event 与 event_planner 见下）：xFamily + xDeps + newXFamily，执行器为方法
├── context.go                    # Event, Context 接口, HandlerContext
├── runtime.go                    # RequestContext：NewRequestContext（探测预算、按请求绑定素材与曲目控制器）、rc.svc() / rc.Assets() / rc.Music() 与请求侧辅助方法
├── messages.go                   # 消息构建辅助
├── helpers.go                    # 工具函数
├── deck.go / event.go / event_planner.go # 组卡、活动与活动规划的命令与执行器（deck_family.go、event_family.go、event_planner_family.go；event 族持有 event_planner 族并向其分发）
├── deck_*.go                     # 组卡相关（builder, config, extractor, helpers, types 等）
├── sk_*.go                       # 冲榜相关（params, parse）
├── score_*.go                    # 分数相关（board_params 等）
├── profile_*.go                  # Profile 相关（settings, bg, custom_profile_card；info_panel 属 MySekai 命令族）
├── mysekai_*.go                  # MySekai 相关（parse、shop、messages、data 等）
├── resolver_*.go                 # 各类解析器（profiles 的请求侧入口、worldbloom 等）
└── *_test.go                     # 测试文件
```

**命令表：** `pjskhandler.Commands()` 返回唯一的 PJSK 命令表，首次使用时由 `NewCommandRegistry()` 构建（Bot 路由注册时即构建，缺执行器的命令在启动时 panic），之后只读；Bot API 的匹配、manifest 同步和帮助文档的别名都读它。测试需要隔离的注册表时调用 `NewCommandRegistry()` 或 `commandregistry.New()`。包导入约定：`internal/commandregistry` 不加别名，`internal/pjsk/handler` 在包外统一别名为 `pjskhandler`。

**区服前缀：** `/<区服>` 前缀（如 `/jpsk`、`/CN查卡`）只由 `region.CutCommandPrefix` 解析，不区分大小写，按 rune 用 `unicode.ToLower` 比较（与命令 trie 一致）。Bot API 的显式区服（`explicitRegionFromCommandText`）、命令 handler 的前缀剥离（`resolveSekaiTrigger`，只认该 handler 支持的区服）和生日监听的解析（`ParseBirthdayMonitorCommand`）都调用它，所以 API 认作显式区服的前缀，handler 一定会剥掉。

**装配与命令族：**

- `wire.go` 的 `NewRuntime(app)` 是 handler 中唯一接触 `renderapp.App` 的代码（`internal/archtest` 的 `wiring_test.go` 守护）：它把 App 的依赖一次性复制进不可变的 `*handler.Runtime`，先装共享请求服务，再按依赖顺序装命令族，App 本身不保留。`internal/server` 每进程构建一次 Runtime，经 `BotRouteDeps.Commands` 交给 Bot 路由。nil App 得到可用的未配置 Runtime：帮助照常以文本回复，其余命令返回未配置错误。
- 每个命令族在 `<family>_family.go` 中声明 `xFamily`、`xDeps` 与 `newXFamily(xDeps) *xFamily`，执行器是方法 `(f *xFamily) executeY(rc *RequestContext) (onebot11.Message, error)`，解析逻辑与执行逻辑放在同一族内。依赖中，被 handler 调用方法的 I/O 服务（封禁、审核、用户设置、图片存储、Toolbox、审核管理、MySekai 载荷、角色别名）用只列出所调用方法的未导出接口；render 控制器、`*assets.AssetHelper` / `*assets.AssetReader`、`*urlhost.Set`、`provider.RegionSet`、配置值、经 `WithContext` 使用的客户端（Drawing、sekaiapi 客户端、`ProfileCache`）以及要交给只接受具体指针的领域入口的服务（profile 族的 `*accountdata.BindingService`、alias 族的 `*pjskalias.Service`）保持具体类型。一个族向另一个族分发时持有其指针（event 族持有 event_planner 族；MySekai 与个人信息面板互相分发，因此是同一族）。
- 命令表保持静态、不依赖 Runtime（manifest 同步、路由列表、帮助与错误匹配都在没有 Runtime 时调用 `Commands()`）：条目用 `bindFamily(h, func(fs *commandFamilies) *xFamily { return fs.x }, (*xFamily).executeY)` 绑定，执行时再从 Runtime 的 `commandFamilies` 选出命令族；不需要依赖的执行器（如 rating）仍用 `bindRequestExecutor`。
- 共享请求服务（`services_*.go`）经 `rc.svc()` 访问；`RequestContext` 以字面量构造（测试）时得到未配置的服务。`Runtime.NewRequestContext` 只施加一次素材探测预算，并把素材助手与曲目控制器绑定到请求 ctx，经 `rc.Assets()` / `rc.Music()` 访问。
- nil 约定：`wire.go` 把 App 指针原样赋给接口字段，nil 指针成为带类型的 nil 接口，沿用具体类型的 nil 接收者行为，从不折叠成无类型 nil；需要判断“是否配置”的分支读 `hasX bool` 依赖（`app != nil && app.X != nil`）。`wire_test.go` 用反射遍历 Runtime，检查接口字段不是无类型 nil（少量有守卫或直接透传的字段除外，名单失效也失败），以及 `has*` 标志对 `NewRuntime(nil)` / `NewRuntime(&renderapp.App{})` 为 false、依赖存在时为 true。
- 测试：命令族与服务的单元测试用假实现加 `newTestRequestContext(ctx, cmd, opts...)`（`runtime_testhelpers_test.go`）；分发测试用 `NewRuntime(&renderapp.App{...}).Execute`，或 `rt.families.x.executeY(rt.NewRequestContext(...))`。

**活动主数据路径：** handler 中与活动相关的代码（组卡活动选择 `deck_resolve_event.go`、冲榜 World Link 选择 `resolver_worldbloom.go`/`sk.go`、活动记录 `event_record_builder.go`）不再直接查询 ent，也不 import `database/sekai`；全部经区服 provider（`provider.RegionSet.ForRegion(region)`，组卡与冲榜经 `characterResolver.eventSelector`）的 `MasterDataProvider`（`Events()`、`Education()`）读取，类型统一为 `render/masterdata`。区服没有 provider 时，组卡活动选择的数据查询全部失败，冲榜 World Link 选择与活动记录返回 Misconfigured。逻辑分工：
- `render/deck/event_selection.go`：`EventSelector` 负责组卡活动选择的数据部分，即自动选当前/下一期活动、未发布活动的锁定判断（JP 看活动卡是否已发布，其他区服看 `GetPublishedEventIDs`）、World Link 第 N 期（按角色、按团体、终章）与期数计算，以及 `EventLockedError`、`FutureWorldBloomTurnError`、`FutureWorldBloomFinaleTurnError`。还没有活动数据的期数会作为模拟活动交给 deck-service，它最多算到第 `MaxSimulatedWorldBloomTurn`（3）期，章节和终章相同；更大的期数由 handler 直接回复该角色、团体或终章目前的期数。handler 只保留角色/曲名查询解析和 `AutoQuery` 的规范化。
- `render/event/worldbloom.go`：World Link 章节通用规则（默认章节、最近已开始章节、按章节号/角色查找、终章判断、`wl<N>` 解析）和活动标签 `Label`，组卡和冲榜共用。
- `render/event/record.go`：`BuildRecordHistories` 根据快照和 `GetRankingRecords`/资源宝箱构建活动记录的普通活动行与 World Link 章节行（排名边界过滤、称号回填档位、排序、区服排名说明）；handler 只负责解析快照、选 provider 和生成名片头部。
- `render/deck/event_planner.go`：活动规划（`/活动规划`）的计算全部在 `deck.Controller.BuildEventPlannerRequest`：按组卡查询定活动（指定活动、属性/团体/World Link 期数的模拟活动、或当前排名开放的活动）、目标 PT（直接给出，或经 tracker 读 T 名榜线；World Link 活动默认读章节榜，`总榜` 读全活动榜）、当前 PT（直接给出，或经 tracker 按绑定 UID 查询，查不到按 0 计并给出提示）、每日所需 PT、曲目列表（显式曲目、组卡查询的曲目，或默认的虾/龙/野车）、逐曲组卡推荐和火数行，最后组装 `drawing.EventPlannerRequest`，出图经 `RenderEventPlannerImage`。它只经 `EventPlannerSources` 读数据：区服 provider 的 `Events()`、绑定了请求 ctx 的 tracker、以及曲名解析回调（复用组卡的 `resolveDeckMusicSelection`）；时间可由 `Now` 注入。handler 的 `event_planner.go` 只保留触发词、参数解析（目标/当前 PT、火数、曲目、组卡选项）、按参数构造基础 `AutoQuery`、角色查询解析（与组卡共用 `resolveDeckCharacterSelections`）和 provider 选择；`handler/testdata/event_planner_payload.golden.json` 固定了端到端的 Drawing 请求与错误文案。

**角色与生日主数据路径：** handler 与 requestbuilder 的非测试代码不 import 任何 `database/*` 包。按名字查角色（养成区域/羁绊、组卡 World Link 角色、生日）走 `provider.LookupCharacterIDs`：由 `services_characters.go` 的 `characterResolver` 完成：先在 `RegionSet.Region(region)`（只取该区服的 provider，不替换成其他区服）的 `Characters().List` 中匹配，没有命中再在 `RegionSet.Ordered()`（JP、CN、TW、EN、KR 顺序）的全部区服中匹配；名字比较忽略大小写和空白，覆盖本名、英文名及其拼接形式（`provider.CharacterNames`）。逮捕的挑战角色名按同一区服顺序取第一个认识该角色的 provider 的全名。生日的生日卡（`Cards().Filter` 按角色和 `rarity_birthday`，按发布时间排序）与角色颜色（`Characters().GetColorCode`，缺省 `#FFFFFF`）读请求区服的 provider；区服没有 provider 时生日卡返回 Misconfigured，完全没有 provider 时角色查询与生日返回 Misconfigured。

**自定义个人信息：** 资源解析在 `render/profile/custom_profile_resources.go`（`Controller.BuildCustomProfileResources`），渲染经 `Controller.RenderCustomProfileCardImage`，handler 只负责目标解析、抓取 profile、审核和错误映射。所有 master 行（`customProfile*`、`omikujis`、剧情收藏、称号背景/文字层）只从该区服注册在 profile controller 上的数据源读取（`ProviderAdapter.CustomProfileMasterRows` → provider 行存储：DB 优先，其次 provider 自己配置的本地 masterdata），没有独立的文件加载器、目录探测或包级缓存，行缓存与失效归 provider（masterdata 重置时一并清理）；返回给 Drawing 的行是克隆。区服没有数据源时报错，不会用其他区服的行。称号请求用同一数据源的 `renderhonor.Builder` 构建。

### 8.3 render — 渲染子系统

```
internal/pjsk/render/
├── app/app.go            # App 结构体：组合根，包含所有 Controller 字段
├── source/               # 数据源注册中心；BindContext / BindContextAs 是 Controller.WithContext 的逐请求克隆
├── masterdata/           # Masterdata 类型定义
├── snapshot/             # 用户游戏快照（live + local fallback）
├── provider/             # 大型 Masterdata 数据 Provider（DB/local 双源）
├── cachefill/            # DB 缓存回填协调：同 key 并发共享一次查询，失败后 5s 内不重试
├── releasecheck/         # 资源版本检查
├── common/               # 共享工具（卡图缩略图；RenderImage：Build* → Generate*Image 的共用出图路径）
├── assets/               # 素材管理：路径选择先探本地根，无本地根（或全部未命中）时按 assets 槽位的目录列举（缓存 listing_ttl、宽目录一次递归列举）判存在并纠正大小写，HEAD 仅作无法列举目录的兜底；连续 3 次失败后熔断 30s
│
│   ── 功能模块（其中 vlive 为文本模块） ──
├── card/                 # 卡片（detail, list, box）
├── costume/              # 3D 服装 / 预览
├── inventory/            # 库存分类查询
├── music/                # 曲目（detail, list, chart, progress, rewards）
├── event/                # 活动（detail, list, record）
├── gacha/                # 卡池（detail, list）
├── deck/                 # 组卡推荐
├── education/            # 教育系统（挑战赛, 加成, 区域道具, 羁绊, 领队统计）
├── score/                # 分数（control, custom-room, music-meta, music-board）
├── sk/                   # SK 排名（line, query, check-room, speed, trace, winrate）
├── honor/                # 称号
├── profile/              # 个人名片、自定义个人信息资源
├── stamp/                # 贴纸
├── misc/                 # 杂项（角色生日）
├── mysekai/              # MySekai（资源, 家具, 大门, 唱片, 对话, 转换器配方）；master 表经 provider 原始行存储读 DB（database_store.go），本地 JSON 仅 allow_fallback 时兜底
└── vlive/                # Virtual Live（当前仅文本查询）
```

每个模块通常包含：
- `controller.go` — 对外暴露的 Controller 方法
- `builder.go` — 构建渲染请求 payload
- 其余文件按模块需要拆分（如 `lookup.go`、`parser.go`、`adapter_provider.go`、`types.go`）

### 8.4 chartstyle — 谱面风格工具

```
internal/pjsk/chartstyle/
└── style.go              # 谱面风格路径解析与映射
```

---

## 9. 已知问题 & 技术债

### ⚠ 结构问题

| 问题 | 位置 | 说明 |
|------|------|------|
| `exports/` 混合导出与临时产物 | `exports/`（本地目录，不入 Git） | 作为 `cmd/importer` 输入的 legacy JSON 快照，尚未形成清晰约束与归档规则 |

### ⚠ 技术债

| 项目 | 说明 |
|------|------|
| 本地用户快照 | `render/snapshot/local.go` 读取本地 JSON 文件（user.json, music_metas.json, mysekai.json），应迁移至 DB 驱动 |
| Deck 引擎 | 简化版实现，原生 CGo 引擎未迁入 |
| Profile 扩展命令未完成 | `internal/pjsk/handler/profile_family.go` 等 | 绑定/解绑/默认绑定、`swap bind`（`profile/bind/swap`）、隐藏/展示抓包、按暴露方式拆分的隐藏/展示（游戏 UID、活动排名、个人信息、逮捕，`/隐藏全部`、`/隐私设置`；`profile_settings.go`）、注册时间（`arrest.go`）已接入；服务状态、抓包模式尚无对应命令 |

---

## 10. 构建 & 测试

```bash
# 构建主服务
go build .

# 运行全部测试
go test ./...

# 单独测试各子系统
go test ./api/public/...                     # 公开 API（pjsk alias, chunithm）
go test ./api/bot/...                        # Bot 端点（auth + pjsk）
go test ./internal/pjsk/parser/...          # 指令解析器
go test ./internal/pjsk/handler/...         # Handler 子系统
go test ./internal/pjsk/render/...          # 渲染子系统
```

> 说明：当前仓库默认 `go test ./...` 已可直接通过；`integration` 测试默认关闭，需显式设置 `HARUKI_RUN_INTEGRATION=1` 才执行。

---

## 11. 文件清单 — `api/` 职责对照

### api/（共享层，package api）

| 文件 | 职责 |
|------|------|
| `helper.go` | 通用响应构建、`InternalAuth`（内部 API 鉴权）、`WithCacheOptions` |
| `struct.go` | 通用结构体、错误常量 |
| `bot_session_middleware.go` | `BotSessionVerifier`（JWT+Redis 会话校验），适用于 `/api/v2/bot/:botId/*` |

### api/public/pjsk/（package pjsk）

| 文件 | 职责 | 关联路由 |
|------|------|----------|
| `route.go` | 公开别名路由注册 | `/api/v2/public/pjsk/alias/*` |
| `alias.go` | 别名查询 Handler | `/api/v2/public/pjsk/alias/*` |
| `struct.go` | 别名请求/响应结构体 | — |
| `helper.go` | PJSK 公开端点通用 Helper | — |
| `alias_test.go` | 别名公开 API 测试 | — |

### api/public/chunithm/（package chunithm）

| 文件 | 职责 | 关联路由 |
|------|------|----------|
| `route.go` | CHUNITHM 公开路由注册 | `/api/v2/public/chunithm/*` |
| `alias.go` | 别名查询 Handler | `/api/v2/public/chunithm/alias/*` |
| `music.go` | 曲目查询 Handler | `/api/v2/public/chunithm/music/*` |
| `struct.go` | 请求/响应结构体 | — |
| `helper.go` | CHUNITHM 通用 Helper | — |
| `public_query_test.go` | 公开查询 API 测试 | — |

### api/bot/auth/（package auth）

| 文件 | 职责 | 关联路由 |
|------|------|----------|
| `route.go` | 路由注册入口（user / internal / statistics 三组） | — |
| `user.go` | 公开路由注册（AuthV3 登录 + 注销） | `/api/v3/bot/:bot_id/auth`, `/api/v3/bot/:bot_id/logout` |
| `credential.go` | credential 校验（bcrypt / 常量时间比较） | — |
| `session.go` | credential JWT 解析、所有者封禁检查、注销 Handler | — |
| `session_v3.go` | AuthV3 登录 Handler（Noise NK 通道，nonce 单次消费，请求上下文绑定） | — |
| `internal.go` | 内部 session 验证 | `/internal/bot/verify-session` |
| `statistics.go` | 统计上报 Handler | `/internal/bot/statistics/record/:botID` |
| `ipban_admin.go` | 登录失败自动封禁的管理接口（`internal/core/authban`） | `/internal/bot/auth-bans` |
| `telemetry.go` / `telemetry_dispatcher.go` | Bot 遥测采集与转发 | — |
| `struct.go` / `helper.go` | 结构体与辅助函数 | — |

### api/trust/（package trust）

| 文件 | 职责 | 关联路由 |
|------|------|----------|
| `keyset.go` | 原样转发离线签名的信任密钥集，按 mtime 热重载 | `/api/v3/trust/keyset` |

### api/bot/pjsk/（package pjsk）

| 文件 | 职责 | 关联路由 |
|------|------|----------|
| `handler.go` | `makeBotHandler`、MsgPack/JSON 请求解码、handler registry 派生路由注册、manifest 端点；把 `BotCommandRequest` 映射为 `election.Request`（`electionRequest`），按请求选择回显变体（`responseFor`），500 panic 信封经 `election.Options.PanicResult` 注入 | `/api/v2/bot/:botId/pjsk/*`, `/api/v2/bot/:botId/command/manifests` |
| `session_payload.go` | `verifyBotSessionFromPayload`：从解密后请求体的 `session_token` 校验 Bot 会话（`api.BotSessionVerifier`） | — |
| `replay.go` | Noise 通道重放保护（timestamp/nonce 窗口 + SET NX） | — |
| `bot_response_envelope.go` | 响应封装 | — |
| `command_trace.go` | 命令执行追踪接入 | — |
| `error_reply.go` / `param_guidance.go` | 错误回复（带类型错误、上游分类、按路由的参数引导、按 `enableParamEcho` 决定是否回显用户输入、最终脱敏） | — |
| `route_deps.go` | `BotRouteDeps`：路由注入的依赖（handler `Runtime`、只读与 3D 预览开关、bot 主人封禁检查、共享的生日订阅服务与 HMES 公开地址），由 `internal/server/bot_route_deps.go` 每进程构建一次 | — |
| `birthday_monitor.go` | MySekai 生日订阅推送（使用 `BotRouteDeps.Birthday` 中共享的订阅服务，地图渲染走 `Runtime.RenderMySekaiMap`） | — |
| `seed.go` | 从 handler registry 同步 command manifest 到 bot DB | — |
| `struct.go` | `BotCommandRequest`、`ManifestEntry`、`ManifestResponse` | — |

多 bot 响应选举与请求守卫在 `internal/bot/election`（package election）：`election.go`（Redis 选举协调、执行/发布/判定、`GuardElection` 回退）、`roster.go`（群成员 roster）、`key.go`（与传输无关的命令身份与 Redis key）、`guard.go` / `guard_cleanup.go`（事件级去重锁与按用户限速，生日订阅路由也用它）、`types.go`（`Request`、共享结果 `Result` 及其 msgpack 编码）、`contract.go`（`ContractParts`，双跑期间冻结的脚本/key/TTL）。等待策略只决定何时调用 decide 脚本，不改变脚本与结果：窗口仍是普通定时器；窗口结束后，执行者在自身发布结果前不轮询 decide（此时 ready 为 0，decide 只会答复“等待”，abort 只能由 owner 发起），只保留 250 ms 的慢速兜底轮询以发现状态 key 丢失（TTL 到期、驱逐）；跟随者按 25 ms 起、指数退避到 100 ms 轮询。同一 `Coordinator`（同进程）内按 state key 的本地广播（`wakeup.go`，只在有等待者时持有条目）在本地发布或中止、本地 decide 得到终态、本地 leave 后立即唤醒同一选举的等待者；共享 Redis 的其他进程（如 haruki-cloud-events、双跑的另一代 Cloud）收不到本地信号，依靠退避轮询，最多晚约 100 ms 察觉状态变化。`api/bot/pjsk` 只把 `BotCommandRequest` 映射成 `election.Request`、编码响应信封，并经 `election.Options.PanicResult` 注入 500 panic 信封；`redis_contract_test.go` 合并 replay 部分后校验契约指纹。

---

## 12. 相关文档索引

| 文档 | 说明 |
|------|------|
| `docs/database-schemas.cn.md` | 数据库 Schema 详解 |
| `docs/pjsk-command-system.cn.md` | PJSK 指令解析 + 请求构建系统技术文档 |
| `docs/toolbox-api.cn.md` | 上游 Toolbox API 契约 |

---

**维护者**：Haruki-Cloud Team  
**文档版本**：v2.0  
**创建日期**：2026-03-23

### 转换器合成表

`/烤森合成表` 对应 `mysekai/convert-recipes`，不读取用户快照，仅接受可选的产物名称，按名称子串筛选，不带名称时返回全部当前有效配方；全部匹配配方按产物分类分区汇总为单张宽幅图片，同一产物的不同转换配方保留在同一分类中。Cloud 发送结构化投入、产出、图标、数量、基础耗时、转换器等级及限额，Drawing 的 `/api/pjsk/mysekai/convert-recipes` 用商店卡片风格按实际数量绘制材料图标、箭头和产物图标，不补空槽；根据结果数量采用 1~6 列，每个分类单独显示标题和数量。图片不可用时返回全部配方的文字结果。

未建模的转换器和小型名称表复用现有主数据 Registry 地址（`masterdata_registry`、组卡 Registry 或 Registry 模式音乐 meta 地址），按区服读取，使用 ETag 和 5 分钟缓存。资源盒按用途和 ID 匹配，数据库查询仅取转换器消耗、产出两个用途。Registry 包装层参与现有主数据更新失效机制，继续保留 DB/local 分层、连接池和缓存填充行为。

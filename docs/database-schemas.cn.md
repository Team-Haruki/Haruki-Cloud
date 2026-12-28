# Haruki-Cloud 数据库 Schema 文档

> 最后更新：2026-10-09（v1.4）

---

## 1. 概览

项目使用 **[Ent ORM](https://entgo.io/)** 管理所有数据库 Schema。Schema 定义（Go 结构体）位于 `ent/<module>/schema/`，通过 `go generate` 自动将其编译为完整的 CRUD 客户端代码，输出至 `database/<module>/`。

### 数据库模块一览

| 模块 | Schema 目录 | 生成目录 | 数据库 | 表数量 |
|------|-------------|----------|--------|--------|
| **bot** | `ent/bot/schema/` | `database/bot/` | MySQL | 7 |
| **censor** | `ent/censor/schema/` | `database/censor/` | MySQL | 4 |
| **chunithm/maindb** | `ent/chunithm/maindb/schema/` | `database/chunithm/maindb/` | MySQL/PostgreSQL | 3 |
| **chunithm/music** | `ent/chunithm/music/schema/` | `database/chunithm/music/` | MySQL/PostgreSQL | 3 |
| **pjsk** | `ent/pjsk/schema/` | `database/pjsk/` | PostgreSQL | 13 |
| **sekai** | `ent/sekai/schema/` | `database/sekai/` | PostgreSQL | 107 |
| **users** | `ent/users/schema/` | `database/users/` | PostgreSQL | 1 |

---

## 2. 代码生成工作流

每个模块的目录结构如下：

```
ent/<module>/
  schema/          # Schema 定义（手工维护）
    *.go
  cmd/entc.go      # 代码生成入口（//go:build ignore）
  generate.go      # //go:generate go run -mod=mod ./cmd/entc.go
```

生成命令：

```bash
# 重新生成单个模块
go generate ./ent/bot/...
go generate ./ent/pjsk/...
go generate ./ent/sekai/...
# 以此类推
```

`cmd/entc.go` 指定输出包路径和目标目录：

```go
entc.Generate("./schema", &gen.Config{
    Package: "haruki-cloud/database/<module>",
    Target:  "../../database/<module>",
})
```

生成产物包括：完整 CRUD 方法、条件查询构建器、类型安全的 Edge 遍历、迁移 SQL、断言工具（`IsNotFound`）等。

---

## 3. Bot 数据库（`database/bot/`）

**用途**：Bot 账号管理 + 请求统计

### 3.1 `user` 表

| 字段 | 类型 | 约束 | 说明 |
|------|------|------|------|
| `id` | auto | PK | 自动主键 |
| `owner_user_id` | int64 | UNIQUE index | 所属用户 ID（绑定到 users 表） |
| `bot_id` | int | UNIQUE | Bot 数字 ID，业务主键 |
| `credential` | string(512) | optional | Bot 凭据（AES 加密后存储） |

### 3.2 `daily_requests` 表

| 字段 | 类型 | 约束 | 说明 |
|------|------|------|------|
| `id` | auto | PK | 自动主键 |
| `date_key` | date | UNIQUE, immutable | 日期（MySQL DATE 类型） |
| `count` | int | default 0 | 当日请求总计 |

### 3.3 `hourly_requests` 表

| 字段 | 类型 | 约束 | 说明 |
|------|------|------|------|
| `id` | auto | PK | 自动主键 |
| `hour_key` | datetime | UNIQUE, immutable | 小时键（MySQL DATETIME 类型） |
| `count` | int | default 0 | 当小时请求总计 |

### 3.4 `requests_ranking` 表

| 字段 | 类型 | 约束 | 说明 |
|------|------|------|------|
| `id` | auto | PK | 自动主键 |
| `bot_id` | int | UNIQUE | Bot 数字 ID |
| `counts` | int64 | optional | 累计请求总量 |

### 3.5 `command_manifests` 表

Bot 客户端启动时下载的指令路由表，每行对应一个 API 端点。管理员可在数据库中调整 `command_priority` 改变前缀匹配顺序。首次启动时由 `SeedCommandManifests` 自动填充当前版本注册的默认记录（数量随路由注册变化）。

| 字段 | 类型 | 约束 | 说明 |
|------|------|------|------|
| `id` | auto | PK | 自动主键 |
| `command_prefixes` | JSON `[]string` | NOT NULL | 触发前缀列表，如 `["/查卡","/card"]` |
| `command_priority` | int | default 0 | 匹配优先级，越大越优先 |
| `command_mode` | string(16) | NOT NULL | 请求方法，如 `"GET"` |
| `command_module` | string(64) | NOT NULL | 功能模块，如 `"pjsk"` |
| `command_path` | string(256) | NOT NULL | 路径（无前导斜杠），如 `"card/detail"` |
| `command_additional_params` | JSON `[]string` | optional | 端点额外接受的参数名列表 |

唯一索引：`(command_module, command_path)`

### 3.6 `command_logs` 表

Bot 命令调用记录，由 `api/bot/auth/telemetry.go` 的 `RecordCommandLog` 写入。

| 字段 | 类型 | 约束 | 说明 |
|------|------|------|------|
| `id` | auto | PK | 自动主键 |
| `platform` | string(32) | default "" | IM 平台，如 `qq` |
| `pid` | string(64) | default "" | Bot 平台实例标识 |
| `gid` | string(128) | default "" | 平台群号 |
| `uid` | string(128) | default "" | 平台用户 ID |
| `command` | string(128) | default "" | 命中的命令 |
| `created_at` | time | immutable | 记录时间 |

索引：`pid`、`gid`、`uid`、`created_at`（各自单列）。`platform`、`command` 两个单列索引没有读者，已从 schema 移除；ent 自动迁移不会删索引，已有库需手动执行：PostgreSQL（生产）用 `DROP INDEX CONCURRENTLY IF EXISTS commandlog_platform;` 与 `DROP INDEX CONCURRENTLY IF EXISTS commandlog_command;`，MySQL 用 `DROP INDEX commandlog_platform ON command_logs;` 与 `DROP INDEX commandlog_command ON command_logs;`（Cloud 与 Toolbox 的 `ent/bot/schema/commandlog.go` 必须同时去掉这两个索引后再执行，否则另一方的 `Schema.Create` 会重新建回来）。

保留期：API 角色的可写节点每天运行一次 `internal/bot/commandlogs.Retention`，按 `created_at` 从旧到新分批删除早于 `haruki_bot.command_log_retention.days`（默认 180 天，负数关闭）的行，每批 `batch`（默认 5000）行、批间暂停 `batch_pause`（默认 1s）；`node.read_only` 节点不运行。每次运行写一行汇总日志，累计计数见诊断监听 `/debug/vars` 的 `command_log_retention`。

### 3.7 `bot_app` 表

平台应用（QQ 官方机器人的 AppID、Discord 应用、Telegram 机器人）登记给哪个 Bot。一个 Bot 可以有多个应用，一个应用只属于一个 Bot。Cloud 只读，用法见 [architecture.cn.md](architecture.cn.md) 第 4.2 节“机器人应用核对”。

| 字段 | 类型 | 约束 | 说明 |
|------|------|------|------|
| `id` | auto | PK | 自动主键 |
| `bot_id` | int | NOT NULL | Bot 数字 ID（`user.bot_id`） |
| `platform` | string(32) | NOT NULL | 请求里的平台：`qqbot`、`discord`、`telegram` |
| `app_id` | string(32) | NOT NULL | 平台上的应用 ID：AppID、Discord 应用 ID、Telegram 机器人的用户 ID |
| `display_name` | string(128) | default "" | 显示给用户的机器人名称 |
| `enabled` | bool | default true | 停用后，这个应用的请求不通过核对 |
| `note` | string(256) | default "" | 备注 |
| `created_at` | time | immutable, default now | 登记时间 |

唯一索引：`(platform, app_id)`；普通索引：`bot_id`。

手动登记：`INSERT INTO bot_app (bot_id, platform, app_id, display_name) VALUES (<bot_id>, 'qqbot', '<AppID>', '<名称>');`，30 秒内生效。`scripts/provision_bot --rebind` 更换 `bot_id` 时会一起更新这张表。

---

## 4. Censor 数据库（`database/censor/`）

**用途**：内容审核记录（**API 层已删除，DB 层保留**）

### 4.1 `name_log` 表

| 字段 | 类型 | 约束 | 说明 |
|------|------|------|------|
| `id` | int | PK, immutable | 主键 |
| `user_id` | string(30) | optional | 平台用户 ID |
| `name` | string(300) | optional | 被审核的昵称 |
| `haruki_user_id` | int | optional | Haruki 用户 ID（index） |
| `time` | timestamp | optional | 审核时间 |
| `result` | string(10) | optional | 审核结果码 |

索引：`haruki_user_id`

### 4.2 `censor_result` 表

| 字段 | 类型 | 约束 | 说明 |
|------|------|------|------|
| `id` | int | PK, immutable | 主键 |
| `name` | string(300) | NOT NULL | 被审核内容 |
| `result` | int | optional | 审核结果整数码 |
| `time` | timestamp | optional | 审核时间 |

### 4.3 `short_bio` 表

| 字段 | 类型 | 约束 | 说明 |
|------|------|------|------|
| `id` | int | PK, immutable | 主键 |
| `user_id` | string(30) | optional | 平台用户 ID |
| `content` | string(500) | optional | 短简介内容 |
| `haruki_user_id` | int | optional | Haruki 用户 ID（index） |
| `result` | string(10) | optional | 审核结果码 |

索引：`haruki_user_id`

### 4.4 `image_mod_verdict` 表

个人信息背景的图片审核结果缓存，由 `utils/censor`（`CensorImageContent`）读写。
Cloud 只下载一次背景图，把重新编码后的 JPEG 字节以 `FileContent`（base64）送腾讯
IMS，存储的也是这同一份字节；缓存键是这份字节的 SHA-256，不再按 URL。缓存有效期
默认 7 天（`censor.DefaultImageVerdictTTL`），过期后同一份字节会重新送审并覆盖这一行。
IMS 出错或超时一律拒绝上传（不计违规次数），失败结果不写缓存。

| 字段 | 类型 | 约束 | 说明 |
|------|------|------|------|
| `id` | int | PK, immutable | 主键 |
| `content_sha256` | string(64) | NOT NULL, UNIQUE | 送审字节的 SHA-256（小写十六进制） |
| `haruki_user_id` | int | optional | 最近一次提交该图片的 Haruki 用户 ID（index） |
| `result` | string(20) | NOT NULL | 审核建议：`Pass` / `Review` / `Block` |
| `checked_at` | time | default now | IMS 给出结论的时间，用于判断是否过期 |

旧的按 URL 缓存的 `image_mod_cache` 表已不再读写；auto-migrate 不会删表，确认无用后可手动 `DROP TABLE image_mod_cache`。

---

## 5. CHUNITHM 数据库（分两库）

CHUNITHM 数据分为两个独立数据库：**maindb**（用户数据）和 **music**（曲目数据）。

### 5.1 maindb（`database/chunithm/maindb/`）

**用途**：用户账号绑定 + 曲目别名

#### `chunithm_bindings` 表

| 字段 | 类型 | 约束 | 说明 |
|------|------|------|------|
| `id` | auto | PK | 自动主键 |
| `haruki_user_id` | int | — | 用户 ID（关联 users 表） |
| `server` | string(10) | — | 服务器区域（如 jp） |
| `aime_id` | string(50) | — | 用户 Aime ID |

唯一索引：`(haruki_user_id, server)`

#### `chunithm_default_servers` 表

| 字段 | 类型 | 约束 | 说明 |
|------|------|------|------|
| `id` | auto | PK | 自动主键 |
| `haruki_user_id` | int | UNIQUE | 用户 ID（关联 users 表） |
| `server` | string(10) | — | 默认服务器区域 |

#### `chunithm_music_aliases` 表

| 字段 | 类型 | 约束 | 说明 |
|------|------|------|------|
| `id` | int64 | PK, immutable | 主键 |
| `music_id` | int | — | 曲目 ID |
| `alias` | string(100) | — | 别名字符串 |

唯一索引：`(music_id, alias)`

### 5.2 music（`database/chunithm/music/`）

**用途**：曲目信息 + 难度数据 + 谱面数据

#### `music` 表（ChunithmMusic）

| 字段 | 类型 | 约束 | 说明 |
|------|------|------|------|
| `id` | auto | PK | 自动主键 |
| `music_id` | int | UNIQUE, immutable | 曲目 ID（业务主键） |
| `title` | string(255) | — | 曲名 |
| `artist` | string(255) | — | 艺术家 |
| `category` | string(50) | optional | 分类 |
| `version` | string(10) | optional | 首次收录版本 |
| `release_date` | time | optional | 发布日期（用于过滤未发布曲目） |
| `is_deleted` | bool | default false | 是否已删除 |
| `deleted_version` | string(10) | optional | 删除时的版本 |

#### `music_difficulties` 表（ChunithmMusicDifficulty）

| 字段 | 类型 | 约束 | 说明 |
|------|------|------|------|
| `id` | auto | PK | 自动主键 |
| `music_id` | int | — | 曲目 ID |
| `version` | string(10) | — | 版本号（同一曲多版本） |
| `diff0_const` | float64 | optional | BASIC 定数 |
| `diff1_const` | float64 | optional | ADVANCED 定数 |
| `diff2_const` | float64 | optional | EXPERT 定数 |
| `diff3_const` | float64 | optional | MASTER 定数 |
| `diff4_const` | float64 | optional | ULTIMA 定数 |

唯一索引：`(music_id, version)`

#### `chart_data` 表（ChunithmChartData）

| 字段 | 类型 | 约束 | 说明 |
|------|------|------|------|
| `id` | auto | PK | 自动主键 |
| `music_id` | int | — | 曲目 ID |
| `difficulty` | int | — | 难度等级（0=BASIC … 4=ULTIMA） |
| `creator` | string(100) | optional | 谱面制作者 |
| `bpm` | float64 | optional | BPM |
| `tap_count` | int | optional | TAP 数量 |
| `hold_count` | int | optional | HOLD 数量 |
| `slide_count` | int | optional | SLIDE 数量 |
| `air_count` | int | optional | AIR 数量 |
| `flick_count` | int | optional | FLICK 数量 |
| `total_count` | int | optional | 总 note 数 |

唯一索引：`(music_id, difficulty)`

---

## 6. PJSK 数据库（`database/pjsk/`）

**用途**：Project SEKAI 别名系统 + 用户绑定 + 偏好设置

### 6.1 `alias` 表（全局别名）

| 字段 | 类型 | 约束 | 说明 |
|------|------|------|------|
| `id` | int64 | PK | 主键 |
| `alias_type` | string(20) | — | 别名类型（music / character） |
| `alias_type_id` | int | — | 游戏内 ID |
| `alias` | string(500) | — | 别名字符串 |

唯一索引：`(alias_type, alias_type_id, alias)`

### 6.2 `group_alias` 表（群组私有别名）

| 字段 | 类型 | 约束 | 说明 |
|------|------|------|------|
| `id` | auto | PK | 自动主键 |
| `platform` | string(20) | — | 平台（如 qq） |
| `group_id` | string(50) | — | 群组 ID |
| `alias_type` | string(20) | — | 别名类型 |
| `alias_type_id` | int | — | 游戏内 ID |
| `alias` | string(500) | — | 别名字符串 |

唯一索引：`(platform, group_id, alias_type, alias_type_id, alias)`

### 6.3 `game_accounts` 表（PJSK 游戏账号）

| 字段 | 类型 | 约束 | 说明 |
|------|------|------|------|
| `id` | int | PK | 主键 |
| `user_id` | string(30) | — | PJSK 游戏内 UID |
| `server` | string(2) | — | 服务器区域（jp/cn/tw/en/kr） |
| `bg` | JSONB | optional | 个人信息背景图设置（`schema.ProfileBG`，JSON 与 `drawing.ProfileBgSettings` 完全一致） |

唯一索引：`(server, user_id)`  
Edge：`← user_bindings`（一对多）

补充说明：

1. `game_accounts` 是当前 PJSK 账号身份与背景图的唯一持久化表。
2. 2026-04-23 起服务启动阶段不再执行 legacy 回填，默认假设线上数据已完成一次性迁移。

### 6.4 `user_bindings` 表（PJSK 用户绑定）

| 字段 | 类型 | 约束 | 说明 |
|------|------|------|------|
| `id` | int | PK | 主键 |
| `haruki_user_id` | int | — | Haruki 用户 ID（关联 users 表） |
| `game_account_id` | int | FK, nullable | 指向 `game_accounts.id` |
| `display_order` | int | default 0 | 绑定列表中的持久化排序 |
| `uid_visible` | bool | nullable（总是写入） | 回复和图片里是否显示完整游戏 UID（`/隐藏id`） |
| `sk_visible` | bool | nullable（总是写入） | 其他人能否通过 @ 查询活动排名（`/隐藏sk`） |
| `profile_visible` | bool | nullable（总是写入） | 其他人能否通过 @ 查看个人信息和用该账号数据生成的结果（`/隐藏个人信息`） |
| `arrest_visible` | bool | nullable（总是写入） | 其他人能否通过 @ 逮捕（`/隐藏逮捕`） |
| `suite_visible` | bool | default true | 是否公开展示抓包 / suite 数据（也挡住本人查询） |
| `mysekai_visible` | bool | default true | 是否公开展示 MySekai 私有数据（也挡住本人查询） |
| `verified` | bool | default false | 当前绑定账号是否已验证 |

唯一索引：`(haruki_user_id, game_account_id)`  
Edge：

1. `→ game_accounts`（多对一，`game_account_id`）
2. `→ user_default_bindings`（一对多）

可见性分项（`uid_visible`、`sk_visible`、`profile_visible`、`arrest_visible`）：

1. 3.9.0 之前只有一个 `visible`，`false` 时隐藏全部。3.9.0 起每种暴露方式一个开关，`/隐藏全部`、`/显示全部` 一次改四个；当时用 `visible` 初始化了四个分项。
2. 任何分项变化都同时写全部四项；新建绑定在创建时就写入四项（`accountdata.NewBindingVisibility`：只隐藏 UID，sk、个人信息、逮捕三项显示）。导入工具按导出数据的单个 `visible` 写四项。抓包和烤森开关不变。
3. 读取时 `NULL` 分项按“隐藏”处理（`bindingVisibility`）。只有 3.9.0 之前的二进制会写出 `NULL`，按隐藏处理不会比用户的设置暴露更多。
4. **`visible` 列已在 3.12.0 删除。** ent 的 auto-migrate 不会自己删列，所以由 `accountdata.DropLegacyVisibleColumn` 在 auto-migrate 之后（只在可写节点，`migratePJSKData`）执行：列还在时先把仍为 `NULL` 的分项按 `visible` 补齐（即 3.9.0 的初始化最后再跑一次），再 `ALTER TABLE user_bindings DROP COLUMN visible`，同一个事务；列已经不在时什么都不做，每次启动都可以执行。只读节点跳过，由主库复制过去。删列不是“只加不减”的变更：升级必须整体停旧起新，新版本启动后不能再有旧版本的 API 进程连着这个库（旧版本建绑定时还会写 `visible`，删列后会失败）。生产上 API 只有一个实例，按容器替换，本来就是这样；events 角色不碰 `user_bindings`。
5. **回滚限制**：删列之后不能再回滚到 3.9.0 之前的版本。那些版本只认 `visible`，它们的 auto-migrate 会以默认值 `true` 重新加回这一列，结果所有绑定都按“全部显示”处理。回滚到 3.9.0~3.11.x 是安全的：它们同样会加回 `visible`（全部为 `true`），但只在分项为 `NULL` 时读它，而删列前已经补齐，没有 `NULL`；再升级时这一列会被再次删除。

### 6.5 `user_default_bindings` 表（默认绑定指针）

| 字段 | 类型 | 约束 | 说明 |
|------|------|------|------|
| `id` | int | PK | 主键 |
| `haruki_user_id` | int | — | Haruki 用户 ID |
| `server` | string(7) | — | 服务器（jp/cn/tw/en/kr/default） |
| `binding_id` | int | FK, CASCADE | 指向 `user_bindings.id` |

唯一索引：`(haruki_user_id, server)`  
Edge：`← user_bindings`（多对一，CASCADE 删除）

### 6.6 `user_preferences` 表

| 字段 | 类型 | 约束 | 说明 |
|------|------|------|------|
| `id` | auto | PK | 自动主键 |
| `haruki_user_id` | int | UNIQUE | Haruki 用户 ID |
| `settings` | JSONB | NOT NULL | 用户设置聚合 JSON（`UserSettings`） |

补充说明：

1. `settings` 当前承载 `pjsk_enabled_difficulties`、`noncompliant_bg_count`、`time_zone`、`chart_style`、`sk_layout` 等配置。
2. 新增设置项通过 JSONB 向后兼容，不再为每个选项单独开列。
3. JSON 列的值类型（`UserSettings`、`ProfileBG`、`MusicDifficulty`）由 `ent/pjsk/schema` 自己定义，不引用 `internal/pjsk/drawing` 或 `internal/pjsk/sekai`；字段名、tag 和枚举字符串就是存储格式，改动需要数据迁移。`accountdata/stored_types.go` 负责和领域类型互转，`stored_types_test.go` 用旧数据样本校验编码逐字节不变。

### 6.7 `alias_admins` 表（别名管理员）

| 字段 | 类型 | 约束 | 说明 |
|------|------|------|------|
| `id` | auto | PK | 自动主键 |
| `haruki_user_id` | int | UNIQUE | Haruki 用户 ID（一人一条） |
| `name` | string(100) | — | 管理员昵称 |

### 6.8 `pending_alias` 表（待审核别名）

| 字段 | 类型 | 约束 | 说明 |
|------|------|------|------|
| `id` | int64 | PK | 主键 |
| `alias_type` | string(20) | — | 别名类型 |
| `alias_type_id` | int | — | 游戏内 ID |
| `alias` | string(100) | — | 别名字符串 |
| `submitted_by` | string(100) | — | 提交者标识 |
| `submitted_at` | time | — | 提交时间 |

唯一索引：`(alias_type, alias_type_id, alias)`

补充说明：

1. 当前 PJSK 别名审核采用“一条别名一条待审记录”的写入方式
2. `/music alias add` 与 `/chara alias add` 都不会直接写入正式 `alias` 表，而是先写入这里
3. 当前审核链路已使用 `alias_type = music | character`

### 6.9 `rejected_alias` 表（已拒绝别名）

| 字段 | 类型 | 约束 | 说明 |
|------|------|------|------|
| `id` | int64 | PK | 主键 |
| `alias_type` | string(20) | — | 别名类型 |
| `alias_type_id` | int | — | 游戏内 ID |
| `alias` | string(100) | — | 别名字符串 |
| `reviewed_by` | string(100) | — | 审核者标识 |
| `reason` | string(255) | — | 拒绝原因 |
| `reviewed_at` | time | — | 审核时间 |

补充说明：

1. `reviewed_by` 保存审核者标识文本
2. 审核权限本身通过 `alias_admins.haruki_user_id` 与 `users.id` 关联判定

### 6.10 `alias_submission_bans` 表（别名提交封禁）

禁止提交新别名的 IM 用户，由 `internal/pjsk/alias` 的审核逻辑维护。

| 字段 | 类型 | 约束 | 说明 |
|------|------|------|------|
| `id` | auto | PK | 自动主键 |
| `platform` | string(20) | — | IM 平台 |
| `platform_user_id` | string(100) | — | 平台用户 ID |
| `banned_by` | string(100) | — | 操作者标识 |
| `banned_at` | time | — | 封禁时间 |

唯一索引：`(platform, platform_user_id)`

### 6.11 `mysekai_birthday_subscriptions` 表（MySekai 生日素材监控）

每个 PJSK 账号当前生效的生日素材监控（`internal/pjsk/subscription`）。`(region, uid)` 唯一，新建监控会覆盖旧监控。

| 字段 | 类型 | 约束 | 说明 |
|------|------|------|------|
| `id` | int | PK | 主键 |
| `region` | string(7) | — | 区服 |
| `uid` | string(30) | — | 游戏 UID |
| `platform` / `platform_user_id` / `platform_group_id` | string | — | 订阅者与推送群 |
| `cloud_bot_id` / `self_id` | string(64) | — | 推送使用的 Bot |
| `materials` | JSON `[]string` | — | 监控的素材 |
| `token` | string(128) | — | 订阅令牌 |
| `active` | bool | default true | 是否生效 |
| `expires_at` | time | — | 过期时间 |
| `created_at` / `updated_at` | time | — | 创建 / 更新时间 |
| `cancelled_at` | time | optional | 取消时间 |

唯一索引：`(region, uid)`；另有 `(platform, platform_user_id)`、`platform_group_id`、`cloud_bot_id`、`self_id`、`expires_at`、`active` 索引。

### 6.12 `mysekai_birthday_subscription_events` 表

旧的无版本订阅写入的生日派对上传事件。带版本的订阅（Toolbox 保存载荷）改用 `realtime_events`。

| 字段 | 类型 | 约束 | 说明 |
|------|------|------|------|
| `id` | int | PK | 主键 |
| `subscription_id` | int | FK → `mysekai_birthday_subscriptions.id`，ON DELETE CASCADE | 所属监控 |
| `region` / `uid` | string | — | 账号 |
| `platform` / `platform_user_id` / `platform_group_id` / `cloud_bot_id` / `self_id` | string | — | 推送目标（与订阅相同） |
| `matched_material_ids` | JSON `[]int` | — | 命中的素材 ID |
| `empty_result` | bool | default false | 是否无命中 |
| `filtered_payload` | bytes | optional | 过滤后的数据 |
| `upload_time` | time | — | 数据上传时间 |
| `created_at` | time | immutable | 记录时间 |
| `acknowledged_at` | time | optional | 确认时间 |

### 6.12.1 `realtime_events` 表（实时推送事件）

events 角色投递给 Client 的事件（`internal/realtime`）。载荷仍在 Toolbox，这里只存引用；`id` 同时是 SSE 的 `id:` 与重放游标。

| 字段 | 类型 | 约束 | 说明 |
|------|------|------|------|
| `id` | bigint | PK，自增 | SSE 事件 ID |
| `topic` | string(64) | — | 事件主题（`mysekai_birthday`） |
| `subscription_id` | int | FK → `mysekai_birthday_subscriptions.id`，ON DELETE CASCADE | 所属订阅 |
| `subscription_version` | string(64) | — | 订阅版本 |
| `event_id` | string(128) | — | Toolbox 生成的事件 ID，原样保存 |
| `payload_ref` | string(512) | default "" | Toolbox 载荷引用 |
| `empty_result` | bool | default false | 是否无命中 |
| `created_at` | time | immutable | 入库时间 |
| `expires_at` | time | — | 订阅过期时间 + 10 分钟；超过 7 天后由 GC 删除 |
| `delivery_count` | int | default 0 | 投递次数 |
| `last_delivered_at` | time | optional | 最近投递时间 |
| `acked_at` | time | optional | 确认时间 |
| `superseded_at` / `superseded_reason` | time / string(32) | optional / default "" | 作废时间与原因（`replaced`、`overflow`、`delivery_limit`、`subscription_replaced`、`subscription_cancelled`） |

唯一索引：`(subscription_id, subscription_version, event_id)`（重复投递幂等）；部分索引：`(subscription_id, subscription_version, id) WHERE acked_at IS NULL AND superseded_at IS NULL`；另有 `expires_at` 索引。

### 6.13 `profile_bg_cleanups` 表（个人背景图对象清理）

上传前登记对象归属，账号引用被替换后记录待删除债务（`internal/pjsk/accountdata`）。刻意不设账号外键：删除账号不能丢弃待清理记录。

| 字段 | 类型 | 约束 | 说明 |
|------|------|------|------|
| `id` | int | PK | 主键 |
| `object_path` | string(512) | UNIQUE | 对象路径 |
| `game_account_id` | int | — | 关联游戏账号 ID（无外键） |
| `state` | enum | `uploading` / `pending` / `deleting` | 清理状态 |
| `not_before` | time | — | 最早处理时间 |
| `attempts` | int | default 0 | 已尝试次数 |
| `created_at` | time | immutable | 记录时间 |

索引：`(not_before, state)`

---

## 7. Users 数据库（`database/users/`）

**用途**：跨游戏通用用户系统，统一管理平台账号 → Haruki ID 映射及封禁状态

### `users` 表

| 字段 | 类型 | 约束 | 说明 |
|------|------|------|------|
| `id` | int | PK | 6 位随机数，业务用户 ID |
| `platform` | string(20) | — | 平台名称（如 qq、discord） |
| `user_id` | string(50) | — | 平台上的用户 ID |
| `ban_state` | bool | default false | 全局封禁 |
| `ban_reason` | string(1020) | optional | 全局封禁原因；指令层限制为 255 个 Unicode 字符 |
| `ban_expires_at` | datetime | optional, nullable | 全局封禁到期时间；空值表示永久封禁 |
| `pjsk_ban_state` | bool | default false | PJSK 功能封禁 |
| `pjsk_ban_reason` | string(255) | optional | — |
| `chunithm_ban_state` | bool | default false | CHUNITHM 功能封禁 |
| `chunithm_ban_reason` | string(255) | optional | — |
| `pjsk_main_ban_state` | bool | default false | PJSK Main 功能封禁 |
| `pjsk_main_ban_reason` | string(255) | optional | — |
| `pjsk_ranking_ban_state` | bool | default false | PJSK 排名功能封禁 |
| `pjsk_ranking_ban_reason` | string(255) | optional | — |
| `pjsk_alias_ban_state` | bool | default false | PJSK 别名功能封禁 |
| `pjsk_alias_ban_reason` | string(255) | optional | — |
| `pjsk_mysekai_ban_state` | bool | default false | PJSK MySekai 功能封禁 |
| `pjsk_mysekai_ban_reason` | string(255) | optional | — |
| `chunithm_main_ban_state` | bool | default false | CHUNITHM Main 功能封禁 |
| `chunithm_main_ban_reason` | string(255) | optional | — |
| `chunithm_alias_ban_state` | bool | default false | CHUNITHM 别名功能封禁 |
| `chunithm_alias_ban_reason` | string(255) | optional | — |

唯一索引：`(platform, user_id)`

> 细粒度封禁设计：全局封禁 + 功能维度封禁各自独立，系统可精确控制单个用户对每个游戏功能模块的访问权限。

---

## 8. Sekai Masterdata 数据库（`database/sekai/`）

**用途**：Project SEKAI 游戏数据镜像。存储 5 个区服（JP/CN/TW/EN/KR）的全量 Masterdata。

### 8.1 通用设计模式

**所有 107 张表均遵循相同模式**：

```
server_region  string     必填，区服标识（jp/cn/tw/en/kr）
game_id        int64      optional，游戏内 ID
...            其他字段   均为 optional
```

- 唯一索引：**`(game_id, server_region)`**（跨区服存储）
  - 例外：`Resourceboxdetail` 没有 `game_id`（tw/kr/cn 的 `resourceBoxDetails.json` 行无 id），
    改用非唯一索引 `(server_region, id)`：Cloud 按区服整表读取并按 `id` 排序，
    以保持导入顺序（即礼盒内容的展示顺序）
- 几乎所有字段均为 `Optional()`，字段值直接来自游戏 Masterdata JSON
- JSON 类型字段用于存储内嵌数组/对象（如 `gacha_details[]`、`skill_effects[]`）

**运行时查询示例**：

```go
// 查询日服所有卡片
cards, _ := client.Card.Query().
    Where(card.ServerRegionEQ("jp")).
    All(ctx)

// 按 game_id + 区服查单张卡
c, _ := client.Card.Query().
    Where(card.GameIDEQ(100), card.ServerRegionEQ("jp")).
    First(ctx)
```

### 8.2 核心游戏实体（8 张）

| Schema 类型 | 表名（推测） | 主要字段 | 说明 |
|------------|-------------|---------|------|
| `Card` | `cards` | `character_id`, `card_rarity_type`, `attr`, `skill_id`, `release_at`, `special_training_costs[]` | 卡片信息（含特训、技能、资产包） |
| `Event` | `events` | `event_type`, `name`, `start_at`, `aggregate_at`, `unit`, `event_ranking_reward_ranges[]` | 活动 |
| `Music` | `music` | `title`, `composer`, `lyricist`, `published_at`, `categories[]`, `infos[]` | 歌曲 |
| `Gacha` | `gachas` | `gacha_type`, `name`, `start_at`, `end_at`, `gacha_details[]`, `gacha_pickups[]` | 卡池 |
| `Skill` | `skills` | `short_description`, `description`, `skill_effects[]` | 技能 |
| `Stamp` | `stamps` | `stamp_type`, `name`, `character_id1`, `game_character_unit_id` | 贴纸 |
| `Honor` | `honors` | `honor_rarity`, `group_id`, `name`, `levels[]`, `honor_mission_type` | 称号 |
| `Gamecharacter` | `gamecharacters` | `first_name`, `given_name`, `unit`, `gender`, `height`, `figure` | 游戏角色（含体型/声部信息） |

### 8.3 卡片系统（5 张）

| Schema 类型 | 主要字段 | 说明 |
|------------|---------|------|
| `Cardraritie` | `card_rarity_type`, `seq`, `training_max_power*` | 卡片稀有度定义 |
| `Cardepisode` | `card_id`, `title`, `assetbundle_name`, `reward_resource_box_ids[]` | 卡片剧情 |
| `Cardcostume3d` | `card_id`, `costume_3d_id` | 卡片 3D 服装 |
| `Cardsupplie` | `card_supply_type`, `seq` | 卡片获取途径（供给类型） |
| `Cardmysekaicanvasbonuse` | `mysekai_canvas_bonus_type`, `bonus_rate` | 卡片烤森画布加成 |

### 8.4 角色系统（5 张）

| Schema 类型 | 主要字段 | 说明 |
|------------|---------|------|
| `Gamecharacterunit` | `game_character_id`, `unit`, `colorcode` | 角色所属组合（VS SEKAI 中可跨组合） |
| `Character2d` | `character_type`, `character_id`, `unit` | 2D 资源关联 |
| `Outsidecharacter` | `name` | 虚拟歌手（MIKU/MEIKO 等） |
| `Characterrank` | `character_id`, `character_rank`, `power_up_bonuses[]` | 角色等级（粉丝等级）加成 |
| `Charactermissionv2parametergroup` | `character_id`, `parameters[]` | 角色任务 V2 参数组 |

### 8.5 音乐系统（6 张）

| Schema 类型 | 主要字段 | 说明 |
|------------|---------|------|
| `Musicdifficultie` | `music_id`, `music_difficulty`, `play_level`, `note_count` | 难度信息 |
| `Musicvocal` | `music_id`, `music_vocal_type`, `character_ids[]`, `assetbundle_name` | 歌曲演唱版本（原创/翻唱） |
| `Musicartist` | `name` | 艺术家 |
| `Musictag` | `music_id`, `music_tag` | 歌曲标签 |
| `Limitedtimemusic` | `music_id`, `music_limited_type`, `start_at`, `end_at` | 限时歌曲 |
| `Musiccategorie` | `music_id`, `music_category_name`, `music_asset_variant_id`, `published_at` | 歌曲分类（JP 6.8 起替代 `musics.categories`；Cloud 在 `categories` 为空时按 `game_id` 顺序回填） |

### 8.6 活动系统（9 张）

| Schema 类型 | 主要字段 | 说明 |
|------------|---------|------|
| `Eventcard` | `event_id`, `card_id`, `bonus_rate` | 活动加成卡 |
| `Eventitem` | `event_id`, `event_item_type`, `name` | 活动道具 |
| `Eventmusic` | `event_id`, `music_id`, `seq` | 活动歌曲 |
| `Eventdeckbonuse` | `event_id`, `game_character_unit_id`, `bonus_rate` | 活动组合加成 |
| `Eventstorie` | `event_id`, `title`, `banner_game_character_unit_id` | 活动故事 |
| `Eventstoryunit` | `event_story_id`, `seq`, `story_type` | 活动故事章节 |
| `Eventexchangesummarie` | `event_exchange_id`, `resource_box_id` | 活动兑换汇总 |
| `Eventraritybonusrate` | `card_rarity_type`, `master_rank`, `bonus_rate` | 活动稀有度加成率 |
| `Cheerfulcarnivalteam` | `event_id`, `seq`, `team_name`, `assetbundle_name` | 欢乐嘉年华队伍 |

### 8.7 卡池系统（2 张）

| Schema 类型 | 主要字段 | 说明 |
|------------|---------|------|
| `Gachaceilitem` | `gacha_ceil_item_type`, `name`, `assetbundle_name` | 天井道具 |
| `Gachaticket` | `name`, `assetbundle_name` | 抽卡票 |

### 8.8 WorldBloom 系统（5 张）

| Schema 类型 | 主要字段 | 说明 |
|------------|---------|------|
| `Worldbloom` | `event_id`, `game_character_id`, `chapter_no` | WL 章节 |
| `Worldbloomsupportdeckbonuse` | `unit`, `support_deck_bonus_type`, `bonus_rate` | WL 支援组合加成 |
| `Worldbloomsupportdeckuniteventlimitedbonuse` | `unit`, `bonus_rate` | WL 活动限定组合加成 |
| `Worldbloomdifferentattributebonuse` | `attr`, `bonus_rate` | WL 异属性加成 |
| `Worldbloomchapterrankingrewardrange` | `event_id`, `game_character_id`, `from_rank`, `to_rank`, `resource_box_id` | WL 章节排名奖励区间 |

### 8.9 MySekai 系统（15 张）

| Schema 类型 | 主要字段 | 说明 |
|------------|---------|------|
| `Mysekaifixture` | `name`, `grid_size{}`, `mysekai_fixture_type{}`, `first_put_cost`, `is_assembled` | 家具（含尺寸/类型/颜色信息） |
| `Mysekaifixturemaingenre` | `name`, `seq` | 家具主分类 |
| `Mysekaifixturesubgenre` | `name`, `seq`, `mysekai_fixture_main_genre_id` | 家具子分类 |
| `Mysekaifixturetag` | `name` | 家具标签 |
| `Mysekaifixturegamecharactergroup` | `game_character_ids[]` | 家具角色组 |
| `Mysekaifixturegamecharactergroupperformancebonuse` | `mysekai_fixture_game_character_group_id`, `bonus_rate` | 家具角色组演出加成 |
| `Mysekaifixtureonlydisassemblematerial` | `mysekai_fixture_id`, `mysekai_material_id` | 家具拆解材料 |
| `Mysekaiblueprint` | `name`, `mysekai_fixture_id`, `mysekai_blueprint_type` | 家具蓝图 |
| `Mysekaiblueprintmysekaimaterialcost` | `mysekai_blueprint_id`, `mysekai_material_id`, `quantity` | 蓝图材料费用 |
| `Mysekaimaterial` | `name`, `mysekai_material_type` | 材料 |
| `Mysekaimaterialgamecharacterrelation` | `mysekai_material_id`, `game_character_id` | 材料与角色关联 |
| `Mysekaiitem` | `name`, `mysekai_item_type` | MySekai 道具 |
| `Mysekaimusicrecord` | `music_id`, `mysekai_music_record_category_id` | 音乐唱片记录 |
| `Mysekaimusicrecordcategorie` | `name` | 音乐唱片分类 |
| `Mysekaisiteharvestfixture` | `mysekai_fixture_id`, `harvest_power` | 场地采集家具 |

### 8.10 MySekai 大门系统（4 张）

| Schema 类型 | 主要字段 | 说明 |
|------------|---------|------|
| `Mysekaigate` | `name`, `mysekai_gate_type`, `character_id` | 大门 |
| `Mysekaigatelevel` | `mysekai_gate_id`, `level`, `open_condition_type` | 大门升级等级 |
| `Mysekaigatematerialgroup` | `mysekai_gate_level_id`, `mysekai_material_id`, `quantity` | 大门升级材料组 |
| `Mysekaigatecharacterlotterie` | `mysekai_gate_id`, `game_character_id`, `weight` | 大门角色抽奖权重 |

### 8.11 MySekai 角色对话系统（6 张）

| Schema 类型 | 主要字段 | 说明 |
|------------|---------|------|
| `Mysekaicharactertalk` | `character_archive_display_type`, `scenario_id`, `talk_text` | 角色对话 |
| `Mysekaicharactertalkfixturecommon` | `mysekai_character_talk_id`, `fixture_conditions[]` | 对话家具触发条件 |
| `Mysekaicharactertalkfixturecommonmysekaifixturegroup` | `group`, `mysekai_fixture_ids[]` | 触发家具组 |
| `Mysekaicharactertalkcondition` | `mysekai_character_talk_id`, `condition_type`, `condition_value` | 对话触发条件 |
| `Mysekaicharactertalkconditiongroup` | `group_id`, `condition_ids[]` | 触发条件组 |
| `Characterarchivemysekaicharactertalkgroup` | `game_character_id`, `talk_group_ids[]` | 角色对话组存档 |

### 8.12 MySekai 现象系统（2 张）

| Schema 类型 | 主要字段 | 说明 |
|------------|---------|------|
| `Mysekaiphenomenon` | `name`, `phenomenon_type`, `mysekai_gate_id` | 现象事件 |
| `Mysekaiphenomenabackgroundcolor` | `phenomenon_id`, `color_code` | 现象背景色 |

### 8.13 MySekai 游戏角色单元组（1 张）

| Schema 类型 | 主要字段 | 说明 |
|------------|---------|------|
| `Mysekaigamecharacterunitgroup` | `game_character_unit_ids[]` | 游戏角色单元分组 |

### 8.14 成长/奖励系统（9 张）

| Schema 类型 | 主要字段 | 说明 |
|------------|---------|------|
| `Level` | `level_type`, `level`, `exp`, `limit_exp` | 等级经验表 |
| `Masterlesson` | `card_rarity_type`, `master_rank`, `costs[]` | 卡片 Master 等级升级费用 |
| `Bond` | `game_character_id`, `bondsHonorWordId`, `level` | 角色羁绊等级 |
| `Bondshonor` | `bond_honor_type`, `rank`, `name`, `levels[]` | 羁绊称号 |
| `Challengelivehighscorereward` | `character_id`, `high_score`, `resource_box_id` | 挑战 Live 高分奖励 |
| `Bondshonorword` | `bonds_group_id`, `seq`, `assetbundle_name`, `name` | 羁绊称号词条 |
| `Charactermissionv2` | `character_mission_type`, `character_id`, `parameter_group_id`, `is_achievement_mission` | 角色任务 |
| `Charactermissionv2Areaitem` | `character_mission_type`, `area_item_id`, `character_id`, `unit` | 角色任务关联区域道具 |
| `Charactermissionv2Exjson` | `character_mission_ex_type`, `character_mission_type`, `resource_type` | 角色任务扩展 |

### 8.15 自定义名片系统（14 张）

`customProfile*` 系列与 `omikujis`、`unitStoryEpisodeGroups` 由 Cloud 整行转发给 Drawing
（`internal/pjsk/render/profile/custom_profile_resources.go`），因此所有顶层键都有对应列，
读取走 `provider.MySekai()` 的原生 SQL 行存储（`SELECT *` → camelCase 键，NULL 列省略），
表不可用时回退到 provider 配置的本地 masterdata，不再另读其他目录。

| Schema 类型 | 主要字段 | 说明 |
|------------|---------|------|
| `Customprofiletextcolor` | `seq`, `color_code` | 文字颜色 |
| `Customprofiletextfont` | `name`, `font_name`, `assetbundle_name` | 文字字体 |
| `Customprofileshaperesource` | `resource_load_val`, `file_name`, `seq`, `name` | 图形素材 |
| `Customprofileplayerinforesource` | `resource_load_val`, `file_name`, `group_id` | 玩家信息组件 |
| `Customprofilegeneralbackgroundresource` | `resource_load_val`, `file_name` | 通用背景 |
| `Customprofilestorybackgroundresource` | `resource_load_val`, `file_name` | 剧情背景 |
| `Customprofilememberstandingpictureresource` | `resource_load_val`, `file_name`, `character_id` | 成员立绘 |
| `Customprofilecollectionresource` | `resource_load_val`, `file_name`, `custom_profile_resource_collection_type`, `group_id` | 收藏品（含御神签） |
| `Customprofileetcresource` | `resource_load_val`, `file_name` | 其他素材 |
| `Customprofilecharactericonresource` | `resource_load_val`, `file_name` | 角色图标（仅 JP） |
| `Customprofilematerialresource` | `resource_load_val`, `file_name` | 素材图标（仅 JP） |
| `Customprofileuserinterfaceiconresource` | `resource_load_val`, `file_name` | UI 图标（仅 JP） |
| `Omikuji` | `omikuji_group_id`, `unit`, `fortune_type`, `summary`, `title1..3`, `description1..3`, `omikuji_cover_*` | 御神签 |
| `Unitstoryepisodegroup` | `unit`, `unit_episode_category`, `outline`, `assetbundle_name` | 团队剧情章节组 |

### 8.16 其他系统（16 张）

| Schema 类型 | 主要字段 | 说明 |
|------------|---------|------|
| `Area` | `area_type`, `name`, `view_type` | 区域（主页区域） |
| `Areaitem` | `area_id`, `area_item_type`, `name` | 区域道具 |
| `Areaitemlevel` | `area_item_id`, `area_item_level`, `costs[]` | 区域道具升级等级 |
| `Virtuallive` | `virtual_live_type`, `name`, `start_at`, `end_at` | 虚拟 LIVE 活动 |
| `Shopitem` | `shop_item_type`, `seq`, `cost_resource_type`, `cost_resource_quantity` | 商店道具 |
| `Boostitem` | `name`, `boost_item_type`, `recover_exp` | 体力恢复道具 |
| `Resourceboxe` | `resource_box_purpose`, `resource_box_type`, `details[]` | 资源礼盒 |
| `Resourceboxdetail` | `resource_box_purpose`, `resource_box_id`, `resource_type`, `resource_id`, `resource_quantity` | 资源礼盒内容（仅 tw/kr/cn；jp/en 内嵌于 `Resourceboxe.details`） |
| `Material` | `name`, `material_type`, `flavor_text`, `can_use` | 素材 |
| `Practiceticket` | `name`, `exp`, `character_id` | 练习券 |
| `Skillpracticeticket` | `name`, `exp`, `character_id` | 技能练习券 |
| `Playerframe` | `name`, `seq`, `playerframe_type`, `assetbundle_name` | 玩家边框 |
| `Playerframegroup` | `name`, `seq` | 边框组 |
| `Honorgroup` | `name`, `honor_type`, `bg_asset_bundle_name` | 称号组 |
| `Ngword` | `word` | NG 词表 |
| `Costume3d` | `costume_3d_type`, `name`, `asset_bundle_name`, `character_id` | 3D 服装 |

---

## 9. PJSK 别名类型说明

PJSK 数据库中的 `alias_type` 字段使用以下值（定义于 `internal/pjsk/alias/types.go`，其他值会被拒绝）：

| 值 | 含义 |
|----|------|
| `music` | 歌曲别名 |
| `character` | 角色别名 |

---

## 10. 数据库间关系

各数据库**物理隔离**（独立连接），无跨库外键约束，通过应用层代码关联：

```
users.id (haruki_user_id)
    ↓ 应用层关联
pjsk.user_bindings.haruki_user_id
pjsk.user_preferences.haruki_user_id
chunithm.maindb.chunithm_bindings.haruki_user_id
chunithm.maindb.chunithm_default_servers.haruki_user_id
```

同一个 `haruki_user_id` 可同时在 PJSK 和 CHUNITHM 数据库中有记录，各 Handler 通过各自的 Ent Client 直接查询对应表。

---

## 11. 构建与迁移

```bash
# 重新生成某个模块的 Ent 代码
go generate ./ent/bot/...
go generate ./ent/pjsk/...
go generate ./ent/chunithm/maindb/...
go generate ./ent/chunithm/music/...
go generate ./ent/sekai/...
go generate ./ent/users/...
```

数据库迁移默认在服务启动时进行：`internal/server/init_database.go` 对每个库调用 `Schema.Create(ctx)` 自动迁移（`database.auto_migrate` / `HARUKI_DB_AUTO_MIGRATE`，默认 `true`）。生产环境把它关掉，改由 **migrate 角色**（`haruki-server migrate` 或 `HARUKI_ROLE=migrate`，`internal/server/run_migrate.go`）在每次部署前执行一次：它按同样的顺序打开各个已配置的库、执行 `Schema.Create` 和 PJSK 的数据步骤，每个库打一行日志后退出。`sekai` 库仍由 `sekai.auto_migrate` 单独控制。

---

## 12. 图片缓存索引（非 Ent）

图片缓存索引库（`pjsk_render.image_cache.pg_url`）不由 Ent 管理，DDL 在 `utils/imagecache/pgstore_ddl.go`，由 API 角色在 `image_cache.render_index.ddl_enabled` 打开时于启动阶段执行（migrate 角色不执行），全部语句可重复执行。三张表：`image_cache_entries`（按内容 hash 去重的对象行：`cdn_path`、`storage_backend`、`media_type`、`size_bytes`、`last_referenced_at`、`writer_node`、`written_at`、`retention_class`）、`render_cache_index`（`request_key` → `content_hash`，`ttl_seconds`、`expires_at`、`last_used_at`）、`image_cache_object_deletions`（对象删除 outbox 与上传意图）。字段语义、发布顺序与 GC 规则见 `docs/storage-migration.cn.md` §3.1、§3.2。

| 字段 | 类型 | 说明 |
|------|------|------|
| `image_cache_entries.retention_class` | `TEXT NULL` | 保留类别。`NULL` 为默认保留（`gc_object_retention_days`）；`store_ref` 为不缓存的按用户渲染，未被引用时按 `gc_store_ref_retention` 回收。同一内容多个持有者时取最长的保留（任何一方为 `NULL` 即为 `NULL`）；例外是 Drawing 在普通 artifact 模式下自己写的渲染索引不会清掉已有的 `store_ref`，这类内容在渲染行存在期间不会被选中，渲染行过期后按 `gc_store_ref_retention` 而非 `gc_object_retention_days` 回收。只由 Cloud 写入，Drawing 不读不写；Cloud 专有 DDL，与跨仓库契约 DDL 分开，部分索引 `idx_ice_retention_class` |
| `render_cache_index.expires_at` | `TIMESTAMPTZ NULL` | `NULL` 表示永不过期（只可能是旧版本写入的行，当前渲染规则全部有限 TTL）；GC 在 `last_used_at` 早于 `gc_object_retention_days` 后删除这类行，部分索引 `idx_rci_never_expires_last_used` |

---

**维护者**：Haruki-Cloud Team  
**文档版本**：v1.0  
**创建日期**：2026-03-23

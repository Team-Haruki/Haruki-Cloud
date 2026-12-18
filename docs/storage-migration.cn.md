# Haruki-Cloud 存储迁移发布表（Phase-2）

本文是运维视角的发布与回滚参考：Cloud 从本地目录迁到 `internal/storage` 槽位与 Garage，渲染缓存索引迁到 PostgreSQL。每一步的回滚都是配置翻转或重新部署上一个 tag，**没有任何一步需要恢复数据**。

配置优先级沿用 `AGENTS.md` §10：环境变量高于 `haruki-cloud.yaml`，排查时先看 `.env`。

## 1. 硬性顺序

1. **Cloud 读侧 → DDL → Drawing 写索引**，不可调换。
2. Cloud 永久接受“请求了 Artifact、收到 `image/*` 字节”（`X-Haruki-Cache-Store: 0`、Garage 写入降级、未升级的 Drawing）。
3. Cloud 的 C1 候选数组（R7 中的 T15）必须在 Drawing 接受候选列表之后发布。

## 2. 发布步骤

| 步骤 | 二进制 | 必需的配置变更 | 可观察效果 | 回滚 |
| --- | --- | --- | --- | --- |
| **R1** | T1–T8 | 必须设置 `asset_dirs.assets_base_url` **或** `assets_base_urls`（公开素材主机为空现在是启动错误）。其他无需变更，旧目录派生覆盖所有槽位 | 行为不变，存储代码处于休眠 | 上一个 tag |
| **R1b** | 同上 | 把 `storage.{assets,user_upload,static,cache,image_cache}` 显式写成 `scheme: fs` 与现有目录 | 在生产上验证槽位与旧路径等价 | 删除 `storage:` 块（恢复派生） |
| **R2** | T9（E1） | `asset_dirs.primary: ""` **并且** `storage.{assets,user_upload,static}.root` 设为原 primary 值 | stamp 门控移除，preview3d 与 profile_bg 通过槽位写入 | 恢复 `asset_dirs.primary` 并部署上一个 tag（T9 是单个可回退提交） |
| **R3** | T10、T11 | `image_cache.render_index.ddl_enabled: true` —— **安排在低峰期**：五条 `ALTER TABLE image_cache_entries`（4 个 `ADD COLUMN` + 1 个 `ALTER COLUMN`）在启动时短暂持有 ACCESS EXCLUSIVE 锁 | 表结构加宽，创建 `render_cache_index`；尚无读取 | 关闭开关；新增列和表保留（可空、有默认值，无害） |
| — | **Drawing 发布索引写入** | — | Drawing 开始为白名单端点写 `render_cache_index` | Drawing 自身的放量开关 |
| **R4** | T12、T13 | 先配置 `image_cache.hosts`（及 `host_order`），再设置 `drawing_artifact.endpoints: ["<一个 api path>"]`，最后 `image_cache.render_index.lookup_enabled: true` | 该端点返回 Artifact 引用，命中来自 PG；其他端点不变 | 清空白名单和/或 `lookup_enabled: false`，旧 `/cache` 路径恢复（T16 之前仍在编译） |
| **R5** | T14 | `image_cache.gc_enabled: true` 且 `gc_dry_run: true` → 观察至少一个周期 → `gc_dry_run: false`（保持 `gc_object_retention_days: 30`）；`image_cache.legacy_redirect.enabled: true`（**至少保留 30 天**）；翻转重定向之前先把旧 `image_cache.dir` `rclone` 到 `image-cache` 桶根目录 | GC 立即回收过期索引行，对象在 30 天保留期后才删除；`/ic/*` 返回 301 | 两个开关都关闭 |
| **R6** | 同一二进制 | profile_bg 翻转：`storage.user_upload.scheme: s3` + `mirror: {scheme: fs, root: <原 primary>}` → `rclone` 回填已有 `user_upload/profile_bg/**` → 删除 `mirror` → **在从节点停止 `sync-static-assets-from-primary.sh` 定时器** | 新上传同时写入 Garage 和本地镜像，之后只写 Garage | 交换 `scheme` / `mirror`（镜像期内本地副本仍是权威） |
| **R7** | T15（依赖 **Drawing T8**）、T16（依赖 T12/T13 + 运维确认 `/cache` 调用方） | 删除 `drawing_cache.*` 与 `image_cache.charts_uri` | 生日图标与五个存在性分叉改发候选数组（一次缓存未命中波）；`/cache`、SQLite 缓存与谱面缓存移除，谱面端点走 Artifact 路径 | 上一个 tag（仅这两步的回滚不是开关） |

## 3. 各步骤细节

### 3.1 DDL（R3）

- DDL 文本以 Cloud 的 `utils/imagecache/pgstore_ddl.go` 为唯一权威（Drawing 为逐字副本）。
- 语句全部可重复执行（`IF NOT EXISTS` / `DROP NOT NULL` / 仅回填 `storage_backend IS NULL`），首次开启后保持开启无额外成本。
- `render_cache_index.content_hash` 外键**不带级联**：误删仍被引用的 `image_cache_entries` 行会直接失败，这是 GC 顺序之外的安全网。
- 契约 DDL 之后，Cloud 还执行一段只属于 Cloud 的保留 DDL（不在 Drawing 的副本里，Drawing 不读不写这些对象）：`ALTER TABLE image_cache_entries ADD COLUMN IF NOT EXISTS retention_class TEXT NULL`（可空、无默认值，只改目录，不重写表，短暂持有 ACCESS EXCLUSIVE 锁），以及 GC 阶段 3、5 用的两个部分索引 `idx_ice_retention_class`（`image_cache_entries (last_referenced_at) WHERE retention_class IS NOT NULL`）和 `idx_rci_never_expires_last_used`（`render_cache_index (last_used_at) WHERE expires_at IS NULL`），与回填索引一样在事务外 `CREATE INDEX CONCURRENTLY` 构建，上次中断留下的无效索引删除后重建一次。这是纯增量变更：旧版本 Cloud 和 Drawing 不知道这一列，写入时保持 `NULL`（默认保留），可以与新版本同时运行，回滚不需要删列。启动时按 `information_schema` 探测该列，缺列时不标记、不跑阶段 3。

### 3.2 GC（R5）

- 开关：`image_cache.gc_enabled`（默认 `false`）、`gc_dry_run`（默认 `true`）、`gc_object_delete_enabled`（默认 `false`）、`gc_interval`（默认 `1h`）、`gc_batch`（默认 `500`）、`gc_object_retention_days`（默认 `30`）、`gc_max_total_bytes`（默认 `0`，不设上限）、`gc_size_cap_min_age`（默认 `24h`，最小 `2h`）、`gc_store_ref_retention`（默认 `72h`，正值最小 `1h`，负值关闭阶段 3）；环境变量 `HARUKI_PJSK_RENDER_IMAGE_CACHE_GC_{ENABLED,DRY_RUN,OBJECT_DELETE_ENABLED,INTERVAL,BATCH,OBJECT_RETENTION_DAYS,MAX_TOTAL_BYTES,SIZE_CAP_MIN_AGE,STORE_REF_RETENTION}`。生产建议：`gc_object_retention_days: 7`，`gc_max_total_bytes` 约 40 GB 作兜底（代码默认仍为 0）。不存在嵌套的 `render_index.gc.*` 写法。
- 需要 `image_cache.pg_url` 可用；索引不可用时记录 Warn 并不启动。
- 顺序：重试上轮遗留对象 → 阶段 1 删除过期 `render_cache_index` 行 → 阶段 2 对每个孤儿 `garage` 行**先删行、再删记录的 `cdn_path` 对象** → 阶段 3 store-ref 短保留 → 阶段 4（仅 `gc_max_total_bytes > 0`）容量上限 → 阶段 5 删除闲置的永不过期渲染行。
- 阶段 2 判断：`storage_backend = 'garage'`、无 `render_cache_index` 引用、`last_referenced_at < now - retention`。`image_cache_entries.expires_at` 不参与；`legacy_disk` 行永不回收。
- 阶段 3（store-ref 短保留）：条件同阶段 2，另加 `retention_class = 'store_ref'`，截止时间换成 `now - gc_store_ref_retention`。`retention_class` 由 Cloud 在写入时标记：只有 store-ref（带 `X-Haruki-Cache-Store: 0` 的按用户渲染，由 Drawing 上传、Cloud 经 `AdoptObject` 记行）写入 `store_ref`，其他写入为 `NULL`（默认保留）。同一内容 hash 有多个持有者时保留最长的：插入冲突时只要一方为 `NULL` 结果就是 `NULL`；默认保留的写入方去重命中（Cloud 的 `StoreAndGetURL`、cache-ref 的 `AdoptRender`）会清除 `store_ref`；store-ref 去重到已有行只刷新 `last_referenced_at`，不缩短它；被 `render_cache_index` 引用的行（例如 Drawing 自己写的缓存行，它不改这一列）永不入选。删除时在内容锁下重新套用全部条件（含类别），SELECT 之后被默认持有者接管的行不删。没有 `retention_class` 列时（未跑过本版 DDL）阶段 3 跳过，store-ref 行按阶段 2 回收；列加上之前写入的行都是 `NULL`。`gc_store_ref_retention` 不短于 `gc_object_retention_days` 时阶段 3 不执行。 短保留只在所有 Cloud 写入方都是 3.29.0 及以上、且都在列加上之后启动时才完全成立：更早的 Cloud 去重命中只刷新 `last_referenced_at`，不会清除 `store_ref`；列加上之前启动的进程不知道这个列，也不会清除。混跑期间先把 `gc_store_ref_retention` 设为负值关闭阶段 3，等所有写入方都升级并重启后再打开。
- 阶段 5（闲置的永不过期渲染行）：`render_cache_index` 中 `expires_at IS NULL`（旧版本按 `Infinite` 规则写入，TTL 0）且 `last_used_at < now - gc_object_retention_days` 的行，按 `last_used_at` 从旧到新每周期最多 `gc_batch` 行；DELETE 原子复核同一条件，选取后被命中续期的行不删。命中会刷新 `last_used_at`（`touch_interval` 限流），仍在用的行不受影响。Drawing 发布会改变所有键中的 renderer epoch，旧一代的永不过期行从此不再被命中，由这一阶段回收。阶段 5 放在最后：本周期删掉的渲染行，其内容最早在下一个周期（阶段 2）才回收，给刚命中该行、已发出链接的请求留出一个 `gc_interval` 的下载时间。 这一段宽限只在单个 GC 进程时成立：GC 进程之间只有进程内互斥，多个进程同时回收时，一个进程删掉渲染行后，另一个进程可能在命中的续期写回之前就回收它的内容。所以 GC 只在一个节点开启（备机保持 `gc_enabled: false`）。3.29.0 起内置规则不再写入永不过期的行（配置覆盖仍可设为永不过期），阶段 5 主要清理存量。
- 阶段 4：阶段 2、3 之后对全部 `garage` 行的 `size_bytes` 求和（每周期一次全表扫描，只在设置上限时执行）；超出上限时，按 `last_referenced_at` 从旧到新挑选孤儿行，直到覆盖超出部分（每周期最多 `gc_batch` 行），以 `now - gc_size_cap_min_age` 代替保留期作为截止时间，删行与删对象流程与阶段 2 完全相同，已是阶段 2、3 候选的行不重复计入。被 `render_cache_index` 引用的行永不入选，`gc_size_cap_min_age` 内被引用过的行也不入选（刚发出的链接 bot 可能还在下载）。客户端对同一 hash 的 `last_referenced_at` 刷新每小时最多一次，节流窗口内的去重命中会发出链接但不刷新行，因此刚发出链接的实际保护时长是 `gc_size_cap_min_age` 减去 1 小时；配置值低于 `2h` 时按 `2h` 处理，保证至少 1 小时的下载余量；容量上限会让保留期内、早于该时限的已发送链接失效，这是开启上限的代价。可选行全部入选仍不够时记 Warn `image cache gc size cap not reachable`，剩余部分要么被渲染索引引用，要么还在时限内。dry-run 或未开启物理删除时，超出量先扣除阶段 2、3 将回收的字节，再只报告候选。
- 删除行时重新套用阶段 2 的全部条件（`hash`、`garage`、`last_referenced_at < cutoff`、无引用）：SELECT 之后被重新引用的行不会被删，也就不会删它的对象。
- 对象删除失败计入 `object_leaks`，债务留在持久 outbox `image_cache_object_deletions`，按指数退避（5 分钟起、最长 6 小时）在后续周期重试，进程重启不丢失；每周期最多重试 `gc_batch` 条。
- 对象 key 按内容寻址：删行之后、删对象之前（含下一周期重试），Drawing 或 Cloud 可能用同样字节重新写入同一 key 并插入新行。因此每次删对象前按主键查一次 `image_cache_entries`，若已有行记录同一 `cdn_path`，放弃这次删除并计入 `skipped_live_object_deletes`；查询失败时本周期不删任何待删对象。
- `last_referenced_at` 由写入方维护：Drawing 的 `UPSERT_CONTENT` 冲突时总是更新；Cloud 的 `StoreAndGetURL` 在 `garage` 行去重命中时更新（每个 hash 每小时最多一次），插入冲突时也总是更新（位置列仍受 `garage` 保护）。因此仍在被 Cloud 复用的 `pjsk/<sha256>.<ext>` 行不会在插入 30 天后被回收。**Drawing 的 A2 复用命中（不经过 `UPSERT_CONTENT` 的路径）也必须更新 `last_referenced_at`，否则同样会在 30 天后被回收——这是对 A2/A6 的契约补充。**
- 日志：dry-run 每阶段一行（计数、字节数 + 最多 10 个样本），每个周期一行汇总 `image cache gc cycle`（失败时为 `image cache gc cycle failed`），带 `orphan_bytes`（阶段 2 候选字节）、`store_ref_entries` / `store_ref_bytes` / `deleted_store_ref_entries`（阶段 3）、`idle_render_rows` / `deleted_idle_render_rows`（阶段 5）与 `retired_bytes`（本周期退役行的字节，含阶段 3，对象已删除或已进 outbox）；设置上限时另带 `max_total_bytes`、`total_bytes`、`size_cap_excess_bytes`、`size_cap_entries`、`size_cap_bytes`。
- 指标：诊断监听 `/debug/vars` 的 `image_cache_gc`。累计计数 `cycles`、`failed_cycles`、`deleted_render_rows`、`deleted_idle_render_rows`、`deleted_entries`（含阶段 3）、`deleted_store_ref_entries`、`deleted_objects`、`retried_object_deletes`、`object_leaks`、`retired_bytes`；最近一周期的值 `last_cycle_unix`、`last_orphan_entries`、`last_orphan_bytes`、`last_idle_render_rows`、`last_store_ref_entries`、`last_store_ref_bytes`、`last_pending_object_deletes`、`last_total_bytes`、`last_size_cap_excess_bytes`。

### 3.3 `/ic/*` 重定向（R5）

- 默认：`static.New(image_cache.dir)`，与旧版本逐字节一致。
- `image_cache.legacy_redirect.enabled: true` 且配置了 `image_cache.hosts`（或旧 `image_cache.uri`）时：`/ic/<key>` 返回 301 到 `<主机>/<key>`；非法 key（`..`、控制字符、非法转义）返回 404；重定向响应带 `Cache-Control: public, max-age=86400`。开关开启但没有主机时继续提供目录并记录 Warn。
- 路由最早在开关开启 **30 天后**才能删除；把开启日期记在部署记录里，不写进代码。旧 `image_cache.uri` 主机名的 301 属于节点 Caddy 配置，不在本仓库。
- **rclone 回填**：旧 key 为 `<group>/<hash>.<ext>`，Cloud 只有 `pjsk` 分组，回填后位于 `pjsk/<hash>.<ext>`，与 Drawing 的 `pjsk/api/<api_path>/<hash>.<ext>` 同一前缀但路径不冲突。任何只针对 Drawing 产物的工具必须使用 `pjsk/api/` 前缀，不能用 `pjsk/`。

### 3.4 C10 观察（`user_data_file_path`）

- deck 旧协议分支在只有文件路径、没有用户数据字节时会把 Cloud 本地路径发给 deck-service。两端各记录一条 ERROR：生产端 `deck user_data_file_path fallback resolved`，消费端 `deck user_data_file_path fallback used`，只带 `region`、`path_base`（文件名）与累计 `count`。
- 观察一个完整周期零次出现后，删除该分支、`RecommendRequest.UserDataFilePath` 与 `resolveUserDataFilePath`。

## 4. 切换前检查（运维，一次性）

- R4 之前与 R6 之前各运行一次 Garage 集成测试：`HARUKI_RUN_INTEGRATION=1 go test ./internal/storage/s3/... -run Garage`，它是唯一能在真实服务端验证 SigV4 的测试。
- 确认 CN08 的 mihomo `NO_PROXY` 覆盖 tailnet 网段（Cloud 自己的 s3 客户端 `Proxy = nil`，其他访问 Garage 的进程仍需要）。
- 确认每个 Drawing/Garage 节点的公开 `image-cache` 与 `assets` 域名已在节点 Caddy 上线（只允许 GET/HEAD、禁止列目录），并已写入 `image_cache.hosts` / `asset_dirs.assets_base_urls`。

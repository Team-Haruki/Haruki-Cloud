# 客户端构建许可与安全事件

本文描述 Cloud 侧的五项机制：

1. **构建许可与撤销**：AuthV3 登录时按发布清单放行客户端构建，并能紧急撤销某个
   build、版本、bot 凭据或来源地址；已签发的会话同样受撤销约束。
2. **安全事件与告警**：登录失败、重放、限速、构建被拒、登录来源突变、客户端身份
   突变等事件统一打点，超阈值时推送 webhook。
3. **登录失败自动封禁**：同一来源地址登录失败次数过多时，自动禁止它登录一段时间。
4. **构建证明**：登录时用该构建的私有模块核对客户端算出的证明，按构建启用。
5. **诱饵**：发现请求用了官方客户端从不使用的路径或请求头时上报。

代码位置：`internal/core/buildpolicy`（策略文档与判定）、`internal/core/buildproof`
（运行证明模块）、`internal/core/secevent`（事件与告警）、`internal/core/authban`（登录失败自动封禁）、
`api/bot/auth/session_v3.go`（登录接入）、`api/bot_session_middleware.go`（会话撤销）。

## 前提与边界

`build_id`、`client_version`、`target`、`binary_sha256` 都是客户端**自报**的。没有
TPM / TEE，这不是远程证明：改过的二进制可以伪造任何一个值。这套机制的作用是把
"改完重新分发的旧版客户端"的成本从"去掉一处检查"抬高到"持续伪造一个仍在许可窗口内
的活身份"，并且运维一发布新清单就能让被撤销的身份立刻失效。它必须与短会话
（`auth_v3_session_ttl`，默认 1h）和异常检测配合使用，不能单独依赖。

## 策略文件

```json
{
  "version": 3,
  "issued_at": 1756800000,
  "expires_at": 1759400000,
  "builds": [
    {
      "build_id": "20260902-1a2b3c",
      "version": "3.1.0",
      "target": "linux-amd64",
      "sha256": "…64 hex…",
      "not_before": 1756800000,
      "not_after": 0
    },
    { "build_id": "20260815-9f8e7d", "version": "3.0.0", "revoked": true, "reason": "leaked build" }
  ],
  "revoked_versions": ["2.*", "3.0.1"],
  "revoked_bots": ["30042042"],
  "blocked_sources": ["203.0.113.7", "198.51.100.0/24"]
}
```

| 字段 | 说明 |
|------|------|
| `version` | 每次发布递增，正整数。 |
| `issued_at` / `expires_at` | Unix 秒，可选。过期文档视为"不可用"，登录放行并记录 `policy_unavailable`，绝不会变成"拒绝所有人"。 |
| `builds[].build_id` | 客户端在 AuthV3 里上报的 `build_id`，全局唯一。 |
| `builds[].version` | 该构建发布时的版本；同一 `build_id` 报了别的版本会被拒绝。 |
| `builds[].target` / `sha256` | 可选；仅当客户端也上报 `target` / `binary_sha256` 时比对。 |
| `builds[].not_before` / `not_after` | 许可窗口，0 表示不限制。 |
| `builds[].proof` | 可选，见“构建证明”。 |
| `builds[].revoked` | 立即撤销该构建，包括已签发的会话。 |
| `revoked_versions` | 精确版本或前缀加 `*`。 |
| `revoked_bots` | 撤销 bot 凭据：登录拒绝、活动会话拒绝。 |
| `decoys` | 可选，见“诱饵”。 |
| `blocked_sources` | 登录来源 IP 或 CIDR。 |

判定顺序：bot 撤销 → 来源封禁 → 版本撤销 → `build_id` 缺失 / 未登记 → 构建撤销 →
版本不符 → 许可窗口 → target → sha256。所有拒绝对客户端只返回同一句
`客户端未获授权`（403），具体原因只进日志。

## 模式与配置

```yaml
haruki_bot:
  build_policy_path: /config/trust/build-policy.signed.json
  build_policy_mode: log-only        # off | log-only | enforce
  build_policy_root_public_key: ""   # 设置后要求文件为 trust-signer 的 release 签名信封
```

| 模式 | 行为 |
|------|------|
| `off` | 不读取策略，`build_id` 只记录。生产环境会 warn。 |
| `log-only` | 判定并记录 `build_rejected` 事件（`enforced=false`），登录照常放行。配置了路径但没写模式时的默认值。 |
| `enforce` | 拒绝登录，并在会话中间件里拒绝已撤销身份的会话。 |

文件按 mtime 热加载，最多每 30 秒检查一次，改完不用重启。文件缺失或解析失败时
**放行**并记录 `policy_unavailable`，启动日志也会提示。

环境变量：`HARUKI_BOT_BUILD_POLICY_PATH`、`HARUKI_BOT_BUILD_POLICY_MODE`、
`HARUKI_BOT_BUILD_POLICY_ROOT_PUBLIC_KEY`。

## 签名发布

策略文件可以签名，签名域为 `haruki-cloud/release/v1`。Cloud 配置了
`build_policy_root_public_key` 后只接受验签通过的信封；未配置时接受裸 JSON，也接受
未验签的信封（此时安全性取决于主机文件系统）。`sign` 会先按文档规则校验，非法文档
不会生成信封。

验签接受两种签名者，按信封 `key_id` 区分：

1. **委托的发布密钥**：`key_id` 出现在 `trust_keyset_path` 所指 keyset 的
   `release_signing_keys` 里。Cloud 先用根公钥验 keyset 信封，再检查该 key 的
   `not_before` / `not_after` 与 keyset 自身的 `expires_at`，最后用它验策略。
   这是日常发布的路径，根 seed 不必上线。
2. **根密钥直签**：`key_id` 不在 keyset 里时回退到 `build_policy_root_public_key`。
   兼容已部署的根签策略，也是 keyset 损坏时的兜底（紧急撤销可以直接用根签）。

keyset 里列出的 `key_id` 只绑定该条目，不会再回退到根：从 keyset 删掉它、或者
`not_after` 到期，用它签的策略立即失效。两个文件都按 mtime 热加载（最多 30 秒）；
keyset 读不到或验签失败时策略整体视为不可用（放行并记 `policy_unavailable`），不会
悄悄退化成只认根。

```bash
# 一次性：生成发布密钥并由根签入 keyset（根 seed 的最后一次日常使用）
trust-signer keygen --out release-2026-10.seed --key-id release-2026-10
trust-signer keyset-add-release-key --in keyset-v3.json --out keyset-v4.json \
  --seed release-2026-10.seed --key-id release-2026-10 --not-after 2027-04-01T00:00:00Z
trust-signer sign --key root.seed --key-id root-2026-09 --domain keyset \
  --in keyset-v4.json --out keyset-v4.signed.json

# 每次发布：用发布密钥签策略，并按 Cloud 的方式验一遍
trust-signer sign --key release-2026-10.seed --key-id release-2026-10 --domain release \
  --in build-policy.json --out build-policy.signed.json
trust-signer verify --public <root-pub-hex> --keyset keyset-v4.signed.json \
  --in build-policy.signed.json --domain release
```

`keyset-add-release-key` 复制 keyset 文档、追加公钥、`version` 加一并刷新
`issued_at`；`release_signing_keys` 条目必须带 `not_after`。客户端会忽略这个列表。
启动日志 `client build policy loaded` 的 `signed_by` 字段显示当前策略由哪个
`key_id` 验过。

### 发布密钥轮换与撤销

| 目标 | 操作 |
|------|------|
| 轮换 | 生成新 seed，`keyset-add-release-key` 追加（新旧并存），根签 keyset v(N+1) 并部署；之后的策略改用新密钥签；下一次 keyset 再去掉旧条目。 |
| 撤销 | 根签一份不含该条目的 keyset 并部署。注意当前策略若正是它签的，会在 30 秒内变成 `policy_unavailable`（放行），所以要同时部署一份用根或新发布密钥签的策略。 |
| 泄露的影响 | 发布密钥只能签策略（放行/撤销构建、bot、来源），签不了 keyset；有效期窗口限定暴露时间。 |

## 会话内撤销

AuthV3 签发的 session JWT 带 `bid`（build_id）和 `cv`（client_version）声明。每个
`/pjsk` 请求和 manifest 请求在会话校验通过后再查一次策略中的撤销项：bot 撤销、版本
撤销、构建撤销或已过 `not_after`。命中时返回 403
`会话已被撤销，请更新客户端后重新登录`，并记录 `session_revoked`。内部服务调用的
`/internal/bot/verify-session` 走同一检查，命中时返回 `valid: false`（log-only 下只记录）。未登记的构建不在
会话阶段拒绝，因为它当初是在当时的模式下被放行的。

## 构建证明

上面的字段都是自报的，构建证明补一样只有该构建的代码才算得出来的东西。每个构建有一个
带密钥的函数，客户端登录时用它对本次登录的内容算出 32 字节，放在 AuthV3 载荷的
`build_proof` 里；Cloud 用同一个构建的私有模块核对。它仍然不是远程证明。

在策略的构建条目里启用：

```json
{ "build_id": "ab12cd34ef-linux-x64", "version": "3.3.0",
  "target": "x86_64-unknown-linux-musl", "sha256": "…",
  "proof": { "module_sha256": "…64 hex…", "mode": "observe" } }
```

| `mode` | 行为 |
|--------|------|
| `off` 或没有 `proof` | 不核对。更早的客户端都属于这一类。自部署的 Cloud 没有这些模块，保持这样即可。 |
| `observe` | 核对，失败只上报。 |
| `require` | 核对，失败时按 `build_proof_failure_action` 处理。 |

`build_policy_mode` 为 `log-only` 时，`require` 按 `observe` 执行；为 `off` 时不核对。

```yaml
haruki_bot:
  build_proof_module_dir: /config/trust/proof-modules
  build_proof_failure_action: alert       # alert：放行，只告警（默认）；reject：拒绝登录
  build_proof_tampered_alert_limit: 0     # 见“安全事件”，0 = 不限
```

环境变量：`HARUKI_BOT_BUILD_PROOF_MODULE_DIR`、`HARUKI_BOT_BUILD_PROOF_FAILURE_ACTION`、
`HARUKI_BOT_BUILD_PROOF_TAMPERED_ALERT_LIMIT`。

核对的顺序固定为构建策略、凭据、证明。凭据通过之前，`bot_id` 只是对方自报的，那时上报会
把别人的失败记到这个 bot 上。结果只进日志和告警，登录响应和会话里都没有；`reject` 时对
客户端返回和策略拒绝相同的 403，并计入登录失败自动封禁。登录成功的日志带 `build_proof`
（`off`、`passed`、`flagged`、`missing`、`invalid`、`tampered`、`unavailable`），可以用来算
误报的比例。

`flagged` 表示证明正确，客户端代码也没有改动，但客户端报告了运行信号。信号是一个数字，各位的
含义由客户端定义，Cloud 只记录。正常用户也可能触发，所以任何模式下都放行，`require` 加
`reject` 也一样。只有 ABI 2 的模块会给出这个结果。

### 模块

文件名是 `<module_sha256>.wasm`，放在 `build_proof_module_dir`。**模块是秘密**：拿到它就
能替这个构建算出任何证明。不要放进仓库、镜像、日志和测试；只读挂载，权限 0600，和策略
文件一起放到每个 Cloud 节点。

上线顺序：先把所有 Cloud 节点（包括备用节点）升级到支持该模块 ABI 的版本，再放模块，最后
发布引用它的策略。不支持的版本会把模块当作不可用，这个构建的登录不核对就放行，`require` 加
`reject` 也一样。降级 Cloud 之前同样要看策略里有没有新 ABI 的模块。

启动时加载当前策略用到的模块，缺少的会记 WARN；之后新策略用到的模块在第一次登录时加载，
失败后每 30 秒最多重试一次。没有带证明或长度不对的登录不用模块就能判定，模块不可用时也算
失败。带了 32 字节证明时，以下情况都放行并上报 `proof_unavailable`：没有配置目录、文件
不存在、哈希不符、不能运行、自检没有通过、0.5 秒内没有返回。自检通过的模块在核对某次登录
时出错，算 `proof_invalid`，否则构造出这种输入就能通过。

模块不能有任何导入，内存最多 1 MiB，导出如下：

| 导出 | 说明 |
|------|------|
| `memory` | 线性内存 |
| `hp_abi() -> i32` | 返回 1 或 2 |
| `hp_buffer() -> i32` | 输入缓冲区的地址，容量 4096 字节 |
| `hp_verify(msg_len: i32, proof_len: i32) -> i32` | 缓冲区里先是消息，后是证明。0：通过；1：不是这个构建的证明；2：参与计算的客户端代码和发布时不同；257～511（只限 ABI 2）：通过，减去 256 是运行信号 |

消息是 `haruki-build-proof/v1`、一个零字节，然后依次是 `bot_id`、`timestamp`（十进制）、
`nonce`、`client_version`、`build_id`、`target`、`method`、`path` 和本次握手所用的服务端静态
公钥（32 字节）。每一项前面是两字节大端长度，内容用载荷里的原文。

## 诱饵

诱饵是官方客户端里有、但从不使用的路径和请求头。用了诱饵的请求来自照着客户端内容写出来的
程序。机制是公开的，具体的值只写在策略文件和客户端里，不要写进仓库、测试和工单：

```json
"decoys": {
  "paths":   [{ "id": "p1", "method": "POST", "path": "/api/v2/bot/{bot_id}/pjsk/…" }],
  "headers": [{ "id": "h1", "name": "X-…", "value_sha256": "…64 hex…" }]
}
```

- `paths`：走和指令相同的 Noise、会话等检查，通过后返回没有内容的正常回复。只能是
  `/pjsk/` 下的小写路径，方法是 `POST`。
- `headers`：在 `/api/v2/bot/{bot_id}/` 下的请求里检查，包括指令清单，不检查登录。请求本身
  照常处理。
- `id`：日志和告警里只写它，最长 32 个字符，不能重复。

路径和真实指令相同（包括没有开放的指令）的诱饵不生效，并上报 `decoy_ignored`。会话验证通过
的请求才把 `decoy_hit` 记到 bot 上，其余只记来源地址，因为路径里的 `bot_id` 谁都能写。
路径和请求头不在 Noise 密文里，能改动传输内容的中间方可以替别人加上，所以告警只是线索，
是否停用 bot 由人判断。`build_policy_mode` 为 `off` 时不检查，`log-only` 和 `enforce` 没有区别。策略过期后诱饵也不再生效。

## 安全事件

所有事件以 `event=security` 打日志，字段：`kind`、`bot_id`、`build_id`、
`client_version`、`source_ip`、`reason`、`enforced`。

| kind | 触发点 |
|------|--------|
| `auth_failed` | 凭据错误、载荷不合法、bot_id 不符等。客户端对 bot 不存在和各类凭据错误只看到同一条“认证失败”，`reason` 记录具体原因（`unknown bot`、`invalid credential token`、`credential issued to another bot`、`credential mismatch`）。 |
| `replay_detected` | 登录 nonce 重复，或命令请求 nonce 重复。 |
| `rate_limited` | 触发登录限速：同一来源 IP 对同一 bot 每分钟 10 次（按 IP + bot_id 计数）。 |
| `build_rejected` | 构建策略判定失败；`enforced` 区分是否真的拒绝。 |
| `session_revoked` | 活动会话被策略撤销。 |
| `login_source_changed` | 登录成功，但来源 IP 与上次不同。 |
| `client_changed` | 登录成功，但 `client_version` 或 `build_id` 与上次不同。 |
| `policy_unavailable` | 策略文件读不到或已过期，登录被放行。 |
| `ip_banned` | 来源地址因登录失败过多被封禁（见下文“登录失败自动封禁”）。每次封禁都告警，不走阈值。 |
| `proof_missing` | 凭据正确，但登录没有带策略要求的构建证明。 |
| `proof_invalid` | 构建证明不是这个构建的。官方客户端不会产生。 |
| `proof_tampered` | 证明的形式对，但参与计算的客户端代码和发布时不同，或客户端读不到自己的代码。 |
| `proof_flagged` | 证明正确，但客户端报告了运行信号，数字在 `reason` 里。登录已放行。 |
| `proof_unavailable` | 模块不可用，登录已放行。 |
| `decoy_hit` | 请求用了诱饵，`reason` 是诱饵的 `id`。没有 `bot_id` 时表示会话没有验证通过。 |
| `decoy_ignored` | 诱饵的路径和真实指令相同，没有生效。 |

### 告警

```yaml
security:
  alert_webhook_url: https://alerts.example.com/internal/bot-security/alerts
  alert_webhook_token: change-me   # 可选；非空时带 Authorization: Bearer <token>
  alert_threshold: 5
  alert_window: 10m
```

同一 `kind` 对同一主体（有 `bot_id` 用 bot_id，否则用来源 IP）在窗口内累计到阈值时，
记一条 ERROR `security alert` 并向 webhook POST 一次 JSON，窗口内不重复：

```json
{"kind":"auth_failed","bot_id":"30042042","build_id":"…","client_version":"…",
 "source_ip":"…","reason":"…","enforced":true,"count":5,"threshold":5,
 "window_seconds":600,"node":"cn06","time":"2026-09-02T09:00:00Z"}
```

字段名、类型和 omitempty 规则由 `secevent_test.go` 的 `TestAlertPayloadShape` 固定，
接收端按这个形状实现，改动须两边同步。`bot_id`、`build_id`、`client_version`、
`source_ip`、`reason`、`node` 为空时省略，其余字段总是存在。

`ip_banned` 告警不经计数，每次封禁发一次：`source_ip` 是被封的地址（IPv6 为 /64），
没有 `bot_id`；`count`、`threshold`、`window_seconds` 是触发封禁的失败次数、封禁阈值和
计数窗口；另带 `ban_seconds`（本次封禁时长）和 `bot_ids`（窗口内出现过的 bot，最多 20 个）。
接收端忽略不认识的字段，所以 `reason` 里也用文字写了这两项：

```json
{"kind":"ip_banned","source_ip":"203.0.113.50",
 "reason":"10 login failures in 10m0s; banned for 6h0m0s (ban 1 within 168h0m0s); bots 30042042",
 "enforced":true,"count":10,"threshold":10,"window_seconds":600,"node":"node-a",
 "time":"2026-10-10T09:00:00Z","ban_seconds":21600,"bot_ids":["30042042"]}
```

`proof_*` 和 `decoy_*` 也不走阈值，因为一个 bot 每小时只登录几次，凑不够次数。它们按 UTC
日期每天告警一次：`proof_unavailable` 每个构建一次，`decoy_ignored` 和没有有效会话的
`decoy_hit` 每个诱饵一次，其余每个 bot 一次。同一个构建当天的
`proof_tampered` 告警超过 `build_proof_tampered_alert_limit` 之后，再发一条说明，其余只记
日志，因为大面积出现多半是构建本身有问题。`proof_flagged` 用同一个上限，单独计数。这些告警的
`threshold` 是 1，`window_seconds` 是 86400。

投递规则：

- 请求头 `Content-Type: application/json`；配置了 `alert_webhook_token` 时再带
  `Authorization: Bearer <token>`，未配置则不发该头。token 不会写进任何日志。
- 超时 5 秒。
- 不跟随重定向：3xx 和其他非 2xx 一样算失败，token 只会发给配置的那个地址。
- 失败记一条 WARN `security alert webhook failed`：非 2xx 只带 `status`（状态码），
  不记录响应体；连接类错误只带 `error_type`。失败不重试，该窗口内也不会再发。

计数放在 Redis（`haruki:sec:<kind>:<subject>`，每天一次的是 `haruki:sec:daily:<日期>:…`），
多实例共享。环境变量：
`HARUKI_SECURITY_ALERT_WEBHOOK_URL`、`HARUKI_SECURITY_ALERT_WEBHOOK_TOKEN`、
`HARUKI_SECURITY_ALERT_THRESHOLD`、`HARUKI_SECURITY_ALERT_WINDOW`。

## 登录失败自动封禁

同一来源地址在窗口内登录失败达到阈值，就禁止它在 AuthV3 登录接口
（`POST /api/v3/bot/:bot_id/auth`）登录一段时间。

### 默认值

```yaml
security:
  auth_ip_ban:
    enabled: false             # 默认关闭，设为 true 才启用
    threshold: 10              # 窗口内计入的失败次数达到这个值就封禁
    window: 10m                # 固定窗口，从第一次失败开始
    ban_duration: 6h           # 第一次封禁时长
    max_ban_duration: 24h      # 重复封禁逐次翻倍，最长到这个值；不大于 ban_duration 时不升级
    escalation_window: 168h    # 最近一次封禁后，封禁次数记多久
    count_build_rejected: true # 构建策略拒绝（enforce）也计入
    exempt_known_bots: true    # 近期从该地址登录成功过的 bot 不受封禁影响
    known_bot_ttl: 168h
    block_bot_routes: false    # 封禁是否同时拦截其他 bot 接口
    never_ban_cidrs: []        # 额外的永不封禁地址 / CIDR
```

环境变量：`HARUKI_SECURITY_AUTH_IP_BAN_` 加大写字段名（`ENABLED`、`THRESHOLD`、`WINDOW`、
`DURATION`、`MAX_DURATION`、`ESCALATION_WINDOW`、`COUNT_BUILD_REJECTED`、
`EXEMPT_KNOWN_BOTS`、`KNOWN_BOT_TTL`、`BLOCK_BOT_ROUTES`、`NEVER_BAN_CIDRS`，后者逗号分隔）。
默认关闭（`enabled` 未设置时为 false），需要显式设为 `true`；开启后没有 Redis 时也不启用。

### 计入哪些失败

| 计入 | 不计入 |
|------|--------|
| 凭据错误、bot 不存在、`bot_id` 不是数字或不一致（400 `auth_failed`） | 每来源 IP 每 bot 每分钟 10 次的登录限速（429） |
| 载荷无法解析、请求上下文不符、时间戳过期、nonce 格式不对（400） | bot 所有者被全局封禁（403） |
| 登录 nonce 重放（400 `replay_detected`） | 服务端错误（5xx） |
| 空请求体或无法解开的 Noise 握手（400） | 构建策略 `log-only` 下的报告（登录照常放行） |
| 构建策略拒绝（403，`count_build_rejected` 为 true 时） | 指令接口的请求 nonce 重放 |

登录成功**不会**清零该地址的失败次数：计数属于地址，如果一次成功登录就能清零，
攻击者用自己的有效凭据就能不断洗掉对其他 bot 的失败记录。成功登录只把这个 bot 记为
该地址的“已知 bot”（`exempt_known_bots`）。

### 封禁范围

- 被封地址请求登录接口时，在 Noise 握手、数据库和 bcrypt 之前直接返回 429，带
  `Retry-After`（秒），正文是目录消息 `account.api.auth_banned`（“认证失败次数过多，
  请稍后再试”，明文，不回显地址）。客户端对非 200 只看状态码。封禁期间的请求不再计数。
- 已签发的会话不受影响：默认只拦登录接口，指令、manifest、注销照常工作，因为一个出口
  地址上常有多个 bot。`block_bot_routes: true` 时，`/api/v2/bot/<bot_id>/…` 和
  `/api/v3/bot/<bot_id>/…` 的其他接口也对被封地址返回 429。
- `exempt_known_bots`：最近 `known_bot_ttl` 内从该地址登录成功、之后没有再从该地址失败过
  的 bot，在封禁期间仍可登录（按 URL 里的 `bot_id` 判断，凭据照常校验）。这个 bot 一旦从该
  地址失败，就失去豁免。
- IPv6 按 /64 计数和封禁。
- 永不封禁：回环、私有地址、链路本地、`100.64.0.0/10`、`0.0.0.0/8`，以及
  `never_ban_cidrs` 里的地址。封这些地址等于封掉代理或内部调用方后面的所有人。
  如果 API 也经 CDN 提供、且 CDN 回源时没有可信的转发头，Cloud 看到的是 CDN 节点地址，
  应把 CDN 的回源地址段加进 `never_ban_cidrs`。

### 来源地址

使用 `c.IP()`，与安全事件的 `source_ip` 相同：只有 TCP 对端在
`backend.trusted_proxies` 里时才读 `backend.proxy_header`（默认 `X-Forwarded-For`），
并且从右往左跳过可信代理，取第一个不是可信代理的合法地址（Fiber
`EnableIPValidation`）。客户端自己写在该头最左边的值不会被采用。

### 存储

计数和封禁在 Redis（多实例共享，重启不丢），每次失败由一段 Lua 脚本原子完成计数、
判阈值、计算时长和写入封禁，并发请求不会越过阈值或重复封禁：

| 键 | 内容 |
|----|------|
| `haruki:authban:fail:<ip>` | 当前窗口的失败次数，TTL 为窗口剩余时间 |
| `haruki:authban:bots:<ip>` | 当前窗口出现过的 bot_id（最多 20 个） |
| `haruki:authban:ban:<ip>` | 封禁（hash：since、until、level、count、bots），TTL 为封禁剩余时间 |
| `haruki:authban:level:<ip>` | 封禁次数，用于升级，TTL 为 `escalation_window` |
| `haruki:authban:known:<ip>` | 已知 bot，TTL 为 `known_bot_ttl` |
| `haruki:authban:active` | 有序集合，成员为地址，分值为到期时间（毫秒），供列表和到期日志使用 |

Redis 出错时放行（记 WARN `auth ip ban store unavailable`）。

### 日志与指标

- 开始：WARN `auth ip ban started`（`source_ip`、`failures`、`window`、`ban_duration`、
  `level`、`until`、`last_reason`、`bot_ids`），同时上报 `ip_banned` 安全事件。
- 到期：每分钟检查一次，INFO `auth ip ban expired`（多实例只记一次）。
- 手动解封：WARN `auth ip ban lifted`。
- `/debug/vars` 的 `auth_ip_ban`：`failures_counted`、`bans`、`requests_rejected`、
  `known_bot_exempted`、`bans_expired`、`bans_lifted`、`redis_errors`。

### 管理接口

`api.InternalAuth` 鉴权（同 `/internal/bot/*`），只在功能启用时注册：

| 方法 | 路径 | 说明 |
|------|------|------|
| GET | `/internal/bot/auth-bans` | 当前封禁列表（最多 500 条，按到期时间排序） |
| GET | `/internal/bot/auth-bans?ip=<地址>` | 该地址的全部状态：封禁、窗口内失败次数和 bot、升级次数、已知 bot、是否永不封禁 |
| DELETE | `/internal/bot/auth-bans?ip=<地址>` | 解封并清空失败次数、窗口 bot 和升级次数（保留已知 bot） |

`ip` 可以是地址或 IPv6 /64；IPv6 地址按所在 /64 处理。列表项：

```json
{"ip":"203.0.113.50","since":"2026-10-10T09:00:00Z","until":"2026-10-10T15:00:00Z",
 "retry_after_seconds":21000,"level":1,"failures":10,"bot_ids":["30042042"]}
```

## 撤销手册

| 目标 | 操作 |
|------|------|
| 某个构建 | 对应条目加 `"revoked": true`，重新签名发布。 |
| 某个版本 | 加进 `revoked_versions`。 |
| 某个 bot 凭据 | 加进 `revoked_bots`；如需同时清掉现有会话，可再删 Redis 的 `hdb:bot:session:<bot_id>`。 |
| 某个来源 | 加进 `blocked_sources`。 |

发布后最多 30 秒生效，先在 `log-only` 下观察 `build_rejected` 的量再切 `enforce`。

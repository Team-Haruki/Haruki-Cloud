# Haruki Toolbox API 客户端文档

> 最后更新：2026-06-21
>
> 本文档描述 `internal/pjsk/sekai.HarukiToolboxClient` 的全部能力、API 路由约定、参数语义、
> 返回类型与错误处理规范。Toolbox 是 Haruki-Cloud 访问私有用户游戏数据的唯一外部入口。

---

## 1. 概览

`HarukiToolboxClient`（`internal/pjsk/sekai/client_toolbox.go`）封装了所有对 **Haruki Toolbox** 服务
的 HTTP 调用。Toolbox 是一个独立后端服务，负责：

1. 持有用户私有游戏数据快照（suite、mysekai 等）
2. 对访问者进行平台身份鉴权（`platform + platform_user_id`）
3. 维护游戏账号绑定关系（供快速验证路径使用）

客户端实例通过 `renderapp.App.Toolbox` 注入；构造函数为
`sekaiapi.NewToolboxClient(*config.ToolboxConfig)`。nil 或未配置客户端会返回
`ErrClientNotConfigured`，不会 panic。

---

## 2. 配置

对应配置块（YAML 路径：`toolbox`）：

```yaml
toolbox:
  base_url: "https://toolbox.haruki.example.com"
  api_token: "Bearer xxxxxxxx"
  user_agent: "haruki-cloud/1.0"
  # suite_profile: ""   # 不写时为 "cloud"；写空串读取完整 Suite
```

对应 Go 类型：`config.ToolboxConfig{BaseURL, APIToken, UserAgent, ConditionalFetch, Timeout, SuiteProfile, Retry}`
（`conditional_fetch` 见下文“条件拉取”；`suite_profile` 见下文“Suite profile”；
`retry` 为 `config.UpstreamRetryConfig`）。

请求默认启用：

- 超时：单次请求（含响应体）由 `toolbox.timeout`（env `HARUKI_TOOLBOX_TIMEOUT`）控制，未设置时为 5s
- 重试：由 `toolbox.retry`（`max_retries` / `wait` / `max_wait` / `budget` / `mode`，env `HARUKI_TOOLBOX_RETRY_*`）控制；
  未设置时最多重试 4 次，首次等待 1s、最长 2s（带 jitter），不设预算；`max_retries` 为负数时关闭重试
- 重试触发条件（默认 `mode: transient`）：网络级错误（`connection refused`、`connection reset`、`no such host`、`EOF`、`i/o timeout`，含客户端超时）或 HTTP 5xx；
  `mode: connect` 时只重试未能连上 Toolbox 的失败和首次请求的 502/504（一次），503 与超时不重试；
  调用方 context 已取消或超时时不重试，退避会越过调用方期限时也不重试；`budget` 为正时，超过首次请求开始后的预算不再发起重试

---

## 3. 通用鉴权规则

所有 Toolbox API 请求均携带：

| Header | 值 |
|--------|----|
| `Authorization` | `config.APIToken`（含 `Bearer ` 前缀） |
| `User-Agent` | `config.UserAgent` |

`platform` 和 `platform_user_id` 作为 Query 参数传递，由 Toolbox 在服务端验证调用方的 IM 平台身份。

---

## 4. 数据类型枚举

```go
// ToolboxDataType 标识快照类型
type ToolboxDataType string

const (
    ToolboxDataTypeSuite   ToolboxDataType = "suite"    // 用户游戏数据快照（等价于 user.json）
    ToolboxDataTypeMySekai ToolboxDataType = "mysekai"  // MySekai 世界快照（等价于 mysekai.json）
)
```

---

## 5. API 端点详细说明

### 5.1 GET /api/private/game-data/:server/:data_type/:user_id

**获取用户私有游戏数据快照（完整 JSON）**

#### 调用方式

```
GET /api/private/game-data/{server}/{data_type}/{user_id}
    ?platform={platform}
    &platform_user_id={platform_user_id}
    [&key={key}]
    [&profile={profile}]
    [&known_upload_time={unix_seconds}]
```

#### 路径参数

| 参数 | 类型 | 说明 |
|------|------|------|
| `server` | string | 区服标识，如 `jp`、`en`、`tw`、`kr`、`cn` |
| `data_type` | string | 快照类型，`suite` 或 `mysekai` |
| `user_id` | int64 | PJSK 游戏 UID |

#### Query 参数

| 参数 | 类型 | 必须 | 说明 |
|------|------|------|------|
| `platform` | string | ✅ | 调用方 IM 平台标识 |
| `platform_user_id` | string | ✅ | 调用方 IM 用户 ID |
| `key` | string | ❌ | 若指定，只返回该顶级字段的值（不含完整 JSON） |
| `profile` | string | ❌ | 服务端定义的完整 Suite 视图（目前只有 `cloud`）。只用于 `suite`，不能与 `key` 同时使用，否则返回 `400` |
| `known_upload_time` | int64 | ❌ | 条件拉取：调用方已持有快照的 `upload_time`（unix 秒）。与存储文档一致时返回 `304`，不传输快照体 |

#### 响应

- `200 OK`：原始 JSON 体（完整快照）；若服务端支持，响应头可能带 `Content-Encoding: zstd`，客户端自动解压。
- `200 OK`（指定 `key`）：该 key 的原始值（如整数 `1774339266`），不是 JSON 对象；若指定多个 key，则返回 JSON 对象。响应同样支持 `Content-Encoding: zstd` 自动解压。
- `304 Not Modified`（携带 `known_upload_time` 且一致）：空响应体 + `X-Upload-Time` 头。条件判断在完整鉴权之后运行；参数非法按未携带处理；同秒内的时间戳不给 304（覆盖窗口守卫）。完整响应（200）的时间戳一律以响应体 `upload_time` 字段为准。

#### Suite 字段投影

`GetSuiteDataFieldsConditionalContext` 在同一请求中组合 `key` 和
`known_upload_time`。字段用逗号连接，始终包含 `userGamedata` 和 `upload_time`，
保证返回对象并保留身份与版本。私有接口按字面字段名读取，缺失字段为 `null`，
不执行公开接口的字段白名单或 compact 字段恢复；嵌套字段不用于此接口。

快照 `ResolveOptions.SuiteFields` 为空时读取完整 Suite；非空字段集会排序、去重，
并参与请求缓存、跨请求原始数据缓存、构建缓存和并发构建的缓存键。
每个独立请求仍携带自己的平台身份完成上游鉴权，304 只能复用相同字段集的数据。
当前已核对依赖的烤森商店、对话列表和大门升级使用各自字段集，其余命令保持全量。
MySekai 始终完整读取，合并时仍保留 `updatedResources` 中尚未建模的字段。

#### Suite profile

- 由 `toolbox.suite_profile`（env `HARUKI_TOOLBOX_SUITE_PROFILE`）控制。不配置时为
  `cloud`；显式写空串（YAML `suite_profile: ""` 或 env 设为空值）时读取完整 Suite，
  即启用 profile 之前的行为，用作回滚开关。只接受 `cloud` 和空串，其他值启动时报错
  （Toolbox 对未知 profile 返回 `400`，会让所有完整 Suite 读取失败）。
- 只加在完整 Suite 读取上（`GetSuiteDataConditionalContext`）。字段投影
  （`key`）、MySekai、`upload_time` 探测和其他 `key` 读取都不带 `profile`。
  旧的两跳模拟（`conditional_fetch` 关闭）中，`key=upload_time` 探测不带
  `profile`，随后的数据请求带。
- `cloud` 是完整文档减去 `userCostume3dStatuses` 和 `userCostume3dShopItems`。
  Cloud 的类型化快照（`RawUserData`）、渲染、组卡服务请求体和其他读取都不使用这两个字段；
  新增读取这两个字段的功能前必须先把 `suite_profile` 设为空串，或改为字段投影。
- 鉴权、`known_upload_time` 的 `304` 判断和 `upload_time` 与完整文档相同，
  因此同一 `upload_time` 下两种形状的响应体不能互换：profile 参与请求缓存、
  跨请求原始数据缓存、构建缓存及其重新验证索引和并发构建的缓存键。
- Toolbox 侧对 profile 响应体使用与完整响应体相同的缓存时长，并原样透传 zstd。

#### 条件拉取（Cloud 侧行为）

- 由 `toolbox.conditional_fetch`（env `HARUKI_TOOLBOX_CONDITIONAL_FETCH`）控制，默认关闭。
  要求 Toolbox 部署支持条件读取（Haruki-Toolbox-Backend PR #58 及之后）。
- 开启时：`PrivateDataCache` 持有的 payload 直接把自身 `upload_time` 作为
  `known_upload_time` 附在数据请求上——未变化单跳 304（复用缓存 payload），
  变化单跳 200（旧流程为 probe + 全量两跳）。
- 关闭时：`GetPrivateDataConditionalContext` 用旧的 `key=upload_time` 探测 + 全量
  拉取模拟同一契约，语义与开启时逐字节一致，调用方无感。
- 命中率遥测：`toolbox.conditional_not_modified` / `toolbox.conditional_changed`
  operation（仅真条件路径记录）。

#### Go 封装函数

```go
// 获取完整快照（自动 zstd 解压）
func (c *HarukiToolboxClient) GetPrivateDataContext(
    ctx context.Context,
    server string,
    dataType ToolboxDataType,
    userID int64,
    platform, platformUserID string,
) ([]byte, error)

// 获取单个顶级 key 的值
func (c *HarukiToolboxClient) GetPrivateDataValueContext(
    ctx context.Context,
    server string,
    dataType ToolboxDataType,
    userID int64,
    platform, platformUserID string,
    key string,
) ([]byte, error)

// 获取多个顶级 key（逗号拼接发送，返回 JSON 对象）
func (c *HarukiToolboxClient) GetPrivateDataValuesContext(
    ctx context.Context,
    server string,
    dataType ToolboxDataType,
    userID int64,
    platform, platformUserID string,
    keys ...string,
) ([]byte, error)

// 语法糖：获取 upload_time 字段（返回整数字节，如 "1774339266"）
func (c *HarukiToolboxClient) GetUploadTimeContext(
    ctx context.Context,
    server string,
    dataType ToolboxDataType,
    userID int64,
    platform, platformUserID string,
) ([]byte, error)

// 语法糖：获取 suite 完整快照
func (c *HarukiToolboxClient) GetSuiteDataContext(
    ctx context.Context,
    server string,
    userID int64,
    platform, platformUserID string,
) ([]byte, error)

// 语法糖：获取 mysekai 完整快照
func (c *HarukiToolboxClient) GetMySekaiDataContext(
    ctx context.Context,
    server string,
    userID int64,
    platform, platformUserID string,
) ([]byte, error)
```

#### 错误处理

| HTTP 状态码 | 响应体 message 关键词 | 返回的 Go 错误 |
|------------|----------------------|---------------|
| `400` | `"both platform and platform_user_id are required"` | `&ToolboxAPIError{StatusCode: 400, Message: ...}` |
| `400` | `"invalid server"` / `"invalid data_type"` / `"invalid user_id"` | `&ToolboxAPIError{StatusCode: 400, Message: ...}` |
| `403` | `"invalid platform or platform_user_id"` | `ErrInvalidPlatformUser` |
| `403` | `"account owner is banned"` | `ErrAccountOwnerBanned` |
| `404` | `"account binding not found"` | `ErrAccountBindingNotFound` |
| `404` | `"game data not found"` | `ErrGameDataNotFound` |
| `500` | `"failed to query game account"` / `"failed to verify authorization"` / `"failed to query game account owner"` / `"failed to query user data"` | `&ToolboxAPIError{StatusCode: 500, Message: ...}` |
| `503` | `"private api is not configured"` / `"session store unavailable"` / `"identity provider unavailable"` / `"user store unavailable"` 或其他 | `&ToolboxAPIError{StatusCode: 503, Message: ...}` |
| 其他 | 任意 | `&ToolboxAPIError{StatusCode: N, Message: ...}` |

说明：

- Toolbox 后端错误响应统一为 `{"status": N, "message": "...", "data": null}`。
- Cloud 客户端只把已知权限/绑定/数据状态映射为哨兵错误；其他 message 会保留在
  `ToolboxAPIError.Message` 中，供日志和诊断使用。
- 面向用户或第三方的 Cloud HTTP 响应仍应使用安全文案，不直接回显上游 message，
  避免泄露内部 URL、token、平台 ID 等细节。

---

### 5.2 GET /api/private/game-binding

**快速验证路径：通过平台身份获取所有关联游戏账号绑定**

#### 调用方式

```
GET /api/private/game-binding
    ?platform={platform}
    &platform_user_id={platform_user_id}
```

#### 行为说明

此端点实现的是"快速验证（fast verification）"路径：

1. 在 `authorize_social_platform_infos` 表中查找所有满足
   `platform = ? AND platform_user_id = ? AND allow_fast_verification = true` 的记录
2. 通过 eager load 获取每条记录关联用户的所有游戏账号绑定
3. 对结果去重，扁平化返回
4. 若没有任何匹配绑定（即该 platform/platform_user_id 在 fast-verification 记录中不存在），返回空数组 `[]`（**200，不返回 404**）
5. 若关联的 toolbox 账号**被封禁**，返回 **HTTP 403**（与 `/api/private/game-data` 的 ban 行为一致）——这与"没有绑定"是不同的语义，被封禁不会返回空数组

> **关键区别**：
> - 找不到绑定 → `200 []`（空列表，无错误）
> - 账号被封禁 → `403` → Go 侧 `ErrAccountOwnerBanned`

> **注意**：此端点依赖 `authorize_social_platform_infos` 表的 `allow_fast_verification` 列，
> 该列需要通过数据库迁移添加（Ent auto-migration 或手动 `ALTER TABLE`）。

#### Query 参数

| 参数 | 类型 | 必须 | 说明 |
|------|------|------|------|
| `platform` | string | ✅ | IM 平台标识 |
| `platform_user_id` | string | ✅ | IM 用户 ID |

#### 响应

```json
[
  {"server": "jp", "gameUserId": "1234567890"},
  {"server": "en", "gameUserId": "9876543210"}
]
```

空结果：

```json
[]
```

#### 响应类型

```go
// UserGameBinding 表示快速验证端点返回的单条游戏账号绑定
type UserGameBinding struct {
    Server     string `json:"server"`
    GameUserID string `json:"gameUserId"`
}
```

注意：此端点**不返回** `verified` 字段（与早期设计不同）。

#### Go 封装函数

```go
// GetToolboxUserFastVerificationGameAccountBindings 通过平台身份获取
// 所有开启了快速验证（allow_fast_verification=true）的关联游戏账号绑定。
//
// 返回空切片（而非错误）表示该平台用户没有任何关联绑定。
// 若关联的 toolbox 账号被封禁，返回 ErrAccountOwnerBanned（HTTP 403），
// 而非空切片——被封禁与无绑定是不同的语义。
func (c *HarukiToolboxClient) GetToolboxUserFastVerificationGameAccountBindings(
    platform, platformUserID string,
) ([]UserGameBinding, error)
```

#### 错误处理

| HTTP 状态码 | 响应体 message 关键词 | 返回的 Go 错误 |
|------------|----------------------|---------------|
| `400` | `"both platform and platform_user_id are required"` | `&ToolboxAPIError{StatusCode: 400, Message: ...}` |
| `403` | `"invalid platform or platform_user_id"` | `ErrInvalidPlatformUser` |
| `403` | `"account owner is banned"` | `ErrAccountOwnerBanned` |
| `404` | `"account binding not found"` | `ErrAccountBindingNotFound` |
| `500` | `"failed to query social platforms"` | `&ToolboxAPIError{StatusCode: 500, Message: ...}` |
| `503` | `"private api is not configured"` / `"session store unavailable"` / `"identity provider unavailable"` / `"user store unavailable"` 或其他 | `&ToolboxAPIError{StatusCode: 503, Message: ...}` |
| 其他 | 任意 | `&ToolboxAPIError{StatusCode: N, Message: ...}` |

> `200 + []`（空数组）表示该平台用户存在但无关联绑定，是正常结果，不属于错误情形。
> `403 ErrAccountOwnerBanned` 表示账号被封禁，与空列表是不同语义，调用方应区分处理。
> 当前 Toolbox 后端不会在此端点用 404 表示“没有绑定”；该行仅用于兼容旧实现或异常代理响应。

---

## 6. 错误类型参考

所有 Toolbox 相关错误定义在 `internal/pjsk/sekai/errors.go`：

### 哨兵错误（用 `errors.Is` 匹配）

```go
var (
    // 403 — platform/user 组合不存在或无权访问
    ErrInvalidPlatformUser = errors.New("forbidden: invalid platform or platform_user_id for this user")

    // 403 — 游戏账号所有者已被封禁
    ErrAccountOwnerBanned = errors.New("forbidden: account owner is banned")

    // 404 — 用户在 suite 服务上没有绑定游戏账号
    ErrAccountBindingNotFound = errors.New("account binding not found on suite service")

    // 404 — 用户从未上传过数据
    ErrGameDataNotFound = errors.New("game data not found: user has not uploaded data")
)
```

### 结构化错误（用 `errors.As` 匹配）

```go
type ToolboxAPIError struct {
    StatusCode int
    Message    string
}

func (e *ToolboxAPIError) Error() string {
    return fmt.Sprintf("toolbox api error: status %d, message: %q", e.StatusCode, e.Message)
}
```

---

## 7. 使用示例

### 获取用户套件快照（profile 渲染）

```go
data, err := toolbox.GetSuiteDataContext(ctx, "jp", 1234567890, "qq", "123456789")
if err != nil {
    switch {
    case errors.Is(err, sekai.ErrGameDataNotFound):
        // 用户还没有上传数据
    case errors.Is(err, sekai.ErrInvalidPlatformUser):
        // 没有权限访问
    case errors.Is(err, sekai.ErrAccountOwnerBanned):
        // 账号已被封禁
    default:
        // 其他错误
    }
}
// data 是原始 JSON bytes，直接传入渲染器
```

### 获取套件上传时间（抓包状态查询 /sud）

```go
raw, err := toolbox.GetUploadTimeContext(ctx, "jp", sekai.ToolboxDataTypeSuite, 1234567890, "qq", "123456789")
// raw = []byte("1774339266")
uploadTime, _ := strconv.ParseInt(string(raw), 10, 64)
```

### 获取平台用户关联的所有游戏账号（快速验证）

```go
bindings, err := toolbox.GetToolboxUserFastVerificationGameAccountBindingsContext(ctx, "qq", "123456789")
switch {
case err == nil:
    // bindings 可能为空切片（无关联绑定），也可能有内容
    // []UserGameBinding{{Server: "jp", GameUserID: "1234567890"}, ...}
case errors.Is(err, sekai.ErrAccountOwnerBanned):
    // 账号被封禁（HTTP 403）—— 注意：这与空列表是不同的语义，不可混淆
case errors.Is(err, sekai.ErrInvalidPlatformUser):
    // 平台身份无效或未授权
default:
    // 其他错误
}
```

---

## 8. 调用路径中的身份传递规范

访问私有数据时，`platform` 和 `platform_user_id` 必须是**发起请求的用户**的 IM 平台信息，
而**不是**被查询的目标用户。

| 场景 | platform | platform_user_id |
|------|----------|-----------------|
| 查自己的数据 | 自己的平台 | 自己的 ID |
| 查他人的数据 | **仍是自己的平台** | **仍是自己的 ID** |

Toolbox 服务端根据这个信息做授权校验（该调用方是否有权查看目标账号的数据）。
因此 Cloud 侧不应将目标用户的 IM 信息填入这两个参数。

---

## 9. 底层行为备注

- **zstd 解压**：`GetPrivateDataContext`、`GetPrivateDataValueContext` 和 `GetPrivateDataValuesContext` 都发送
  `Accept-Encoding: zstd`，并在响应头含 `Content-Encoding: zstd` 时自动解压。调用方收到的始终是解压后的原始 bytes。每个 Toolbox 客户端最多保留两个空闲解码器，每次请求独占借用；解压输出仍有大小限制并响应取消。异步读取结束后解除响应与请求上下文引用，客户端随 App 关闭时释放空闲资源。超过保留窗口上限的帧使用一次性解码器，继续兼容原窗口限制。
- **`key` 参数**：单 key 通常很小，服务端可能不会压缩；多 key 返回 JSON 对象时也走同一套自动解压逻辑。
- **重试策略**：网络错误和 HTTP 5xx 均会触发重试，4xx 不重试。

---

## 10. 生日材料监听

`/烤森生日监听 电池 紫水晶` 可同时监听电池（`battery`，材料 ID 17）和
紫水晶（`amethyst`，材料 ID 11，主数据名称为闪耀石英）。支持繁体名称、
英文 `battery` / `amethyst` / `quartz`，及既有的开启、关闭参数。
不指定材料时仍默认监听钻石。

Cloud 在创建监听时将材料名转换为 ID 发送给 Toolbox，并将命中 ID 转回名称。
Toolbox 负责掉落过滤和事件载荷存储；Cloud 的 events 角色只保存并推送事件 ID、
订阅信息和载荷引用，无需维护材料名单。投递失败时 Toolbox 在后台按 1/5/15 秒重试，
409（订阅已失效）不重试。地图图标和基础稀有度沿用主数据。

## 11. 相关文档

- [PJSK 用户快照 Provider 设计](pjsk-user-snapshot-provider-design.cn.md)
- [PJSK 账号绑定实现说明](pjsk-profile-binding-implementation.cn.md)
- [项目进展总结](project-status-summary.cn.md)

## 连接（`/关联`、`/取消关联`）

由 `toolbox.connections_enabled`（env `HARUKI_TOOLBOX_CONNECTIONS_ENABLED`）控制，默认关闭。关闭时两条指令
不注册、不进指令清单，下面的错误码和响应头都不使用，回复和以前一样。打开前 Toolbox 必须已经提供这些接口；
Toolbox 另有按用户放行的开关，没有放行的用户不受影响。

`toolbox.connections_open_to_all`（env `HARUKI_TOOLBOX_CONNECTIONS_OPEN_TO_ALL`）在 Toolbox 对所有用户开放以后再打开，
默认关闭。它只改提示：找不到数据或没有授权时，普通 QQ 引导到“HarukiBot 数据授权”页添加 QQ 号，QQ 官方机器人引导用
短码和 `/关联`，不再引导 `/查qid`。试用期间大多数用户还看不到那个页面，所以和上面的开关分开。

| 接口 | 用途 |
| --- | --- |
| `POST /api/private/connection-links/claim` | `/关联 <短码>`：把短码交给当前聊天身份，返回确认码 |
| `POST /api/private/connections/confirm-legacy` | `/关联`：确认授权给当前 QID 的旧授权，可以重复执行；只对 `qqbot` 调用 |
| `GET /api/private/connections` | 列出当前聊天身份的连接 |
| `POST /api/private/connections/disconnect` | `/取消关联`：撤销一个连接。200 表示这个编号的连接已经不在了；404 `connection_not_found` 表示旧授权刚被确认、换了编号，要重新选 |

- QQ 官方机器人、Discord 和 Telegram 使用这些接口；普通 QQ 只回复到网页操作。请求必须通过应用核对
  （`chatapp.VerifiedApp`），没有登记就拒绝，`log-only` 时也一样。QQ 官方机器人因此要求 `qqbot_app_check_mode` 是
  `log-only` 或 `enforce`：`off` 时不核对官方机器人，已登记的也会被拒绝。Discord 和 Telegram 在每种模式下都核对，
  不受这项设置影响。
  `identity_group` 固定为 `<平台>:<应用 ID>`，例如 `qqbot:<AppID>`。
- 响应的数据在 `updatedData` 里。错误码在 `updatedData.code`，读私有数据被拒绝（403）时也会带。
  错误码列在 `internal/core/upstreamerr/contract.go`；没有错误码时按 `message` 判断。
- `GET /api/private/game-binding` 的每一项带 `source`。`BindingService.ImportConfirmed` 只绑定
  `link_code` 和 `qq_mail`，也就是聊天身份自己确认过的账号；其他来源由对方单方面填写，不自动绑定。
  触发时机：发送 `/关联`（不带短码）；或者领取短码后 24 小时内、还没有任何绑定时发送其他指令。
  其他用户不会自动绑定，解绑过的账号不会自己回来。
- `/取消关联 <编号>` 的编号对应 10 分钟内上次显示的列表，Cloud 记住当时的 `id`；没有列表时要求重新查看。
- 读私有数据的 200 和 304 响应可能带 `X-Haruki-Grant: legacy`，表示靠没有确认的旧授权放行；
  `X-Haruki-Grant-Until` 是停用时间。发指令的人用自己的身份读取时，回复末尾附一句提醒：
  每人 7 天最多一次，停用前 14 天内改为 3 天一次。只附在纯文字或单张图片的回复上。

# 05 详细设计说明书（LLD）

> 文档编号：UD-DOC-05 ｜ 版本：v0.10 ｜ 状态：草案（P0 实现基线已落地；P1 WBS 7/8/9/10/11 已补记；**§5 慢启动 2026-11-17 已落地**；**P2 WBS 12/14 已于 2026-11-20 补记**） ｜ 日期：2026-11-20 ｜ 上游：`04`、`06`、`07`

> **v0.8 变更 / 2026-11-14 时点口径（ADR-0021 路径 A，追加；下文 v0.7 及更早说明与「重要校准」为提案期时点值，保留不改）**：
> 项目发起人明确指令「按 A 方案补齐」，ADR-0021 由 `Proposed` 转 `Accepted（路径 A）`
> 并同步 ADR 索引。**实现差距已消除**：`bt.*` 生效、受限做种 / 分享率 / `seed-time` /
> 上传槽 / UPnP-NAT-PMP / 诚实 PeerID / `tasks.bytes_*` 统一统计与
> `Completed → Seeding → Completed` 条件迁移已落地（见 `internal/transport/bt/seeding.go`、
> `internal/config/config.go`、`internal/app/seeding_observer.go`）。
> **但 `12` §3.1 的 L4 判据未改**：`BT-01..BT-14` 仍 **0/14**；`BT-02` / `BT-11`
> 在 `internal/interop/suite.go` 仍按 `ScopeProductGap` 固定 `UNSUPPORTED`
> （实现具备 ≠ 真实客户端矩阵已验证，路径 A 不翻转证据状态），
> `release_gate_met=false`、`l4_executed=false`、`nfr_perf_01.met=false`、序 6 仍开放。
> **评审组五方签署表仍全部留白**：本次为发起人指令裁决，不冒充三方会签；
> 法务口径、`14` R-10 反吸血风险重评与安全 / P2P 礼仪复签仍待补。
>
> **v0.7 说明**（2026-11-13，仅范围补记、不改契约）：新增 `internal/interop/preflight.go`
> 与 `cmd/udl4preflight`（L4 前置条件清点，不进入 daemon 注册链、零新增依赖）。
>
> **重要校准（2026-11-13 提案期时点值，保留不改）**：§5 状态机的 `Completed --> Seeding` / `Seeding --> Completed` 是
> ADR-0004 / ADR-0017 与 `03` FR-INT-04 下的**目标态**，当前实现
> `internal/transport/bt.clientConfig` 固定 `NoUpload=true` / `Seed=false`，
> 既无 `Seeding` 状态迁移也无分享率 / `seed-time` 策略；这属于**未签署范围缩减**，
> 按 `15` §4 规则②视为缺陷，已由 [ADR-0021](adr/ADR-0021-L4门禁与P2P礼仪范围冲突裁决提案.md)
> （`Proposed`，未生效）定档待评审，签署前不得把该状态机改写成「已实现」或自行删除。
> `Resource` / `PostProcessor` / 状态机三大冻结契约与 `core` 注册链仍未改动。
>
> **v0.6 说明**（2026-11-13，仅实现校准、不改契约）：CI 复跑暴露 WAL 下
> `SQLITE_BUSY_SNAPSHOT` 不受 `busy_timeout` 保护，`internal/store.withTx` 增加
> **有界事务重放**（最多 6 次、5ms 递增退避、只对 `SQLITE_BUSY` / `SQLITE_LOCKED` 重放）。
> §4 不变式②补充「重放不改变事务边界」口径；`Resource` / `PostProcessor` / 状态机
> 三大冻结契约与 `core` 注册链均未改动。
>
> **v0.5 说明**（2026-11-13，仅范围补记、不改契约）：P1 WBS 11 续包新增
> `cmd/udinteropx`（双引擎外部 harness）、`tools/interop_libtorrent.py`（可选外部 seeder，
> 非项目依赖）、`cmd/udperf`（1GiB 性能基准），三者均为**测试 / 证据基础设施**，
> 不进入 daemon 的 Resolver / Transport 注册链，`core` 三大冻结契约仍未改动、零新增依赖。
> `internal/transport/bt` 新增**仅实验室使用**的 `WithPlainHandshake()` 选项
> （出站握手优先明文，`udd` 默认策略与 ADR-0004 的 `NoUpload` / `Seed=false` 不变）。
> §1 当前态已同步；L4 判据与产品边界的冲突待评审（`12` §3.1、`14` §11，
> 2026-11-13 时点值）。**2026-11-14 路径 A 落地注**：`Completed → Seeding → Completed`
> 现已由 `internal/app/seeding_observer.go` + `store.TrySetSeedingState` 条件驱动
> （仅在 `scheduler.Commit` 完成后翻转，避免抢跑）；`Seeding` 会话由
> `bt.SeedingManager` 管理，达标 / daemon ctx 取消 / `Close()` 时回收。
> **但真实 L4 矩阵未执行**，`BT-11` 仍 `UNSUPPORTED`、序 6 仍开放。
>
> **v0.4 说明**（2026-11-11，仅范围补记、不改契约）：P1 WBS 11 新建 `internal/interop/`
> 与 `cmd/udinterop`（互操作套件 v1），§1「当前态」按实际目录更新。该包是**测试 / 证据
> 基础设施**，不参与 daemon 的 Resolver / Transport 注册链，也不引入 `core` 契约变更；
> 零新增依赖、零 cgo。`Resource` / `PostProcessor` / 状态机三大冻结契约**未改动**。
> 套件只覆盖本地回环，`12` §3.1 的 L4 真实客户端矩阵仍未执行（`14` §11 序 6 不关闭）。
>
> **v0.3 说明**（2026-11-10，仅范围补记、不改契约）：`internal/plugin/` 已随 P1 WBS 10 创建，§1 的「P0 实际落地范围」与 §10 的注册顺序按当前态更新。`Resource` / `PostProcessor` / 状态机三大冻结契约未改动。

本文定义 P0 必须钉死的代码级契约。**`Resource` 结构、`PostProcessor` 契约、状态机是三个不可延后的设计点**（ADR-0012 / ADR-0013）。

> **v0.2 实现校准（2026-11-08）**：P0 编码完成后按实际代码修订 §2 接口与 §4 状态机，并把 §12 检查表换成可验证的落地证据。三处规范修正：
> ① `ResolveContext.Guard` 原写作 `*security.SSRFGuard`，会使 `core` 反向依赖 `internal/security`，违反 §1 依赖方向，改为 `core` 自有 `URLGuard` 接口；
> ② `ChunkWriter` 原缺 `Next()` / `Release()`，导致 Transport 自行推算分片边界，与「`chunks` 表为唯一真值源」冲突，已补齐；
> ③ 状态机原图只画了 `Running/Paused → Canceled`，而 §4 表格写「任意 → Canceled」，实现按表格取「任意非终态可取消」，此处显式写明。
> 代码位置见 [ADR-0020](adr/ADR-0020-P0实现基线与范围声明.md) 与 `internal/core/interfaces.go`、`internal/core/task.go`。

## 1. 仓库与包结构

```
.
├── cmd/
│   ├── udd/                 # daemon 主程序
│   └── udctl/               # CLI
├── internal/
│   ├── core/                # Task / Resource / 状态机 / 事件（不依赖任何具体实现）
│   ├── resolve/             # Resolver 注册与各实现
│   │   ├── wrapper/         # thunder / flashget / qqdl / metalink
│   │   └── source/          # lux / ytdlp / telegram / wechat(plug)
│   ├── transport/           # Transport 注册与各实现
│   │   ├── http/  ftp/  sftp/  torrent/  ed2k/  hlsdash/
│   ├── scheduler/           # 唯一调度器：队列、并发、Limiter、重试
│   ├── postproc/            # Remux(内置) / Transcode(可选)
│   ├── store/               # SQLite(modernc) + migration + keychain 接口
│   ├── plugin/              # goja / wazero 运行时与能力裁剪
│   ├── sidecar/             # manifest / supervisor / jsonrpc / capability
│   ├── api/                 # REST / WS / CLI 适配 / jsonrpc facade(L1)
│   └── security/            # SSRF Guard / 凭据脱敏 / 路径校验
├── pkg/                     # 可对外复用的公共类型（谨慎开放）
├── docs/  tools/  test/
└── go.mod
```

**依赖方向**：`core` 只定义接口与类型，不 import 任何 `transport/*`；`transport`/`resolve`/`postproc` 依赖 `core`；`scheduler` 编排它们；`api` 只依赖 `scheduler` 与 `core`。禁止反向依赖与跨实现直连。由 `tools/check_arch.py` 守卫 1 静态校验（CI 门禁）。

**P0 实际落地范围**（2026-11-09 时点快照，作为历史证据保留）：P0 只实现了 `cmd/{udd,udctl}` 与 `internal/{core,config,security,store,resolve,transport/http,postproc,scheduler,api,app,version}`。

**当前态（2026-11-11，WBS 7/8/9/10/11 后）**：`internal/transport/{ftp,sftp,bt}`、`internal/transport/tputil`、`internal/plugin/`、`internal/interop/`、`cmd/udinterop`、`internal/resolve/{wrapper,metalink,magnet,torrent}` 均已落地（目录形态与上表目标结构略有差异：链接封装与 Metalink 使用 `resolve/` 下的平铺文件而非 `resolve/wrapper/` 子包；BT 传输为 `transport/bt` 而非 `transport/torrent`；`interop` 为测试基础设施，不在上表目标结构内、不进 daemon 调用链）。**仍未创建**：`transport/{ed2k,hlsdash}`、`resolve/source`、`sidecar/`、`pkg/`，以及正式 UI。P0 不引入空壳占位包的原则继续有效。
**续包（2026-11-13）**：新增 `cmd/udinteropx`（双引擎外部 harness：aria2-next +
可选 `tools/interop_libtorrent.py` 的真实 libtorrent 2.1.1）与 `cmd/udperf`（1GiB
HTTP Range 性能基准），三者与 `internal/interop/` 同属**测试 / 证据基础设施**，不进 daemon
注册链；`internal/transport/bt` 增加 `WithPlainHandshake()` **仅实验室选项**，
由 `cmd/udinteropx` 显式开启以消除第三方引擎 MSE 首试竞态，`udd` 默认配置不变。
`clientConfig` 因此多一个 `plainHandshake bool` 参数（`Run` / `Probe` 两处调用点同步），
不影响 `core.Resource` / `ChunkWriter` / 状态机契约，也不改变 ADR-0004 的产品边界。
**续包（2026-11-27）**：上段「仍未创建 `transport/{ed2k,hlsdash}`」已过期——
`internal/transport/{ed2k,hls,dash}` 均已落地，其中 `internal/ed2k` 是 fork 的 eD2k 引擎实现，
`internal/transport/ed2k` 是它到 `core.Transport` 的适配层（reader adapter + `Goed2kDownloader`）。
本轮为对齐 eMule 线协议新增/重写以下模块（详见 `16` §3.1）：

| 模块 | 职责 |
|---|---|
| `internal/ed2k/protocol/server/server_ident.go` | `OP_SERVERIDENT`（`0x41`）解析，取出 `ST_UDPFLAGS/UDPKEY/UDPKEYIP`（新增协议包，2026-11-27） |
| `internal/ed2k/protocol/server/udp.go` | Server UDP 源请求/搜索结果编解码 + server-key RC4 信封；严格头解析、支持重复子包头 |
| `internal/ed2k/protocol/client/callback.go` | `OP_CALLBACK`（`0x99`）低 ID 回调转发报文 |
| `internal/ed2k/protocol/client/secure_ident.go` | `OP_PUBLICKEY` / `OP_SECIDENTSTATE` / `OP_SIGNATURE` 线格式（签名不重复带公钥） |
| `internal/ed2k/protocol/client/message.go` | `OP_MESSAGE`（`0x4E`），`MaxClientMessageLen = 450` |
| `internal/ed2k/protocol/client/aich.go` | `OP_AICHREQUEST` / `OP_AICHANSWER`，含 16 字节拒绝应答 |
| `internal/ed2k/protocol/kad/packets.go` | `KADEMLIA_CALLBACK_REQ`（`0x52`，34 字节）/ `FIND_BUDDY_REQ`（`0x51`）/ `FIND_BUDDY_RES`（`0x5A`） |
| `internal/ed2k/secure_ident.go` | 会话级持久 RSA 1024 身份与双向挑战状态机 |
| `internal/ed2k/server_udp.go` | 两个 UDP socket：`CUDPSocket`（`ed2k.serverUDPPort`，默认随机，逐包取 server key）与 `CClientUDPSocket`（`ed2k.udpPort`，peer reask + KAD） |
| `internal/ed2k/friend_list.go` / `collection.go` / `ipfilter.go` / `preview.go` / `search_rating.go` | 好友持久化、Collection 读写、P2P IP 过滤、part 级预览、搜索结果评分 |
| `internal/scheduler/bandwidth_schedule.go` | 分时限速窗口（`Limiter.ApplyAt`，30s 评估） |


## 2. 核心接口（Go）

```go
// ---- core ----
// URLGuard 由 core 定义，实现在 internal/security。core 不得 import
// 任何实现包（§1 依赖方向 / ADR-0020）。
type URLGuard interface {
    Check(ctx context.Context, raw string) error
    DialContext(ctx context.Context, network, addr string) (net.Conn, error)
    MaxRedirects() int
}

type ResolveContext struct {
    Ctx        context.Context
    Credential CredentialRef // 只传引用，不传明文
    Options    map[string]any
    Guard      URLGuard
}

type Resolver interface {
    Name() string
    Match(in Input) bool
    Resolve(ctx ResolveContext, in Input) (*Resource, error)
}

type Transport interface {
    Name() string
    Supports(r *Resource) bool
    // Run 只负责「把字节交给 Writer」，不管理队列/限速/状态迁移；
    // 预算由 Scheduler 通过 Budget 注入。
    Run(ctx context.Context, r *Resource, w ChunkWriter, b Budget) error
    Probe(ctx context.Context, r *Resource) (*ProbeResult, error)
}

type PostProcessor interface {
    Name() string
    // 输入必须是本地文件路径；禁止传入 URL / io.Reader / 网络流。
    Process(ctx context.Context, in LocalFiles, out OutputSpec) (*ProcessResult, error)
}

// Next/Release 让 SQLite chunks 表成为分片唯一真值源：Transport 只领取
// 与归还，不自行推算分片边界、不自行决定重试次数。
type ChunkWriter interface {
    Next(ctx context.Context) (Chunk, bool, error)
    WriteChunk(ctx context.Context, c Chunk, p []byte) error
    Verified(ctx context.Context, c Chunk, sum Hash) error
    Release(ctx context.Context, c Chunk, err error) error
}
```

`Release` 的 `err` 决定归还语义：取消类错误（`context.Canceled` / `DeadlineExceeded`）与可重试错误回 `pending`，不可重试且已达最大次数才落 `failed`；`failed` 只能由用户显式 `Resume` 或崩溃恢复重置，`Transport` 不得静默自动重试。

```go
// ---- scheduler ----
type Scheduler interface {
    Create(ctx context.Context, in Input, opt TaskOptions) (TaskID, error)
    Pause(ctx context.Context, id TaskID) error
    Resume(ctx context.Context, id TaskID) error
    Cancel(ctx context.Context, id TaskID) error
    SetOption(ctx context.Context, id TaskID, opt TaskOptions) error
}

type Limiter interface {
    // 全局唯一权威：所有 Transport 与可选适配器都必须向此处申请预算
    Acquire(ctx context.Context, scope Scope, n int64) (Budget, error)
    SetGlobal(rate BytesPerSec)
}
```

## 3. `Resource` 结构（P0 一次性定死）

```go
type Resource struct {
    ID          string            `json:"id"`
    Kind        ResourceKind      `json:"kind"`      // single | multi | stream | torrent | ed2k
    Engine      Engine            `json:"engine"`    // go（默认）| byo_adapter（可选任务级路由）
    Files       []ResourceFile    `json:"files"`     // 原生支持多文件输出（BT/种子、Metalink）
    Mirrors     []Mirror          `json:"mirrors"`   // 多源，含优先级/区域/失败率
    Checksum    *Checksum         `json:"checksum"`  // 整文件 + 分块 hash 列表
    Headers     map[string]string `json:"headers"`   // 按任务隔离，不共享
    Credential  CredentialRef     `json:"cred_ref"`  // 引用系统钥匙串，禁止内联明文
    Identity    ProtocolIdentity  `json:"identity"`  // ★ 协议身份（见下）
    PostProcess []ProcessSpec     `json:"post_process"`
    Limits      TaskLimits        `json:"limits"`
}

type ResourceFile struct {
    Index    int    `json:"index"`
    Path     string `json:"path"`
    Size     int64  `json:"size"`
    Offset   int64  `json:"offset,omitempty"`
    Selected bool   `json:"selected"`
    URL      string `json:"url,omitempty"` // ADR-0027: 多文件任务的每文件源 URL
}

type ProtocolIdentity struct {
    // BitTorrent
    InfoHashV1  string   `json:"infohash_v1,omitempty"`
    InfoHashV2  string   `json:"btmh,omitempty"`          // v2 / hybrid
    Private     bool     `json:"private,omitempty"`       // BEP 27
    Trackers    [][]string `json:"trackers,omitempty"`   // 分层 tier
    PasskeyRef  string   `json:"passkey_ref,omitempty"`  // 引用，不存明文、不进日志
    PeerID      string   `json:"peer_id,omitempty"`      // 诚实身份，默认 -GT0001-
    TorrentMeta []byte   `json:"-"`                      // 原始 metainfo，不序列化
    // eD2k
    ED2KFileHash string  `json:"ed2k_file_hash,omitempty"`
    AICHRoot     string  `json:"aich_root,omitempty"`
    UserHash     string  `json:"user_hash,omitempty"`
    IdentKeyRef  string  `json:"ident_key_ref,omitempty"` // 持久 RSA 身份，0600
    CreditsRef   string  `json:"credits_ref,omitempty"`   // clients.met 积分
    // 流媒体
    VariantID   string   `json:"variant_id,omitempty"`
    IsAdaptive  bool     `json:"is_adaptive,omitempty"`
}
```

> **设计理由**：若 P0 只按 `URL + Header + Size` 建模，后续加 private flag、v2 双 infohash、passkey、eD2k UserHash / RSA 身份 / 积分时会被迫改表改接口；`getFiles` 等 aria2 RPC 映射也要求 `Files` 原生多文件。完整字段字典见 `06`。

## 4. Task 状态机

```mermaid
stateDiagram-v2
    [*] --> Pending: Create
    Pending --> Resolving: Scheduler 分配
    Resolving --> Ready: Resource 生成
    Resolving --> Failed: 解析失败(不可重试)
    Ready --> Running: 预算就绪
    Running --> Paused: Pause
    Paused --> Running: Resume
    Running --> PostProcessing: 所有分片校验通过
    Running --> Failed: 不可恢复错误
    Running --> Paused: 网络/磁盘暂不可用(可重试)
    PostProcessing --> Completed: .part 原子提交
    PostProcessing --> Failed: 后处理失败(可重试/降级)
    Running --> Canceled: Cancel
    Paused --> Canceled: Cancel
    Completed --> Seeding: BT 且分享率未达标
    Seeding --> Completed: 达到分享率/时长
    Failed --> Ready: 用户重试
```

| 迁移 | 触发 | 持久化动作 |
|---|---|---|
| Create → Pending | API/CLI | 插入 `tasks`，事务内写 `resources` |
| Resolving → Ready | Resolver 成功 | 写 `files` / `mirrors` / `chunks` 初始分片 |
| Running → Paused | 用户 / 重试退避 | 刷 `chunks` 进度、释放预算 |
| PostProcessing → Completed | `.part` rename 成功 | 单事务更新状态 + 清理临时记录 |
| 任意 → Canceled | 用户取消 | 取消 context 树、杀子进程组、清理 `.part` |

**实现校准（2026-12-05）**：`KindTransient`（无源、KAD 超时、连接重置、引擎 `Wait` 异常）
不进入 `Failed`：Scheduler 保持 worker 与 `Running` 状态，以 2s→60s 有界指数退避继续等待，
源稀缺可以无限期等待；只有永久/安全/能力错误与「分片重试次数已耗尽」才落 `Failed`。
`process()` 是这条分类的唯一入口，`core.ErrorKind` 是唯一分类依据。

**不变式**：① 状态迁移只能由 Scheduler 发起；② 任何状态写入必须与分片进度在同一事务；③ 崩溃恢复只信任 `chunks` 表 + 实际文件校验结果，不信任内存态。

> **进度展示快照（2026-12-05）**：eD2k/BT 等引擎自有传输不经过分片账本，只有引擎自己的字节计数器。
> 调度器每 5 秒及每次停机把最后采样写进 `task_options(engine_progress/engine_uploaded)`；
> API 在**所有**状态（Running/Paused/Failed/Canceled 与重启后）都可用该快照补足 `bytesDone`，
> 不再只在 Paused 时读内存冻结表。快照仅用于展示，`tasks.bytes_done` 与 `chunks` 表仍由核心独占记账。

> **实现校准（v0.6，2026-11-13）**：`internal/store.withTx` 在命中 `SQLITE_BUSY` /
> `SQLITE_LOCKED` 时会重放**整个**写事务回调（最多 6 次、5ms 递增退避）。每次重放前
> 事务已回滚，回调只含数据库操作、无 DB 外副作用，因此②「状态写入 + 分片进度同事务」
> 在重放后依然成立，也不会重复提交行；①的 Scheduler 单一写入权威不变。永久锁库、
> `ctx` 取消与非 BUSY 错误立即返回，不改变错误模型。

**取消规则（v0.2 明确）**：`Cancel` 允许从**任意非终态**（`Pending / Resolving / Ready / Running / Paused / PostProcessing / Failed`）进入 `Canceled`；终态 `Completed / Canceled / Seeding` 不可再迁移。上图只绘制了主路径，完整迁移表以 `internal/core/task.go` 的 `transitions` 与 `internal/core/state_test.go` 为准。取消时 Scheduler 取消该任务的 context 树，`chunkWriter.Release` 把在途分片一律回 `pending`，避免「暂停/退出 → 永久 failed → 无法恢复」。

## 5. 分片、断点与校验

- `Chunk{ID, FileIndex, Start, End, State, Attempt, Hash, MirrorIndex}`；BT 的 Piece 映射为同表记录，`ChunkWriter` 统一接口。
- 分配策略：固定大小分片 + 末尾对齐；慢启动（初始 1 连接，按吞吐逐步增至 `maxConnections`）；长尾分片可被空闲连接「窃取」以避免拖尾。
  - **2026-11-17 实现注（HTTP Range 传输）**：慢启动落在 `internal/transport/http/ramp.go` 的 `rampGate`——gate 持有恰好 `maxConnections` 个槽位令牌，但一开始只放出 1 个，其余**扣留**。增长信号是**背压**而非定时器或吞吐估算：分发循环在取不到槽位、真正要排队时才置位，某次分片成功完成后交还一个扣留槽位（一次背压只换取一次增长，上限 `maxConnections`）。因此「填不满一条连接」的链路不会开第二条，而快链路几次分片内就爬到上限；令牌总数守恒，慢启动不会把快链路卡死。失败分片不触发增长。
  - **不做性能声明**：本机回环吞吐波动达 ±3 倍（见 `docs/22`/ADR-0015 注），无法据此断言加速；该项只兑现「初始 1 连接、按观察到的瓶颈逐步增加」这一行为语义，由 `ramp_test.go` 的确定性用例（初始 1 / 仅背压才增长 / 一次背压一次增长 / 单调爬到上限 / 绝不越界 / ctx 取消）与 `TestRunSlowStartRampsConnections`（首个请求必须独占、峰值不超过上限）固定。
- 续传：HTTP 用 `Range`，FTP 用 `RetrFrom(offset)`，SFTP 用偏移读，BT 由库自身 resume，ed2k 由 AICH 分块校验。
- 校验失败：只重下该分片并降该镜像权重，连续失败切换镜像，达到上限才判任务失败。
- 落盘：`预分配（可选）→ 写 .part → fsync 策略可配 → 全片校验 → 原子 rename`。

## 6. 全局限流与并发

- 单进程令牌桶，按 `global / per-task / per-host / per-transport` 分层取号；上传与下载分别计账。
- 并发信号量分两级：全局任务并发、单任务连接数；BT 分片哈希与后处理竞争 CPU，另设 CPU 信号量。
- 取消：`context.WithCancel` 树向下传递；子进程 Unix `Setpgid: true` 杀进程组、Windows `taskkill /T /F`。
- 若启用 BYO 适配器，预算由核心分配后下发，禁止其自读配置（§5.3 of `04`）。

## 7. 错误模型

```go
type ErrorKind int
const (
    KindPermanent ErrorKind = iota // 404、格式错误、凭据无效 → 不重试
    KindTransient                  // 超时、连接重置、5xx、FLOOD_WAIT → 退避重试
    KindCapability                 // sidecar 缺失/版本过低 → 降级并标记能力
    KindSecurity                   // SSRF、路径穿越、校验和不匹配 → 立即失败并告警
)
```

统一错误码见 `07` §6；退避 `min(base * 2^n, cap) + jitter`；`FLOOD_WAIT` 使用服务端给定秒数。

## 8. 事件与可观测性

`Event{TaskID, Type, Timestamp, Payload}` 经内存总线广播到 WebSocket、日志与指标；事件类型与 WS 推送格式见 `07` §4。日志强制脱敏 `Authorization / Cookie / passkey / session`；指标包含吞吐、连接数、分片重试率、sidecar 健康度。

## 9. `PostProcessor` 契约（P0 必须定死）

| 规则 | 说明 |
|---|---|
| 输入 | **只能传本地文件路径**；禁止 URL / `io.Reader` / 网络流。防止 ffmpeg `-i URL` 自己拉流，绕开进度、限速、断点与 Cookie 管理 |
| 输出 | 写 `<target>.part`，成功后由核心 `rename` 原子提交；失败保留原输入以便重试 |
| 实现分层 | `Remux`（纯 Go，默认内置，零依赖）/ `Transcode`（ffmpeg，桌面可选插件） |
| 移动端 | 默认禁用 Transcode，Remux 顶上 |
| 资源 | 预检可用空间（输入+输出约 2×），`-threads N` + 全局并发信号量 + 内存上限 |
| 可观测 | ffmpeg 用 `-progress pipe:1 -nostats` 的 key=value；同时读 stdout 与 stderr 防管道死锁；`-nostdin -y` |
| 取消 | 杀整个进程组/进程树，避免残留进程继续写文件 |

`Remux` 内部步骤：TS 解封装（PAT/PMT/PES）→ H.264 Annex B→AVCC（SPS/PPS 写 `avcC`）、ADTS AAC→MP4 sample → **PTS/DTS 重基准**（跨分片、`EXT-X-DISCONTINUITY`、分离音轨对齐）→ 写 `moov(stts/stsc/stco)` + faststart。fMP4/CMAF 可用 `mp4ff` 直接处理。

> **实现时点注（WBS 14，2026-11-20）**：`internal/postproc` 已注册内置 `remux`（与
> `none` 并列，零 sidecar）。当前实现覆盖单路 TS（H.264/AAC）→ 前置 `moov` 的渐进 MP4
> 与结构合法的 fMP4 直通；写出 `<target>.remux.part` 由核心改名。上表中的
> `EXT-X-DISCONTINUITY` 语义、分离音轨合并与 `mp4ff` 依赖**尚未实现**，不得据此宣称
> 完成；输入总量上限 1GiB，超限返回 `E_CAPABILITY_UNAVAILABLE` 交可选 ffmpeg。

## 10. 插件与 Resolver 注册

`resolve.Registry.Register(resolver)` / `transport.Registry.Register(transport)`，按注册顺序首个 `Match()` 命中者执行。当前链（`internal/app/daemon.go:newBuiltinResolvers()`）：
`metalink → link-wrapper → magnet → torrent → hls → dash → lux? → telegram? → yt-dlp? → [plugin] → direct-http → direct-file → unsupported`。
（`telegram?` 为 opt-in 站点解析器（ADR-0029），`sources.telegram.enabled` 开启才注册，与 transport 同批。）
（`lux?` / `yt-dlp?` 为 opt-in 站点解析器：`sources.lux.enabled` / `sources.ytdlp.enabled` 开启才注册；lux 为进程内纯 Go（ADR-0026），yt-dlp 为 sidecar（ADR-0010 时点注）。）

> **2026-11-19 时点注（WBS 13，ADR-0023）**：`hls` 为协议原生 Resolver，插在 torrent 之后、插件钩子之前——`.m3u8` 直链（或 `{"hls": true}` 强制分类）在此被归为 `KindStream`，不得被站点规则吞掉；变体选流与段下载在传输层 Probe/Run 完成，解析阶段零网络 I/O。

> **2026-11-20 时点注（WBS 12）**：`yt-dlp` 是**可选**站点解析器，仅当
> `sources.ytdlp.enabled=true` 时由 `newBuiltinResolversForConfig` 插在 `dash` 之后、
> 插件钩子之前：`… → hls → dash → yt-dlp → [plugin] → direct-http → …`。
> 默认链仍为上表原样，零 sidecar 基线不变。它只执行 `-J` 取 JSON，
> 不下载字节；选中格式 URL 与站点 URL 均过 SSRFGuard。

协议专属 / 安全敏感内置实现恒在插件之前；插件不得覆盖 `thunder` 解码、Metalink、magnet/.torrent 解析与 SSRF Guard，`internal/plugin/manifest.go:Validate()` 在加载期直接拒绝与之冲突的 `match` 规则。插件位于泛型 `direct-http` 兜底之前，否则站点规则永无命中机会（ADR-0014 §4 的非覆盖清单不含该兜底）。SSRF Guard 在 `Resolve()` 出口统一校验所有产出 URL（含插件 `ctx.http` 的逐跳重定向）。详见 `08` §5 / §10。

## 11. 关键时序（创建任务）

```
API.Create → core.Task(Pending) → Store.Tx 持久化
  → Scheduler.Enqueue → Resolver.Resolve（含 SSRF Guard）
  → Resource → Store.Tx(files/mirrors/chunks) → 状态 Ready
  → Limiter.Acquire → Transport.Run(ChunkWriter, Budget)
  → 分片完成/校验 → PostProcessor.Process(本地路径) → Store 原子提交
  → Event(completed) → WS 推送
```

## 12. P0 交付检查表（2026-11-08 已验收）

| 检查项 | 状态 | 证据 |
|---|---|---|
| `Resource` 含 `Files[]` 与 `ProtocolIdentity` 全字段，且有 JSON 往返测试 | ✅ | `internal/core/types.go`；`internal/core/resource_test.go`（含 `TorrentMeta` 不序列化断言） |
| `PostProcessor` 签名只收本地路径，且有静态检查防止被改成 URL | ✅ | `internal/core/interfaces.go`；`internal/postproc/postproc_test.go`；`tools/check_arch.py` 守卫 3 |
| `Limiter` 为唯一实现，代码中不存在第二处速率配置读取 | ✅ | `internal/scheduler/limiter.go`；`tools/check_arch.py` 守卫 4；`internal/scheduler/limiter_test.go` |
| Task 状态机迁移表与 `06` 表结构一致，kill -9 恢复用例通过 | ✅ | `internal/core/task.go`；`internal/store/recover.go`；`internal/scheduler/scheduler_test.go:TestCrashRecoveryReusesChunks` |
| `CGO_ENABLED=0 go build ./...` 通过 | ✅ | `make build` 六平台矩阵（`darwin/linux/windows × amd64/arm64`），全绿 |
| 所有外部能力以接口占位，P0 不引入任何 sidecar 框架实现 | ✅ | `go.mod` 仅 3 个直接依赖；无 `os/exec`、无 `import "C"`（守卫 2 / 5） |

附加门禁：`go test ./... -count=1`、`go test -race` 关键包、`go vet ./...`、`gofmt`、`python3 tools/check_arch.py`、`python3 tools/build_docs.py --check` 均通过；端到端冒烟见 [CHANGELOG.md](../CHANGELOG.md) `0.1.0` 的 Fixed 段。

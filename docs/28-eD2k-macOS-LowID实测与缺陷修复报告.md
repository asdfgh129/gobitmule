# eD2k macOS LowID 实测与四处缺陷修复报告

> 文档编号：UD-DOC-28 ｜ 版本：v1.0 ｜ 状态：**草案（实测报告；待评审组复核）** ｜ 日期：2026-12-01 ｜ 维护责任：架构/QA

> **本报告回答的问题**：在一台**没有端口 NAT、不可能取得 HighID** 的 macOS 机器上，`udd` 的
> eD2k 搜索与下载是否可用；以及实测暴露出的四处缺陷的根因、修复与回归证据。
> 结论先行：**搜索可用（KAD 14/14 条）、LowID 下下载可用（46–77 KiB/s，来源池 2–5/23）、
> 断点续传可用（0 → 19,456,000 → 48,640,000 字节）、完整性校验通过（MD4 与链接一致）**；
> 四处缺陷已修复并各配单测；服务器 UDP 搜索 `added=0` **不是匹配器缺陷**，是服务器不回包
> 与真实过滤两类原因，已新增 `hash_only` 计数把两者分开报告。

---

## 1. 目的与范围

| 项 | 内容 |
| --- | --- |
| 目的 | 验证 eD2k 在 **LowID 环境**下的搜索、下载、续传、完整性；复核服务器 UDP 搜索 `added=0`；修复实测暴露的缺陷 |
| 范围内 | `cmd/udd` + `internal/ed2k`（fork 的 goed2k 引擎）+ `internal/transport/ed2k` + `internal/scheduler` + `internal/store` + `internal/config` |
| 范围外 | BT/DASH/HLS 通路；HighID 能力（本机无端口 NAT，不构成本轮结论）；AICH 完整性与 SecureIdent 对端信任（未逐项取证） |
| 复跑方式 | §9 给出全部命令；`dist/logs/*.log` 与 `dist/ed2k-mac/*.json` 为原始证据（`dist/` 已 gitignore） |

---

## 2. 实测环境

| 项 | 值 |
| --- | --- |
| 机型 / 架构 | Mac（x86_64，`darwin/amd64`） |
| 操作系统 | macOS 15.5（Darwin，APFS，根卷 sealed 只读 + `/System/Volumes/Data` 数据卷） |
| Go | `go1.27.4 darwin/amd64`，`CGO_ENABLED=0`，`GOTOOLCHAIN=auto` |
| 二进制 | `dist/udd`、`dist/udctl`（单文件，无外部依赖） |
| 数据库 | 默认 `~/Library/Application Support/ud/state.db`；本轮另用 `dist/ud-verify/state.db`（§7.4） |
| 下载目录 | `/Users/bemin/Downloads/ud/ed2k` |
| 监听 | `127.0.0.1:0`（随机回环端口），eD2k `tcpPort=4662` / `udpPort=4672` |
| 网络约束 | **无端口 NAT**：4662/4672 不可从公网回连，服务器必然判 LowID；上行带宽有限 |

**LowID 判定证据**：`OP_IDCHANGE` 回传的 `clientID` 全程小于 `16777216`（HighID 阈值），
四轮实测分别为 `14179680`、`14227086`、`932226`、`932464`；服务器侧同时打印
`WARNING : You have a lowid`。这符合「无端口 NAT」的预期，**不是缺陷**。

---

## 3. 测试方法

1. `go build -o dist/udd ./cmd/udd && go build -o dist/udctl ./cmd/udctl`。
2. 以仓库根的本地 `config.yaml`（已 gitignore）启动：`./dist/udd -config config.yaml -log-level debug -open-browser=false`。
3. 全部操作走 REST：`POST /api/v1/ed2k/search`、`GET /api/v1/ed2k/search`、`POST /api/v1/tasks`、
   `GET /api/v1/tasks/{id}`、`PATCH /api/v1/config`、`POST /api/v1/ed2k/servers/{connect,disconnect}`。
4. 速率采样脚本每 20 s 记录一次 `bytesDone` / `speed` / 活跃来源数，落 `dist/ed2k-mac/speed.csv`。
5. 完整性：下载一个**小体积**已知哈希的 eD2k 文件，本地算 MD4 与链接哈希比对。
6. 续传：下载中两次 `SIGTERM`，重启后核对 `resumedBytes` 与进度是否继续增长。

---

## 4. 结果一：搜索

### 4.1 KAD 通路（主通路，可用）

`POST /api/v1/ed2k/search {"query":"ubuntu 26.04","scope":"all"}` 在约 20 s 内 `FINISHED`，
返回 **14 条**结果，**全部 `source=kad`**（`dist/ed2k-mac/search-1.json`）。前四条：

| 文件名 | 大小（字节） | 哈希（MD4） |
| --- | --- | --- |
| `ubuntu-26.04-desktop-amd64.iso` | 6,518,974,464 | `26DFB3060428ACECE9EC8864DE7126AE` |
| `ubuntu-26.04.1-desktop-amd64.iso` | 6,482,409,472 | `64AB70154A7E25D6408988A37E3D0AF3` |
| `ubuntu-unity-26.04-desktop-amd64.iso` | 4,189,728,768 | `A1E52EB7857561C2FF5FC9285D62D39F` |
| `ubuntu-budgie-26.04-desktop-amd64.iso` | 4,121,487,360 | `54810141DA74B5CB09626DD8A8A338AF` |

第二轮复跑（修复后的二进制）同样 `state=FINISHED results=14`，说明搜索结果可复现、不依赖修复项。

### 4.2 服务器 UDP 搜索通路（部分服务器不回包）

第二轮实测对 `176.123.5.89:4725`（eMule Sunrise）发出 `OP_GLOBSEARCHREQ3 (0x90)`：
日志有 `server udp -> glob search`，但**该服务器从不回任何 UDP 报文**（明文/加密、
装/不装 server key、改用 legacy `0x98` 四种组合均为零回包）。对 `82.192.72.186:4661`
（Drunken Donkey）同一份代码能正常收到 `0x99` 并入库。详见 §6。

---

## 5. 结果二：LowID 下的下载能力

### 5.1 速率与来源池

采样窗口 8 个点（`dist/ed2k-mac/speed.csv`，间隔 20 s）：`bytesDone` 从 **76,428,745** 增至
**86,117,834**（Δ 9,689,089 字节 / 约 2.5 min）；`speed` 最小 **46.2**、均值 **61.0**、最大
**77.3 KiB/s**；活跃来源 `2`。整轮观测区间为 **46–130 KiB/s**。

`peersinfo` 证据：`26DFB306…126AE live=5 known=23 out=23`，波动区间 `live=1..17`，
即**已知 23 个来源里只有 2–5 个能真正连上**。LowID 的代价主要体现在这里：己方无法被回连，
只能主动连出，可用来源被对端的连接槽位与队列位置压制。

### 5.2 完整性（端到端校验通过）

以 494,938 字节的 `ubuntu-26.04.1-desktop-amd64.iso.1.torrent` 做小样本校验：任务进入
`Completed`，本地文件 MD4 = `cdbbf9c0f5453413f816c05111d5d449`，与 eD2k 链接哈希一致。
说明分片落盘、块校验、合并与 `Commit` 全链路正确。

> 6.07 GiB 的 ISO **未在本轮 macOS 会话完成**（86.1 MB / 6.52 GB）。按实测均值 ~61 KiB/s 外推，
> LowID + 23 个来源的池子无法在单次会话内完成，这是**环境结论，不是缺陷**。
>
> 同一文件在 Windows 主机 A（`192.168.1.206`）上已完成：`docs/27` §10 记录 `2026-12-01 03:13:55`
> 转 `Completed`，6,518,974,464 字节、`numPieces=1555` / `chunksVerified=1555`、bitfield 全 `ff`、
> 偏移 `0x8001` 读到 `CD001`，修复后 121 分钟补完 4.06 GB（均速约 0.53 MB/s）。**两台主机的
> 速率差异（0.53 MB/s vs 46–130 KiB/s）本轮未归因**，候选因素为 LowID、源池大小与时段，
> 不下结论。

### 5.3 续传（可用，无死锁）

两次 `SIGTERM` 后重启，`ed2k transfer started` 记录的 `resumedBytes` 依次为
`0` → **19,456,000** → **48,640,000**，随后进度继续增长。两个数值都是 102,400 字节分片的整数倍
（190 片 / 475 片），符合「只续传完整分片」的不变量。第一轮修复的
「续传后 `paused=true` 死锁」（见 `docs/27`）在本轮未复现。

---

## 6. 缺陷一：服务器 UDP 搜索 `got=9/9/9/3 条, added=0` 复核

### 6.1 现象

第一轮日志反复出现：

```
server udp search results got=9 added=0     ×3
server udp search results got=3 added=0     ×1
server udp search results got=1 added=0     ×9
server udp search results got=1 added=1     ×8
```

`got` 有回包但 `added=0`，怀疑「解析出来的条目全被匹配器丢掉」。

### 6.2 复核方法与结论

对真实服务器抓包并回放到生产解析路径，逐字节比对后结论是**两类完全不同的原因**：

| 情形 | 现象 | 判定 |
| --- | --- | --- |
| 服务器根本不回包 | `176.123.5.89:4725` 对 `0x90` 零回包（明文/加密/`0x98` 均零） | **服务器侧行为**，与匹配器无关 |
| 回包但条目确实不匹配 | `82.192.72.186:4661` 回的条目是 `Collegamento Internet Ubuntu [ITA].pdf` 一类「查询词出现在无关语境」的文件 | **过滤正确**，`added=0` 是期望行为 |

即：**`added=0` 不是缺陷**。真正的问题是**可观测性缺陷**——`hash_only`（仅哈希索引的服务器
回 `hash/size/sources` 但不带 `FT_FILENAME`，只能丢弃）与「被过滤器正常丢弃」被混在同一个
`added=0` 里，无法区分。

### 6.3 修复

`internal/ed2k/session.go` 的 `onUDPSearchResults` 把三元归因拆开：

```go
if result.FileName == "" {
    hashOnly++
    continue
}
if !matchesSearchFilters(result, params) { continue }
if !s.applySearchRating(&result) { continue }
task.mergeResult(result); count++
debugPeerf("server udp search results got=%d added=%d hash_only=%d filtered=%d",
    len(entries), count, hashOnly, len(entries)-count-hashOnly)
```

第二轮修复后实测（Drunken Donkey，同一查询）：

```
server udp search results got=1 added=1 hash_only=0 filtered=0   ×4
server udp search results got=1 added=0 hash_only=0 filtered=1   ×2
```

`filtered=1` 明确表示「回包里的条目被过滤器丢弃」，不再是不可区分的 `added=0`。
回归单测：`internal/ed2k/udp_search_hash_only_test.go`（`TestOnUDPSearchResultsSkipsHashOnlyEntries`）。

---

## 7. 缺陷二～四：三处工程缺陷

### 7.1 `~` 不展开（数据写错目录）

| 项 | 内容 |
| --- | --- |
| 现象 | `ed2k.outputDir: "~/Downloads/ud/ed2k"` 时，下载数据落在 **`<仓库根>/~/Downloads/ud/ed2k/`**，而任务的 `.part` 仍是一个空的稀疏文件 |
| 根因 | 只有 `downloadDir` 走 `ExpandHome`，`ed2k.outputDir` / `nodesDat` / `serverMet` / `ipFilter` / `spamFilter` / `plugins.dir` / `postProcess.ffmpegBinary` / `sources.ytdlp.binary` 全部原样使用，`~` 被当作普通目录名 |
| 修复 | `internal/config/config.go` 新增 `expandPaths()`，`Load()` 统一展开上述字段；**只对以 `~/` 开头的路径生效**，裸二进制名（`ffmpeg`、`yt-dlp`）保持不变 |
| 续传侧 | `internal/ed2k/client_state.go` 的 `LoadState` 用本地 `expandUserPath()` 迁移已持久化的 `target_path`，避免旧记录继续写错目录（引擎层不依赖 config） |
| 回归 | `internal/config/expand_paths_test.go`（2 例）、`internal/ed2k/client_state_tilde_test.go`（2 例） |
| 残留证据 | 引擎 resume 文件里确实存着字面 `~` 路径：`/tmp/ud-test/ed2k-resume/26dfb30….json` 与 `5e4e8ea….json` 的 `target_path` 均为 `~/Downloads/ud/ed2k/…`；同一目录下修复后新建的 `cdbbf9c….json` 已是绝对路径。旧路径持续写入，在仓库根堆出 **217 MB** 的 `~/` 目录（§8 第 4 项） |

### 7.2 Paused 时 `bytesDone` 归零

| 项 | 内容 |
| --- | --- |
| 现象 | 运行中暂停任务，`GET /api/v1/tasks/{id}` 的 `bytesDone` 变成 `0` |
| 根因 | `bytesDone` 来自「核心分片账本」，而引擎自有传输的已提交分片为 0；进度靠调度器的 `liveProgress` 覆盖层补上。`run()` 的 defer 在 `cancel()` 后立即 `clearLiveProgress`，覆盖层被抹掉，任务又处于 `Paused`（不会重新上报），于是显示 0 |
| 修复 | `internal/scheduler/scheduler.go` 新增 `pausedProgress` / `pausedUploaded` 冻结表：`Pause()` 先 `freezeLiveProgress`，`run()` 在 `clearLiveProgress` 之后 `thawLiveProgress` 恢复；`applyLiveProgress` 仅在 `t.State == StatePaused` 时回落到冻结值；`Delete()` 清理冻结表 |
| 语义 | 冻结值只服务「暂停期间的展示」，恢复运行后以引擎上报为准，不参与账本，不改变 ADR-0002 的两本账 |
| 回归 | `internal/scheduler/paused_progress_test.go`（2 例） |

> **2026-12-05 扩展**：冻结表只覆盖用户主动暂停，且只活在内存里；失败、取消、优雅停机与
> daemon 重启仍会把 `bytesDone` 显示成 0。现在 `engine_progress` / `engine_uploaded` 快照
> 每 5 秒及每次 `clearLiveProgress` 写入 `task_options`，`applyLiveProgress` 对所有状态回退，
> 并把冻结表保留为同进程内更即时的样本。回归见 `extra_test.go`
> `TestFailureKeepsPersistedProgress`（含「新调度器」重启场景）。

### 7.3 默认 DB 路径 WAL 失败（`enable WAL: disk I/O error (2570)`）

这一项是本轮最花时间的一处，结论分三层。

**(1) 根因：不是 WAL 本身的问题，是「删不掉 journal 文件」。**

`2570` = `SQLITE_IOERR | (10<<8)` = **`SQLITE_IOERR_DELETE`**。切到 WAL 时 SQLite 必须
**unlink 回滚日志文件**；该 unlink 在 `~/Library/Application Support/ud/` 下被拒绝，
于是整个 `Open` 失败、守护进程直接起不来。用系统自带 `sqlite3` 独立复现，排除驱动因素：

```
$ sqlite3 /Users/bemin/ud-probe2/w.db "PRAGMA journal_mode=WAL; create table t(x); insert into t values(1);"
wal
Error: stepping, disk I/O error (10)        ← 与 udd 完全一致的失败
$ sqlite3 /tmp/ud-probe/a.db "PRAGMA journal_mode=WAL;"
wal                                          ← 同一命令，/tmp 下成功
```

对照实验（同一台机器）：

| 路径 | WAL | DELETE | TRUNCATE | PERSIST |
| --- | --- | --- | --- | --- |
| `/tmp/...` | ✅ | ✅ | ✅ | ✅ |
| `/Volumes/Data-common/...`（仓库卷） | ✅ | ✅ | ✅ | ✅ |
| `~/Library/Application Support/ud/` | ❌ 2570 | 首轮可写，崩溃后卡死 | 提交后残留 12,824 字节 journal | 需先回滚 hot journal，同样失败 |

即**该目录的 journal 文件删除/截断被环境策略拒绝**（本轮由运行环境的安全策略施加），
属环境性限制；但它暴露了代码侧的真实脆弱点：**WAL 是优化项，却被当成启动的硬前提**。

**(2) 修复：降级 + 提交自检。**

`internal/store/store.go`：

- `applyJournalMode()` 按 **WAL → PERSIST → TRUNCATE → DELETE** 阶梯尝试，返回实际生效的模式；
  PERSIST 排在最前，因为它是唯一**既不 unlink 也不 ftruncate** 的回滚模式——恰恰是拒绝 WAL
  的主机最可能接受的那个。
- `verifyCommit()` 在选模后跑一个**真实事务**（建表/插入/删表全在同一事务内，成功后不留痕迹），
  证明「这个模式真的能提交」。这一步把原先运行中才炸的
  `task failed: disk I/O error (2570)` 提前成启动期错误。
- `JournalMode()` / `JournalWarn()` 暴露实际模式与降级原因；`internal/app/daemon.go` 在启动时
  打一条 WARN，降级不再是静默行为。

实测对照：

| 场景 | 修复前 | 修复后 |
| --- | --- | --- |
| 仓库卷 `dist/ud-verify/state.db` | 正常（WAL） | 正常（WAL，无告警） |
| `~/Library/Application Support/ud/state.db`（可写但禁删 journal） | `enable WAL: disk I/O error (2570)`，进程退出 | 降级并 WARN；若连提交都不行则**报可执行的错**（见下） |
| 已被 hot journal 卡死的同目录 DB | 同上，且无法自愈 | `sqlite cannot use any journal mode in …: disk I/O error (2570); the filesystem is refusing journal-file operations — point --db at a writable volume, or remove a stale -journal file next to the database` |

**(3) 结论与运维口径。** 该目录被策略锁死后，**连回滚 hot journal 都需要被拒绝的那个操作**，
任何代码都无法自愈，必须由人删掉 `state.db-journal`（或换 `--db`）。因此本轮口径是：

- 代码侧：**WAL 不可用不再等于启动失败**，且降级可见、可自检（已修复，含 6 例单测）。
- 环境侧：`~/Library/Application Support/ud/` 在受策略约束的会话中不可用；请把 `--db`
  指向可写卷（本轮验证：仓库卷与 `/tmp` 均正常），或在普通终端里直接运行 `udd`（无策略注入）。

回归单测：`internal/store/journal_mode_test.go`（`TestApplyJournalMode*` 3 例、
`TestOpenUsesWALOnAWritableFilesystem`、`TestVerifyCommitRejectsAReadOnlyDatabase`、
`TestVerifyCommitLeavesNoTrace`）。

---

## 8. 未修复项与已知问题（如实记录，不翻转发布结论）

| # | 问题 | 影响 | 处置 |
| --- | --- | --- | --- |
| 1 | `POST /api/v1/ed2k/servers/connect` 在**已有活动连接**时忽略请求体里的地址，仍返回旧服务器 | 无法脚本化切服务器；本轮靠 `disconnect` 后再 `connect` 绕过 | 记录，未修 |
| 2 | `OP_SERVERIDENT` 的 `udpFlags` 未参与 UDP 搜索 opcode 选择：Drunken Donkey 报 `udpFlags=0x0010073b`（含 `0x10` `SRV_UDPFLG_EXT_GETFILES`），代码仍选 legacy `0x98` | 可能错过 `0x92/0x90` 的更优路径 | 记录，未修（`docs/26` 已收口该议题） |
| 3 | `GET /api/v1/ed2k/servers` 的顶层 `connected` 在握手进行中为空，而 `servers[]` 里目标项已是 `connected=true` | 字段语义不一致，易误判 | 记录，未修 |
| 4 | 仓库根残留缺陷 7.1 产生的 `~/` 目录（`./~/Downloads/ud/ed2k/ubuntu-26.04-desktop-amd64.iso`，217 MB） | 占空间；若被 `git add .` 会误提交 | 未删除，需人工 `rm -rf './~'` |
| 5 | `~/Library/Application Support/ud/daemon.json` 可能指向已退出实例的端口 | `udctl` 连不上 | 重启 `udd` 会覆盖；卡死场景见 §7.3 |

---

## 9. 证据清单与复跑命令

原始证据（`dist/` 已 gitignore，仅本机留存）：

| 文件 | 内容 |
| --- | --- |
| `dist/ed2k-mac/search-1.json` | 第一轮搜索快照（14 条，全 KAD） |
| `dist/ed2k-mac/task-detail-{1,2,3}.json` | 下载中三个时点的任务详情（10.8 MB / 16.1 MB / 21.6 MB） |
| `dist/ed2k-mac/speed.csv` | 速率采样（8 点，76.4 → 86.1 MB） |
| `dist/logs/udd-run.log` | 第一轮主日志（`peersinfo` / `GetFileSources` / `CompressedPart32`） |
| `dist/logs/udd-diag*.log` | UDP 抓包与回放诊断 |
| `dist/logs/udd-verify{,2,3}.log` | 第二轮修复验证日志（WAL 降级、`hash_only` 计数） |

复跑：

```bash
# 构建
go build -o dist/udd ./cmd/udd && go build -o dist/udctl ./cmd/udctl

# 启动（DB 放在可写卷上，避开受限目录）
./dist/udd -config config.yaml \
  -db "$PWD/dist/ud-verify/state.db" -log-level debug -open-browser=false

# 搜索
curl -s -X POST http://127.0.0.1:PORT/api/v1/ed2k/search \
  -H 'Content-Type: application/json' -d '{"query":"ubuntu 26.04","scope":"all"}'
curl -s http://127.0.0.1:PORT/api/v1/ed2k/search | jq '.snapshot.state, (.snapshot.results|length)'

# 下载 + 采样
curl -s -X POST http://127.0.0.1:PORT/api/v1/tasks -H 'Content-Type: application/json' \
  -d '{"input":"ed2k://|file|ubuntu-26.04-desktop-amd64.iso|6518974464|26DFB3060428ACECE9EC8864DE7126AE|/"}'
curl -s http://127.0.0.1:PORT/api/v1/tasks/$ID | jq '.task.state, .task.bytesDone'

# UDP 归因（看 hash_only / filtered 两个计数）
grep -o 'server udp search results got=[0-9]* added=[0-9]* hash_only=[0-9]* filtered=[0-9]*' dist/logs/*.log | sort | uniq -c

# 回归
go test ./internal/store/ ./internal/config/ ./internal/scheduler/ ./internal/ed2k/ -run 'JournalMode|VerifyCommit|Expand|Tilde|Paused|HashOnly' -v
```

---

## 10. 结论

1. **LowID 下 eD2k 可用**：搜索走 KAD 稳定返回；下载 46–130 KiB/s；续传与完整性校验均通过。
   HighID 的收益（可被回连、来源更多）在本机无法验证，不作为结论。
2. **服务器 UDP 搜索 `added=0` 不是缺陷**：一台服务器根本不回 `0x90`，另一台回的是真不匹配的条目。
   已把 `hash_only` 从 `filtered` 里拆出来，使此类归因不再靠猜。
3. **三处工程缺陷（`~` 展开、Paused 归零、WAL 失败）已修复并各配回归单测**；
   WAL 一处额外加了「提交自检」，把运行期数据面错误提前为启动期可执行错误。
4. **未闭环项**见 §8，均为记录在案、不影响本轮结论的已知问题。

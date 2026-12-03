package app

// Bridge the forked goed2k engine's protocol log into ud's durable event
// timeline. The engine already describes every meaningful wire operation in
// logx; forwarding those records keeps the UI honest without duplicating the
// protocol state machine. Noisy byte-level lines (socket reads, fragment
// writes) are deliberately not turned into events.

import (
	"context"
	"fmt"
	"log/slog"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/asdfgh129/gobitmule/internal/core"
	goed2k "github.com/asdfgh129/gobitmule/internal/ed2k"
	"github.com/asdfgh129/gobitmule/internal/resolve"
	"github.com/asdfgh129/gobitmule/internal/security"
	"github.com/asdfgh129/gobitmule/internal/store"
)

type ed2kActivity struct {
	op       string
	phase    string
	summary  string
	level    string
	hash     string
	endpoint string
	count    int
	dedupe   string
	skip     bool
}

type ed2kEventRelay struct {
	bus *core.EventBus
	st  *store.Store
	log *slog.Logger

	mu       sync.Mutex
	lastSeen map[string]int64

	taskMu     sync.Mutex
	taskByHash map[string]core.TaskID
	taskAt     int64

	unsubscribe func()
}

func newED2KEventRelay(bus *core.EventBus, st *store.Store, log *slog.Logger) *ed2kEventRelay {
	r := &ed2kEventRelay{bus: bus, st: st, log: log, lastSeen: make(map[string]int64)}
	r.unsubscribe = goed2k.SubscribeActivity(r.accept)
	return r
}

func (r *ed2kEventRelay) close() {
	if r != nil && r.unsubscribe != nil {
		r.unsubscribe()
		r.unsubscribe = nil
	}
}

func (r *ed2kEventRelay) accept(record goed2k.ActivityRecord) {
	activity := classifyED2KActivity(record)
	if activity.skip || strings.TrimSpace(activity.summary) == "" {
		return
	}
	if !r.shouldEmit(activity) {
		return
	}
	level := activity.level
	if level == "" {
		switch {
		case record.Level >= slog.LevelError:
			level = "danger"
		case record.Level >= slog.LevelWarn:
			level = "warn"
		default:
			level = "info"
		}
	}
	event := core.Event{
		Type:   core.EventED2KActivity,
		TaskID: r.taskID(activity.hash, activity.endpoint),
		Ts:     time.Now().UnixMilli(),
		Payload: map[string]any{
			"op":       activity.op,
			"phase":    activity.phase,
			"summary":  security.Redact(activity.summary),
			"level":    level,
			"hash":     activity.hash,
			"endpoint": activity.endpoint,
		},
	}
	if activity.count >= 0 {
		event.Payload["count"] = activity.count
	}
	r.bus.Publish(event)
	if err := r.st.InsertEvent(context.Background(), event); err != nil && r.log != nil {
		r.log.Debug("persist eD2k activity event", "error", err)
	}
}

func (r *ed2kEventRelay) shouldEmit(a ed2kActivity) bool {
	key := a.dedupe
	if key == "" {
		key = strings.Join([]string{a.op, a.phase, a.hash, a.endpoint, a.summary}, "|")
	}
	ttl := int64(1500)
	switch a.op {
	case "peer.transfer", "peer.status", "upload.accept", "upload.request", "upload.queue", "upload.transfer", "upload.session":
		ttl = 10000
	case "source.query", "kad.query":
		ttl = 2000
	case "server.state", "peer.state":
		ttl = 5000
	}
	now := time.Now().UnixMilli()
	r.mu.Lock()
	defer r.mu.Unlock()
	if last := r.lastSeen[key]; last > 0 && now-last < ttl {
		return false
	}
	r.lastSeen[key] = now
	if len(r.lastSeen) > 2048 {
		for k, ts := range r.lastSeen {
			if now-ts > 60000 {
				delete(r.lastSeen, k)
			}
		}
	}
	return true
}

// taskID resolves an eD2k file hash (or a live peer endpoint) to the ud task
// that owns it. The cache is refreshed lazily: most relays carry a hash and a
// handful of runs never carry any at all.
func (r *ed2kEventRelay) taskID(hash, endpoint string) core.TaskID {
	hash = strings.ToUpper(strings.TrimSpace(hash))
	if hash == "" && endpoint != "" {
		// Two simultaneous eD2k transfers can use the same peer endpoint. The
		// wire logs that need this fallback (SendingPart32, block register)
		// carry no file hash, so guessing the first match attributed Budgie's
		// 4.1GB offsets to the video task. Ambiguous means unknown: drop the
		// event rather than write a false task history.
		var found string
		for _, snap := range goed2k.ActivePeerStatuses() {
			if snap.Peer.Endpoint.String() != endpoint {
				continue
			}
			candidate := strings.ToUpper(snap.TransferHash.String())
			if found != "" && found != candidate {
				return ""
			}
			found = candidate
		}
		hash = found
	}
	if hash == "" || strings.EqualFold(hash, "00000000000000000000000000000000") {
		return ""
	}
	now := time.Now().UnixMilli()
	r.taskMu.Lock()
	cached := now-r.taskAt < 10000
	id := r.taskByHash[hash]
	r.taskMu.Unlock()
	if cached {
		return id
	}
	tasks, _, err := r.st.ListTasks(context.Background(), core.TaskFilter{Limit: 200})
	if err != nil {
		return ""
	}
	byHash := make(map[string]*core.Task)
	priority := make(map[string]int)
	for _, task := range tasks {
		if !strings.HasPrefix(strings.ToLower(task.Input), "ed2k://") {
			continue
		}
		_, _, taskHash, _, err := resolve.ParseED2KLink(task.Input)
		if err != nil || taskHash == "" {
			continue
		}
		key := strings.ToUpper(taskHash)
		// Two tasks can point at the same file (a failed retry plus the live
		// one). Attribute live protocol activity to the running task, not the
		// newest row in the database.
		rank := 0
		switch task.State {
		case core.StateRunning:
			rank = 4
		case core.StatePaused, core.StatePostProcessing, core.StateSeeding:
			rank = 3
		case core.StateReady, core.StateResolving, core.StatePending:
			rank = 2
		case core.StateCompleted:
			rank = 1
		}
		current := byHash[key]
		if current == nil || rank > priority[key] ||
			(rank == priority[key] && task.UpdatedAt > current.UpdatedAt) {
			byHash[key] = task
			priority[key] = rank
		}
	}
	ids := make(map[string]core.TaskID, len(byHash))
	for key, task := range byHash {
		ids[key] = task.ID
	}
	r.taskMu.Lock()
	r.taskByHash = ids
	r.taskAt = now
	r.taskMu.Unlock()
	return ids[hash]
}

func logArg(args []any, key string) any {
	for i := 0; i+1 < len(args); i += 2 {
		if name, ok := args[i].(string); ok && name == key {
			return args[i+1]
		}
	}
	return nil
}

func logString(args []any, key string) string {
	switch v := logArg(args, key).(type) {
	case string:
		return v
	case fmt.Stringer:
		return v.String()
	case nil:
		return ""
	default:
		return fmt.Sprint(v)
	}
}

func logInt(args []any, key string) int {
	switch v := logArg(args, key).(type) {
	case int:
		return v
	case int64:
		return int(v)
	case float64:
		return int(v)
	case string:
		n, _ := strconv.Atoi(v)
		return n
	default:
		return 0
	}
}

var (
	ed2kEndpointPattern = regexp.MustCompile(`^(?:server|peer)\s+(\S+)\s`)
	ed2kHashPattern     = regexp.MustCompile(`(?i)\b[0-9a-f]{32}\b`)
	ed2kGetSources      = regexp.MustCompile(`(?i)^server\s+(\S+)\s+->\s+GetFileSources\s+([0-9a-f]{32})\s+size=(\d+)`)
	ed2kFoundSources    = regexp.MustCompile(`(?i)^server\s+(\S+)\s+<-\s+FoundFileSources\s+hash=([0-9a-f]{32})\s+count=(\d+)`)
	ed2kUDPSources      = regexp.MustCompile(`(?i)^server udp sources hash=([0-9a-f]{32}) got=(\d+) added=(\d+)`)
	ed2kUDPQuery        = regexp.MustCompile(`(?i)^server udp -> glob sources ([0-9a-f]{32}) to (\S+)`)
	ed2kCountPattern    = regexp.MustCompile(`count=(\d+)`)
	ed2kRankPattern     = regexp.MustCompile(`rank=(\d+)`)
	ed2kCodePattern     = regexp.MustCompile(`code=(-?\d+)`)
	ed2kBytesPattern    = regexp.MustCompile(`bytes=(\d+)`)
	ed2kBlocksPattern   = regexp.MustCompile(`blocks=(\d+)`)
)

func firstEndpoint(msg string) string {
	if m := ed2kEndpointPattern.FindStringSubmatch(msg); len(m) == 2 {
		return m[1]
	}
	return ""
}

func firstHash(msg string) string {
	return strings.ToUpper(ed2kHashPattern.FindString(msg))
}

func classifyED2KActivity(record goed2k.ActivityRecord) ed2kActivity {
	msg := strings.TrimSpace(record.Message)
	args := record.Args
	var a ed2kActivity
	a.count = -1

	// Structured slog calls carry reliable keys; prefer them over regexes.
	switch msg {
	case "source discovery triggered":
		a.op, a.phase = "source.query", "request"
		a.hash = logString(args, "hash")
		a.summary = fmt.Sprintf("发起找源：服务器 %d、KAD %d；活跃源 %d / 已知源 %d",
			logInt(args, "server"), logInt(args, "dht"),
			logInt(args, "active_peers"), logInt(args, "known_peers"))
		return a
	case "dht source search started":
		a.op, a.phase = "kad.query", "request"
		a.hash = logString(args, "hash")
		a.summary = fmt.Sprintf("KAD 发起 find-sources（%s）", formatED2KSize(logInt64(args, "size")))
		return a
	case "dht source search skipped: no bootstrap nodes":
		a.op, a.phase, a.level = "kad.query", "skipped", "warn"
		a.hash = logString(args, "hash")
		a.summary = "KAD 无可用引导节点，跳过 find-sources"
		return a
	case "dht source search start failed":
		a.op, a.phase, a.level = "kad.query", "failed", "warn"
		a.hash = logString(args, "hash")
		a.summary = fmt.Sprintf("KAD find-sources 启动失败：%s", logString(args, "err"))
		return a
	case "dht source search result":
		a.op, a.phase, a.level = "kad.answer", "response", "success"
		a.hash = logString(args, "hash")
		results, parsed, added := logInt(args, "results"), logInt(args, "parsed"), logInt(args, "added")
		a.count = added
		a.summary = fmt.Sprintf("KAD 应答 %d 个源：有效 %d，加入任务 %d", results, parsed, added)
		return a
	case "dht source search result dropped":
		a.op, a.phase, a.level = "kad.answer", "dropped", "warn"
		a.hash = logString(args, "hash")
		a.count = logInt(args, "results")
		a.summary = fmt.Sprintf("KAD 应答 %d 个源，但任务已结束或替换，结果丢弃", a.count)
		return a
	case "kad traversal done":
		kind := logString(args, "kind")
		if kind == "" || kind == "find-keywords" || kind == "search-keyword" {
			a.skip = true
			return a
		}
		a.op, a.phase = "kad.answer", "response"
		a.hash = logString(args, "target")
		responses, timeouts, results := logInt(args, "responses"), logInt(args, "timeouts"), logInt(args, "results")
		a.count = results
		a.summary = fmt.Sprintf("KAD %s 完成：应答 %d / 超时 %d / 结果 %d", kind, responses, timeouts, results)
		return a
	case "connect server":
		a.op, a.phase = "server.login", "request"
		a.endpoint = logString(args, "server")
		a.summary = fmt.Sprintf("连接 eD2k 服务器 %s", a.endpoint)
		return a
	case "upnp port mapped", "upnp port unmapped":
		a.op, a.phase = "network", "state"
		a.endpoint = logString(args, "gateway")
		a.summary = fmt.Sprintf("UPnP %s %s 端口 %d",
			map[bool]string{true: "映射", false: "撤销"}[msg == "upnp port mapped"],
			logString(args, "protocol"), logInt(args, "port"))
		return a
	case "server udp capabilities seeded from server.met":
		a.skip = true
		return a
	}

	// debugPeerf messages are formatted strings, but they are the only place
	// the engine reports individual wire operations.
	if m := ed2kGetSources.FindStringSubmatch(msg); m != nil {
		a.op, a.phase = "source.query", "request"
		a.endpoint, a.hash = m[1], strings.ToUpper(m[2])
		a.summary = fmt.Sprintf("向服务器 %s 查询文件源（%s）", a.endpoint, shortED2KHash(a.hash))
		a.dedupe = "source.query|server|" + a.hash
		return a
	}
	if m := ed2kFoundSources.FindStringSubmatch(msg); m != nil {
		a.op, a.phase, a.level = "source.answer", "response", "success"
		a.endpoint, a.hash = m[1], strings.ToUpper(m[2])
		a.count, _ = strconv.Atoi(m[3])
		a.summary = fmt.Sprintf("服务器 %s 返回 %d 个源（%s）", a.endpoint, a.count, shortED2KHash(a.hash))
		a.dedupe = "source.answer|server|" + a.hash
		return a
	}
	if m := ed2kUDPQuery.FindStringSubmatch(msg); m != nil {
		a.op, a.phase = "source.query", "request"
		a.hash, a.endpoint = strings.ToUpper(m[1]), m[2]
		a.summary = fmt.Sprintf("UDP 向 %s 查询文件源（%s）", a.endpoint, shortED2KHash(a.hash))
		a.dedupe = "source.query|udp|" + a.hash
		return a
	}
	if m := ed2kUDPSources.FindStringSubmatch(msg); m != nil {
		a.op, a.phase, a.level = "source.answer", "response", "success"
		a.hash = strings.ToUpper(m[1])
		got, _ := strconv.Atoi(m[2])
		added, _ := strconv.Atoi(m[3])
		a.count = added
		a.summary = fmt.Sprintf("服务器 UDP 应答 %d 个源，新加入 %d 个（%s）", got, added, shortED2KHash(a.hash))
		a.dedupe = "source.answer|udp|" + a.hash
		return a
	}

	a.endpoint = firstEndpoint(msg)
	a.hash = firstHash(msg)
	switch {
	case strings.Contains(msg, "<- HelloAnswer"), strings.Contains(msg, "<- ExtHello"), strings.Contains(msg, "<- Hello "):
		a.op, a.phase, a.level = "peer.handshake", "response", "success"
		a.summary = fmt.Sprintf("与 %s 握手完成", a.endpoint)
	case strings.Contains(msg, "-> Hello "):
		a.op, a.phase = "peer.handshake", "request"
		a.summary = fmt.Sprintf("向 %s 发送 Hello", a.endpoint)
	case strings.Contains(msg, "<- FileAnswer"):
		a.op, a.phase, a.level = "peer.status", "response", "success"
		a.summary = fmt.Sprintf("%s 确认可提供文件", a.endpoint)
	case strings.Contains(msg, "-> FileRequest"):
		a.op, a.phase = "peer.status", "request"
		a.summary = fmt.Sprintf("向 %s 请求文件", a.endpoint)
	case strings.Contains(msg, "-> FileStatusRequest"):
		a.op, a.phase = "peer.status", "request"
		a.summary = fmt.Sprintf("向 %s 请求分块位图（FileStatus）", a.endpoint)
	case strings.Contains(msg, "<- FileStatusAnswer"):
		a.op, a.phase, a.level = "peer.status", "response", "success"
		a.summary = fmt.Sprintf("%s 应答分块位图：%s", a.endpoint, afterPrefix(msg, "FileStatusAnswer"))
		a.dedupe = "peer.status|" + a.endpoint
	case strings.Contains(msg, "-> HashSetRequest"):
		a.op, a.phase = "peer.status", "request"
		a.summary = fmt.Sprintf("向 %s 请求哈希集", a.endpoint)
	case strings.Contains(msg, "<- HashSetAnswer"):
		a.op, a.phase, a.level = "peer.status", "response", "success"
		a.summary = fmt.Sprintf("%s 应答哈希集：%s", a.endpoint, afterPrefix(msg, "HashSetAnswer"))
	case strings.Contains(msg, "<- StartUpload"):
		a.op, a.phase = "upload.request", "request"
		a.summary = fmt.Sprintf("%s 请求下载文件（%s）", a.endpoint, shortED2KHash(a.hash))
	case strings.Contains(msg, "upload request rejected"):
		a.op, a.phase, a.level = "upload.request", "failed", "warn"
		a.summary = fmt.Sprintf("拒绝 %s 的下载请求：无此文件或不可上传", a.endpoint)
	case strings.Contains(msg, "<- QueueRanking"):
		a.op, a.phase, a.level = "peer.queue", "response", "warn"
		if m := ed2kRankPattern.FindStringSubmatch(msg); len(m) == 2 {
			a.count, _ = strconv.Atoi(m[1])
			a.summary = fmt.Sprintf("%s 远端排队第 %d 位", a.endpoint, a.count)
		} else {
			a.summary = fmt.Sprintf("%s 已排队，等待 AcceptUpload", a.endpoint)
		}
	case strings.Contains(msg, "<- AcceptUpload"):
		a.op, a.phase, a.level = "peer.transfer", "response", "success"
		a.summary = fmt.Sprintf("%s 接受上传请求，开始传块", a.endpoint)
	case strings.Contains(msg, "-> StartUpload"):
		a.op, a.phase = "peer.transfer", "request"
		a.summary = fmt.Sprintf("向 %s 发送 StartUpload", a.endpoint)
	case strings.Contains(msg, "-> QueueRanking"):
		a.op, a.phase = "upload.queue", "response"
		if m := ed2kRankPattern.FindStringSubmatch(msg); len(m) == 2 {
			a.count, _ = strconv.Atoi(m[1])
			a.summary = fmt.Sprintf("%s 在上传队列第 %d 位", a.endpoint, a.count)
		} else {
			a.summary = fmt.Sprintf("%s 已进入我们的上传队列", a.endpoint)
		}
		a.dedupe = "upload.queue|" + a.endpoint
	case strings.Contains(msg, "-> AcceptUpload"):
		a.op, a.phase, a.level = "upload.accept", "response", "success"
		a.summary = fmt.Sprintf("接受 %s 的下载请求，开始传块（%s）", a.endpoint, shortED2KHash(a.hash))
		a.dedupe = "upload.accept|" + a.endpoint
	case strings.Contains(msg, "<- RequestParts32"), strings.Contains(msg, "<- RequestParts64"):
		a.op, a.phase = "upload.request", "parts"
		if m := ed2kBlocksPattern.FindStringSubmatch(msg); len(m) == 2 {
			a.count, _ = strconv.Atoi(m[1])
		}
		a.summary = fmt.Sprintf("%s 请求 %d 个分块（%s）", a.endpoint, a.count, shortED2KHash(a.hash))
		a.dedupe = "upload.request|" + a.endpoint
	case strings.Contains(msg, "-> SendingPart"):
		a.op, a.phase, a.level = "upload.transfer", "progress", "success"
		if m := ed2kBytesPattern.FindStringSubmatch(msg); len(m) == 2 {
			a.count, _ = strconv.Atoi(m[1])
		}
		a.summary = fmt.Sprintf("向 %s 发送分块 %s（%s）", a.endpoint, formatED2KBytes(a.count), shortED2KHash(a.hash))
		a.dedupe = "upload.transfer|" + a.endpoint + "|" + a.hash
	case strings.Contains(msg, "upload finished"):
		a.op, a.phase, a.level = "upload.session", "done", "success"
		if m := ed2kBytesPattern.FindStringSubmatch(msg); len(m) == 2 {
			a.count, _ = strconv.Atoi(m[1])
		}
		a.summary = fmt.Sprintf("完成向 %s 上传 %s（%s）", a.endpoint, formatED2KBytes(a.count), shortED2KHash(a.hash))
	case strings.Contains(msg, "-> RequestParts"):
		a.op, a.phase = "peer.transfer", "request"
		a.summary = fmt.Sprintf("向 %s 请求分块：%s", a.endpoint, afterPrefix(msg, "RequestParts"))
		a.dedupe = "peer.transfer|request|" + a.endpoint
	case strings.Contains(msg, "<- SendingPart"), strings.Contains(msg, "<- CompressedPart"):
		a.op, a.phase, a.level = "peer.transfer", "response", "success"
		a.summary = fmt.Sprintf("%s 返回分块：%s", a.endpoint, afterPrefix(msg, "Part"))
		a.dedupe = "peer.transfer|response|" + a.endpoint
	case strings.Contains(msg, "Secure Ident verified"):
		a.op, a.phase, a.level = "peer.handshake", "response", "success"
		a.summary = fmt.Sprintf("%s Secure Ident 校验通过", a.endpoint)
	case strings.Contains(msg, "quarantined as dead source"):
		a.op, a.phase, a.level = "peer.state", "failed", "warn"
		a.summary = fmt.Sprintf("%s 被隔离为失效源：%s", a.endpoint, afterPrefix(msg, "quarantined"))
	case strings.Contains(msg, "dial failed"):
		a.op, a.phase, a.level = "peer.state", "failed", "warn"
		a.summary = fmt.Sprintf("连接 %s 失败：%s", a.endpoint, afterPrefix(msg, "dial failed"))
	case strings.Contains(msg, "disconnect code="):
		code := ""
		if m := ed2kCodePattern.FindStringSubmatch(msg); len(m) == 2 {
			code = m[1]
		}
		a.op, a.phase = "peer.state", "disconnect"
		if code != "" && code != "0" {
			a.level = "warn"
		}
		a.summary = fmt.Sprintf("%s 断开连接（code=%s）", a.endpoint, code)
	case strings.Contains(msg, "hash mismatch"):
		a.op, a.phase, a.level = "peer.transfer", "failed", "danger"
		a.summary = fmt.Sprintf("分块校验失败（%s）：%s", shortED2KHash(a.hash), afterPrefix(msg, "hash mismatch"))
	case strings.Contains(msg, "server callback requested"):
		a.op, a.phase = "source.callback", "request"
		a.summary = fmt.Sprintf("请求服务器回调（%s）：%s", shortED2KHash(a.hash), afterPrefix(msg, "file="))
	case strings.Contains(msg, "server callback endpoint="):
		a.op, a.phase, a.level = "source.callback", "response", "success"
		a.summary = fmt.Sprintf("服务器回调端点 %s：%s", afterPrefix(msg, "endpoint="), afterPrefix(msg, "offered to"))
	case strings.Contains(msg, "a4af source"):
		a.op, a.phase = "source.assign", "state"
		a.summary = afterPrefix(msg, "source")
	case strings.Contains(msg, "-> SearchRequest"):
		a.op, a.phase = "search.query", "request"
		a.summary = fmt.Sprintf("服务器搜索请求：%s", afterPrefix(msg, "query="))
	case strings.Contains(msg, "<- SearchResult"):
		a.op, a.phase, a.level = "search.answer", "response", "success"
		if m := ed2kCountPattern.FindStringSubmatch(msg); len(m) == 2 {
			a.count, _ = strconv.Atoi(m[1])
			a.summary = fmt.Sprintf("服务器搜索应答 %d 条结果", a.count)
		} else {
			a.summary = "服务器搜索应答"
		}
	case strings.HasPrefix(msg, "server ") && strings.Contains(msg, "<- IdChange"):
		a.op, a.phase, a.level = "server.login", "response", "success"
		a.summary = fmt.Sprintf("%s 登录应答：%s", a.endpoint, afterPrefix(msg, "IdChange"))
	case strings.HasPrefix(msg, "server ") && strings.Contains(msg, "disconnect code="):
		a.op, a.phase = "server.state", "disconnect"
		a.summary = fmt.Sprintf("服务器 %s 断开：%s", a.endpoint, afterPrefix(msg, "disconnect"))
	default:
		a.skip = true
	}
	return a
}

func afterPrefix(msg, marker string) string {
	i := strings.Index(msg, marker)
	if i < 0 {
		return ""
	}
	return strings.TrimSpace(msg[i+len(marker):])
}

func shortED2KHash(hash string) string {
	if len(hash) <= 8 {
		return hash
	}
	return hash[:8] + "…"
}

func logInt64(args []any, key string) int64 {
	switch v := logArg(args, key).(type) {
	case int:
		return int64(v)
	case int64:
		return v
	case float64:
		return int64(v)
	case string:
		n, _ := strconv.ParseInt(v, 10, 64)
		return n
	default:
		return 0
	}
}

func formatED2KSize(n int64) string {
	if n <= 0 {
		return "未知大小"
	}
	const unit = 1024 * 1024
	return fmt.Sprintf("%.1f MiB", float64(n)/unit)
}

// formatED2KBytes renders a single upload fragment, which is usually far smaller
// than one MiB and would show up as "0.0 MiB" with formatED2KSize.
func formatED2KBytes(n int) string {
	switch {
	case n <= 0:
		return "0 B"
	case n < 1024:
		return fmt.Sprintf("%d B", n)
	case n < 1024*1024:
		return fmt.Sprintf("%.1f KiB", float64(n)/1024)
	default:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1024*1024))
	}
}

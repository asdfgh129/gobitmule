<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import TaskTable from '@/components/TaskTable.vue'
import Drawer from '@/components/Drawer.vue'
import StateBadge from '@/components/StateBadge.vue'
import ProgressBar from '@/components/ProgressBar.vue'
import PieceMap from '@/components/PieceMap.vue'
import PieceGrid from '@/components/PieceGrid.vue'
import EventFeed from '@/components/EventFeed.vue'
import Icon from '@/components/Icon.vue'
import { useTasksStore } from '@/stores/tasks'
import { useEventsStore } from '@/stores/events'
import { useSessionStore } from '@/stores/session'
import {
  eventGroup, formatBytes, formatCountdown, formatEta, formatRatioPercent, formatRate, formatTime,
  sourceStateLabel, sourceStateRank, taskDisplayName,
} from '@/utils/format'
import type { InputKind, TaskSource, TaskState, UDEvent } from '@/types/api'

const route = useRoute()
const router = useRouter()
const tasks = useTasksStore()
const events = useEventsStore()
const session = useSessionStore()
const detailTab = ref<'overview' | 'files' | 'sources' | 'uploads' | 'events'>('overview')
const taskEventGroup = ref('no-progress')
const onlyConnected = ref(false)
let sourceTimer: ReturnType<typeof setInterval> | null = null
let listTimer: ReturnType<typeof setInterval> | null = null

function sourceChip(state: string): string {
  if (state === 'downloading') return 'chip--success'
  if (state === 'requesting' || state === 'connected' || state === 'queued') return 'chip--active'
  if (state === 'dead') return 'chip--danger'
  if (state === 'unconnectable') return 'chip--soft'
  return 'chip--warn'
}

/** States that own a live socket, so the remote bitfield is meaningful. */
function hasRemoteProgress(state: string): boolean {
  return ['downloading', 'requesting', 'connected', 'queued', 'handshaking', 'disconnecting'].includes(state)
}

const sourceSummary = computed(() => {
  const list = tasks.detail?.sources ?? []
  const summary = { total: list.length, active: 0, queued: 0, pending: 0, unavailable: 0 }
  for (const source of list) {
    if (source.state === 'downloading' || source.state === 'requesting') summary.active += 1
    else if (source.state === 'queued') summary.queued += 1
    else if (source.state === 'dead' || source.state === 'unconnectable') summary.unavailable += 1
    else summary.pending += 1
  }
  return summary
})

// "可用源"= 还有机会供数据的源（传输中/排队/待连接），不含已失效隔离的。
// 累计已知源总数只增不减，用它当"源数量"会长期不变，看起来像找不到源。
const availableSourceCount = computed(() =>
  sourceSummary.value.active + sourceSummary.value.queued + sourceSummary.value.pending,
)

// eMule's client list is sorted by state by default; the header click keeps
// that as the baseline and lets the user fall back to progress/speed/queue.
const sourceSort = ref<'state' | 'progress' | 'speed' | 'queue'>('state')
const sourceSortDir = ref<'asc' | 'desc'>('asc')

// Every comparator is written so that ascending means "best first" — the most
// advanced state, the largest remote progress, the fastest source, the shortest
// remote queue. Clicking the same header again reverses it.
const sourceSortValue: Record<string, (source: TaskSource) => number> = {
  state: (source) => -sourceStateRank(source.state),
  progress: (source) => source.progress || 0,
  speed: (source) => source.downloadSpeed || 0,
  // 0 means "not queued on the remote side", which must sort last, not first.
  queue: (source) => -(source.remoteQueueRank || Number.MAX_SAFE_INTEGER),
}

const visibleSources = computed<TaskSource[]>(() => {
  const list = tasks.detail?.sources ?? []
  const filtered = onlyConnected.value
    ? list.filter((source) => hasRemoteProgress(source.state))
    : list.slice()
  const value = sourceSortValue[sourceSort.value]
  const dir = sourceSortDir.value === 'asc' ? 1 : -1
  return filtered.sort((a, b) => {
    const cmp = value(b) - value(a)
    if (cmp !== 0) return cmp * dir
    // Stable tiebreak so rows do not jump between the 3s polls.
    const speedDelta = (b.downloadSpeed || 0) - (a.downloadSpeed || 0)
    if (speedDelta !== 0) return speedDelta
    return a.endpoint < b.endpoint ? -1 : a.endpoint > b.endpoint ? 1 : 0
  })
})

function setSourceSort(key: 'state' | 'progress' | 'speed' | 'queue'): void {
  if (sourceSort.value === key) {
    sourceSortDir.value = sourceSortDir.value === 'asc' ? 'desc' : 'asc'
    return
  }
  sourceSort.value = key
  sourceSortDir.value = 'asc'
}

// The source table carries eight columns (state, remote progress, both speeds,
// queue ranks), which the old 560px drawer clipped into a horizontal scroller.
// Widen only for that tab so the reading width of the other tabs stays intact.
const drawerWidth = computed(() =>
  detailTab.value === 'sources' || detailTab.value === 'uploads'
    ? 'min(1180px, 96vw)' : 'min(660px, 94vw)')

function sortIndicator(key: 'state' | 'progress' | 'speed' | 'queue'): string {
  if (sourceSort.value !== key) return ''
  return sourceSortDir.value === 'asc' ? ' ▲' : ' ▼'
}

const sourceTagLabels: Record<string, string> = {
  server: '服务器', kad: 'KAD', resume: '续传', incoming: '入站', unknown: '未知',
}
function sourceTagLabel(tag: string): string {
  return sourceTagLabels[tag] || tag
}

const uploadStateLabels: Record<string, string> = {
  uploading: '正在上传', queued: '排队中', connecting: '连接中',
}
function uploadStateLabel(state: string): string {
  return uploadStateLabels[state] || state || '未知'
}

const states: Array<TaskState | ''> = [
  '', 'Pending', 'Resolving', 'Ready', 'Running', 'Paused',
  'PostProcessing', 'Seeding', 'Completed', 'Failed', 'Canceled',
]
const kinds: Array<InputKind | ''> = ['', 'url', 'magnet', 'torrent', 'metalink', 'thunder', 'site', 'ed2k']

function openTask(id: string): void {
  void tasks.open(id)
  void router.replace({ name: 'tasks', query: { task: id } })
}

function closeTask(): void {
  tasks.close()
  void router.replace({ name: 'tasks' })
}

function removeTask(id: string): void {
  if (window.confirm('确认删除该任务？此操作不会删除已下载的文件。')) void tasks.remove(id)
}

watch(() => tasks.filter.state, () => void tasks.fetchList())
watch(() => tasks.filter.kind, () => void tasks.fetchList())

// eMule refreshes its client list continuously; poll the task detail only
// while the source tab is visible so speeds and queue ranks stay fresh.
watch(detailTab, (tab) => {
  if (sourceTimer) { clearInterval(sourceTimer); sourceTimer = null }
  if ((tab === 'sources' || tab === 'uploads') && tasks.selectedId) {
    void tasks.refreshDetail()
    sourceTimer = setInterval(() => {
      if (!document.hidden && tasks.selectedId) void tasks.refreshDetail()
    }, 3000)
  }
})
onUnmounted(() => {
  if (sourceTimer) clearInterval(sourceTimer)
  if (listTimer) clearInterval(listTimer)
})

onMounted(() => {
  const id = route.query.task
  if (typeof id === 'string' && id) void tasks.open(id)
  // Live rates are not event-driven; refresh the list on the same 3s cadence
  // as the source table so the speed and user columns stay current.
  listTimer = setInterval(() => {
    if (!document.hidden) void tasks.fetchList()
  }, 3000)
})

const taskEvents = (): UDEvent[] => {
  let list = events.items.filter((e) => e.taskId === tasks.detail?.id)
  if (taskEventGroup.value === 'ed2k' || taskEventGroup.value === 'task') {
    list = list.filter((e) => eventGroup(e) === taskEventGroup.value)
  }
  return list
}
// Upload-side events are separate from the live queue snapshot: they keep a
// short history of requests, queueing, accept and part transfers even after a
// peer disconnects and disappears from the uploaders table.
const uploadEvents = (): UDEvent[] =>
  events.items.filter(
    (e) => e.taskId === tasks.detail?.id && String(e.payload?.op ?? '').startsWith('upload.'),
  )

const sidecars = () => Object.keys(session.health?.sidecars ?? {})

const identity = computed<Record<string, unknown>>(
  () => (tasks.detail?.resource?.identity ?? {}) as Record<string, unknown>,
)
const checksum = computed(() => tasks.detail?.resource?.checksum)

function asText(value: unknown): string {
  if (value === null || value === undefined) return ''
  if (Array.isArray(value)) return value.map((v) => asText(v)).filter(Boolean).join(', ')
  return String(value)
}

function baseName(path: string): string {
  const parts = path.split(/[\\/]/)
  return parts[parts.length - 1] || path
}

// ed2k:// names are URL-escaped in the wire resource. The engine writes the
// decoded file to disk; the console must show the same readable name.
function safeDecode(value: string): string {
  try {
    return decodeURIComponent(value)
  } catch {
    return value
  }
}

function joinPath(dir: string, name: string): string {
  if (!dir) return name
  const sep = dir.includes('\\') && !dir.includes('/') ? '\\' : '/'
  return `${dir.replace(/[\\/]+$/, '')}${sep}${name.replace(/^[\\/]+/, '')}`
}

const ed2kHash = computed(() => {
  const fromIdentity = asText(identity.value.ed2k_file_hash)
  if (fromIdentity) return fromIdentity
  const match = tasks.detail?.input?.match(/ed2k:\/\/\|file\|[^|]*\|[^|]*\|([0-9a-fA-F]{32})\|/)
  return match?.[1] ?? ''
})

const ed2kSources = computed<string[]>(() => {
  const value = identity.value.ed2k_sources
  return Array.isArray(value) ? value.map(asText).filter(Boolean) : []
})

const selectedFiles = computed(() => (tasks.detail?.resource?.files ?? []).filter((f) => f.selected !== false))
const totalSelectedBytes = computed(() => selectedFiles.value.reduce((sum, f) => sum + (f.size || 0), 0))

const taskFileName = computed(() => {
  const out = tasks.detail?.options.out
  if (out) return safeDecode(baseName(out))
  const file = selectedFiles.value[0]
  if (file?.path) return safeDecode(baseName(file.path))
  try {
    return decodeURIComponent(new URL(tasks.detail?.input ?? '').pathname.split('/').pop() ?? '')
  } catch {
    return tasks.detail?.resource?.id ?? '—'
  }
})

const finalPath = computed(() => {
  const out = tasks.detail?.options.out
  if (out) return out
  const file = selectedFiles.value[0]
  if (file?.path) return file.path
  const cfg = session.config
  const dir = tasks.detail?.options.dir || (tasks.detail?.inputKind === 'ed2k' ? cfg?.ed2k.outputDir : '') || cfg?.downloadDir
  return joinPath(dir || '', taskFileName.value)
})

const tempPath = computed(() => {
  const suffix = session.config?.tempSuffix || '.part'
  return finalPath.value ? `${finalPath.value}${suffix}` : ''
})

const identityRows = computed(() => {
  const d = tasks.detail
  if (!d) return []
  const rows: Array<{ label: string; value: string; mono?: boolean }> = [
    { label: '资源类型', value: `${d.resource?.kind || '未解析'} · ${d.resource?.engine || '未知引擎'}` },
    { label: '文件名', value: taskFileName.value },
    { label: '任务总大小', value: formatBytes(d.bytesTotal), mono: true },
    { label: '已选文件', value: `${selectedFiles.value.length} / ${d.resource?.files?.length || 0} · ${formatBytes(totalSelectedBytes.value)}`, mono: true },
  ]
  if (ed2kHash.value) rows.push({ label: 'eD2k 根哈希', value: ed2kHash.value, mono: true })
  const aich = asText(identity.value.aich_root)
  if (aich) rows.push({ label: 'AICH Root', value: aich, mono: true })
  if (d.numPieces > 0) {
    rows.push({
      label: 'eD2k 分块',
      value: `${d.numPieces} 块 · ${formatBytes(d.pieceLength)} / 块`,
      mono: true,
    })
  }
  if (checksum.value?.algo) {
    rows.push({ label: '校验算法', value: checksum.value.algo, mono: true })
    if (checksum.value.whole) rows.push({ label: '完整校验值', value: checksum.value.whole, mono: true })
    if (checksum.value.pieces?.length) {
      rows.push({ label: '分片校验值', value: `${checksum.value.pieces.length} 项`, mono: true })
    }
  }
  return rows
})
</script>

<template>
  <div class="view">
    <section class="panel">
      <header class="panel__head panel__head--toolbar">
        <div>
          <h2>任务列表 <span class="count-pill">{{ tasks.total }}</span></h2>
          <p>状态与进度通过 REST + WebSocket 实时同步</p>
        </div>
        <div class="toolbar">
          <label class="search">
            <Icon name="search" :size="16" />
            <input v-model="tasks.filter.search" type="search" placeholder="搜索链接或任务 ID" />
          </label>
          <select v-model="tasks.filter.state" class="select" aria-label="按状态筛选">
            <option v-for="s in states" :key="s" :value="s">{{ s || '全部状态' }}</option>
          </select>
          <select v-model="tasks.filter.kind" class="select" aria-label="按类型筛选">
            <option v-for="k in kinds" :key="k" :value="k">{{ k || '全部类型' }}</option>
          </select>
          <button class="icon-btn" title="刷新列表" @click="tasks.fetchList()"><Icon name="refresh" /></button>
        </div>
      </header>
      <TaskTable
        :tasks="tasks.visible"
        :loading="tasks.loading"
        :selected-id="tasks.selectedId"
        @open="openTask"
        @act="(id, act) => tasks.act(id, act, act === 'pause' ? '暂停' : act === 'resume' ? '继续' : '取消')"
        @remove="removeTask"
      />
    </section>

    <Drawer
      v-if="tasks.detail"
      :title="taskDisplayName(tasks.detail)"
      :subtitle="tasks.detail.id"
      :width="drawerWidth"
      @close="closeTask"
    >      <div class="detail-head">
        <StateBadge :state="tasks.detail.state" />
        <span class="chip">{{ tasks.detail.inputKind }}</span>
        <span class="chip chip--soft">{{ tasks.detail.resource?.kind || '未解析' }}</span>
        <button class="btn btn--ghost btn--sm" @click="tasks.refreshDetail()">
          <Icon name="refresh" :size="14" /> 刷新
        </button>
      </div>

      <div class="tabs">
        <button :class="{ active: detailTab === 'overview' }" @click="detailTab = 'overview'">概览</button>
        <button :class="{ active: detailTab === 'files' }" @click="detailTab = 'files'">资源与文件</button>
        <button :class="{ active: detailTab === 'sources' }" @click="detailTab = 'sources'">
          源列表 <span class="count-pill">{{ availableSourceCount }}<span v-if="sourceSummary.unavailable" class="count-pill__muted">/{{ tasks.detail.sources?.length || 0 }}</span></span>
        </button>
        <button :class="{ active: detailTab === 'uploads' }" @click="detailTab = 'uploads'">
          上传 <span class="count-pill">{{ tasks.detail.uploaders?.length || 0 }}</span>
        </button>
        <button :class="{ active: detailTab === 'events' }" @click="detailTab = 'events'">事件</button>
      </div>

      <div v-if="detailTab === 'overview'" class="detail-section">
        <div class="detail-progress">
          <ProgressBar :done="tasks.detail.bytesDone" :total="tasks.detail.bytesTotal" />
          <div class="detail-progress__meta">
            <span>{{ formatBytes(tasks.detail.bytesDone) }} / {{ formatBytes(tasks.detail.bytesTotal) }}</span>
            <span v-if="tasks.detail.bytesUploaded">已上传 {{ formatBytes(tasks.detail.bytesUploaded) }}</span>
          </div>
        </div>
        <div v-if="tasks.detail.bitfield && tasks.detail.numPieces" class="local-pieces">
          <div class="local-pieces__head">
            <span>文件分块</span>
            <span class="mono muted">{{ tasks.detail.numPieces }} 块 · 每块 {{ formatBytes(tasks.detail.pieceLength) }}</span>
          </div>
          <PieceGrid
            :have-hex="tasks.detail.bitfield"
            :active-hex="tasks.detail.activeBitfield || ''"
            :pieces="tasks.detail.numPieces"
            :piece-length="tasks.detail.pieceLength"
          />
          <div class="local-pieces__legend">
            <span><i class="legend-swatch legend-swatch--have"></i>已下载 / 已校验</span>
            <span><i class="legend-swatch legend-swatch--active"></i>正在下载</span>
            <span><i class="legend-swatch legend-swatch--missing"></i>未下载</span>
          </div>
        </div>
        <div class="kv-grid">
          <div class="kv"><span>下载速度</span><strong>{{ formatRate(tasks.detail.speed) }}</strong></div>
          <div class="kv"><span>上传速度</span><strong>{{ formatRate(tasks.detail.uploadRate || 0) }}</strong></div>
          <div class="kv"><span>预计剩余</span><strong>{{ formatEta(tasks.detail.eta) }}</strong></div>
          <div class="kv"><span>连接数</span><strong>{{ tasks.detail.connections }}</strong></div>
          <div class="kv"><span>上传 / 下载用户</span><strong>{{ tasks.detail.uploadUsers || 0 }} / {{ tasks.detail.downloadUsers || 0 }}</strong></div>
          <div class="kv"><span>已校验分片</span><strong>{{ tasks.detail.chunksVerified }}</strong></div>
          <div class="kv"><span>创建时间</span><strong>{{ formatTime(tasks.detail.createdAt) }}</strong></div>
          <div class="kv"><span>后处理</span><strong>{{ tasks.detail.options.postProcess || 'none' }}</strong></div>
          <div v-if="tasks.detail.peers?.length" class="kv"><span>Peer</span><strong>{{ tasks.detail.peers.length }}</strong></div>
          <div v-if="tasks.detail.trackers?.length" class="kv"><span>Tracker</span><strong>{{ tasks.detail.trackers.length }}</strong></div>
          <div class="kv kv--wide">
            <span>链接</span>
            <strong class="mono kv-link" :title="tasks.detail.input">{{ tasks.detail.input }}</strong>
          </div>
        </div>
        <div v-if="tasks.detail.errorMessage" class="notice notice--danger">
          <Icon name="alert" :size="16" />
          <div><strong>{{ tasks.detail.errorKind }}</strong><p>{{ tasks.detail.errorMessage }}</p></div>
        </div>
        <div class="detail-actions">
          <button v-if="tasks.detail.state === 'Running'" class="btn btn--ghost" @click="tasks.act(tasks.detail.id, 'pause', '暂停')">
            <Icon name="pause" :size="15" /> 暂停
          </button>
          <button v-else-if="tasks.detail.state !== 'Completed'" class="btn btn--ghost" @click="tasks.act(tasks.detail.id, 'resume', '继续')">
            <Icon name="play" :size="15" /> 继续 / 重试
          </button>
          <button v-if="!['Completed', 'Canceled'].includes(tasks.detail.state)" class="btn btn--ghost" @click="tasks.act(tasks.detail.id, 'cancel', '取消')">
            <Icon name="close" :size="15" /> 取消
          </button>
        </div>
      </div>

      <div v-else-if="detailTab === 'files'" class="detail-section">
        <h3 class="subhead">任务概要</h3>
        <div class="kv-grid kv-grid--tight">
          <div v-for="row in identityRows" :key="row.label" class="kv" :class="{ 'kv--wide': row.value.length > 48 }">
            <span>{{ row.label }}</span>
            <strong :class="{ mono: row.mono }" :title="row.value">{{ row.value }}</strong>
          </div>
        </div>

        <h3 class="subhead">本地路径</h3>
        <div class="path-card">
          <div class="path-row">
            <span>完成文件</span>
            <strong class="mono" :title="finalPath">{{ finalPath }}</strong>
            <span class="chip chip--soft">目标</span>
          </div>
          <div class="path-row">
            <span>临时文件</span>
            <strong class="mono" :title="tempPath">{{ tempPath }}</strong>
            <span class="chip chip--active">{{ session.config?.tempSuffix || '.part' }}</span>
          </div>
          <div class="path-row">
            <span>下载目录</span>
            <strong class="mono">{{ tasks.detail.options.dir || session.config?.downloadDir || '—' }}</strong>
            <span class="chip chip--soft">全局</span>
          </div>
          <p class="path-card__hint">
            临时文件与完成文件同目录，由全局 downloadDir + tempSuffix 决定；eD2k 任务优先使用 eMule 完成目录。
          </p>
        </div>

        <h3 class="subhead">输出文件</h3>
        <ul v-if="tasks.detail.resource?.files?.length" class="file-list">
          <li v-for="file in tasks.detail.resource.files" :key="file.index">
            <Icon name="file" :size="16" />
            <span class="file-list__name" :title="safeDecode(file.path)">{{ safeDecode(file.path) }}</span>
            <span class="mono muted">{{ formatBytes(file.size) }}</span>
            <span v-if="file.offset" class="mono muted">偏移 {{ formatBytes(file.offset) }}</span>
            <span class="chip chip--soft">{{ file.selected ? '已选' : '未选' }}</span>
          </li>
        </ul>
        <p v-else class="muted">解析完成后显示文件列表。</p>

        <h3 class="subhead">来源与镜像</h3>
        <div class="source-line">
          <span class="chip chip--active">已知源 {{ tasks.detail.sources?.length || 0 }}</span>
          <span class="chip chip--soft">镜像 {{ tasks.detail.resource?.mirrors?.length || 0 }}</span>
          <span v-if="ed2kSources.length" class="chip chip--soft">链接内源 {{ ed2kSources.length }}</span>
        </div>
        <ul v-if="ed2kSources.length" class="hint-list">
          <li v-for="source in ed2kSources" :key="source" class="mono">{{ source }}</li>
        </ul>
        <ul v-if="tasks.detail.resource?.mirrors?.length" class="file-list">
          <li v-for="(mirror, i) in tasks.detail.resource.mirrors" :key="i">
            <Icon name="link" :size="16" />
            <span class="file-list__name" :title="mirror.url">{{ mirror.url }}</span>
            <span class="chip chip--soft">P{{ mirror.priority ?? 0 }}</span>
          </li>
        </ul>
        <p v-if="!ed2kSources.length && !tasks.detail.resource?.mirrors?.length" class="muted">
          没有链接内源提示或镜像，下载源由服务器 / KAD 持续查找。
        </p>

        <details class="raw-identity">
          <summary>原始协议标识</summary>
          <pre class="code-block">{{ JSON.stringify(tasks.detail.resource?.identity ?? {}, null, 2) }}</pre>
        </details>
        <p v-if="sidecars().length" class="hint-line">
          <Icon name="info" :size="14" /> 已探测 sidecar：{{ sidecars().join(', ') }}
        </p>
      </div>

      <div v-else-if="detailTab === 'sources'" class="detail-section">
        <div class="source-progress">
          <ProgressBar :done="tasks.detail.bytesDone" :total="tasks.detail.bytesTotal" />
          <div class="source-progress__meta">
            <span>{{ formatBytes(tasks.detail.bytesDone) }} / {{ formatBytes(tasks.detail.bytesTotal) }}</span>
            <span class="mono">{{ formatRate(tasks.detail.speed) }}</span>
            <span>剩余 {{ formatEta(tasks.detail.eta) }}</span>
          </div>
        </div>
        <div class="source-summary">
          <span class="pill">可用 {{ availableSourceCount }} · 已知 {{ sourceSummary.total }}</span>
          <span v-if="sourceSummary.active" class="pill pill--ok">传输中 {{ sourceSummary.active }}</span>
          <span v-if="sourceSummary.queued" class="pill pill--warn">排队中 {{ sourceSummary.queued }}</span>
          <span v-if="sourceSummary.pending" class="pill">待连接 {{ sourceSummary.pending }}</span>
          <span v-if="sourceSummary.unavailable" class="pill pill--bad">已失效 {{ sourceSummary.unavailable }}</span>
          <label class="source-filter">
            <input v-model="onlyConnected" type="checkbox" />
            只看已连接
          </label>
        </div>
        <p class="muted source-hint">
          每 3 秒刷新。「可用」= 传输中/排队/待连接，不含已隔离的失效源；累计已知源只增不减，
          失效源会随重试预算耗尽被清出。
        </p>
        <p v-if="!tasks.detail.sources?.length" class="muted">
          当前还没有已知源。服务器 / KAD 返回源后会立即出现在这里。
        </p>
        <p v-else-if="!visibleSources.length" class="muted">没有符合筛选条件的源。</p>
        <div v-else class="task-table__wrap source-table__wrap">
          <table class="task-table ed-table source-table">
            <thead>
              <tr>
                <th>端点</th>
                <th>客户端</th>
                <th>来源</th>
                <th class="th-sort" title="按连接状态排序" @click="setSourceSort('state')">
                  状态{{ sortIndicator('state') }}
                </th>
                <th class="th-sort" title="条形图是对方拥有的分块，点击按比例排序" @click="setSourceSort('progress')">
                  对方拥有{{ sortIndicator('progress') }}
                </th>
                <th class="th-sort" title="按下载速度排序" @click="setSourceSort('speed')">
                  下载 / 上传{{ sortIndicator('speed') }}
                </th>
                <th class="th-sort" title="按远端排队位置排序" @click="setSourceSort('queue')">
                  队列{{ sortIndicator('queue') }}
                </th>
                <th>失败</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="(source, i) in visibleSources" :key="`${source.endpoint}-${i}`">
                <td class="mono">{{ source.endpoint }}</td>
                <td>
                  {{ source.client || '未知客户端' }}
                  <span v-if="source.version" class="muted-cell">{{ source.version }}</span>
                </td>
                <td>
                  <span v-for="tag in source.sources" :key="tag" class="chip chip--soft">{{ sourceTagLabel(tag) }}</span>
                  <span v-if="!source.sources?.length" class="muted-cell">—</span>
                </td>
                <td>
                  <span class="chip" :class="sourceChip(source.state)">{{ sourceStateLabel(source.state) }}</span>
                  <span v-if="formatCountdown(source.retryIn || 0)" class="muted-cell source-retry">
                    {{ formatCountdown(source.retryIn || 0) }}
                  </span>
                </td>
                <td>
                  <div v-if="source.progressKnown" class="source-progress-cell">
                    <PieceMap
                      :piece-map="source.pieceMap"
                      :pieces="source.pieces"
                      :progress-known="!!source.progressKnown"
                    />
                    <span class="mono muted-cell source-progress-pct">
                      {{ formatRatioPercent(source.progress || 0) }}
                    </span>
                  </div>
                  <span v-else class="muted-cell" title="该源还没有回复 FileStatusRequest">—</span>
                </td>
                <td class="mono source-speed">
                  <span :class="{ 'source-speed--active': source.downloadSpeed > 0 }">
                    ↓ {{ formatRate(source.downloadSpeed) }}
                  </span>
                  <span class="muted-cell">↑ {{ formatRate(source.uploadSpeed) }}</span>
                </td>
                <td class="mono">
                  <template v-if="source.queueRank || source.remoteQueueRank">
                    <span v-if="source.queueRank">本地 {{ source.queueRank }}</span>
                    <span v-if="source.remoteQueueRank"> / 远端 {{ source.remoteQueueRank }}</span>
                  </template>
                  <span v-else class="muted-cell">—</span>
                </td>
                <td>
                  <span v-if="source.failCount" class="muted-cell">{{ source.failCount }}</span>
                  <span v-else class="muted-cell">—</span>
                </td>
              </tr>
            </tbody>
          </table>
        </div>
      </div>

      <div v-else-if="detailTab === 'uploads'" class="detail-section">
        <div class="source-summary">
          <span class="pill">上传客户端 {{ tasks.detail.uploaders?.length || 0 }}</span>
          <span class="pill pill--ok">上传速度 {{ formatRate(tasks.detail.uploadRate || 0) }}</span>
          <span class="pill">已上传 {{ formatBytes(tasks.detail.bytesUploaded) }}</span>
        </div>
        <p class="muted source-hint">
          每 3 秒刷新。这里显示本地上传队列中的客户端：对方请求本任务文件后进入排队或上传状态，
          「本地队列」是对方在我们这里的名次，与源列表中的「远端队列」方向相反。
        </p>
        <p v-if="!tasks.detail.uploaders?.length" class="muted">
          当前没有客户端从我们这里下载该文件。有客户端请求后会自动出现在这里。
        </p>
        <div v-else class="task-table__wrap source-table__wrap">
          <table class="task-table ed-table source-table">
            <thead>
              <tr>
                <th>客户端</th>
                <th>端点</th>
                <th>状态</th>
                <th>本地队列</th>
                <th>上传速度</th>
                <th>已上传</th>
                <th>来源</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="(client, i) in tasks.detail.uploaders" :key="`${client.endpoint}-${i}`">
                <td>
                  {{ client.client || '未知客户端' }}
                  <span v-if="client.version" class="muted-cell">{{ client.version }}</span>
                </td>
                <td class="mono">{{ client.endpoint }}</td>
                <td>
                  <span class="chip" :class="client.uploadState === 'uploading' ? 'chip--active' : 'chip--soft'">
                    {{ uploadStateLabel(client.uploadState || '') }}
                  </span>
                </td>
                <td class="mono">{{ client.queueRank || '—' }}</td>
                <td class="mono source-speed">
                  <span :class="{ 'source-speed--active': client.uploadSpeed > 0 }">
                    {{ formatRate(client.uploadSpeed) }}
                  </span>
                </td>
                <td class="mono">{{ formatBytes(client.uploadedBytes || 0) }}</td>
                <td>
                  <span v-for="tag in client.sources" :key="tag" class="chip chip--soft">{{ sourceTagLabel(tag) }}</span>
                  <span v-if="!client.sources?.length" class="muted-cell">—</span>
                </td>
              </tr>
            </tbody>
          </table>
        </div>
        <div v-if="uploadEvents().length" class="upload-history">
          <h4>最近上传事件</h4>
          <EventFeed :events="uploadEvents()" :limit="30" compact />
        </div>
      </div>

      <div v-else class="detail-section">
        <div class="event-filter">
          <span class="muted">事件范围</span>
          <select v-model="taskEventGroup" class="select" aria-label="筛选任务事件">
            <option value="no-progress">操作与状态（隐藏进度）</option>
            <option value="ed2k">仅 eMule 操作</option>
            <option value="task">仅任务生命周期</option>
            <option value="all">全部事件</option>
          </select>
        </div>
        <EventFeed
          :events="taskEvents()"
          :limit="80"
          :group="taskEventGroup === 'all' ? '' : taskEventGroup"
          @open-task="openTask"
        />
      </div>
    </Drawer>
  </div>
</template>

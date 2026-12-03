<script setup lang="ts">
import { computed, ref } from 'vue'
import { decodePieceHex } from '@/utils/pieceMap'
import { formatBytes } from '@/utils/format'

/**
 * PieceGrid paints one square per eD2k part, like a disk-surface scan. A
 * verified part is solid teal, a part currently requested from peers is amber,
 * and an untouched part is empty grey. For files with more parts than can be
 * shown comfortably, neighbouring parts share a cell; a shared cell is marked
 * active as soon as any of its parts is in flight.
 */
const props = withDefaults(defineProps<{
  haveHex?: string
  activeHex?: string
  pieces?: number
  pieceLength?: number
}>(), { haveHex: '', activeHex: '', pieces: 0, pieceLength: 0 })

type CellState = 'done' | 'active' | 'missing'

interface Cell {
  index: number
  state: CellState
  from: number
  to: number
  have: number
  active: number
  total: number
}

const MAX_CELLS = 1600
const MAX_COLUMNS = 48

const hovered = ref<number | null>(null)

const cellCount = computed(() => Math.min(Math.max(0, props.pieces || 0), MAX_CELLS))

const cells = computed<Cell[]>(() => {
  const totalPieces = props.pieces || 0
  const count = cellCount.value
  if (totalPieces <= 0 || count <= 0) return []
  const haveBits = decodePieceHex(props.haveHex || '')
  const activeBits = decodePieceHex(props.activeHex || '')
  const perCell = totalPieces / count
  const out: Cell[] = []
  for (let i = 0; i < count; i += 1) {
    const from = Math.floor(i * perCell)
    const to = Math.min(totalPieces, Math.floor((i + 1) * perCell)) - 1
    let have = 0
    let active = 0
    for (let p = from; p <= to; p += 1) {
      const bit = (bits: Uint8Array) => ((bits[p >> 3] ?? 0) >> (7 - (p & 7))) & 1
      if (bit(haveBits)) have += 1
      else if (bit(activeBits)) active += 1
    }
    const size = to - from + 1
    const state: CellState = have === size ? 'done' : active > 0 || have > 0 ? 'active' : 'missing'
    out.push({ index: i, state, from, to, have, active, total: size })
  }
  return out
})

const columns = computed(() => {
  const count = cellCount.value
  if (count <= 0) return 1
  return Math.max(1, Math.min(MAX_COLUMNS, Math.ceil(Math.sqrt(count))))
})

const cellSize = computed(() => {
  if (cellCount.value <= 400) return 12
  if (cellCount.value <= 900) return 10
  return 9
})

const gridStyle = computed(() => ({
  gridTemplateColumns: `repeat(${columns.value}, ${cellSize.value}px)`,
}))

const doneCount = computed(() => cells.value.filter((c) => c.state === 'done').reduce((n, c) => n + c.total, 0))
const activeCount = computed(() => cells.value
  .filter((c) => c.state === 'active')
  .reduce((n, c) => n + (c.total - c.have), 0))
const missingCount = computed(() => Math.max(0, (props.pieces || 0) - doneCount.value - activeCount.value))

const current = computed(() => {
  if (hovered.value === null) return null
  return cells.value.find((c) => c.index === hovered.value) ?? null
})

function cellTitle(cell: Cell): string {
  const part = cell.from === cell.to ? `第 ${cell.from + 1} 块` : `第 ${cell.from + 1}–${cell.to + 1} 块`
  const state = cell.state === 'done' ? '已校验' : cell.state === 'active' ? '正在下载' : '未下载'
  if (cell.total === 1) return `${part} · ${state}`
  return `${part}（${cell.total} 块合并）· ${cell.have} 已校验 / ${cell.active} 下载中 / ${cell.total - cell.have - cell.active} 未下载`
}

function byteRange(cell: Cell): string {
  const len = props.pieceLength || 0
  if (!len) return ''
  const start = cell.from * len
  const end = Math.min((props.pieces || 0) * len, (cell.to + 1) * len)
  return `${formatBytes(start)} – ${formatBytes(end)}`
}
</script>

<template>
  <div v-if="cells.length" class="piece-grid">
    <div class="piece-grid__canvas" :style="gridStyle" role="img" aria-label="文件分块状态点阵图">
      <span
        v-for="cell in cells"
        :key="cell.index"
        class="piece-grid__cell"
        :class="`piece-grid__cell--${cell.state}`"
        :title="cellTitle(cell)"
        @mouseenter="hovered = cell.index"
        @mouseleave="hovered = null"
      />
    </div>
    <div class="piece-grid__detail">
      <template v-if="current">
        <span class="mono">{{ cellTitle(current) }}</span>
        <span v-if="byteRange(current)" class="mono muted">{{ byteRange(current) }}</span>
      </template>
      <template v-else>
        <span class="mono">已校验 {{ doneCount }} · 下载中 {{ activeCount }} · 未下载 {{ missingCount }}</span>
        <span v-if="cellCount < (pieces || 0)" class="muted">每格代表 {{ Math.ceil((pieces || 0) / cellCount) }} 块</span>
      </template>
    </div>
  </div>
</template>

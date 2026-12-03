<script setup lang="ts">
import { computed } from 'vue'
import Icon from './Icon.vue'
import {
  eventGroup, eventLabel, eventOpLabel, eventPhaseLabel,
  formatBytes, relativeTime, shortId,
} from '@/utils/format'
import type { UDEvent } from '@/types/api'

const props = withDefaults(defineProps<{
  events: UDEvent[]
  limit?: number
  compact?: boolean
  /** '' shows everything; 'no-progress' keeps lifecycle + eMule operations. */
  group?: string
}>(), { limit: 8, compact: false, group: '' })
const emit = defineEmits<{ openTask: [id: string] }>()

const available = computed(() => {
  if (props.group === 'no-progress') {
    return props.events.filter((e) => eventGroup(e) !== 'progress')
  }
  if (props.group && props.group !== 'all') {
    return props.events.filter((e) => eventGroup(e) === props.group)
  }
  return props.events
})

const shown = computed(() => [...available.value].reverse().slice(0, props.limit))
const hiddenProgress = computed(() => props.events.length - available.value.length)

function payload(event: UDEvent): Record<string, unknown> {
  return event.payload ?? {}
}

function title(event: UDEvent): string {
  if (event.type === 'ed2k.activity') return eventOpLabel(String(payload(event).op ?? ''))
  return eventLabel(event.type)
}

function phase(event: UDEvent): string {
  if (event.type !== 'ed2k.activity') return ''
  return eventPhaseLabel(String(payload(event).phase ?? ''))
}

function detail(event: UDEvent): string {
  const p = payload(event)
  switch (event.type) {
    case 'ed2k.activity': return String(p.summary ?? '')
    case 'task.progress':
      return `${formatBytes(Number(p.bytesDone ?? 0))} / ${formatBytes(Number(p.bytesTotal ?? 0))}`
    case 'task.state': return String(p.state ?? '')
    case 'task.failed': return String(p.message ?? p.errorCode ?? '')
    case 'task.chunk.failed': return `分片 ${p.chunk ?? '?'} · 第 ${p.attempt ?? '?'} 次`
    case 'config.changed': return `${p.keys ?? 0} 项参数已更新`
    case 'task.created': return String(p.kind ?? '')
    default: return ''
  }
}

function tone(event: UDEvent): string {
  if (event.type === 'ed2k.activity') {
    const level = String(payload(event).level ?? '')
    if (['success', 'danger', 'warn', 'info'].includes(level)) return level
    return 'info'
  }
  if (event.type === 'task.completed') return 'success'
  if (event.type === 'task.failed' || event.type === 'task.chunk.failed') return 'danger'
  if (event.type === 'config.changed' || event.type === 'capability.changed') return 'info'
  return 'neutral'
}

function countOf(event: UDEvent): number | null {
  const value = payload(event).count
  if (typeof value !== 'number' || !Number.isFinite(value) || value < 0) return null
  return value
}
</script>

<template>
  <div class="event-feed" :class="{ 'event-feed--compact': compact }">
    <ul>
      <li v-for="(event, i) in shown" :key="`${event.ts}-${event.type}-${i}`" class="event-feed__item">
        <span class="event-feed__marker" :class="`event-feed__marker--${tone(event)}`" />
        <div class="event-feed__body">
          <div class="event-feed__line">
            <span class="event-feed__title">
              <strong>{{ title(event) }}</strong>
              <span v-if="event.type === 'ed2k.activity'" class="event-feed__source">eMule</span>
              <span v-if="phase(event)" class="event-feed__phase">{{ phase(event) }}</span>
              <span v-if="countOf(event) !== null" class="event-feed__count">{{ countOf(event) }}</span>
            </span>
            <time :title="new Date(event.ts).toLocaleString('zh-CN', { hour12: false })">
              {{ relativeTime(event.ts) }}
            </time>
          </div>
          <p v-if="detail(event)">{{ detail(event) }}</p>
          <button
            v-if="event.taskId"
            class="link-btn"
            @click="emit('openTask', event.taskId!)"
          >任务 {{ shortId(event.taskId) }} <Icon name="chevron" :size="12" /></button>
        </div>
      </li>
      <li v-if="shown.length === 0" class="event-feed__empty">
        暂无事件，连接实时流后将自动更新。
      </li>
    </ul>
    <p v-if="hiddenProgress > 0" class="event-feed__hidden">
      已折叠 {{ hiddenProgress }} 条传输进度事件，eMule 操作与任务生命周期照常显示。
    </p>
  </div>
</template>

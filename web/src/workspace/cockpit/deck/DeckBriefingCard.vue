<script setup lang="ts">
/**
 * 作战航道 · 智脑简报卡（曜石 Obsidian）：
 * - 结论前置 + 三档核对徽标 + 可点击 E1..E6 溯源证据芯片。
 */
import { ref } from 'vue'
import type { Briefing, EvidenceItem } from '@/api/brain'
import SymbolName from '@/display/SymbolName.vue'
import { clock } from '@/utils/format'

defineProps<{
  briefing: Briefing | null
  focused?: boolean
}>()

const emit = defineEmits<{
  (e: 'open-intel'): void
}>()

const activeEvidence = ref<EvidenceItem | null>(null)

function toggleEvidence(ev: EvidenceItem) {
  activeEvidence.value =
    activeEvidence.value?.field === ev.field && activeEvidence.value?.span === ev.span ? null : ev
}

function verdictText(v: string): string {
  if (v === 'sourced') return '有出处'
  if (v === 'recomputed') return '重算✓'
  if (v === 'omitted') return '已略※'
  return v || '—'
}
</script>

<template>
  <section class="nd-sec brief" :class="{ 'is-session-focus': focused }" aria-label="智脑简报">
    <header class="nd-sec__head">
      <h2 class="nd-sec__title nd-sec__title--ai"><span aria-hidden="true">✦</span>智脑简报</h2>
      <span v-if="briefing?.createdAt" class="nd-sec__hint">
        生成于 <span class="mono">{{ clock(briefing.createdAt) }}</span>
      </span>
      <div class="nd-sec__meta">
        <span v-if="briefing?.degraded" class="nd-tag nd-tag--warn">模型降级</span>
        <span v-else-if="briefing" class="nd-tag nd-tag--ai">
          {{ briefing.omittedCount ? `略 ${briefing.omittedCount} 项无出处` : '三档核对通过' }}
        </span>
        <button type="button" class="nd-link" @click="emit('open-intel')">情报与追踪</button>
      </div>
    </header>

    <div class="brief-body">
      <template v-if="briefing && (briefing.headline || briefing.marketView || briefing.news.length)">
        <p v-if="briefing.headline" class="brief-headline">{{ briefing.headline }}</p>
        <p v-if="briefing.marketView" class="brief-view">{{ briefing.marketView }}</p>
        <p v-else-if="briefing.reason" class="brief-view">{{ briefing.reason }}</p>
        <ul v-if="briefing.news.length && !briefing.marketView" class="brief-news">
          <li v-for="n in briefing.news.slice(0, 4)" :key="n.id || n.title">
            <span class="mono imp-tag">P{{ n.importance ?? '—' }}</span>
            <SymbolName v-if="n.symbol" :code="n.symbol" mode="inline" />
            <span class="news-title">{{ n.title }}</span>
          </li>
        </ul>
        <div v-if="briefing.evidence.length" class="cite-row">
          <button
            v-for="(ev, idx) in briefing.evidence.slice(0, 6)"
            :key="`${ev.field}-${idx}`"
            type="button"
            class="cite-chip"
            :class="{
              warn: ev.verdict === 'omitted',
              active: activeEvidence?.field === ev.field && activeEvidence?.span === ev.span,
            }"
            @click="toggleEvidence(ev)"
          >
            E{{ idx + 1 }} · {{ verdictText(ev.verdict) }} · {{ ev.field || ev.span }}
          </button>
        </div>
        <div v-if="activeEvidence" class="cite-detail">
          <strong>{{ activeEvidence.field }}（{{ activeEvidence.span || '—' }}）</strong>
          <span>{{ activeEvidence.match || '无出处，正文已替换为「（略※）」' }}</span>
        </div>
      </template>
      <p v-else class="nd-blank empty--inline">
        今日晨报尚未生成或模型未配置；可前往「情报与追踪」手动触发，或先按规则分与盘口操作。
      </p>
    </div>
  </section>
</template>

<style scoped>
.brief.is-session-focus {
  box-shadow: inset 3px 0 0 var(--nt-ai);
}

.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}

.brief-body {
  padding: 4px var(--nt-gutter, 20px) 20px;
}

.brief-headline {
  margin: 0;
  max-width: 72ch;
  font-size: var(--nt-fs-num-lg);
  line-height: 28px;
  font-weight: 600;
  color: var(--nt-text-1);
  text-wrap: balance;
}

.brief-view {
  margin: 8px 0 0;
  max-width: 72ch;
  font-size: var(--nt-fs-body);
  line-height: 20px;
  color: var(--nt-text-2);
  text-wrap: pretty;
}

.brief-news {
  margin: 12px 0 0;
  padding: 0;
  list-style: none;
  display: grid;
  gap: 8px;
}

.brief-news li {
  display: flex;
  align-items: baseline;
  gap: 8px;
  min-width: 0;
  font-size: var(--nt-fs-body);
  color: var(--nt-text-1);
}

.imp-tag {
  flex: none;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.news-title {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.cite-row {
  margin-top: 12px;
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
}

.cite-chip {
  height: 24px;
  padding: 0 8px;
  border: 0;
  border-radius: var(--nt-radius-s);
  background: var(--nt-ai-soft);
  color: var(--nt-ai);
  font-family: var(--nt-font-mono);
  font-size: var(--nt-fs-micro);
  cursor: pointer;
}

.cite-chip.warn {
  background: var(--nt-bg-2);
  color: var(--nt-text-3);
}

.cite-chip.active,
.cite-chip:hover {
  box-shadow: inset 0 0 0 1px currentColor;
}

.cite-chip:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
}

.cite-detail {
  margin-top: 8px;
  display: grid;
  gap: 4px;
  padding: 8px 12px;
  border-radius: var(--nt-radius-m);
  background: var(--nt-bg-0);
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-2);
}

.cite-detail strong {
  font-weight: 500;
  color: var(--nt-text-1);
}

.empty--inline {
  padding: 0;
}
</style>

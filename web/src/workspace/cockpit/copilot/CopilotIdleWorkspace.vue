<script setup lang="ts">
/**
 * NovaBrain 专业待命工作区（曜石 Obsidian）：
 * - 呈示四席投委会快捷席位 + 2×2 机构量化研判剧本速启矩阵 + 紧凑近期会话历史；
 * - 已完成（done）检查点支持一键「查看」恢复完整快照（零算力消耗）与「再研」重跑；
 * - 未选标的时显式提示「未选标的」并禁用强依赖标的的剧本（杜绝静默回落 600519.SH）；
 * - 严守「没取到 ≠ 0」与离线零骨架纪律：后端离线时立显结构化离线态（—）与重试入口。
 */
import { computed } from 'vue'
import type { RunCheckpoint } from '@/api/sse-client'
import NtBadge, { type BadgeTone } from '@/ui/NtBadge.vue'
import NtIcon from '@/ui/NtIcon.vue'
import NtMissing from '@/ui/NtMissing.vue'
import { clock } from '@/utils/format'
import {
  computeModeLabel,
  formatTokenCount,
  QUANT_PLAYBOOKS,
  type CopilotPlaybook,
} from './types'

const props = withDefaults(
  defineProps<{
    symbol: string
    symbolName?: string
    checkpoints: RunCheckpoint[]
    loading?: boolean
    offline?: boolean
    busy?: boolean
    readonly?: boolean
  }>(),
  {
    symbolName: '',
    loading: false,
    offline: false,
    busy: false,
    readonly: false,
  },
)

const COMMITTEE_ROLES: ReadonlyArray<{
  id: 'microstructure' | 'catalyst' | 'capital' | 'cro_veto'
  role: string
  scope: string
  tone: 'accent' | 'up' | 'ai' | 'warn'
}> = [
  { id: 'microstructure', role: '技术微结构', scope: '趋势 · OFI / VPIN', tone: 'accent' },
  { id: 'catalyst', role: '基本面催化', scope: '业绩 · 研报 · 公告', tone: 'up' },
  { id: 'capital', role: '资金席位', scope: '主力 · 筹码 · 龙虎榜', tone: 'ai' },
  { id: 'cro_veto', role: '首席风控官 Veto', scope: 'R01–R17 · 证伪红线', tone: 'warn' },
]

const emit = defineEmits<{
  (e: 'launch-playbook', playbook: CopilotPlaybook): void
  (e: 'launch-role', roleId: 'microstructure' | 'catalyst' | 'capital' | 'cro_veto'): void
  (e: 'resume', cp: RunCheckpoint): void
  (e: 'rerun', cp: RunCheckpoint): void
  (e: 'restore', cp: RunCheckpoint): void
  (e: 'refresh-sessions'): void
}>()

const hasSymbol = computed(() => Boolean(props.symbol.trim()))

const recentSessions = computed(() =>
  [...props.checkpoints]
    .sort((a, b) => (b.updatedAt || b.createdAt || '').localeCompare(a.updatedAt || a.createdAt || ''))
    .slice(0, 5),
)

function isResumable(cp: RunCheckpoint): boolean {
  return cp.status === 'paused' || cp.status === 'failed' || cp.status === 'running'
}

function sessionStatus(status: string): { label: string; tone: BadgeTone } {
  switch (status) {
    case 'done':
      return { label: '已完成', tone: 'success' }
    case 'paused':
      return { label: '已暂停', tone: 'warn' }
    case 'running':
      return { label: '运行中', tone: 'ai' }
    case 'failed':
      return { label: '失败', tone: 'danger' }
    case 'aborted':
      return { label: '已中止', tone: 'neutral' }
    default:
      return { label: status || '—', tone: 'neutral' }
  }
}

function tokenTextOf(cp: RunCheckpoint): string | null {
  return formatTokenCount(cp.tokenUsage?.totalTokens ?? null)
}
</script>

<template>
  <div class="idle-ws" aria-label="智脑待命工作区">
    <!-- 四席投委会待命席位（点击直发对应席位研判） -->
    <section class="ws-section" aria-label="四席投委会待命">
      <header class="ws-head">
        <div class="ws-head__left">
          <h3 class="ws-title">四席投委会</h3>
          <span v-if="hasSymbol" class="ws-target mono">
            {{ symbol }}<template v-if="symbolName"> {{ symbolName }}</template>
          </span>
          <span v-else class="ws-target ws-target--empty">未选标的</span>
        </div>
        <span class="ws-hint mono">4-Role · Veto</span>
      </header>

      <div class="role-grid">
        <button
          v-for="seat in COMMITTEE_ROLES"
          :key="seat.id"
          type="button"
          class="role-card"
          :class="`role-card--${seat.tone}`"
          :disabled="busy || !hasSymbol"
          :title="!hasSymbol ? '请先在工作台选定标的' : undefined"
          @click="emit('launch-role', seat.id)"
        >
          <div class="role-card__top">
            <span class="role-card__name">{{ seat.role }}</span>
            <NtMissing label="—" />
          </div>
          <span class="role-card__scope">{{ seat.scope }}</span>
        </button>
      </div>
    </section>

    <!-- 2×2 机构量化研判剧本速启矩阵 -->
    <section class="ws-section" aria-label="机构量化研判剧本">
      <header class="ws-head">
        <div class="ws-head__left">
          <h3 class="ws-title">量化研判剧本</h3>
        </div>
        <span class="ws-hint mono">一键直发 SSE</span>
      </header>

      <div class="playbook-grid">
        <button
          v-for="pb in QUANT_PLAYBOOKS"
          :key="pb.id"
          type="button"
          class="playbook-card"
          :class="`playbook-card--${pb.tone}`"
          :disabled="busy || !hasSymbol"
          :title="!hasSymbol ? '请先在工作台选定标的' : undefined"
          @click="emit('launch-playbook', pb)"
        >
          <div class="playbook-card__top">
            <span class="playbook-ico" :class="`playbook-ico--${pb.tone}`" aria-hidden="true">
              <NtIcon :name="pb.icon" :size="14" />
            </span>
            <span class="playbook-badge mono">{{ pb.badge }}</span>
          </div>
          <span class="playbook-title">{{ pb.title }}</span>
          <span class="playbook-sub">{{ pb.summary }}</span>
        </button>
      </div>
    </section>

    <!-- 紧凑近期会话历史 -->
    <section class="ws-section" aria-label="最近研判会话">
      <header class="ws-head">
        <div class="ws-head__left">
          <h3 class="ws-title">最近研判会话</h3>
          <span v-if="!offline || recentSessions.length" class="ws-count mono">{{ recentSessions.length }}</span>
          <NtMissing v-else label="—" />
          <NtBadge v-if="offline && recentSessions.length" tone="warn">离线缓存</NtBadge>
        </div>
        <button
          type="button"
          class="ws-refresh"
          :disabled="loading"
          aria-label="刷新最近会话"
          @click="emit('refresh-sessions')"
        >
          <NtIcon name="refresh" :size="13" />
          <span>刷新</span>
        </button>
      </header>

      <div v-if="offline && !recentSessions.length" class="session-empty session-empty--offline" role="status">
        <div class="session-empty__main">
          <NtBadge tone="warn">离线</NtBadge>
          <span class="session-empty__text">历史会话暂不可达</span>
          <span class="session-empty__metric mono">记录 <NtMissing label="—" /></span>
        </div>
        <button type="button" class="session-act" :disabled="loading" @click="emit('refresh-sessions')">
          重试
        </button>
      </div>

      <div v-else-if="!recentSessions.length" class="session-empty" role="status">
        <div class="session-empty__main">
          <span class="session-empty__text">暂无近期研判记录 · 点击上方剧本或「深研」发起首次 SSE 研判</span>
        </div>
        <span class="session-empty__metric mono"><NtMissing label="—" /></span>
      </div>

      <ul v-else class="session-list">
        <li v-for="cp in recentSessions" :key="cp.threadId" class="session-row">
          <div class="session-row__main">
            <div class="session-row__top">
              <strong class="session-sym mono">{{ cp.symbol || '—' }}</strong>
              <NtBadge :tone="sessionStatus(cp.status).tone">{{ sessionStatus(cp.status).label }}</NtBadge>
              <span class="session-mode">{{ computeModeLabel(cp.mode) }}</span>
            </div>
            <div class="session-row__meta mono">
              <span>{{ cp.completedStages.length }} 步</span>
              <span>·</span>
              <span>
                Tok
                <template v-if="tokenTextOf(cp) !== null">{{ tokenTextOf(cp) }}</template>
                <NtMissing v-else label="—" />
              </span>
              <span>·</span>
              <span>{{ cp.updatedAt ? clock(cp.updatedAt) : '—' }}</span>
            </div>
          </div>

          <div class="session-acts">
            <button
              v-if="cp.status === 'done'"
              type="button"
              class="session-act session-act--restore"
              :disabled="busy"
              @click="emit('restore', cp)"
            >
              查看
            </button>
            <button
              v-if="isResumable(cp)"
              type="button"
              class="session-act session-act--resume"
              :disabled="busy || readonly"
              @click="emit('resume', cp)"
            >
              续跑
            </button>
            <button
              v-else
              type="button"
              class="session-act"
              :disabled="busy || readonly"
              @click="emit('rerun', cp)"
            >
              再研
            </button>
          </div>
        </li>
      </ul>
    </section>
  </div>
</template>

<style scoped>
.idle-ws {
  container-type: inline-size;
  display: flex;
  flex-direction: column;
  gap: 12px;
}

.role-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 6px;
}

.role-card {
  display: flex;
  flex-direction: column;
  justify-content: flex-start;
  gap: 3px;
  min-width: 0;
  width: 100%;
  min-height: 0;
  padding: 7px 9px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-inset);
  text-align: left;
  overflow: hidden;
  cursor: pointer;
}

.role-card--warn {
  border-color: color-mix(in srgb, var(--nt-warn) 36%, var(--nt-border-1));
}

.role-card:hover:not(:disabled) {
  border-color: var(--nt-ai-border);
  background: var(--nt-bg-2);
}

.role-card:disabled {
  opacity: 0.48;
  cursor: not-allowed;
}

.role-card:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
}

.role-card__top {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 6px;
  width: 100%;
  min-width: 0;
}

.role-card__name {
  min-width: 0;
  max-width: 100%;
  font-size: var(--nt-fs-caption);
  font-weight: 600;
  color: var(--nt-text-1);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.role-card__scope {
  min-width: 0;
  max-width: 100%;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.ws-section {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.ws-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  min-height: 24px;
}

.ws-head__left {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
}

.ws-title {
  margin: 0;
  font-size: var(--nt-fs-caption);
  font-weight: 600;
  line-height: 1.35;
  color: var(--nt-text-2);
  white-space: nowrap;
}

.ws-target {
  font-size: var(--nt-fs-micro);
  color: var(--nt-ai);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.ws-target--empty {
  color: var(--nt-text-3);
}

.ws-count {
  padding: 0 5px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-2);
  color: var(--nt-text-2);
  font-size: var(--nt-fs-micro);
  line-height: 18px;
}

.ws-hint {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  white-space: nowrap;
}

.ws-refresh {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  min-height: 22px;
  padding: 0 6px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-1);
  background: transparent;
  color: var(--nt-text-3);
  font: 500 var(--nt-fs-micro)/1 var(--nt-font-sans);
  white-space: nowrap;
  cursor: pointer;
}

.ws-refresh:hover:not(:disabled) {
  border-color: var(--nt-border-2);
  background: var(--nt-bg-2);
  color: var(--nt-text-1);
}

.ws-refresh:disabled {
  opacity: 0.45;
  cursor: not-allowed;
}

.ws-refresh:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
}

.playbook-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 8px;
}

.playbook-card {
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  justify-content: flex-start;
  gap: 6px;
  min-width: 0;
  width: 100%;
  min-height: 0;
  padding: 10px 12px;
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-bg);
  text-align: left;
  white-space: normal;
  overflow: hidden;
  cursor: pointer;
}

.playbook-card:hover:not(:disabled) {
  border-color: var(--nt-ai-border);
  background: var(--nt-bg-2);
}

.playbook-card:disabled {
  opacity: 0.48;
  cursor: not-allowed;
}

.playbook-card:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
}

.playbook-card__top {
  width: 100%;
  min-width: 0;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 6px;
}

.playbook-ico {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 24px;
  height: 24px;
  flex-shrink: 0;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-0);
}

.playbook-ico--warn {
  background: var(--nt-warn-soft);
  color: var(--nt-warn);
}

.playbook-ico--up {
  background: var(--nt-up-soft);
  color: var(--nt-up);
}

.playbook-ico--ai {
  background: var(--nt-ai-soft);
  color: var(--nt-ai);
}

.playbook-ico--danger {
  background: var(--nt-danger-soft);
  color: var(--nt-danger);
}

.playbook-badge {
  min-width: 0;
  max-width: 100%;
  padding: 1px 6px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-data-inset);
  border: 1px solid var(--nt-border-0);
  color: var(--nt-text-3);
  font-size: var(--nt-fs-micro);
  line-height: 1.4;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.playbook-title {
  width: 100%;
  min-width: 0;
  font-size: var(--nt-fs-caption);
  font-weight: 600;
  line-height: 1.35;
  color: var(--nt-text-1);
  white-space: normal;
  overflow-wrap: anywhere;
}

.playbook-sub {
  width: 100%;
  min-width: 0;
  font-size: var(--nt-fs-micro);
  line-height: 1.4;
  color: var(--nt-text-3);
  white-space: normal;
  overflow-wrap: anywhere;
  display: -webkit-box;
  -webkit-line-clamp: 2;
  -webkit-box-orient: vertical;
  overflow: hidden;
}

.session-list {
  list-style: none;
  margin: 0;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: 4px;
}

.session-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  min-height: 36px;
  padding: 6px 10px;
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-bg);
}

.session-row__main {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
  flex: 1 1 auto;
}

.session-row__top {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: nowrap;
  min-width: 0;
}

.session-sym {
  font-size: var(--nt-fs-caption);
  font-weight: 600;
  color: var(--nt-text-1);
  white-space: nowrap;
}

.session-mode {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  white-space: nowrap;
}

.session-row__meta {
  display: flex;
  align-items: center;
  gap: 5px;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  white-space: nowrap;
}

.session-acts {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  flex-shrink: 0;
}

.session-act {
  min-height: 24px;
  padding: 0 8px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-bg-2);
  color: var(--nt-text-2);
  font: 500 var(--nt-fs-micro)/1 var(--nt-font-sans);
  white-space: nowrap;
  flex-shrink: 0;
  cursor: pointer;
}

.session-act:hover:not(:disabled) {
  border-color: var(--nt-accent-border);
  background: var(--nt-bg-3);
  color: var(--nt-text-1);
}

.session-act--resume {
  border-color: var(--nt-ai-border);
  background: var(--nt-ai-soft);
  color: var(--nt-ai);
}

.session-act--restore {
  border-color: var(--nt-accent-border);
  background: var(--nt-accent-soft);
  color: var(--nt-accent);
}

.session-act:disabled {
  opacity: 0.42;
  cursor: not-allowed;
}

.session-act:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
}

.session-empty {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  min-height: 36px;
  padding: 8px 10px;
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-inset);
}

.session-empty--offline {
  border-color: color-mix(in srgb, var(--nt-warn) 40%, var(--nt-border-1));
}

.session-empty__main {
  display: flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
  flex: 1 1 auto;
}

.session-empty__text {
  min-width: 0;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  line-height: 1.4;
  overflow-wrap: anywhere;
}

.session-empty__metric {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  white-space: nowrap;
  flex-shrink: 0;
}

.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}

@container (max-width: 340px) {
  .playbook-grid,
  .role-grid {
    grid-template-columns: 1fr;
  }
}
</style>

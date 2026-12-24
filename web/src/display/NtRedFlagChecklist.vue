<script lang="ts">
export type RedFlagStatus = 'pass' | 'warn' | 'fail' | 'missing'

export interface RedFlagItem {
  key: string
  label: string
  status: RedFlagStatus
  /** 实测值（如 "+18.4%"、"0.32"）；null 或空串展示 NtMissing。 */
  value?: string | number | null
  /** 参考阈值（如 "≤15%"、"≥1.5%"）。 */
  threshold?: string
  /** 详细解释，仅通过 NtHint 悬停/聚焦展示，绝不平铺。 */
  detail?: string
  /** 是否触发一票否决。 */
  veto?: boolean
}

export interface RedFlagDefaultDef {
  key: string
  label: string
  threshold: string
  detail: string
}

export const DEFAULT_RED_FLAG_DEFS: readonly RedFlagDefaultDef[] = [
  {
    key: 'bias_rate',
    label: '乖离率',
    threshold: '≤15%',
    detail: '收盘价偏离 5/10 日均线幅度。短期乖离过高极易触发获利盘集中兑现与均值回归回撤。',
  },
  {
    key: 'unlock_reduce',
    label: '解禁/减持',
    threshold: '无大额(>5%)',
    detail: '未来 30 日限售股解禁比例与重要股东减持预披露检查；解禁超流通股 5% 触发硬排雷。',
  },
  {
    key: 'st_regulatory',
    label: 'ST/监管异动',
    threshold: '距停牌≥4%',
    detail: '核查 ST/立案调查及 10 日 +100% / 30 日 +200% 严重异动停牌剩余空间。',
  },
  {
    key: 'broken_rate',
    label: '炸板率',
    threshold: '≤30%',
    detail: '同题材与全市场实时炸板率；高位炸板率飙升代表接力资金承接衰减。',
  },
  {
    key: 'seal_to_amount',
    label: '封成比',
    threshold: '≥1.5%',
    detail: '涨停封单金额占流通市值或当日成交额比例；封成比过低易在次日竞价发生核按钮。',
  },
  {
    key: 'quant_lasa_ratio',
    label: '量化/拉萨席位占比',
    threshold: '≤35%',
    detail: '龙虎榜量化高频席位与东方财富拉萨散户席位合计占比；霸榜接力次日溢价显著走低。',
  },
] as const
</script>

<script setup lang="ts">
/**
 * 盘前排雷核对清单网格（曜石 Obsidian）：
 * - 覆盖 A 股六大核心雷区：乖离率、解禁/减持、ST/监管异动、炸板率、封成比、量化/拉萨席位占比；
 * - 紧凑双/三列网格 + 语义胶囊（通过 / 警戒 / 红线 / 未覆盖） + 紧贴标签的 NtHint 极小感叹号详述；
 * - 严守「没取到 ≠ 0」与零常驻说明墙：缺失项显式展示 NtMissing（—），绝不伪造通过或 0。
 * 纯展示组件（禁引 store/router）。
 */
import { computed } from 'vue'
import NtBadge, { type BadgeTone } from '@/ui/NtBadge.vue'
import NtHint from '@/ui/NtHint.vue'
import NtMissing from '@/ui/NtMissing.vue'

const STATUS_META: Record<RedFlagStatus, { label: string; tone: BadgeTone }> = {
  pass: { label: '通过', tone: 'success' },
  warn: { label: '警戒', tone: 'warn' },
  fail: { label: '红线', tone: 'danger' },
  missing: { label: '未覆盖', tone: 'neutral' },
}

const props = withDefaults(
  defineProps<{
    items?: RedFlagItem[]
    /** 当为 true 时自动补齐六大默认排雷项（未传项标为 missing，绝不伪造 pass）。 */
    includeDefaults?: boolean
    title?: string
    compact?: boolean
    /** 扁平嵌入模式：去除外层卡片边框与背景，避免窄舱盒套盒。 */
    embedded?: boolean
  }>(),
  {
    items: () => [],
    includeDefaults: true,
    title: '盘前排雷核对清单',
    compact: false,
    embedded: false,
  },
)

const emit = defineEmits<{
  (e: 'select-item', item: RedFlagItem): void
}>()

const resolvedItems = computed<RedFlagItem[]>(() => {
  if (!props.includeDefaults) return props.items
  const byKey = new Map(props.items.map((it) => [it.key, it]))
  const merged: RedFlagItem[] = DEFAULT_RED_FLAG_DEFS.map((def) => {
    const incoming = byKey.get(def.key)
    if (!incoming) {
      return {
        key: def.key,
        label: def.label,
        status: 'missing',
        value: null,
        threshold: def.threshold,
        detail: def.detail,
      }
    }
    byKey.delete(def.key)
    return {
      ...incoming,
      label: incoming.label || def.label,
      threshold: incoming.threshold ?? def.threshold,
      detail: incoming.detail || def.detail,
    }
  })
  // 保留调用方追加的自定义排雷项
  for (const extra of byKey.values()) {
    merged.push(extra)
  }
  return merged
})

const counts = computed(() => {
  let fail = 0
  let warn = 0
  let pass = 0
  let missing = 0
  for (const it of resolvedItems.value) {
    if (it.status === 'fail') fail += 1
    else if (it.status === 'warn') warn += 1
    else if (it.status === 'pass') pass += 1
    else missing += 1
  }
  return { fail, warn, pass, missing }
})

function hasValue(val: string | number | null | undefined): boolean {
  return val !== null && val !== undefined && String(val).trim() !== ''
}
</script>

<template>
  <section
    class="nt-redflags"
    :class="{ 'is-compact': compact, 'is-embedded': embedded }"
    aria-label="盘前排雷核对清单"
  >
    <header class="nt-redflags__head">
      <div class="nt-redflags__title-wrap">
        <h3 class="nt-redflags__title">{{ title }}</h3>
        <NtHint
          text="交易前硬排雷清单：逐项核查乖离率、解禁减持、ST/严重异动、炸板率、封成比及量化/拉萨席位占比。命中红线项触发一票否决；缺失数据标为未覆盖，绝不按通过处理。"
        />
      </div>

      <div class="nt-redflags__counts mono" aria-label="排雷汇总计数">
        <NtBadge v-if="counts.fail > 0" tone="danger">红线 {{ counts.fail }}</NtBadge>
        <NtBadge v-if="counts.warn > 0" tone="warn">警戒 {{ counts.warn }}</NtBadge>
        <NtBadge v-if="counts.pass > 0" tone="success">通过 {{ counts.pass }}</NtBadge>
        <NtBadge v-if="counts.missing > 0" tone="neutral">缺失 {{ counts.missing }}</NtBadge>
      </div>
    </header>

    <div class="nt-redflags__grid" role="list">
      <div
        v-for="item in resolvedItems"
        :key="item.key"
        role="listitem"
        class="nt-rf-cell"
        :class="`is-${item.status}`"
        :data-status="item.status"
      >
        <div class="nt-rf-cell__top">
          <div class="nt-rf-cell__label-wrap">
            <button
              type="button"
              class="nt-rf-cell__trigger"
              @click="emit('select-item', item)"
            >
              <span class="nt-rf-cell__label">{{ item.label }}</span>
            </button>
            <NtHint v-if="item.detail" :text="item.detail" class="nt-rf-cell__hint" />
          </div>
          <NtBadge :tone="STATUS_META[item.status].tone" :dot="item.status === 'fail'">
            {{ item.veto && item.status === 'fail' ? '否决' : STATUS_META[item.status].label }}
          </NtBadge>
        </div>

        <div class="nt-rf-cell__bottom mono">
          <span
            class="nt-rf-cell__val"
            :class="{
              'is-fail': item.status === 'fail',
              'is-warn': item.status === 'warn',
              'is-pass': item.status === 'pass',
            }"
          >
            <template v-if="hasValue(item.value)">{{ item.value }}</template>
            <NtMissing v-else label="—" reason="未返回" />
          </span>
          <span v-if="item.threshold" class="nt-rf-cell__thresh">阈值 {{ item.threshold }}</span>
        </div>
      </div>
    </div>
  </section>
</template>

<style scoped>
.nt-redflags {
  container-type: inline-size;
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 12px 16px;
  border-radius: var(--nt-radius-l);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-bg);
}

.nt-redflags.is-compact {
  padding: 8px 12px;
}

.nt-redflags.is-embedded {
  padding: 8px 0 0;
  border: 0;
  border-top: 1px solid var(--nt-border-0);
  border-radius: 0;
  background: transparent;
}

.nt-redflags__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  min-height: 32px;
  max-height: 40px;
  padding-bottom: 8px;
  border-bottom: 1px solid var(--nt-border-0);
  flex-wrap: nowrap;
}

.nt-redflags__title-wrap {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
  white-space: nowrap;
}

.nt-redflags__title {
  margin: 0;
  font-size: var(--nt-fs-panel);
  font-weight: 600;
  line-height: 1.35;
  color: var(--nt-text-1);
  white-space: nowrap;
}

.nt-redflags__counts {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  flex-wrap: nowrap;
  flex-shrink: 0;
}

/* 机构 2 列微卡网格：保证 ST/监管异动、量化/拉萨席位占比、解禁/减持与阈值全量展示，杜绝 2 字截断 */
.nt-redflags__grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 8px;
}

.nt-rf-cell {
  position: relative;
  display: flex;
  flex-direction: column;
  justify-content: space-between;
  gap: 6px;
  min-height: 52px;
  padding: 7px 9px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-0);
  border-left-width: 2px;
  background: var(--nt-data-inset);
  color: var(--nt-text-1);
  text-align: left;
  transition:
    background var(--nt-transition),
    border-color var(--nt-transition);
}

.nt-redflags.is-compact .nt-rf-cell {
  padding: 8px 10px;
  gap: 6px;
}

.nt-rf-cell:hover {
  background: var(--nt-bg-2);
  border-color: var(--nt-border-2);
}

.nt-rf-cell:has(> .nt-rf-cell__top .nt-rf-cell__trigger:focus-visible) {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
}

.nt-rf-cell__trigger {
  display: inline-flex;
  align-items: center;
  min-width: 0;
  padding: 0;
  border: none;
  background: transparent;
  color: inherit;
  font: inherit;
  text-align: left;
  cursor: pointer;
}

.nt-rf-cell__trigger::after {
  content: '';
  position: absolute;
  inset: 0;
  border-radius: inherit;
}

.nt-rf-cell__trigger:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
  border-radius: var(--nt-radius-s);
}

.nt-rf-cell__hint {
  position: relative;
  z-index: 2;
  flex-shrink: 0;
}

.nt-rf-cell.is-pass {
  border-left-color: var(--nt-success);
}

.nt-rf-cell.is-warn {
  border-left-color: var(--nt-warn);
}

.nt-rf-cell.is-fail {
  border-left-color: var(--nt-danger);
  background: color-mix(in srgb, var(--nt-danger) 6%, var(--nt-data-inset));
}

.nt-rf-cell.is-missing {
  border-color: var(--nt-border-0);
  border-left-color: var(--nt-border-2);
  background: var(--nt-data-inset);
}

.nt-rf-cell__top {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 6px;
  min-width: 0;
}

.nt-rf-cell__top :deep(.nt-badge) {
  flex-shrink: 0;
  white-space: nowrap;
}

.nt-rf-cell__label-wrap {
  display: inline-flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 4px;
  min-width: 0;
  flex: 1 1 auto;
}

.nt-rf-cell__label {
  font-size: var(--nt-fs-caption);
  font-weight: 600;
  line-height: 1.3;
  color: var(--nt-text-1);
  word-break: keep-all;
  overflow-wrap: anywhere;
}

.nt-rf-cell__bottom {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 4px 8px;
}

.nt-rf-cell__val {
  font-size: var(--nt-fs-body);
  font-weight: 600;
  color: var(--nt-text-1);
  white-space: nowrap;
}

.nt-rf-cell__val.is-fail {
  color: var(--nt-danger);
}

.nt-rf-cell__val.is-warn {
  color: var(--nt-warn);
}

.nt-rf-cell__val.is-pass {
  color: var(--nt-success);
}

.nt-rf-cell__thresh {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  white-space: nowrap;
}

.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}

@container (max-width: 260px) {
  .nt-redflags__grid {
    grid-template-columns: minmax(0, 1fr);
  }
}
</style>

<script setup lang="ts">
/**
 * /dev/theme-preview —— 曜石（Obsidian）主题与设计系统陈列室（仅 DEV 构建）。
 * 覆盖四切片（暗色·曜石 / 亮色·晨雾 / 暗色·色觉安全 / 亮色·色觉安全）× 密度/画质/动态三模，
 * 复合徽标（.nd-tag--* 与 NtBadge 78%/22% 合成前景）、300ms 跳动峰值与 FDC3 四通道（G / 1–4 / ∅）。
 * 零裸色字面量、零静态内联样式、全部走 --nt-* 语义令牌。
 */
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import NtBadge, { type BadgeTone } from '@/ui/NtBadge.vue'
import NtButton from '@/ui/NtButton.vue'
import NtHint from '@/ui/NtHint.vue'
import NtInput from '@/ui/NtInput.vue'
import NtMissing from '@/ui/NtMissing.vue'
import NtModal from '@/ui/NtModal.vue'
import NtSegmented, { type SegmentOption } from '@/ui/NtSegmented.vue'
import NtSelect from '@/ui/NtSelect.vue'
import NtSwitch from '@/ui/NtSwitch.vue'
import NtTable, { type NtTableColumn } from '@/ui/NtTable.vue'
import NtTabs from '@/ui/NtTabs.vue'
import { useSettingsStore, type ColorVisionName, type DensityName, type ThemeName } from '@/stores/settings'
import { FDC3_CHANNELS, type SymbolLinkGroup } from '@/stores/symbol'
import type { VisualQuality } from '@/theme/visual-quality'
import { pnlClass, pnlSign } from '@/utils/format'

interface ObsidianSlice {
  id: 'dark' | 'light' | 'dark-safe' | 'light-safe'
  label: string
  sub: string
  theme: ThemeName
  colorVision: ColorVisionName
  selector: string
}

const OBSIDIAN_SLICES: readonly ObsidianSlice[] = [
  {
    id: 'dark',
    label: '暗色 · 曜石',
    sub: 'Dark Obsidian',
    theme: 'dark',
    colorVision: 'default',
    selector: "data-skin='obsidian' · data-theme='dark'",
  },
  {
    id: 'light',
    label: '亮色 · 晨雾',
    sub: 'Light Morning Mist',
    theme: 'light',
    colorVision: 'default',
    selector: "data-skin='obsidian' · data-theme='light'",
  },
  {
    id: 'dark-safe',
    label: '暗色 · 色觉安全',
    sub: 'Dark Safe (朱红/钴蓝)',
    theme: 'dark',
    colorVision: 'safe',
    selector: "data-theme='dark' · data-colorvision='safe'",
  },
  {
    id: 'light-safe',
    label: '亮色 · 色觉安全',
    sub: 'Light Safe (朱红/钴蓝)',
    theme: 'light',
    colorVision: 'safe',
    selector: "data-theme='light' · data-colorvision='safe'",
  },
] as const

const DENSITY_OPTIONS: SegmentOption[] = [
  { value: 'normal', label: '标准 normal' },
  { value: 'compact', label: '紧凑 compact' },
]

const QUALITY_OPTIONS: SegmentOption[] = [
  { value: 'full', label: '完整 full' },
  { value: 'eco', label: '节能 eco' },
  { value: 'reduced', label: '减少动态 reduced' },
]

const SURFACE_TIERS = [
  { key: 'bg-0', label: '画布 bg-0' },
  { key: 'bg-1', label: '舱面 bg-1' },
  { key: 'bg-2', label: '抬升 bg-2' },
  { key: 'bg-3', label: '选中 bg-3' },
  { key: 'data-bg', label: '数据 data-bg' },
  { key: 'data-raised', label: '数据抬升' },
  { key: 'data-inset', label: '数据内嵌' },
] as const

const SOLID_CHIPS = [
  { key: 'accent', label: '操作 accent' },
  { key: 'up', label: '涨 up' },
  { key: 'down', label: '跌 down' },
  { key: 'warn', label: '预警 warn' },
  { key: 'danger', label: '风险 danger' },
  { key: 'success', label: '通过 success' },
  { key: 'ai', label: 'AI 紫' },
] as const

const ND_TAGS = [
  { cls: '', label: '默认 neutral' },
  { cls: 'nd-tag--accent', label: '操作 accent' },
  { cls: 'nd-tag--ok', label: '通过 ok' },
  { cls: 'nd-tag--warn', label: '预警 warn' },
  { cls: 'nd-tag--danger', label: '风险 danger' },
  { cls: 'nd-tag--ai', label: 'AI 研判' },
  { cls: 'nd-tag--up', label: '封板 up' },
  { cls: 'nd-tag--down', label: '回落 down' },
] as const

const BADGE_TONES: readonly { tone: BadgeTone; label: string; dot?: boolean }[] = [
  { tone: 'neutral', label: 'neutral' },
  { tone: 'accent', label: 'accent' },
  { tone: 'success', label: 'success', dot: true },
  { tone: 'warn', label: 'warn' },
  { tone: 'danger', label: 'danger', dot: true },
  { tone: 'ai', label: 'ai' },
  { tone: 'up', label: 'up' },
  { tone: 'down', label: 'down' },
] as const

const BADGE_SURFACES = [
  { key: 'bg-0', label: 'bg-0 画布' },
  { key: 'bg-1', label: 'bg-1 舱面' },
  { key: 'bg-2', label: 'bg-2 抬升' },
  { key: 'bg-3', label: 'bg-3 选中' },
  { key: 'data-bg', label: 'data-bg 数据面' },
] as const

const FDC3_TOKEN_NAMES: Record<SymbolLinkGroup, string> = {
  global: '--nt-text-2',
  red: '--nt-link-1',
  blue: '--nt-link-2',
  green: '--nt-link-3',
  purple: '--nt-link-4',
  unlinked: '--nt-text-3',
}

type PreviewRow = Record<string, unknown> & {
  symbol: string
  name: string
  price: number
  pct: number
  tag: 'ok' | 'warn' | 'danger'
  status: string
}

const TABLE_COLUMNS: NtTableColumn<PreviewRow>[] = [
  { key: 'symbol', title: '代码', mono: true },
  { key: 'name', title: '标的' },
  { key: 'price', title: '现价', align: 'right', mono: true },
  { key: 'pct', title: '涨跌幅', align: 'right', mono: true },
  { key: 'status', title: '状态', align: 'center' },
]

const TABLE_ROWS: PreviewRow[] = [
  { symbol: '600519', name: '贵州茅台', price: 1683.5, pct: 2.31, tag: 'ok', status: '已成交' },
  { symbol: '300750', name: '宁德时代', price: 214.2, pct: -1.08, tag: 'warn', status: '部成' },
  { symbol: '002594', name: '比亚迪', price: 268.04, pct: 5.66, tag: 'danger', status: '风控拦截' },
]

const settings = useSettingsStore()

const activeSliceId = computed<ObsidianSlice['id']>(() => {
  if (settings.theme === 'light' && settings.colorVision === 'safe') return 'light-safe'
  if (settings.theme === 'light') return 'light'
  if (settings.colorVision === 'safe') return 'dark-safe'
  return 'dark'
})

const activeSlice = computed(
  () => OBSIDIAN_SLICES.find((slice) => slice.id === activeSliceId.value) ?? OBSIDIAN_SLICES[0]!,
)

const isReducedMotion = computed(
  () => settings.reducedMotion || settings.visualQuality === 'eco' || settings.visualQuality === 'reduced',
)

function applySlice(slice: ObsidianSlice) {
  document.documentElement.dataset.skin = 'obsidian'
  settings.setTheme(slice.theme)
  settings.setColorVision(slice.colorVision)
}

function setDensity(value: string | number) {
  const next: DensityName = value === 'compact' ? 'compact' : 'normal'
  settings.setDensity(next)
}

function setQuality(value: string | number) {
  const next: VisualQuality = value === 'eco' || value === 'reduced' ? value : 'full'
  settings.setVisualQuality(next)
}

/* ---------- 300ms 跳动峰值演示 ---------- */
const tickFlashActive = ref(false)
const tickPulseCount = ref(0)
let flashTimer = 0

function triggerTickFlash() {
  tickFlashActive.value = false
  if (flashTimer) window.clearTimeout(flashTimer)
  tickPulseCount.value += 1
  requestAnimationFrame(() => {
    tickFlashActive.value = true
    flashTimer = window.setTimeout(() => {
      tickFlashActive.value = false
    }, 340)
  })
}

/* ---------- FDC3 联动组演示 ---------- */
const activeChannel = ref<SymbolLinkGroup>('red')

/* ---------- 控件状态 ---------- */
const checked = ref(true)
const radio = ref<'a' | 'b'>('a')
const toggle = ref(true)
const sliderVal = ref(62)
const sampleText = ref('600519.SH')
const sampleSelect = ref('active')
const tableEmpty = ref(false)
const tableLoading = ref(false)
const tab = ref<'overview' | 'detail' | 'history'>('overview')
const dialogOpen = ref(false)

onMounted(() => {
  document.documentElement.dataset.skin = 'obsidian'
  settings.applyAll()
})

onBeforeUnmount(() => {
  if (flashTimer) window.clearTimeout(flashTimer)
})
</script>

<template>
  <div class="tp-page" data-testid="theme-preview">
    <header class="nt-terminal-card tp-topbar">
      <div class="nt-card-head">
        <div class="nt-card-head__left">
          <h1 class="nt-card-head__title">Theme Preview · 曜石设计系统陈列室</h1>
          <NtHint text="验证曜石四切片（暗/亮/暗安全/亮安全）× 密度/节能/减少动态、复合徽标、300ms 跳动峰值与 FDC3 通道标识。" />
          <span class="nt-card-head__meta">
            {{ activeSlice.label }} · {{ settings.density }} · {{ settings.visualQuality }} · motion={{
              isReducedMotion ? 'reduced' : 'full'
            }}
          </span>
        </div>
        <div class="nt-card-head__actions">
          <NtSegmented
            size="sm"
            :model-value="settings.density"
            :options="DENSITY_OPTIONS"
            @update:model-value="setDensity"
          />
          <NtSegmented
            size="sm"
            :model-value="settings.visualQuality"
            :options="QUALITY_OPTIONS"
            @update:model-value="setQuality"
          />
        </div>
      </div>

      <div class="tp-slice-bar" role="group" aria-label="曜石四切片切换">
        <button
          v-for="slice in OBSIDIAN_SLICES"
          :key="slice.id"
          type="button"
          class="tp-slice-btn"
          :class="{ 'is-active': activeSliceId === slice.id }"
          :aria-pressed="activeSliceId === slice.id"
          :data-slice-id="slice.id"
          @click="applySlice(slice)"
        >
          <span class="tp-slice-btn__title">{{ slice.label }}</span>
          <span class="tp-slice-btn__sub">{{ slice.sub }}</span>
          <code class="tp-slice-btn__sel">{{ slice.selector }}</code>
        </button>
      </div>
    </header>

    <!-- 0 · 曜石四切片与模式基线矩阵 -->
    <section class="nt-terminal-card tp-card" aria-labelledby="tp-matrix">
      <div class="nt-card-head">
        <div class="nt-card-head__left">
          <h2 id="tp-matrix" class="nt-card-head__title">0 · 曜石表面阶梯、语义实色与模式状态</h2>
          <NtHint text="七层底面（bg-0..bg-3 + data-*）与六组 on-* 实色前景在全部四切片均通过 WCAG AA 4.5:1 门禁。" />
        </div>
        <div class="nt-card-head__actions">
          <span class="nd-tag nd-tag--accent">skin=obsidian</span>
          <span class="nd-tag">{{ settings.density === 'compact' ? 'head=32px · micro=11px' : 'head=34px · micro=11px' }}</span>
          <span class="nd-tag" :class="isReducedMotion ? 'nd-tag--warn' : 'nd-tag--ok'">
            {{ isReducedMotion ? 'dur=0ms · blur=none' : 'dur=120ms · overlay-blur' }}
          </span>
        </div>
      </div>
      <div class="tp-card__body">
        <div class="tp-surfaces">
          <div v-for="tier in SURFACE_TIERS" :key="tier.key" class="tp-surface" :data-surface="tier.key">
            <span class="tp-surface__name">{{ tier.label }}</span>
            <span class="tp-surface__sample tp-text-0 nt-tabular">1,683.50</span>
            <span class="tp-surface__sample tp-text-2">次级文字 text-2</span>
            <span class="tp-surface__sample tp-text-3">微注 text-3</span>
          </div>
        </div>
        <div class="tp-solids">
          <span v-for="chip in SOLID_CHIPS" :key="chip.key" class="tp-solid-chip" :data-solid="chip.key">
            {{ chip.label }}
          </span>
        </div>
      </div>
    </section>

    <!-- 复合徽标（.nd-tag--* 与 NtBadge） -->
    <section class="nt-terminal-card tp-card" aria-labelledby="tp-badges">
      <div class="nt-card-head">
        <div class="nt-card-head__left">
          <h2 id="tp-badges" class="nt-card-head__title">1 · 复合徽标（.nd-tag--* × NtBadge）</h2>
          <NtHint text="统一采用 78% 语义色 + 22% text-1 合成前景配 12% 柔底，在 bg-0..bg-3 与 data-bg 全表面硬卡 ≥ 4.5:1。" />
        </div>
        <div class="nt-card-head__actions">
          <span class="nt-card-head__meta">78%/22% · 12% tint</span>
        </div>
      </div>
      <div class="tp-card__body tp-stack">
        <div class="tp-row">
          <span class="tp-row__label">.nd-tag--*</span>
          <span v-for="tag in ND_TAGS" :key="tag.label" class="nd-tag" :class="tag.cls">{{ tag.label }}</span>
        </div>
        <div class="tp-row">
          <span class="tp-row__label">NtBadge</span>
          <NtBadge v-for="item in BADGE_TONES" :key="item.tone" :tone="item.tone" :dot="item.dot">
            {{ item.label }}
          </NtBadge>
        </div>
        <div class="tp-surface-matrix">
          <div v-for="surf in BADGE_SURFACES" :key="surf.key" class="tp-surface-strip" :data-surface="surf.key">
            <span class="tp-surface-strip__label">{{ surf.label }}</span>
            <span class="nd-tag nd-tag--accent">策略</span>
            <span class="nd-tag nd-tag--ok">通过</span>
            <span class="nd-tag nd-tag--warn">关注</span>
            <span class="nd-tag nd-tag--danger">拦截</span>
            <span class="nd-tag nd-tag--ai">AI</span>
            <span class="nd-tag nd-tag--up">涨停</span>
            <span class="nd-tag nd-tag--down">跌停</span>
          </div>
        </div>
      </div>
    </section>

    <!-- 300ms 跳动峰值 + FDC3 联动通道 -->
    <div class="tp-two-col">
      <section class="nt-terminal-card tp-card" aria-labelledby="tp-flash">
        <div class="nt-card-head">
          <div class="nt-card-head__left">
            <h2 id="tp-flash" class="nt-card-head__title">2 · 300ms 跳动峰值（Tick-Flash Peaks）</h2>
            <NtHint text="0% 峰值 18% 涨/跌背景叠 bg-3 时前景切 --nt-text-0 防对比度塌陷；eco/reduced 模式自动停动画。" />
          </div>
          <div class="nt-card-head__actions">
            <NtButton size="sm" variant="quiet" @click="triggerTickFlash">触发跳动 ({{ tickPulseCount }})</NtButton>
          </div>
        </div>
        <div class="tp-card__body tp-stack">
          <div class="tp-flash-grid">
            <div class="tp-flash-peak tp-flash-peak--up-bg1">
              <span class="tp-flash-peak__tag">峰值静态 · up @ bg-1</span>
              <strong class="tp-flash-peak__num nt-tabular">1,683.50 (+2.31%)</strong>
            </div>
            <div class="tp-flash-peak tp-flash-peak--down-bg1">
              <span class="tp-flash-peak__tag">峰值静态 · down @ bg-1</span>
              <strong class="tp-flash-peak__num nt-tabular">214.20 (-1.08%)</strong>
            </div>
            <div class="tp-flash-peak tp-flash-peak--up-bg3">
              <span class="tp-flash-peak__tag">峰值静态 · up @ bg-3</span>
              <strong class="tp-flash-peak__num nt-tabular">268.04 (+5.66%)</strong>
            </div>
            <div class="tp-flash-peak tp-flash-peak--down-bg3">
              <span class="tp-flash-peak__tag">峰值静态 · down @ bg-3</span>
              <strong class="tp-flash-peak__num nt-tabular">98.77 (-3.42%)</strong>
            </div>
          </div>
          <div class="tp-flash-live">
            <div class="tp-flash-cell" :class="{ 'is-flash-up': tickFlashActive }">
              <span class="tp-flash-cell__k">买盘异动</span>
              <strong class="nt-tabular">1,685.00</strong>
            </div>
            <div class="tp-flash-cell" :class="{ 'is-flash-down': tickFlashActive }">
              <span class="tp-flash-cell__k">卖盘回落</span>
              <strong class="nt-tabular">213.80</strong>
            </div>
          </div>
        </div>
      </section>

      <section class="nt-terminal-card tp-card" aria-labelledby="tp-fdc3">
        <div class="nt-card-head">
          <div class="nt-card-head__left">
            <h2 id="tp-fdc3" class="nt-card-head__title">3 · FDC3 联动通道（--nt-link-1..4 · G / 1–4 / ∅）</h2>
            <NtHint text="色点 + 色觉无关字母数字双编码，四通道两两 OKLab 可辨且与 --nt-warn 零冲突。" />
          </div>
          <div class="nt-card-head__actions">
            <span class="nd-tag nd-tag--warn">参照 --nt-warn</span>
          </div>
        </div>
        <div class="tp-card__body tp-stack">
          <div class="tp-fdc3-grid" role="group" aria-label="FDC3 联动通道样例">
            <button
              v-for="ch in FDC3_CHANNELS"
              :key="ch.id"
              type="button"
              class="tp-fdc3-item"
              :class="{ 'is-active': activeChannel === ch.id }"
              :aria-pressed="activeChannel === ch.id"
              :data-group="ch.id"
              @click="activeChannel = ch.id"
            >
              <span class="tp-fdc3-pill">
                <i class="tp-fdc3-dot" :data-group="ch.id" aria-hidden="true" />
                <span class="tp-fdc3-glyph nt-tabular">{{ ch.glyph }}</span>
              </span>
              <span class="tp-fdc3-meta">
                <strong class="tp-fdc3-label">{{ ch.label }}</strong>
                <code class="tp-fdc3-token">{{ FDC3_TOKEN_NAMES[ch.id] }}</code>
              </span>
            </button>
          </div>
          <div class="tp-fdc3-strip" data-surface="bg-3">
            <span class="tp-surface-strip__label">bg-3 选中态可读性</span>
            <span v-for="ch in FDC3_CHANNELS" :key="`s-${ch.id}`" class="tp-fdc3-chip" :data-group="ch.id">
              <i class="tp-fdc3-dot" :data-group="ch.id" aria-hidden="true" />
              <span class="nt-tabular">{{ ch.glyph }}</span>
              <span>{{ ch.shortLabel }}</span>
            </span>
          </div>
        </div>
      </section>
    </div>

    <!-- ① 层级 -->
    <section class="nt-terminal-card tp-card" aria-labelledby="p-hierarchy">
      <div class="nt-card-head">
        <div class="nt-card-head__left">
          <h2 id="p-hierarchy" class="nt-card-head__title">① 层级（Hierarchy · NtButton）</h2>
          <NtHint text="主操作走 --nt-accent，中性次操作归默认按钮，危险操作与禁用原因各自独立语义。" />
        </div>
      </div>
      <div class="tp-card__body">
        <div class="tp-row">
          <NtButton variant="primary">主操作</NtButton>
          <NtButton>次操作 ghost</NtButton>
          <NtButton variant="quiet">文字 quiet</NtButton>
          <NtButton variant="success">通过 success</NtButton>
          <NtButton variant="danger">危险操作</NtButton>
          <NtButton size="sm" variant="primary">紧凑 sm</NtButton>
          <NtButton disabled disabled-reason="等待风控核验">禁用带原因</NtButton>
          <NtButton loading>加载中</NtButton>
        </div>
      </div>
    </section>

    <!-- ② 选择与 ③ 输入 -->
    <div class="tp-two-col">
      <section class="nt-terminal-card tp-card" aria-labelledby="p-choices">
        <div class="nt-card-head">
          <div class="nt-card-head__left">
            <h2 id="p-choices" class="nt-card-head__title">② 选择（Choices · NtSwitch / .nt-slider）</h2>
          </div>
        </div>
        <div class="tp-card__body tp-stack">
          <div class="tp-row">
            <label class="tp-check"><input v-model="checked" type="checkbox" /> 复选框</label>
            <label class="tp-check"><input v-model="radio" type="radio" name="tp-r" value="a" /> 选项 A</label>
            <label class="tp-check"><input v-model="radio" type="radio" name="tp-r" value="b" /> 选项 B</label>
            <NtSwitch v-model="toggle" label="实时行情推送" />
          </div>
          <div class="nt-slider-field">
            <input
              v-model.number="sliderVal"
              type="range"
              min="0"
              max="100"
              class="nt-slider"
              aria-label="仓位阈值滑块"
            />
            <span class="nt-slider-field__value">{{ sliderVal }}%</span>
          </div>
        </div>
      </section>

      <section class="nt-terminal-card tp-card" aria-labelledby="p-inputs">
        <div class="nt-card-head">
          <div class="nt-card-head__left">
            <h2 id="p-inputs" class="nt-card-head__title">③ 输入（Inputs · NtInput / NtSelect）</h2>
          </div>
        </div>
        <div class="tp-card__body">
          <div class="tp-inputs-grid">
            <NtInput v-model="sampleText" label="标的代码" mono placeholder="输入代码" />
            <NtSelect
              v-model="sampleSelect"
              label="状态筛选"
              :options="[
                { value: 'active', label: '激活' },
                { value: 'pending', label: '待审核' },
                { value: 'archived', label: '已归档' },
              ]"
            />
            <NtInput model-value="999999" label="错误态" mono invalid hint="代码格式不正确" />
            <NtInput model-value="锁定只读" label="禁用态" disabled />
          </div>
        </div>
      </section>
    </div>

    <!-- ④ 列表与 ⑤ 分组 -->
    <section class="nt-terminal-card tp-card" aria-labelledby="p-table">
      <div class="nt-card-head">
        <div class="nt-card-head__left">
          <h2 id="p-table" class="nt-card-head__title">④ 列表（Lists · NtTable & 离线空态）</h2>
        </div>
        <div class="nt-card-head__actions">
          <label class="tp-check"><input v-model="tableEmpty" type="checkbox" /> 空态</label>
          <label class="tp-check"><input v-model="tableLoading" type="checkbox" /> 加载</label>
        </div>
      </div>
      <div class="tp-card__body tp-stack">
        <NtTable
          :columns="TABLE_COLUMNS"
          :rows="tableEmpty ? [] : TABLE_ROWS"
          :loading="tableLoading"
          row-key="symbol"
          clickable
        >
          <template #cell-pct="{ row }">
            <span :class="pnlClass(row.pct)">{{ pnlSign(row.pct) }}{{ Math.abs(row.pct).toFixed(2) }}%</span>
          </template>
          <template #cell-status="{ row }">
            <span class="nd-tag" :class="`nd-tag--${row.tag}`">{{ row.status }}</span>
          </template>
        </NtTable>
        <div class="nt-offline-state">
          <span class="nt-offline-state__badge">OFFLINE · 数据纪律</span>
          <span class="nt-offline-state__title">后端离线结构化空态（没取到 ≠ 0）</span>
          <span class="nt-offline-state__meta">最新价 <NtMissing reason="行情源断开" /> · 成交量 —</span>
        </div>
      </div>
    </section>

    <!-- ⑤ 分组、⑥ 浮层、⑦ 反馈 -->
    <div class="tp-two-col">
      <section class="nt-terminal-card tp-card" aria-labelledby="p-tabs">
        <div class="nt-card-head">
          <div class="nt-card-head__left">
            <h2 id="p-tabs" class="nt-card-head__title">⑤ 分组（Groups · 0ms 瞬切）</h2>
            <NtHint text="页签切换遵循 0ms 瞬切规范，不叠渐隐动画。" />
          </div>
        </div>
        <div class="tp-card__body tp-stack">
          <NtTabs
            v-model="tab"
            :items="[
              { value: 'overview', label: '概览' },
              { value: 'detail', label: '详情' },
              { value: 'history', label: '历史' },
            ]"
          />
          <div v-show="tab === 'overview'" class="tp-tab-panel" role="tabpanel">概览面板 · 0ms 瞬切展示</div>
          <div v-show="tab === 'detail'" class="tp-tab-panel" role="tabpanel">详情面板 · 0ms 瞬切展示</div>
          <div v-show="tab === 'history'" class="tp-tab-panel" role="tabpanel">历史面板 · 0ms 瞬切展示</div>
          <div class="tp-row">
            <NtButton variant="primary" size="sm" @click="dialogOpen = true">⑥ 打开 NtModal 浮层</NtButton>
          </div>
        </div>
      </section>

      <section class="nt-terminal-card tp-card" aria-labelledby="p-feedback">
        <div class="nt-card-head">
          <div class="nt-card-head__left">
            <h2 id="p-feedback" class="nt-card-head__title">⑦ 反馈（Feedback · 语义横幅）</h2>
          </div>
        </div>
        <div class="tp-card__body tp-stack">
          <div class="tp-banner tp-banner--ok" role="status">通过 · 全部门禁测试通过</div>
          <div class="tp-banner tp-banner--accent" role="status">提示 · 当前使用曜石语义令牌</div>
          <div class="tp-banner tp-banner--warn" role="alert">预警 · 行情延迟超过阈值</div>
          <div class="tp-banner tp-banner--danger" role="alert">风险 · 触发风控规则 R07 拦截</div>
        </div>
      </section>
    </div>

    <NtModal v-model:open="dialogOpen" title="⑥ 浮层验证（--nt-overlay-*）" width="440px">
      <p class="tp-modal-body">
        浮层遵循 --nt-overlay-bg 与 --nt-overlay-filter：完整模式启用背景模糊；节能模式自动关闭模糊，亮色「晨雾」节能态保持纯白实底不沉降。
      </p>
      <template #footer>
        <NtButton variant="quiet" @click="dialogOpen = false">取消</NtButton>
        <NtButton variant="primary" @click="dialogOpen = false">确认</NtButton>
      </template>
    </NtModal>
  </div>
</template>

<style scoped>
/* 全部走 --nt-* 语义令牌，零裸色字面量，间距严格 4/8px 倍数 */
.tp-page {
  min-height: 100vh;
  max-width: 1320px;
  margin: 0 auto;
  padding: 16px 20px 48px;
  display: flex;
  flex-direction: column;
  gap: 16px;
  background: var(--nt-bg-0);
  color: var(--nt-text-1);
}

.tp-topbar {
  overflow: visible;
}

.tp-slice-bar {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(220px, 1fr));
  gap: 8px;
  padding: 12px;
  background: var(--nt-data-inset);
}

.tp-slice-btn {
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  gap: 4px;
  padding: 8px 12px;
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-bg-1);
  color: var(--nt-text-1);
  text-align: left;
  cursor: pointer;
}

.tp-slice-btn:hover {
  background: var(--nt-bg-2);
  border-color: var(--nt-border-2);
}

.tp-slice-btn.is-active {
  background: var(--nt-bg-3);
  border-color: var(--nt-accent);
  box-shadow: inset 2px 0 0 var(--nt-accent);
}

.tp-slice-btn:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
}

.tp-slice-btn__title {
  font-size: var(--nt-fs-panel);
  font-weight: 600;
  color: var(--nt-text-0);
}

.tp-slice-btn__sub {
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-2);
}

.tp-slice-btn__sel {
  font-family: var(--nt-font-mono);
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.tp-card__body {
  padding: 12px 16px;
  background: var(--nt-data-bg);
}

.tp-stack {
  display: flex;
  flex-direction: column;
  gap: 12px;
}

.tp-two-col {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(420px, 1fr));
  gap: 16px;
}

.tp-row {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px;
}

.tp-row__label {
  min-width: 72px;
  font-family: var(--nt-font-mono);
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

/* 0 · 表面阶梯与实色前景 */
.tp-surfaces {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(140px, 1fr));
  gap: 8px;
  margin-bottom: 12px;
}

.tp-surface {
  display: flex;
  flex-direction: column;
  gap: 4px;
  padding: 8px 12px;
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-border-1);
}

[data-surface='bg-0'] {
  background: var(--nt-bg-0);
}

[data-surface='bg-1'] {
  background: var(--nt-bg-1);
}

[data-surface='bg-2'] {
  background: var(--nt-bg-2);
}

[data-surface='bg-3'] {
  background: var(--nt-bg-3);
}

[data-surface='data-bg'] {
  background: var(--nt-data-bg);
}

[data-surface='data-raised'] {
  background: var(--nt-data-raised);
}

[data-surface='data-inset'] {
  background: var(--nt-data-inset);
}

.tp-surface__name {
  font-family: var(--nt-font-mono);
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.tp-surface__sample {
  font-size: var(--nt-fs-caption);
}

.tp-text-0 {
  font-size: var(--nt-fs-panel);
  font-weight: 600;
  color: var(--nt-text-0);
}

.tp-text-2 {
  color: var(--nt-text-2);
}

.tp-text-3 {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.tp-solids {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
}

.tp-solid-chip {
  display: inline-flex;
  align-items: center;
  height: 24px;
  padding: 0 12px;
  border-radius: var(--nt-radius-s);
  font-size: var(--nt-fs-caption);
  font-weight: 600;
}

[data-solid='accent'] {
  background: var(--nt-accent);
  color: var(--nt-on-accent);
}

[data-solid='up'] {
  background: var(--nt-up);
  color: var(--nt-on-up);
}

[data-solid='down'] {
  background: var(--nt-down);
  color: var(--nt-on-down);
}

[data-solid='warn'] {
  background: var(--nt-warn);
  color: var(--nt-on-warn);
}

[data-solid='danger'] {
  background: var(--nt-danger);
  color: var(--nt-on-danger);
}

[data-solid='success'] {
  background: var(--nt-success);
  color: var(--nt-on-success);
}

[data-solid='ai'] {
  background: var(--nt-ai);
  color: var(--nt-on-accent);
}

/* 1 · 复合徽标多底面验证 */
.tp-surface-matrix {
  display: flex;
  flex-direction: column;
  gap: 4px;
}

.tp-surface-strip {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px;
  padding: 8px 12px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-0);
}

.tp-surface-strip__label {
  min-width: 108px;
  font-family: var(--nt-font-mono);
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

/* 2 · 300ms 跳动峰值 */
.tp-flash-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(180px, 1fr));
  gap: 8px;
}

.tp-flash-peak {
  display: flex;
  flex-direction: column;
  gap: 4px;
  padding: 8px 12px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-1);
  color: var(--nt-text-0);
}

.tp-flash-peak--up-bg1 {
  background: color-mix(in srgb, var(--nt-up) 18%, var(--nt-bg-1));
}

.tp-flash-peak--down-bg1 {
  background: color-mix(in srgb, var(--nt-down) 18%, var(--nt-bg-1));
}

.tp-flash-peak--up-bg3 {
  background: color-mix(in srgb, var(--nt-up) 18%, var(--nt-bg-3));
}

.tp-flash-peak--down-bg3 {
  background: color-mix(in srgb, var(--nt-down) 18%, var(--nt-bg-3));
}

.tp-flash-peak__tag {
  font-family: var(--nt-font-mono);
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-1);
}

.tp-flash-peak__num {
  font-size: var(--nt-fs-panel);
  font-weight: 600;
  color: var(--nt-text-0);
}

.tp-flash-live {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 8px;
}

.tp-flash-cell {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 8px 12px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-bg-3);
  color: var(--nt-text-1);
}

.tp-flash-cell__k {
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-2);
}

.tp-flash-cell.is-flash-up {
  color: var(--nt-text-0);
  animation: tp-flash-up 300ms var(--nt-ease, ease-out);
}

.tp-flash-cell.is-flash-down {
  color: var(--nt-text-0);
  animation: tp-flash-down 300ms var(--nt-ease, ease-out);
}

@keyframes tp-flash-up {
  0% {
    background-color: color-mix(in srgb, var(--nt-up) 18%, var(--nt-bg-3));
  }
  100% {
    background-color: var(--nt-bg-3);
  }
}

@keyframes tp-flash-down {
  0% {
    background-color: color-mix(in srgb, var(--nt-down) 18%, var(--nt-bg-3));
  }
  100% {
    background-color: var(--nt-bg-3);
  }
}

:global(:root[data-motion='reduced']) .tp-flash-cell.is-flash-up,
:global(:root[data-motion='reduced']) .tp-flash-cell.is-flash-down,
:global(:root[data-visual-quality='eco']) .tp-flash-cell.is-flash-up,
:global(:root[data-visual-quality='eco']) .tp-flash-cell.is-flash-down {
  animation: none;
}

/* 3 · FDC3 联动通道 */
.tp-fdc3-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(156px, 1fr));
  gap: 8px;
}

.tp-fdc3-item {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 8px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-bg-1);
  color: var(--nt-text-1);
  text-align: left;
  cursor: pointer;
}

.tp-fdc3-item:hover {
  background: var(--nt-bg-2);
  border-color: var(--nt-border-2);
}

.tp-fdc3-item.is-active {
  background: var(--nt-bg-3);
  border-color: var(--nt-accent);
}

.tp-fdc3-item:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
}

.tp-fdc3-pill {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  height: 24px;
  padding: 0 8px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-inset);
  flex-shrink: 0;
}

.tp-fdc3-dot {
  display: inline-block;
  width: 8px;
  height: 8px;
  border-radius: var(--nt-radius-pill);
  flex-shrink: 0;
  background: var(--nt-text-2);
  box-sizing: border-box;
}

.tp-fdc3-dot[data-group='global'] {
  background: var(--nt-text-2);
}

.tp-fdc3-dot[data-group='red'] {
  background: var(--nt-link-1, var(--nt-up));
}

.tp-fdc3-dot[data-group='blue'] {
  background: var(--nt-link-2, var(--nt-accent));
}

.tp-fdc3-dot[data-group='green'] {
  background: var(--nt-link-3, var(--nt-down));
}

.tp-fdc3-dot[data-group='purple'] {
  background: var(--nt-link-4, var(--nt-ai));
}

.tp-fdc3-dot[data-group='unlinked'] {
  background: transparent;
  border: 1.5px solid var(--nt-text-3);
}

.tp-fdc3-glyph {
  font-size: var(--nt-fs-caption);
  font-weight: 600;
  line-height: 1;
  color: var(--nt-text-1);
}

.tp-fdc3-meta {
  display: flex;
  flex-direction: column;
  min-width: 0;
}

.tp-fdc3-label {
  font-size: var(--nt-fs-caption);
  font-weight: 600;
  color: var(--nt-text-1);
  white-space: nowrap;
}

.tp-fdc3-token {
  font-family: var(--nt-font-mono);
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.tp-fdc3-strip {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px;
  padding: 8px 12px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-1);
}

.tp-fdc3-chip {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  font-size: var(--nt-fs-caption);
  font-weight: 600;
}

.tp-fdc3-chip[data-group='global'] {
  color: var(--nt-text-2);
}

.tp-fdc3-chip[data-group='red'] {
  color: var(--nt-link-1, var(--nt-up));
}

.tp-fdc3-chip[data-group='blue'] {
  color: var(--nt-link-2, var(--nt-accent));
}

.tp-fdc3-chip[data-group='green'] {
  color: var(--nt-link-3, var(--nt-down));
}

.tp-fdc3-chip[data-group='purple'] {
  color: var(--nt-link-4, var(--nt-ai));
}

.tp-fdc3-chip[data-group='unlinked'] {
  color: var(--nt-text-3);
}

/* 控件区 */
.tp-check {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-2);
  cursor: pointer;
}

.tp-inputs-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(180px, 1fr));
  gap: 12px;
}

.tp-tab-panel {
  padding: 12px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-bg-1);
  font-size: var(--nt-fs-body);
  color: var(--nt-text-2);
}

.tp-banner {
  padding: 8px 12px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-0);
  font-size: var(--nt-fs-body);
  font-weight: 500;
}

.tp-banner--ok {
  background: var(--nt-success-soft);
  color: color-mix(in srgb, var(--nt-success) 78%, var(--nt-text-1));
}

.tp-banner--accent {
  background: var(--nt-accent-soft);
  color: color-mix(in srgb, var(--nt-accent) 78%, var(--nt-text-1));
}

.tp-banner--warn {
  background: var(--nt-warn-soft);
  color: color-mix(in srgb, var(--nt-warn) 78%, var(--nt-text-1));
}

.tp-banner--danger {
  background: var(--nt-danger-soft);
  color: color-mix(in srgb, var(--nt-danger) 78%, var(--nt-text-1));
}

.tp-modal-body {
  margin: 0;
  font-size: var(--nt-fs-body);
  line-height: 1.6;
  color: var(--nt-text-2);
}
</style>

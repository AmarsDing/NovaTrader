<script setup lang="ts">
/**
 * 涨停梯队（M02 涨停生态核心展示，W1-T3 升级）：
 * - 个股一律走 SymbolName stacked（零 store 直连，经 shell-bridge 解析）；
 * - 显式渲染开板/回封次数 openCount（>0 时展示「开N」微标）；
 * - 炸板（status === 'BROKEN'）采用空心琥珀 --nt-warn「炸」徽标（严禁实心 --nt-up 红底，符合 HC-06）；
 * - 右列 = 板块角标 + 封单额 compactAmount + 首封时间 formatMinute（缺位显 —）。
 */
import NtBoardTag from '@/display/NtBoardTag.vue'
import SymbolName from '@/display/SymbolName.vue'
import { compactAmount } from '@/utils/format'
import { formatMinute } from '@/utils/time'

export interface LadderStock {
  symbol: string
  /** 旧字段：名称已由 SymbolName 从字典解析，调用方无需再传。 */
  name?: string
  sealAmount?: number | null
  openCount?: number | null
  status?: string
  /** 首封时间（ISO 串，可空串）；行内渲染 HH:mm，缺位显「—」。 */
  firstSealAt?: string
}

export interface LadderTier {
  height: number
  stocks: LadderStock[]
}

defineProps<{ tiers: LadderTier[]; empty?: string }>()

function isBroken(s: LadderStock): boolean {
  return String(s.status || '').toUpperCase() === 'BROKEN'
}

function hasOpens(s: LadderStock): boolean {
  return typeof s.openCount === 'number' && Number.isFinite(s.openCount) && s.openCount > 0
}
</script>

<template>
  <div class="nt-ladder">
    <p v-if="!tiers.length" class="nt-ladder__empty">{{ empty || '今日无涨停梯队' }}</p>
    <div v-else class="nt-ladder__cols">
      <section v-for="tier in tiers" :key="tier.height" class="nt-ladder__tier">
        <header class="nt-ladder__head">
          <b>{{ tier.height }} 板</b>
          <span>{{ tier.stocks.length }} 只</span>
        </header>
        <ul class="nt-ladder__stocks">
          <li
            v-for="s in tier.stocks"
            :key="s.symbol"
            class="nt-ladder__stock"
            :class="{ broken: isBroken(s) }"
          >
            <div class="nt-ladder__id">
              <SymbolName :code="s.symbol" :name="s.name" mode="stacked" />
              <div v-if="isBroken(s) || hasOpens(s)" class="nt-ladder__flags">
                <span v-if="isBroken(s)" class="nt-ladder__broken-badge" title="炸板">炸</span>
                <span v-if="hasOpens(s)" class="nt-ladder__open-cnt mono" :title="`盘中开板 ${s.openCount} 次`">
                  开{{ s.openCount }}
                </span>
              </div>
            </div>
            <span class="nt-ladder__meta">
              <NtBoardTag :code="s.symbol" />
              <b class="nt-ladder__seal">{{ compactAmount(s.sealAmount) }}</b>
              <span class="nt-ladder__time">{{ formatMinute(s.firstSealAt) || '—' }}</span>
            </span>
          </li>
        </ul>
      </section>
    </div>
  </div>
</template>

<style scoped>
.nt-ladder {
  min-width: 0;
}

.nt-ladder__cols {
  display: flex;
  gap: 8px;
  overflow-x: auto;
  padding-bottom: 4px;
}

.nt-ladder__tier {
  flex: 1 0 144px;
  min-width: 140px;
  background: var(--nt-data-bg);
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-m);
  overflow: hidden;
  /* U4 左轨道：2px accent inset，零常驻渐变 tint。 */
  box-shadow: inset 2px 0 0 var(--nt-accent);
  transition: background-color var(--nt-transition);
}

.nt-ladder__tier:hover {
  background: var(--nt-bg-2);
}

.nt-ladder__head {
  display: flex;
  justify-content: space-between;
  align-items: baseline;
  gap: 8px;
  padding: 6px 8px 6px 12px;
  background: var(--nt-bg-1);
  border-bottom: 1px solid var(--nt-border-1);
}

.nt-ladder__head b {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
  font-size: var(--nt-fs-panel);
  color: var(--nt-up);
  white-space: nowrap;
}

.nt-ladder__head span {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  text-align: right;
  white-space: nowrap;
}

.nt-ladder__stocks {
  list-style: none;
  margin: 0;
  padding: 4px 8px 4px 12px;
  display: flex;
  flex-direction: column;
}

.nt-ladder__stock {
  display: flex;
  justify-content: space-between;
  align-items: center;
  gap: 8px;
  min-width: 0;
  padding: 4px 0;
  border-bottom: 1px solid var(--nt-border-0);
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-1);
}

.nt-ladder__stock:last-child {
  border-bottom: 0;
}

.nt-ladder__stock.broken {
  color: var(--nt-text-3);
}

.nt-ladder__id {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
}

.nt-ladder__flags {
  display: inline-flex;
  align-items: center;
  gap: 4px;
}

/* 炸板空心琥珀徽标（HC-06）：严禁使用实心 --nt-up 红底 */
.nt-ladder__broken-badge {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  height: 16px;
  padding: 0 4px;
  font-size: var(--nt-fs-micro);
  font-weight: 700;
  line-height: 1;
  color: var(--nt-warn);
  background: transparent;
  border: 1px solid var(--nt-warn);
  border-radius: var(--nt-radius-s);
  white-space: nowrap;
}

.nt-ladder__open-cnt {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  white-space: nowrap;
}

.nt-ladder__meta {
  display: flex;
  flex-direction: column;
  align-items: flex-end;
  justify-content: center;
  gap: 2px;
  flex: none;
  text-align: right;
}

.nt-ladder__seal {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
  font-weight: 600;
  text-align: right;
  color: var(--nt-text-2);
  white-space: nowrap;
}

.nt-ladder__time {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
  font-size: var(--nt-fs-micro);
  text-align: right;
  color: var(--nt-text-3);
  white-space: nowrap;
}

.nt-ladder__empty {
  margin: 0;
  padding: 12px;
  background: var(--nt-data-inset);
  border: 1px solid var(--nt-border-0);
  border-radius: var(--nt-radius-m);
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}
</style>

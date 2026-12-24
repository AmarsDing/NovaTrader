<script setup lang="ts">
/**
 * 涨停梯队（M02 涨停生态核心展示）。
 * tiers: 连板高度分组，每组一列股票；sealed/broken 计数。
 * 个股一律走 SymbolName stacked（方案 §6.3 R5）：名称出自 security 名称字典，缺名显「名称未返回」。
 * U4 视觉语言：梯队卡左 inset 1px 轨道（accent）+ hover 底色走 bg 阶层提亮（bg-1→bg-2，
 * 非 glow、零常驻 tint——数据背板稳定底色纪律）；个股行右列 = 板块角标（NtBoardTag，
 * 主板不打标）+ 封单额 compactAmount（null 显「—」，数据纪律）。
 * FE-L2/三页签收口：个股行右列补首封时间（formatMinute，缺时点显「—」不编）——
 * 打板视角「谁带的头」一眼可读，时间排在封单额下弱一档。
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
            :class="{ broken: s.status === 'BROKEN' }"
          >
            <SymbolName :code="s.symbol" mode="stacked" />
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

/* U4 hover 提亮：走 bg 阶层一步抬升，禁 glow/禁 tint。 */
.nt-ladder__tier:hover {
  background: var(--nt-bg-2);
}

.nt-ladder__head {
  display: flex;
  justify-content: space-between;
  align-items: baseline;
  gap: 8px;
  padding: 6px 10px 6px 12px;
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
  padding: 4px 10px 4px 12px;
  display: flex;
  flex-direction: column;
}

.nt-ladder__stock {
  display: flex;
  justify-content: space-between;
  align-items: center;
  gap: 8px;
  min-width: 0;
  padding: 5px 0;
  border-bottom: 1px solid var(--nt-border-0);
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-1);
}

.nt-ladder__stock:last-child {
  border-bottom: 0;
}

.nt-ladder__stock.broken {
  color: var(--nt-text-3);
  text-decoration: line-through;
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

/* 首封时间：封单额下弱一档（打板带队顺序的辅读数，不抢金额）。 */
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
  padding: 12px 14px;
  background: var(--nt-data-inset);
  border: 1px solid var(--nt-border-0);
  border-radius: var(--nt-radius-m);
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}
</style>

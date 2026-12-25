<script setup lang="ts">
/** 影响随时间怎么展开：预期累计超额、50% / 80% 区间、实际走势与「现在」。 */
import { computed } from 'vue'
import type { ImpactCurve } from '@/api/impact'
import { useChartPalette } from '@/theme/tokens'
import NtEmpty from '@/ui/NtEmpty.vue'
import NtEChart from '@/viz/NtEChart.vue'
import { decayFanOption } from './decay-fan-option'
import { fmtBp, NO_EVIDENCE } from './impact-text'

const props = defineProps<{ curve: ImpactCurve | null }>()
const palette = useChartPalette()
const option = computed(() => (props.curve ? decayFanOption(props.curve, palette.value) : null))

/** 图的文字版，供读屏和不看图的人。 */
const summary = computed(() => {
  const c = props.curve
  if (!c) return ''
  const last = [...c.actual].reverse().find((a) => a.bp !== null)
  const end = c.points[c.points.length - 1]
  const seen = last ? `事件后第 ${last.day} 个交易日，${c.name}实际累计 ${fmtBp(last.bp)}` : '还没有走出实际收益'
  return end ? `${seen}；历史平均到第 ${end.day} 日为 ${fmtBp(end.mean)}。` : `${seen}。${NO_EVIDENCE}。`
})
</script>

<template>
  <figure class="fan">
    <NtEmpty
      v-if="!option"
      title="暂时画不出走势"
      :hint="curve ? '事件之后还没有走完一个交易日，也没有历史样本。' : '这条消息没有单一标的，看下方逐行业的结果。'"
    />
    <template v-else>
      <NtEChart :option="option" height="220px" role="img" :aria-label="summary" />
      <figcaption class="fan__cap">
        {{ summary }}
        <span v-if="curve && !curve.points.length" class="fan__prior">没有预期区间</span>
        <span v-else>深色带为一半情况，浅色带为八成情况。</span>
      </figcaption>
    </template>
  </figure>
</template>

<style scoped>
.fan {
  display: flex;
  flex-direction: column;
  gap: 6px;
  margin: 0;
}

.fan__cap {
  font-size: var(--nt-fs-caption);
  line-height: 1.5;
  color: var(--nt-text-2);
}

.fan__prior {
  padding: 0 6px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-1);
  background: repeating-linear-gradient(135deg, transparent 0 4px, var(--nt-border-0) 4px 5px);
}
</style>

<script setup lang="ts">
/** 幅度或「先验、无幅度」标签。D 级用斜线底纹，不上涨跌色，避免把经验判断看成实测。 */
import type { EvidenceGrade } from '@/api/impact'
import { bpAsPct, dirClass, fmtBp, NO_EVIDENCE } from './impact-text'

withDefaults(defineProps<{ bp?: number | null; grade?: EvidenceGrade | null; range?: string | null }>(), { bp: null, grade: null, range: null })
</script>

<template>
  <span v-if="bp !== null && grade !== 'D'" class="ev" :title="`约 ${bpAsPct(bp)}${range ? ` · 80% 区间 ${range}` : ''}${grade ? ` · 证据 ${grade} 级` : ''}`">
    <strong class="ev__v" :class="dirClass(bp)">{{ fmtBp(bp) }}</strong>
  </span>
  <span v-else class="ev ev--prior" :title="NO_EVIDENCE">先验、无幅度</span>
</template>

<style scoped>
.ev {
  display: inline-flex;
  align-items: baseline;
  font-size: var(--nt-fs-caption);
  white-space: nowrap;
}

.ev__v {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
  font-weight: 600;
  color: var(--nt-text-1);
}

.ev__v.is-up {
  color: var(--nt-up);
}

.ev__v.is-down {
  color: var(--nt-down);
}

.ev--prior {
  padding: 0 6px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-1);
  background: repeating-linear-gradient(135deg, transparent 0 4px, var(--nt-border-0) 4px 5px);
  color: var(--nt-text-2);
  font-size: var(--nt-fs-micro);
  line-height: 18px;
}
</style>

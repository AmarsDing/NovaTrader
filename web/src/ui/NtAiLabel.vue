<script lang="ts">
/** 与后端 biz.AIDisclosure 同文；导出、复制正文时也用这一句。 */
export const AI_DISCLOSURE = '本内容由人工智能生成，仅供研究参考，不构成投资建议'
</script>

<script setup lang="ts">
/** 大模型写出来的文字旁边都放这个标识。规则分、程序统计不要用它。 */
import { computed } from 'vue'

import NtBadge from './NtBadge.vue'
import NtTooltip from './NtTooltip.vue'

const props = withDefaults(defineProps<{ model?: string; time?: string }>(), { model: '', time: '' })

const detail = computed(() =>
  [AI_DISCLOSURE + '。', props.model && `模型：${props.model}。`, props.time && `生成时间：${props.time}。`].filter(Boolean).join(''),
)
</script>

<template>
  <NtTooltip :text="detail">
    <NtBadge tone="ai" tabindex="0" :aria-label="detail" data-testid="ai-label">AI 生成</NtBadge>
  </NtTooltip>
</template>

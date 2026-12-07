<script setup lang="ts">
/**
 * 随行 AI 智脑研判抽屉（融合 OpenBB Copilot + Dexter 过程透明化 + 长桥主画布退后机制）：
 * - 使用 AI 专属色 --nt-ai（紫），与规则计算区严格视觉隔离；
 * - 自动感知全局当前证券（useSymbolStore），支持实时四维深研（analyzeBrain）与自然语言追问（askBrain）；
 * - 显式展示调用步骤与边界声明（AI 仅产出评分与理由，不直接下单）。
 */
import { computed, ref } from 'vue'
import { analyzeBrain, askBrain, type Analysis } from '@/api/brain'
import NtButton from '@/ui/NtButton.vue'
import { useAuthStore } from '@/stores/auth'
import { useSymbolStore } from '@/stores/symbol'
import { clock, messageOf } from '@/utils/format'

const props = defineProps<{ open: boolean }>()
const emit = defineEmits<{ (e: 'close'): void }>()

const auth = useAuthStore()
const symbolStore = useSymbolStore()

interface ChatEntry {
  id: string
  role: 'user' | 'ai'
  text: string
  citations?: string[]
  model?: string
  at?: string
}

const question = ref('')
const busy = ref(false)
const error = ref('')
const steps = ref<string[]>([])
const latestAnalysis = ref<Analysis | null>(null)
const messages = ref<ChatEntry[]>([])

const DIM_CN: Record<string, string> = {
  technical: '技术面',
  news: '消息面',
  capital: '资金面',
  external: '外围情绪',
}

function dimLabel(name: string): string {
  return DIM_CN[name.toLowerCase()] || name || '—'
}

function openModelConfig() {
  emit('close')
  window.dispatchEvent(new CustomEvent('nt:open-config'))
}

const activeSymbol = computed(() => symbolStore.code || '600519.SH')

async function runAnalyze() {
  if (busy.value) return
  busy.value = true
  error.value = ''
  steps.value = [
    `1. 读取 ${activeSymbol.value} 实时盘口与多源情报上下文…`,
    '2. 请求 /api/brain/analyze 执行四维量化研判…',
  ]
  try {
    const res = await analyzeBrain({ symbol: activeSymbol.value })
    latestAnalysis.value = res
    steps.value = [
      `✓ 1. 已加载 ${res.symbol || activeSymbol.value} 上下文${res.decisionId ? `（决策 #${res.decisionId}）` : ''}`,
      res.aiDegraded
        ? `⚠ 2. 模型未配置或不可用，已诚实退回规则分（规则 ${res.ruleScore ?? '—'}）`
        : `✓ 2. 四维模型（${res.model || '默认档'}）完成研判 · 评分 ${res.score ?? '—'}`,
      '✓ 3. 确定性价格与风控仍由规则引擎独立把关',
    ]
  } catch (err) {
    error.value = messageOf(err)
    steps.value = [...steps.value, `✕ 研判失败：${error.value}`]
  } finally {
    busy.value = false
  }
}

async function sendQuestion(custom?: string) {
  const q = (custom ?? question.value).trim()
  if (!q || busy.value) return
  question.value = ''
  error.value = ''
  messages.value.push({ id: `u-${Date.now()}`, role: 'user', text: q })
  busy.value = true
  steps.value = [`1. 绑定当前证券 ${activeSymbol.value} 决策上下文…`]
  try {
    let decisionId =
      latestAnalysis.value && latestAnalysis.value.symbol === activeSymbol.value
        ? latestAnalysis.value.decisionId || ''
        : ''
    if (!decisionId) {
      steps.value = [...steps.value, `2. 自动调用 /api/brain/analyze 生成 ${activeSymbol.value} 决策锚点…`]
      const an = await analyzeBrain({ symbol: activeSymbol.value })
      latestAnalysis.value = an
      decisionId = an.decisionId || ''
    }
    steps.value = [...steps.value, `3. 调用 /api/brain/ask（决策 #${decisionId || '—'}）检索证据并作答…`]
    const reply = await askBrain({
      ...(decisionId ? { decision_id: Number(decisionId) || decisionId } : {}),
      question: q,
      symbol: activeSymbol.value,
      pane: 'ai-copilot',
    })
    messages.value.push({
      id: `a-${Date.now()}`,
      role: 'ai',
      text: reply.answer || (reply.aiDegraded && reply.reason ? `模型降级：${reply.reason}` : '模型未返回正文。'),
      citations: reply.citations,
      model: reply.model || (reply.aiDegraded ? '模型降级' : ''),
      at: reply.generatedAt,
    })
    steps.value = [
      `✓ 1. 上下文已对齐（决策 #${decisionId || '—'}）`,
      reply.aiDegraded
        ? `⚠ 2. 模型降级未给出正文（${reply.reason || '模型未配置'}）`
        : `✓ 2. 已返回带 ${reply.citations.length} 条证据引用的回答`,
    ]
  } catch (err) {
    error.value = messageOf(err)
    steps.value = [...steps.value, `✕ 追问未完成：${error.value}`]
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <aside
    class="ai-drawer"
    :class="{ open: props.open }"
    role="dialog"
    aria-label="NovaBrain 随行智脑研判抽屉"
    :aria-hidden="!props.open"
  >
    <header class="drawer-head">
      <div class="drawer-head__left">
        <span class="ai-icon" aria-hidden="true">✦</span>
        <div>
          <h2>NovaBrain 随行智脑</h2>
          <p class="mono">上下文已绑定：{{ activeSymbol }} {{ symbolStore.name || '' }}</p>
        </div>
      </div>
      <button type="button" class="close-btn" @click="emit('close')">关闭 Esc</button>
    </header>

    <div class="drawer-body">
      <div class="trace-box">
        <div class="trace-head">
          <span>✦ 工具调用与推理溯源</span>
          <NtButton v-if="!auth.isViewer()" size="sm" :loading="busy" @click="runAnalyze">
            四维深研 {{ activeSymbol }}
          </NtButton>
        </div>
        <ul v-if="steps.length" class="trace-steps mono">
          <li v-for="(s, i) in steps" :key="i">{{ s }}</li>
        </ul>
        <p v-else class="trace-hint">点击上方「四维深研」或下方快捷追问，实时查看模型推理与证据引用。</p>
      </div>

      <p v-if="error" class="err-box">{{ error }}</p>

      <div v-if="latestAnalysis" class="analysis-card">
        <div class="analysis-head">
          <strong>{{ latestAnalysis.symbol }} {{ latestAnalysis.name }}</strong>
          <span class="mono score">
            {{ latestAnalysis.aiDegraded ? `模型降级 · 规则 ${latestAnalysis.ruleScore ?? '—'}` : `综合 ${latestAnalysis.score ?? '—'}` }}
            · {{ latestAnalysis.verdict || '—' }}
          </span>
        </div>
        <div v-if="latestAnalysis.dimensions.length" class="dim-list">
          <div v-for="d in latestAnalysis.dimensions" :key="d.name" class="dim-row">
            <span>{{ dimLabel(d.name) }}</span>
            <strong class="mono">{{ d.score ?? '—' }}</strong>
            <span v-if="d.comment" class="dim-comment">{{ d.comment }}</span>
          </div>
        </div>
        <ul v-if="latestAnalysis.reasons.length" class="plain-list">
          <li v-for="(r, i) in latestAnalysis.reasons" :key="i">{{ r }}</li>
        </ul>
        <button v-if="latestAnalysis.aiDegraded" type="button" class="quick-chip" @click="openModelConfig">
          前往配置大模型地址与密钥 →
        </button>
      </div>

      <div v-if="messages.length" class="chat-stream">
        <div v-for="m in messages" :key="m.id" class="msg" :class="`msg--${m.role}`">
          <p class="msg__text">{{ m.text }}</p>
          <div v-if="m.citations?.length" class="msg__cites">
            <span v-for="(c, i) in m.citations" :key="i" class="cite-tag mono">{{ c }}</span>
          </div>
          <span v-if="m.model || m.at" class="msg__meta mono">
            {{ m.model || '' }} {{ m.at ? `· ${clock(m.at)}` : '' }}
          </span>
        </div>
      </div>
    </div>

    <footer class="drawer-foot">
      <div class="quick-row">
        <button type="button" class="quick-chip" @click="sendQuestion(`分析 ${activeSymbol} 当前核心催化与主要风险`)">
          催化与风险
        </button>
        <button type="button" class="quick-chip" @click="sendQuestion(`${activeSymbol} 与同板块龙头相比胜率如何？`)">
          对比板块龙头
        </button>
        <button type="button" class="quick-chip" @click="sendQuestion(`总结 ${activeSymbol} 需要注意的反面异议`)">
          反面异议
        </button>
      </div>
      <form class="ask-form" @submit.prevent="sendQuestion()">
        <input
          v-model="question"
          type="text"
          class="ask-input"
          :placeholder="`向智脑追问 ${activeSymbol}…`"
          :disabled="busy"
        />
        <NtButton type="submit" size="sm" variant="primary" :loading="busy">发送</NtButton>
      </form>
      <p class="disclaimer">AI 仅产出评分、理由与证据索引，不直接下单；价格与仓位由规则引擎计算并过风控。</p>
    </footer>
  </aside>
</template>

<style scoped>
.ai-drawer {
  position: fixed;
  top: 0;
  right: 0;
  bottom: 0;
  z-index: 80;
  width: min(480px, 100vw);
  display: flex;
  flex-direction: column;
  background: var(--nt-overlay-bg); /* 浮层统一配方，见 theme/skin-obsidian.css */
  border-left: 1px solid var(--nt-ai-border);
  box-shadow: var(--nt-edge-light), var(--nt-shadow-depth);
  -webkit-backdrop-filter: var(--nt-overlay-filter);
  backdrop-filter: var(--nt-overlay-filter);
  transform: translateX(104%);
  transition: transform 0.28s cubic-bezier(0.22, 0.8, 0.22, 1);
  pointer-events: none;
}

.ai-drawer.open {
  transform: translateX(0);
  pointer-events: auto;
}

.drawer-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 8px;
  padding: 12px 16px;
  border-bottom: 1px solid var(--nt-border-1);
}

.drawer-head__left {
  display: flex;
  align-items: flex-start;
  gap: 12px;
}

.drawer-head h2 {
  margin: 0;
  font-size: var(--nt-fs-title);
  color: var(--nt-text-1);
}

.drawer-head p {
  margin: 2px 0 0;
  font-size: var(--nt-fs-micro);
  color: var(--nt-ai);
}

.ai-icon {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 32px;
  height: 32px;
  flex-shrink: 0;
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-ai-border);
  background: var(--nt-ai-soft);
  color: var(--nt-ai);
}

.close-btn {
  padding: 4px 12px;
  border-radius: var(--nt-radius-pill);
  border: 1px solid var(--nt-border-2);
  background: transparent;
  color: var(--nt-text-2);
  font: inherit;
  font-size: var(--nt-fs-caption);
  cursor: pointer;
}

.close-btn:hover {
  border-color: var(--nt-accent);
  color: var(--nt-accent);
}

.drawer-body {
  flex: 1;
  overflow-y: auto;
  padding: 12px 16px;
  display: flex;
  flex-direction: column;
  gap: 12px;
}

.trace-box,
.analysis-card {
  padding: 12px;
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-bg);
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.trace-head,
.analysis-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  font-size: var(--nt-fs-caption);
  color: var(--nt-ai);
  font-weight: 600;
}

.score {
  color: var(--nt-accent);
}

.trace-steps {
  list-style: none;
  margin: 0;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: 4px;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-2);
}

.trace-hint {
  margin: 0;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.err-box {
  margin: 0;
  padding: 8px 12px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-danger);
  background: var(--nt-data-inset);
  color: var(--nt-danger);
  font-size: var(--nt-fs-caption);
}

.dim-list {
  display: flex;
  flex-direction: column;
  gap: 4px;
  font-size: var(--nt-fs-caption);
}

.dim-row {
  display: flex;
  flex-wrap: wrap;
  justify-content: space-between;
  gap: 4px 8px;
  padding: 4px 8px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-data-inset);
}

.dim-comment {
  flex-basis: 100%;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.plain-list {
  margin: 0;
  padding-left: 16px;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-2);
}

.chat-stream {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.msg {
  padding: 8px 12px;
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-bg);
  font-size: var(--nt-fs-body);
}

.msg--user {
  border-color: var(--nt-accent-border);
  background: var(--nt-accent-soft);
}

.msg--ai {
  border-color: var(--nt-ai-border);
}

.msg__text {
  margin: 0;
  white-space: pre-wrap;
  color: var(--nt-text-1);
}

.msg__cites {
  margin-top: 8px;
  display: flex;
  flex-wrap: wrap;
  gap: 4px;
}

.cite-tag {
  padding: 2px 8px;
  border-radius: var(--nt-radius-pill);
  border: 1px solid var(--nt-border-2);
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-2);
}

.msg__meta {
  display: block;
  margin-top: 4px;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.drawer-foot {
  padding: 12px 16px;
  border-top: 1px solid var(--nt-border-1);
  background: var(--nt-data-bg);
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.quick-row {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
}

.quick-chip {
  padding: 4px 8px;
  border-radius: var(--nt-radius-pill);
  border: 1px solid var(--nt-border-2);
  background: transparent;
  color: var(--nt-text-2);
  font: inherit;
  font-size: var(--nt-fs-micro);
  cursor: pointer;
}

.quick-chip:hover {
  border-color: var(--nt-ai);
  color: var(--nt-ai);
}

.ask-form {
  display: flex;
  gap: 8px;
}

.ask-input {
  flex: 1;
  min-width: 0;
  padding: 8px 12px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-2);
  background: var(--nt-data-inset);
  color: var(--nt-text-1);
  font: inherit;
  font-size: var(--nt-fs-body);
}

.ask-input:focus {
  border-color: var(--nt-ai);
}

.disclaimer {
  margin: 0;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}
</style>

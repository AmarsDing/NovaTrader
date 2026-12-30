<script setup lang="ts">
/**
 * 一句话选股（Wave 2 Track D）：
 * - 彻底解耦 ad-hoc analyzeBrain('600519.SH') 决策锚点：优先使用本地白名单确定性解析（parseLocalRule）
 *   与 28px 副栏机构预设模板（RULE_PRESETS），仅当宿主显式传入既有 decisionId 时才可选调用智脑转译；
 * - 统一收口 Obsidian .nt-terminal-card + 34px .nt-card-head + 28px .nt-card-subbar；
 * - 所有网络请求经 withOfflineSettlement 包装，严守「只试扫、不出信号、不写候选池（autoExecute: false）」。
 */
import { computed, ref, watch } from 'vue'
import { askBrain } from '@/api/brain'
import { tryRule, type TryRuleResult } from '@/api/strategy'
import SymbolName from '@/display/SymbolName.vue'
import NtBadge from '@/ui/NtBadge.vue'
import NtButton from '@/ui/NtButton.vue'
import NtHint from '@/ui/NtHint.vue'
import { useF10Store } from '@/stores/f10'
import {
  exprText,
  extractRule,
  parseLocalRule,
  RULE_PRESETS,
  rulePrompt,
  type RulePreset,
} from '@/view/rule-text'
import { parseRuleDraft } from '@/view/rule-draft'
import { messageOf, price } from '@/utils/format'
import { withOfflineSettlement } from '@/utils/offline-guard'

const props = withDefaults(
  defineProps<{
    /** 可选既有研判决策锚点 ID；为空时全程走本地确定性解析与预设，绝不隐式触发 analyzeBrain */
    decisionId?: number | string | null
  }>(),
  { decisionId: null },
)

const f10 = useF10Store()

const sentence = ref('')
const code = ref('')
const busy = ref(false)
const tryBusy = ref(false)
const err = ref('')
const note = ref('')
const result = ref<TryRuleResult | null>(null)
const full = ref(false)

const parsed = computed(() => parseRuleDraft(code.value))
const editorOpen = ref(false)
const accepted = ref(false)
const canTry = computed(() => !!parsed.value && accepted.value && !busy.value && !tryBusy.value)
let draftRevision = 0
let scanRevision = 0

watch([sentence, code, full], () => {
  scanRevision++
  result.value = null
  err.value = ''
}, { flush: 'sync' })

watch([sentence, code], () => {
  draftRevision++
  accepted.value = false
  note.value = ''
}, { flush: 'sync' })

watch(sentence, () => {
  code.value = ''
  if (editorOpen.value) note.value = '条件已更改，请重新转译或编辑规则。'
}, { flush: 'sync' })

function acceptRule(value: string, message: string) {
  code.value = value
  editorOpen.value = true
  accepted.value = !!parsed.value
  note.value = accepted.value ? message : ''
}

const validAnchorId = computed<number>(() => {
  const n = Number(props.decisionId)
  return Number.isInteger(n) && n > 0 ? n : 0
})

function applyPreset(p: RulePreset) {
  sentence.value = p.sentence
  acceptRule(JSON.stringify(p.def, null, 2), `已载入「${p.label}」`)
  err.value = ''
  result.value = null
}

async function translate() {
  const s = sentence.value.trim()
  if (!s || busy.value) return
  accepted.value = false
  editorOpen.value = true
  code.value = ''
  const revision = ++draftRevision
  busy.value = true
  err.value = ''
  note.value = ''
  result.value = null

  try {
    // 1. 优先本地白名单确定性解析（零 LLM 调用，零 ad-hoc analyzeBrain 依赖）
    const local = parseLocalRule(s)
    if (local) {
      acceptRule(local.code, '本地转译完成')
      return
    }

    // 2. 仅当调用方显式传入既有 decisionId 时，才借助智脑转译
    if (validAnchorId.value > 0) {
      const res = await withOfflineSettlement(
        () => askBrain({ decision_id: validAnchorId.value, question: rulePrompt(s), pane: 'rule-screen' }),
        { timeoutMs: 8000, fastFailIfOffline: false },
      )
      if (revision !== draftRevision) return
      if (!res.ok) {
        err.value = res.reason
        return
      }
      const extracted = extractRule(res.data.answer)
      if (extracted) {
        acceptRule(extracted.code, '智脑转译完成')
      } else {
        err.value = res.data.aiDegraded
          ? `模型降级（${res.data.reason || '未配置'}），请选择上方预设或直接编辑规则 JSON。`
          : '未能从回复中提取有效声明式规则，可直接使用上方预设模板或手工编辑 JSON。'
      }
      return
    }

    // 3. 无既有锚点且本地未命中关键词：绝不隐式伪造 analyzeBrain('600519.SH')，引导预设或 JSON 编辑
    err.value = '暂未匹配选股条件，请改写、选择预设或编辑并采用 JSON。'
  } catch (e) {
    if (revision === draftRevision) err.value = messageOf(e)
  } finally {
    busy.value = false
  }
}

async function runTry() {
  if (!canTry.value) return
  const revision = ++scanRevision
  const rule = code.value
  const market = full.value
  tryBusy.value = true
  err.value = ''
  result.value = null
  try {
    const res = await withOfflineSettlement(() => tryRule(rule, [], market), {
      timeoutMs: 6000,
      fastFailIfOffline: false,
    })
    if (revision !== scanRevision) return
    if (res.ok) {
      result.value = res.data
    } else {
      err.value = res.reason
      result.value = null
    }
  } catch (e) {
    if (revision !== scanRevision) return
    err.value = messageOf(e)
    result.value = null
  } finally {
    tryBusy.value = false
  }
}
</script>

<template>
  <section class="rs nt-terminal-card" aria-label="一句话选股">
    <header class="nt-card-head">
      <div class="nt-card-head__left">
        <h3 class="nt-card-head__title rs__t">一句话选股</h3>
        <NtHint
          text="输入选股条件后优先经本地白名单规则引擎确定性转译（不依赖临时研判锚点）；先核对中文翻译，再点击「试扫」。试扫只做只读求值，不出信号、不写候选池、不自动下单；默认扫当日盘前池，勾选「全市场」扫全池。"
        />
        <NtBadge tone="neutral">只读试扫</NtBadge>
      </div>
      <div class="nt-card-head__actions">
        <label class="rs__full">
          <input v-model="full" type="checkbox" />
          <span>全市场</span>
        </label>
      </div>
    </header>

    <!-- 28px 副栏：机构声明式预设模板 -->
    <div class="nt-card-subbar rs__subbar" aria-label="规则预设模板">
      <div class="rs__presets">
        <button
          v-for="p in RULE_PRESETS"
          :key="p.id"
          type="button"
          class="rs__preset"
          @click="applyPreset(p)"
        >
          {{ p.label }}
        </button>
      </div>
    </div>

    <div class="rs__body">
      <form class="rs__ask" @submit.prevent="translate">
        <input
          v-model="sentence"
          type="text"
          class="rs__input"
          placeholder="例如：量比大于 3、换手率 5% 到 15% 的首板"
          aria-label="选股条件"
        />
        <NtButton type="submit" size="sm" variant="primary" :loading="busy">转成规则</NtButton>
      </form>

      <p v-if="note" class="rs__note" role="status">{{ note }}</p>

      <template v-if="editorOpen">
        <p v-if="parsed" class="rs__text">
          <strong>{{ parsed.title || parsed.name }}</strong>：{{ exprText(parsed.filter) }}
        </p>
        <p v-else-if="code" class="rs__err" role="alert">规则 JSON 格式不对，请核对版本、名称、持有天数和表达式。</p>
        <textarea
          v-model="code"
          class="rs__code"
          rows="6"
          spellcheck="false"
          aria-label="规则 JSON"
          :aria-invalid="!!code && !parsed"
          placeholder='{"version":1,"name":"dsl_x","hold_days":2,"filter":{...}}'
        />
        <div class="rs__acts">
          <NtButton v-if="!accepted" size="sm" :disabled="!parsed || busy" @click="acceptRule(code, '已采用手动规则')">采用 JSON</NtButton>
          <NtButton size="sm" :loading="tryBusy" :disabled="!canTry" @click="runTry">试扫</NtButton>
        </div>
      </template>

      <p v-if="err" class="rs__err" role="alert">{{ err }}</p>

      <div v-if="result" class="rs__result">
        <p class="rs__sum nt-tabular">
          股池 {{ result.universe }} 只 · 命中 {{ result.matched }} 只<template v-if="result.matched > result.hits.length">（显示前 {{ result.hits.length }}）</template>
        </p>
        <ul v-if="result.hits.length" class="rs__hits">
          <li v-for="h in result.hits" :key="h.symbol">
            <button type="button" class="rs__hit" @click="f10.openFor(h.symbol, 'quote')">
              <SymbolName :code="h.symbol" mode="inline" :clickable="false" />
              <span class="rs__score nt-tabular">{{ h.score.toFixed(0) }} 分</span>
              <span class="nt-tabular t3">{{ price(h.entry) }}</span>
            </button>
          </li>
        </ul>
        <p v-else class="rs__note">没有票满足这条规则。</p>
      </div>
    </div>
  </section>
</template>

<style scoped>
.rs__t {
  color: var(--nt-ai);
}

.rs__subbar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--nt-sp-2);
  height: 28px;
  min-height: 28px;
  padding: 0 var(--nt-sp-3);
  border-bottom: 1px solid var(--nt-border-0);
  background: var(--nt-data-inset);
}

.rs__presets {
  display: grid;
  width: 100%;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: 4px;
}

.rs__preset {
  height: 20px;
  padding: 0 4px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-bg);
  color: var(--nt-text-2);
  font: inherit;
  font-size: var(--nt-fs-micro);
  white-space: nowrap;
  cursor: pointer;
}

.rs__preset:hover {
  background: var(--nt-bg-2);
  border-color: var(--nt-border-2);
  color: var(--nt-text-1);
}

.rs__preset:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 4px;
}

.rs__body {
  display: flex;
  flex-direction: column;
  gap: var(--nt-sp-2);
  padding: var(--nt-sp-3);
  min-width: 0;
}

.rs__ask {
  display: flex;
  gap: var(--nt-sp-2);
}

.rs__input,
.rs__code {
  width: 100%;
  min-width: 0;
  padding: 6px 8px;
  border: 0;
  border-radius: var(--nt-ctl-radius, var(--nt-radius-s));
  background: var(--nt-field-bg, var(--nt-bg-0));
  box-shadow: inset 0 0 0 1px var(--nt-field-border, var(--nt-border-1));
  color: var(--nt-text-1);
  font: inherit;
  font-size: var(--nt-fs-caption);
}

.rs__code {
  font-family: var(--nt-font-mono);
  resize: vertical;
}

.rs__text {
  overflow-wrap: anywhere;
  margin: 0;
  font-size: var(--nt-fs-caption);
  line-height: 18px;
  color: var(--nt-text-1);
}

.rs__note,
.rs__sum {
  margin: 0;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.rs__err {
  margin: 0;
  font-size: var(--nt-fs-caption);
  color: var(--nt-danger);
  white-space: pre-wrap;
}

.rs__acts {
  display: flex;
  align-items: center;
  justify-content: flex-end;
  gap: var(--nt-sp-2);
}

.rs__full {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-2);
  cursor: pointer;
}

.rs__hits {
  display: grid;
  gap: 2px;
  margin: 6px 0 0;
  padding: 0;
  list-style: none;
}

.rs__hit {
  display: grid;
  grid-template-columns: minmax(0, 1fr) auto auto;
  gap: 12px;
  width: 100%;
  min-height: 28px;
  padding: 2px 6px;
  border: 0;
  border-radius: var(--nt-radius-s);
  background: none;
  color: var(--nt-text-1);
  font: inherit;
  font-size: var(--nt-fs-caption);
  text-align: left;
  cursor: pointer;
}

.rs__hit:hover {
  background: var(--nt-bg-2);
}

.rs__score {
  color: var(--nt-ai);
}

.t3 {
  color: var(--nt-text-3);
}
</style>

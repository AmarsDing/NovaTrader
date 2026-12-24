<script setup lang="ts">
/**
 * 一句话选股（业务深度方案第三期）：
 * 1 写一句话，交给智脑转成声明式规则（只许用白名单字段与算子）；
 * 2 规则翻成中文给人确认，也可以直接改 JSON；
 * 3 试扫：后端只求值，不出信号、不写候选池、不过 AI；命中列表点开看个股全景。
 * 模型没配置或降级时，可以直接手写规则 JSON 试扫。
 */
import { computed, ref } from 'vue'
import { analyzeBrain, askBrain } from '@/api/brain'
import { useSymbolStore } from '@/stores/symbol'
import { tryRule, type TryRuleResult } from '@/api/strategy'
import SymbolName from '@/display/SymbolName.vue'
import NtButton from '@/ui/NtButton.vue'
import NtHint from '@/ui/NtHint.vue'
import { useF10Store } from '@/stores/f10'
import { exprText, extractRule, rulePrompt, type RuleDef } from '@/view/rule-text'
import { messageOf, price } from '@/utils/format'

const f10 = useF10Store()
const symbolStore = useSymbolStore()
/** 后端追问接口要求决策锚点：用当前标的跑一次研判拿到 decision_id，本次打开内复用 */
let anchor = 0
/** 模型不可用时给的样例规则：量比大于 3 */
const SAMPLE_RULE = {
  version: 1,
  name: 'dsl_my_rule',
  title: '我的规则',
  hold_days: 2,
  filter: { op: 'gt', args: [{ op: 'field', name: 'vol_ratio' }, { op: 'num', num: 3 }] },
  score: { base: 50 },
}
const sentence = ref('')
const code = ref('')
const busy = ref(false)
const tryBusy = ref(false)
const err = ref('')
const note = ref('')
const result = ref<TryRuleResult | null>(null)
const full = ref(false)

const parsed = computed<RuleDef | null>(() => {
  try {
    const d = JSON.parse(code.value) as RuleDef
    return d && d.version === 1 && d.filter ? d : null
  } catch {
    return null
  }
})

async function translate() {
  const s = sentence.value.trim()
  if (!s || busy.value) return
  busy.value = true
  err.value = ''
  note.value = ''
  result.value = null
  try {
    if (!anchor) {
      const an = await analyzeBrain({ symbol: symbolStore.code || '600519.SH' })
      anchor = Number(an.decisionId) || 0
    }
    if (!anchor) {
      note.value = '智脑没有返回决策锚点（模型可能没配置），可以直接在下面写规则 JSON 试扫。'
      code.value = code.value || JSON.stringify(SAMPLE_RULE, null, 2)
      return
    }
    const reply = await askBrain({ decision_id: anchor, question: rulePrompt(s), pane: 'rule-screen' })
    const r = extractRule(reply.answer)
    if (r) {
      code.value = r.code
    } else {
      note.value = reply.aiDegraded ? `模型降级（${reply.reason || '未配置'}），没能生成规则，可以直接在下面写规则 JSON。` : '智脑的回答里没有可用的规则，换个说法再试，或直接写规则 JSON。'
    }
  } catch (e) {
    err.value = messageOf(e)
  } finally {
    busy.value = false
  }
}

async function runTry() {
  if (!code.value.trim() || tryBusy.value) return
  tryBusy.value = true
  err.value = ''
  try {
    result.value = await tryRule(code.value, [], full.value)
  } catch (e) {
    err.value = messageOf(e)
    result.value = null
  } finally {
    tryBusy.value = false
  }
}
</script>

<template>
  <div class="rs">
    <div class="rs__head">
      <span class="rs__t">一句话选股</span>
      <NtHint text="写一句选股条件，智脑把它转成声明式规则（只能用白名单字段，比如量比、换手率、连板数、竞价涨幅）。先看中文翻译确认意思对，再试扫。试扫只算一遍、不出信号、不进候选池；默认在今天的盘前池里扫，勾「全市场」扫全部。" />
    </div>
    <form class="rs__ask" @submit.prevent="translate">
      <input v-model="sentence" type="text" class="rs__input" placeholder="例如：量比大于 3、换手率 5% 到 15% 的首板" aria-label="选股条件" />
      <NtButton type="submit" size="sm" variant="primary" :loading="busy">转成规则</NtButton>
    </form>
    <p v-if="note" class="rs__note">{{ note }}</p>

    <template v-if="code || note">
      <p v-if="parsed" class="rs__text"><strong>{{ parsed.title || parsed.name }}</strong>：{{ exprText(parsed.filter) }}</p>
      <p v-else-if="code" class="rs__note">规则 JSON 格式不对（要有 version=1、name、filter）。</p>
      <textarea v-model="code" class="rs__code" rows="6" spellcheck="false" aria-label="规则 JSON" placeholder='{"version":1,"name":"dsl_x","filter":{...},"score":{"base":50}}' />
      <div class="rs__acts">
        <label class="rs__full"><input v-model="full" type="checkbox" /> 全市场</label>
        <NtButton size="sm" :loading="tryBusy" :disabled="!code.trim()" @click="runTry">试扫</NtButton>
      </div>
    </template>

    <p v-if="err" class="rs__err" role="alert">{{ err }}</p>

    <div v-if="result" class="rs__result">
      <p class="rs__sum">股池 {{ result.universe }} 只 · 命中 {{ result.matched }} 只<template v-if="result.matched > result.hits.length">（显示前 {{ result.hits.length }}）</template></p>
      <ul v-if="result.hits.length" class="rs__hits">
        <li v-for="h in result.hits" :key="h.symbol">
          <button type="button" class="rs__hit" @click="f10.openFor(h.symbol, 'quote')">
            <SymbolName :code="h.symbol" mode="inline" :clickable="false" />
            <span class="rs__score mono">{{ h.score.toFixed(0) }} 分</span>
            <span class="mono t3">{{ price(h.entry) }}</span>
          </button>
        </li>
      </ul>
      <p v-else class="rs__note">没有票满足这条规则。</p>
    </div>
  </div>
</template>

<style scoped>
.rs {
  display: grid;
  gap: 8px;
}

.rs__head {
  display: flex;
  align-items: center;
  gap: 8px;
}

.rs__t {
  font-weight: 600;
  color: var(--nt-ai);
}

.rs__ask {
  display: flex;
  gap: 8px;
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
  margin: 0;
  font-size: var(--nt-fs-body);
  line-height: 20px;
  color: var(--nt-text-1);
}

.rs__note,
.rs__sum {
  margin: 0;
  font-size: var(--nt-fs-caption);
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
  gap: 12px;
}

.rs__full {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.rs__hits {
  display: grid;
  gap: 2px;
  margin: 0;
  padding: 0;
  list-style: none;
}

.rs__hit {
  display: grid;
  grid-template-columns: minmax(0, 1fr) auto auto;
  gap: 12px;
  width: 100%;
  min-height: 28px;
  padding: 2px 4px;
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

.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}

.t3 {
  color: var(--nt-text-3);
}
</style>

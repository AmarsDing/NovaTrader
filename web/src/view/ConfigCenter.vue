<script lang="ts">
/**
 * palette「设置 <关键词>」直达挂点（§9.3，S2 批）：
 * nt:open-config 先于实例挂载派发（overlay 路线），模块作用域暂存 detail.category，
 * 实例 onMounted 消费；实例存活期（SettingsView 面板）由实例监听即时定位。
 * 事件合同与 workspace/function-index.ts 的 buildSettingsSpecs 同源。
 */
let pendingConfigCategory: string | null = null

function captureConfigCategory(event: Event): string | null {
  const category = (event as CustomEvent<{ category?: unknown }>).detail?.category
  return typeof category === 'string' && category ? category : null
}

window.addEventListener('nt:open-config', (event) => {
  pendingConfigCategory = captureConfigCategory(event)
})
</script>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import {
  changeConfigPassword,
  getConfigSchema,
  getConfigSecurity,
  getConfigSnapshot,
  saveConfig,
  previewConfig,
  rollbackConfig,
  testConfigValue,
  type ConfigPreview,
  type ConfigSchema,
  type ConfigSchemaCategory,
  type ConfigSchemaField,
  type ConfigSecurity,
  type ConfigSnapshot,
  type ConfigTestResult,
} from '@/api/config'
import NtSchemaForm, { type SchemaFormRow } from '@/display/NtSchemaForm.vue'
import NtSourceTable from '@/display/NtSourceTable.vue'
import { toOpsSourceRow } from '@/display/source-rows'
import NotifyTierPrefs from '@/panels/notify/NotifyTierPrefs.vue'
import ConfigRevisionPanel from './ConfigRevisionPanel.vue'
import { opsStatus, type OpsNode } from '@/api/ops'
import { useAuthStore } from '@/stores/auth'
import { useRiskStore } from '@/stores/risk'
import { useLayoutStore, type ViewLevel } from '@/stores/layout'
import { useSettingsStore, type ColorVisionName, type DensityName, type ThemeName } from '@/stores/settings'
import type { VisualQuality } from '@/theme/visual-quality'
import NtButton from '@/ui/NtButton.vue'
import NtBadge from '@/ui/NtBadge.vue'
import NtErrorGuide from '@/ui/NtErrorGuide.vue'
import NtHint from '@/ui/NtHint.vue'
import NtInput from '@/ui/NtInput.vue'
import NtSegmented from '@/ui/NtSegmented.vue'
import NtSwitch from '@/ui/NtSwitch.vue'
import { getHost, getHttpPort, getWsPort, setHost, setHttpPort, setWsPort } from '@/utils/endpoint'
import { messageOf } from '@/utils/format'
import { inTauri } from '@/utils/tauri'
import { restartLink } from '@/ws/hub'
import { coerceField, fieldId, fileItems, mergeBlob, readBlobField, type ConfigCategory, type ConfigField } from './config-catalog'
import { effectiveScopeOf } from './config-field-meta'

const props = defineProps<{ overlay?: boolean }>()
const emit = defineEmits<{ (e: 'close'): void }>()

const auth = useAuthStore()
const risk = useRiskStore()
const settings = useSettingsStore()
const layoutStore = useLayoutStore()
const viewLevelOptions: { value: ViewLevel; label: string }[] = [
  { value: 'simple', label: '简洁' },
  { value: 'pro', label: '专业' },
]

function setViewLevel(next: ViewLevel) {
  layoutStore.setViewLevel(next)
  window.dispatchEvent(new CustomEvent('nt:workspace-prefs-dirty'))
}
/** 当前是否启用曜石皮肤（index.html 的 <html data-skin>），外观说明随明暗主题动态切换 */
function isObsidianSkin(): boolean {
  return typeof document !== 'undefined' && document.documentElement.dataset.skin === 'obsidian'
}

const materialPreviewTitle = computed(() => {
  if (!isObsidianSkin()) {
    return settings.theme === 'light' ? '清透玻璃（亮色高对比）' : '深海霓虹玻璃'
  }
  return settings.theme === 'light'
    ? '曜石 · 晨曦精简（亮色高对比）'
    : '曜石 · 夜航墨蓝（暗色专业终端）'
})

const materialPreviewSub = computed(() => {
  if (!isObsidianSkin()) return '壳层透光 · 数据清晰 · 状态可辨'
  return settings.theme === 'light'
    ? '晨雾亮底 · 锐利边界 · 状态可辨'
    : '实底舱面 · 浮层玻璃 · 状态可辨'
})

const themeOptions: { value: ThemeName; label: string }[] = [
  { value: 'dark', label: '深色' },
  { value: 'light', label: '亮色' },
]
const densityOptions: { value: DensityName; label: string }[] = [
  { value: 'normal', label: '标准' },
  { value: 'compact', label: '紧凑' },
]
const colorVisionOptions: { value: ColorVisionName; label: string }[] = [
  { value: 'default', label: '红涨绿跌' },
  { value: 'safe', label: '色觉安全' },
]
const qualityOptions: { value: VisualQuality; label: string }[] = [
  { value: 'full', label: '完整' },
  { value: 'eco', label: '节能' },
  { value: 'reduced', label: '减少动态' },
]
const modes = ['L0', 'L1', 'L2', 'L3']
const modeHint: Record<string, string> = {
  L0: '只看',
  L1: '模拟',
  L2: '半自动实盘',
  L3: '按 L2 处理',
}

/** W7b：把后端 schema 字段映射为 catalog 既有的 ConfigField/ConfigCategory 形态（薄壳适配）。 */
function fieldFromSchema(field: ConfigSchemaField): ConfigField {
  return {
    key: field.key,
    label: field.label,
    hint: field.hint,
    kind: field.kind,
    fallback: field.fallback,
    store: field.store,
    section: field.section || undefined,
    jsonKey: field.jsonKey || undefined,
    options: field.options.length ? field.options : undefined,
    wide: field.wide || undefined,
    clearable: field.clearable || undefined,
  }
}
function categoryFromSchema(cat: ConfigSchemaCategory): ConfigCategory {
  return {
    id: cat.id,
    title: cat.title,
    note: cat.note,
    blobKey: cat.blobKey || undefined,
    fields: cat.fields.map(fieldFromSchema),
  }
}
function categoriesFromSchema(schema: ConfigSchema): ConfigCategory[] {
  return schema.categories.map(categoryFromSchema)
}

const schemaCategories = ref<ConfigCategory[] | null>(null)
const schemaError = ref('')
const schemaReady = computed(() => schemaCategories.value !== null)
const configCategories = computed<ConfigCategory[]>(() => schemaCategories.value ?? [])

const nav = computed(() => [
  { id: 'look', title: '外观' },
  { id: 'link', title: '连接与桌面' },
  ...configCategories.value.map((item) => ({ id: item.id, title: item.title })),
  { id: 'security', title: '运维只读' },
  { id: 'files', title: '启动项' },
])

const GROUP_MAP: Record<string, string> = {
  datasource: '数据与大模型', models: '数据与大模型', intel: '数据与大模型', kb: '数据与大模型',
  risk: '交易与风控', mode: '交易与风控', trade: '交易与风控', execution: '交易与风控', broker: '交易与风控',
  select: '选股与情绪', score: '选股与情绪', strategy: '选股与情绪', sentiment: '选股与情绪', sector: '选股与情绪', emotion: '选股与情绪',
  look: '外观与运维', link: '外观与运维', security: '外观与运维', files: '外观与运维',
}

const navGroups = computed(() => {
  const order = ['数据与大模型', '交易与风控', '选股与情绪', '外观与运维']
  const buckets = new Map<string, { id: string; title: string }[]>(order.map((g) => [g, []]))
  for (const item of nav.value) {
    const key = GROUP_MAP[item.id] ?? (item.id.includes('risk') || item.id.includes('trade')
      ? '交易与风控'
      : item.id.includes('ds') || item.id.includes('data') || item.id.includes('model') || item.id.includes('brain')
        ? '数据与大模型'
        : item.id.includes('look') || item.id.includes('link') || item.id.includes('sec') || item.id.includes('file') || item.id.includes('notify') || item.id.includes('auth')
          ? '外观与运维'
          : '选股与情绪')
    buckets.get(key)!.push(item)
  }
  return order.map((label) => ({ label, items: buckets.get(label) ?? [] })).filter((g) => g.items.length > 0)
})

/** 可在界面上当场验证的键（P3）：令牌/模型地址/来源白名单/指标令牌。 */
const TESTABLE_KEYS = new Set([
  'app.ds.tushare.token',
  'app.ds.tavily.token',
  'app.brain.large.url',
  'app.brain.small.url',
  'app.brain.large.key',
  'app.brain.small.key',
  'app.auth.allowed_origins',
  'app.auth.metrics_token',
])

const instanceId = Math.random().toString(36).slice(2)
const currentId = ref('look')
const stored = ref<Record<string, string>>({})
const draft = ref<Record<string, string>>({})
const baseline = ref<Record<string, string>>({})
const host = ref(getHost())
const httpPort = ref(String(getHttpPort()))
const wsPort = ref(String(getWsPort()))
const sources = ref<OpsNode[]>([])
/** W0-3b/FE-D1：链路段数据源清单归一行（状态点/状态词在 NtSourceTable 收口），本页只喂 opsStatus 数据。 */
const opsRows = computed(() => sources.value.map(toOpsSourceRow))
/** 当前登录账号在运维区里的口令来源/默认标记（与后端 security.users 同源）。 */
const currentUser = computed(() => {
  // 登录接口把 display_name 映射进了 auth.user.name（= 管理员），账号名要优先用 id 匹配。
  const keys = [auth.user?.id, auth.user?.name].filter(Boolean)
  return security.value?.users.find(u => keys.includes(u.name)) || null
})
const SOURCE_TEXT: Record<string, string> = { ui: '界面', env: '环境变量', file: '配置文件', none: '未配置' }
function sourceLabel(source?: string) { return SOURCE_TEXT[source || ''] || source || '未知' }
const auto = ref(false)
const desktop = ref(false)
const error = ref('')
const hint = ref('')
const saving = ref(false)
const ready = ref(false)
const configLoaded = ref(false)
const configSnapshot = ref<ConfigSnapshot | null>(null)
const impact = ref<ConfigPreview | null>(null)
const prepared = ref<Record<string, string>>({})
const rollbackTarget = ref<number | null>(null)
const clearSecrets = ref<string[]>([])
/** 访问与安全（P3/P5）：测试结果、运维只读快照、改密表单。 */
const testResults = ref<Record<string, ConfigTestResult>>({})
const security = ref<ConfigSecurity | null>(null)
const securityError = ref('')
const pwdCurrent = ref('')
const pwdNew = ref('')
const pwdConfirm = ref('')
const pwdBusy = ref(false)
let configGeneration = 0

const current = computed(() => configCategories.value.find((item) => item.id === currentId.value))
const dirty = computed(() => {
  const category = current.value
  if (!category) return false
  return category.fields.some((field) => clearSecrets.value.includes(field.key) || draft.value[fieldId(category.blobKey, field)] !== baseline.value[fieldId(category.blobKey, field)])
})

/** 密文三态（§9.1 章口径）：清除待保存=clearing；否则按服务端 secretSet。 */
function secretStateOf(field: ConfigField): 'unset' | 'set' | 'clearing' {
  if (clearSecrets.value.includes(field.key)) return 'clearing'
  return configSnapshot.value?.secretSet[field.key] ? 'set' : 'unset'
}

/** 字段卡回写草稿：bool 归一 'true'/'false' 字串（strategy_config 存字串），其余显式转串。 */
function onSchemaValue(id: string, value: unknown, field: { kind: ConfigField['kind'] }) {
  if (field.kind === 'bool') setDraft(id, value === true ? 'true' : 'false')
  else setDraft(id, value == null ? '' : String(value))
}

/** 当前分类 → NtSchemaForm rows（含生效范围与密文态，display 层不读 store）。 */
const schemaRows = computed<SchemaFormRow[]>(() => {
  const category = current.value
  if (!category) return []
  return category.fields.map((field) => {
    const id = fieldId(category.blobKey, field)
    return {
      id,
      field: {
        key: field.key,
        label: field.label,
        hint: field.hint || undefined,
        kind: field.kind,
        fallback: field.fallback,
        section: field.section,
        options: field.options,
        wide: field.wide,
        clearable: field.clearable,
      },
      value: draft.value[id] ?? '',
      secretState: field.kind === 'secret' ? secretStateOf(field) : undefined,
      secretTail: configSnapshot.value?.secretTail?.[field.key] || undefined,
      secretSource: configSnapshot.value?.secretSource?.[field.key] || undefined,
      effective: effectiveScopeOf(id),
      testable: TESTABLE_KEYS.has(field.key),
      testResult: testResults.value[field.key],
    }
  })
})

const colorVisionHint = computed(() =>
  settings.colorVision === 'safe'
    ? '色觉安全：涨跌与成败改为朱红/钴蓝暖冷对，红绿色盲下仍可分辨；A 股红涨绿跌约定以暖冷方式保留。'
    : '红涨绿跌：A 股惯例配色，正常视觉下区分度最佳。',
)

const visualQualityHint = computed(() => {
  const base =
    settings.visualQuality === 'eco'
      ? '节能：使用实体背板，关闭玻璃模糊、光晕与装饰运动。'
      : settings.visualQuality === 'reduced'
        ? '减少动态：保留玻璃和静态光轨，停止装饰运动。'
        : '完整：浮层玻璃、局部光效与真实事件反馈。'
  return `${base}${settings.systemReducedMotion ? ' 系统已要求减少动态，动态效果已关闭。' : ''} 数据更新、告警与交易规则保持运行；选择会自动保存。`
})

function pickField(category: ConfigCategory, field: ConfigField): string {
  if (field.kind === 'secret') return ''
  if (field.store === 'risk') return stored.value[field.key] ?? field.fallback
  if (category.blobKey && field.jsonKey) {
    return readBlobField(stored.value[category.blobKey] || '', field.jsonKey, field.fallback)
  }
  const raw = stored.value[field.key]
  return raw != null && raw !== '' ? raw : field.fallback
}

function fill(category?: ConfigCategory) {
  const list = category ? [category] : configCategories.value
  const next = { ...draft.value }
  const base = { ...baseline.value }
  for (const item of list) {
    for (const field of item.fields) {
      const id = fieldId(item.blobKey, field)
      const value = pickField(item, field)
      next[id] = value
      base[id] = value
    }
  }
  draft.value = next
  baseline.value = base
}

async function load() {
  const generation = ++configGeneration
  error.value = ''
  void risk.refresh()
  try {
    const next = await getConfigSnapshot()
    if (generation !== configGeneration) return
    configSnapshot.value = next
    stored.value = configSnapshot.value.values
    impact.value = null
    rollbackTarget.value = null
    clearSecrets.value = []
    configLoaded.value = true
  } catch (err) {
    if (generation !== configGeneration) return
    stored.value = {}
    configLoaded.value = false
    error.value = messageOf(err)
  }
  fill()
  ready.value = true
}

function select(id: string) {
  configGeneration++
  impact.value = null
  rollbackTarget.value = null
  currentId.value = id
  if (id === 'security') void loadSecurity()
  if (!configLoaded.value && !ready.value) void load()
  error.value = ''
  hint.value = ''
}

function setDraft(id: string, value: string) {
  configGeneration++
  impact.value = null
  rollbackTarget.value = null
  clearSecrets.value = clearSecrets.value.filter(key => key !== id)
  dropTest(id)
  draft.value = { ...draft.value, [id]: value }
}

function jumpToCategory(id: unknown) {
  if (typeof id !== 'string' || !id || !nav.value.some((item) => item.id === id)) return
  select(id)
}

/** 存活期直达：实例已挂载时（SettingsView 面板）消费事件并清模块暂存，防下次挂载误跳。 */
function onConfigJump(event: Event) {
  const category = captureConfigCategory(event)
  pendingConfigCategory = null
  if (category) jumpToCategory(category)
}

async function saveHost() {
  error.value = ''
  hint.value = ''
  try {
    host.value = setHost(host.value)
    httpPort.value = String(setHttpPort(httpPort.value))
    wsPort.value = String(setWsPort(wsPort.value))
    restartLink()
    hint.value = `已改为 admin ${host.value} 的 ${httpPort.value} / ${wsPort.value}`
  } catch (err) {
    error.value = messageOf(err)
  }
}

async function switchMode(mode: string) {
  error.value = ''
  hint.value = ''
  if (auth.isViewer()) {
    error.value = '当前是查看角色，不能改模式'
    return
  }
  try {
    await risk.switchMode({ mode, operator: auth.operatorName, reason: '配置页切换运行模式' })
    hint.value = '模式已提交'
  } catch (err) {
    error.value = messageOf(err)
  }
}

async function toggleAuto() {
  error.value = ''
  try {
    const mod = await import('@tauri-apps/plugin-autostart')
    if (auto.value) await mod.disable()
    else await mod.enable()
    auto.value = await mod.isEnabled()
  } catch (err) {
    error.value = messageOf(err)
  }
}

function payloadOf(field: ConfigField, raw: string): string {
  const text = raw.trim()
  if (field.kind === 'bool') return text === 'true' ? 'true' : 'false'
  if (field.kind === 'json') {
    if (!text) throw new Error('请填写 JSON')
    const parsed = JSON.parse(text) as unknown
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) throw new Error('系数要是 JSON 对象')
    return text
  }
  if (field.kind === 'select') {
    if (!field.options?.some((opt) => opt.value === text)) throw new Error('请从列表里选择')
    return text
  }
  if (field.kind === 'text' || field.kind === 'secret') {
    if (!text) throw new Error('请填写内容')
    return text
  }
  coerceField(field.kind, text)
  return text
}

async function refreshReceipts() {
  try { const next = await getConfigSnapshot(); if (configSnapshot.value?.revision !== next.revision) { hint.value = '保存版本已改变，请重新读取并核对草稿'; return }; configSnapshot.value = next } catch (err) { error.value = messageOf(err) }
}
function clearSecret(key: string) { configGeneration++; impact.value = null; rollbackTarget.value = null; clearSecrets.value = [...new Set([...clearSecrets.value, key])]; draft.value[key] = ''; dropTest(key) }

/** 测试连接（P3）：只验当前输入或已存值，结果不写库。 */
async function runTest(key: string, value: string) {
  if (auth.isViewer()) return
  error.value = ''
  try {
    const credential = key.endsWith('.url') ? String(draft.value[key.replace(/\.url$/, '.key')] ?? '').trim() : ''
    const result = await testConfigValue(key, value.trim() || undefined, credential || undefined)
    testResults.value = { ...testResults.value, [key]: result }
  } catch (err) {
    error.value = messageOf(err)
  }
}

function dropTest(key: string) {
  const next = { ...testResults.value }
  delete next[key]
  testResults.value = next
}

async function loadSecurity() {
  securityError.value = ''
  try {
    security.value = await getConfigSecurity()
  } catch (err) {
    securityError.value = messageOf(err)
  }
}

/** 改口令（P2）：校验当前口令，成功后旧令牌全部失效，本窗口换用新令牌。 */
async function submitPassword() {
  if (auth.isViewer() || pwdBusy.value) return
  error.value = ''
  hint.value = ''
  if (pwdNew.value !== pwdConfirm.value) { error.value = '两次输入的新口令不一致'; return }
  if (!configSnapshot.value) { error.value = '还没读到版本化配置，无法改口令'; return }
  pwdBusy.value = true
  try {
    const { snapshot, token } = await changeConfigPassword({
      baseRevision: configSnapshot.value.revision,
      currentPassword: pwdCurrent.value,
      newPassword: pwdNew.value,
    })
    configSnapshot.value = snapshot
    stored.value = snapshot.values
    if (token) await auth.replaceToken(token)
    pwdCurrent.value = ''
    pwdNew.value = ''
    pwdConfirm.value = ''
    hint.value = '口令已更新；该账号在其它设备上的登录已失效'
    void loadSecurity()
  } catch (err) {
    error.value = messageOf(err)
  } finally {
    pwdBusy.value = false
  }
}
function currentValues(): Record<string, string> {
  const category = current.value
  if (!category) return {}
  const values: Record<string, string> = {}
  const patch: Record<string, string | number> = {}
  for (const field of category.fields) {
    const id = fieldId(category.blobKey, field)
    if (clearSecrets.value.includes(field.key)) { values[field.key] = ''; continue }
    if (draft.value[id] === baseline.value[id]) continue
    if (category.blobKey) patch[field.jsonKey || field.key] = coerceField(field.kind, draft.value[id] || '')
    else if (field.clearable && !(draft.value[id] || '').trim()) values[field.key] = ''
    else values[field.key] = payloadOf(field, draft.value[id] || '')
  }
  if (category.blobKey && Object.keys(patch).length) values[category.blobKey] = mergeBlob(stored.value[category.blobKey] || '', patch)
  return values
}
async function previewRollback(target: number) {
  if (!configSnapshot.value || auth.isViewer()) return
  const generation = ++configGeneration
  try { error.value = ''; const next = await previewConfig({}, configSnapshot.value.revision, target); if (generation !== configGeneration) return; impact.value = next; rollbackTarget.value = target; prepared.value = {} } catch (err) { error.value = messageOf(err) }
}
function cancelPreview() {
  configGeneration++
  impact.value = null
  rollbackTarget.value = null
  prepared.value = {}
  error.value = ''
  hint.value = '已取消变更预览'
}
function discardDraft() {
  configGeneration++
  impact.value = null
  rollbackTarget.value = null
  prepared.value = {}
  clearSecrets.value = []
  testResults.value = {}
  error.value = ''
  if (current.value) fill(current.value)
  hint.value = '已放弃未保存草稿'
}
async function saveCurrent() {
  if (!current.value || saving.value || auth.isViewer()) return
  if (schemaError.value) { error.value = '配置项目录没取到，这次不能保存。请检查后台连接后重试'; return }
  if (!configLoaded.value || !configSnapshot.value) { error.value = '还没读到版本化配置，无法保存'; return }
  error.value = ''; hint.value = ''; saving.value = true
  const generation = configGeneration
  try {
    if (!impact.value) {
      prepared.value = currentValues()
      if (!Object.keys(prepared.value).length) { hint.value = '这一类没有改动'; return }
      const next = await previewConfig(prepared.value, configSnapshot.value.revision)
      // FE-N5：会使在途计划失效的改动统一拦下（对齐 datasource-center 既有做法）
      if (next.invalidatesPlans) { error.value = '该改动会使在途计划失效，已拦下（先处理计划再改）'; return }
      if (generation === configGeneration) impact.value = next
      return
    }
    const saved = rollbackTarget.value == null ? await saveConfig(prepared.value, impact.value.baseRevision) : await rollbackConfig(impact.value.baseRevision, rollbackTarget.value)
    if (generation !== configGeneration) { hint.value = `版本 #${saved.revision} 已保存，当前新草稿已保留，请重新读取核对`; return }
    configSnapshot.value = saved; stored.value = saved.values; impact.value = null; rollbackTarget.value = null; clearSecrets.value = []
    testResults.value = {}
    fill()
    hint.value = saved.sourceReload?.message || `已保存版本 #${saved.revision}，请查看目标服务加载回执`
    window.dispatchEvent(new CustomEvent('nt:config-saved', { detail: instanceId }))
    void risk.refresh()
    void loadSecurity()
  } catch (err) { error.value = err instanceof SyntaxError ? 'JSON 格式不对' : messageOf(err) }
  finally { saving.value = false }
}

function onSaved(event: Event) {
  if ((event as CustomEvent<string>).detail === instanceId) return
  if (dirty.value) { hint.value = '另一窗口修改了配置；草稿已保留，保存时会校验版本'; return }
  void load()
}

onMounted(async () => {
  window.addEventListener('nt:config-saved', onSaved)
  window.addEventListener('nt:open-config', onConfigJump)
  desktop.value = inTauri()
  // W7b：先把 schema 拉上来再决定渲染面。schema 不可达时表单整组缺位（R-UI-38）——
  // 不静默回退到旧硬编码目录（漂移口径会误导用户去保存不存在的字段）。
  // 深链跳转必须等 schema 入 nav 之后，否则 jumpToCategory 找不到分类。
  try {
    const schema = await getConfigSchema()
    schemaCategories.value = categoriesFromSchema(schema)
    schemaError.value = ''
  } catch (err) {
    schemaCategories.value = []
    schemaError.value = messageOf(err) || '配置 schema 不可达'
  }
  if (pendingConfigCategory) {
    const category = pendingConfigCategory
    pendingConfigCategory = null
    jumpToCategory(category)
  }
  void load()
  void loadSecurity()
  try {
    const data = await opsStatus()
    sources.value = data.sources
  } catch {
    sources.value = []
  }
  if (!desktop.value) return
  try {
    const { isEnabled } = await import('@tauri-apps/plugin-autostart')
    auto.value = await isEnabled()
  } catch {
    auto.value = false
  }
})

onBeforeUnmount(() => {
  window.removeEventListener('nt:config-saved', onSaved)
  window.removeEventListener('nt:open-config', onConfigJump)
})
</script>

<template>
  <div class="cfg" :class="{ overlay }">
    <header class="cfg__head">
      <div class="cfg__head-left">
        <h1 class="nt-title">配置</h1>
        <NtHint text="按分类修改运行参数。保存成功表示配置已存储，各服务是否加载仍需核验。外观和连接保存在这台电脑。" />
      </div>
      <NtButton v-if="props.overlay" size="sm" @click="emit('close')">关闭</NtButton>
    </header>

    <div class="cfg__body">
      <nav class="cfg__nav" aria-label="配置分类">
        <div v-for="group in navGroups" :key="group.label" class="cfg__group">
          <span class="cfg__group-title">{{ group.label }}</span>
          <button
            v-for="item in group.items"
            :key="item.id"
            type="button"
            :class="{ on: currentId === item.id }"
            @click="select(item.id)"
          >
            {{ item.title }}
          </button>
        </div>
      </nav>

      <div class="cfg__main">
        <p v-if="schemaError" class="cfg-schema-error" role="alert" data-testid="schema-error">
          配置项目录没取到，为避免存错，暂时不能保存。{{ schemaError }}
        </p>

        <section v-if="currentId === 'look'" class="block">
          <div class="sec-head">
            <h2 class="sec-head__title">外观偏好</h2>
            <NtHint text="改完立即作用在这个窗口并自动保存。数据更新、告警与交易规则始终保持运行。" />
            <NtBadge v-if="settings.systemReducedMotion" tone="warn">系统减少动态已生效</NtBadge>
          </div>
          <div class="look-grid">
            <div class="pref-card">
              <div class="pref-card__head"><span>主题</span></div>
              <NtSegmented
                :model-value="settings.theme"
                :options="themeOptions"
                @update:model-value="settings.setTheme($event as ThemeName)"
              />
            </div>
            <div class="pref-card">
              <div class="pref-card__head"><span>密度</span></div>
              <NtSegmented
                :model-value="settings.density"
                :options="densityOptions"
                @update:model-value="settings.setDensity($event as DensityName)"
              />
            </div>
            <div class="pref-card">
              <div class="pref-card__head">
                <span>色觉</span>
                <NtHint :text="colorVisionHint" />
              </div>
              <NtSegmented
                :model-value="settings.colorVision"
                :options="colorVisionOptions"
                @update:model-value="settings.setColorVision($event as ColorVisionName)"
              />
            </div>
            <div class="pref-card">
              <div class="pref-card__head">
                <span>显示质量</span>
                <NtHint :text="visualQualityHint" />
              </div>
              <NtSegmented
                :model-value="settings.visualQuality"
                :options="qualityOptions"
                @update:model-value="settings.setVisualQuality($event as VisualQuality)"
              />
            </div>
            <div class="pref-card">
              <div class="pref-card__head"><span>预警声</span></div>
              <NtSwitch
                :model-value="settings.sound"
                :label="settings.sound ? '极端预警时循环响铃' : '已静音'"
                @update:model-value="settings.setSound($event)"
              />
            </div>
            <div class="pref-card">
              <div class="pref-card__head">
                <span>视图</span>
                <NtHint text="简洁视图只放今天该看什么、持仓、信号与理由、风险；专业视图是完整的五航道与 27 面板。随时可换，不影响交易与风控。" />
              </div>
              <NtSegmented
                :model-value="layoutStore.viewLevel"
                :options="viewLevelOptions"
                @update:model-value="setViewLevel($event as ViewLevel)"
              />
            </div>
            <div class="pref-card">
              <div class="pref-card__head">
                <span>术语小提示</span>
                <NtHint text="带虚下划线的词可以悬停看大白话解释。熟悉后可以关掉；F1 里始终能查到全部术语。" />
              </div>
              <NtSwitch
                :model-value="settings.termTips"
                :label="settings.termTips ? '悬停时解释术语' : '已关闭'"
                @update:model-value="settings.setTermTips($event)"
              />
            </div>
            <div class="material-preview" aria-hidden="true">
              <span class="material-preview__rail"></span>
              <div><b>{{ materialPreviewTitle }}</b><small>{{ materialPreviewSub }}</small></div>
            </div>
          </div>
        </section>

        <section v-else-if="currentId === 'link'" class="block">
          <div class="sec-head">
            <h2 class="sec-head__title">连接与桌面</h2>
            <NtHint text="填 admin 主机与端口。默认 HTTP 2001、WebSocket 2003；共享机部署可改。关闭窗口会缩进托盘。" />
          </div>
          <form class="nt-form link-form" @submit.prevent="saveHost">
            <label class="grow"><span>admin 主机</span><NtInput v-model="host" mono /></label>
            <label><span>HTTP</span><NtInput v-model="httpPort" mono /></label>
            <label><span>WS</span><NtInput v-model="wsPort" mono /></label>
            <NtButton variant="primary" @click="saveHost">保存</NtButton>
          </form>
          <div class="link-desktop">
            <NtButton v-if="desktop" size="sm" variant="ghost" @click="toggleAuto">开机自启：{{ auto ? '已开' : '已关' }}</NtButton>
            <NtBadge v-else tone="neutral">浏览器模式（桌面自启与系统凭据仅桌面壳可用）</NtBadge>
          </div>
          <NtSourceTable variant="ops" :ops="opsRows" empty="数据源清单未返回。健康状态在数据源面板。" />
        </section>

        <section v-else-if="currentId === 'mode'" class="block">
          <div class="sec-head">
            <h2 class="sec-head__title">运行模式</h2>
            <NtBadge tone="accent" dot>当前 {{ risk.mode || '—' }}</NtBadge>
            <NtHint text="切到 L2 / L3 需要实盘准入已经打开。" />
          </div>
          <div class="modes">
            <NtButton
              v-for="mode in modes"
              :key="mode"
              :variant="risk.mode === mode ? 'primary' : 'ghost'"
              :disabled="auth.isViewer()"
              @click="switchMode(mode)"
            >
              {{ mode }} {{ modeHint[mode] }}
            </NtButton>
            <NtButton :disabled="saving" @click="load">重新读取配置</NtButton>
          </div>
        </section>

        <section v-else-if="currentId === 'security'" class="block">
          <div class="sec-head">
            <h2 class="sec-head__title">运维只读</h2>
            <NtHint text="只读观察区：启动密钥、加密密钥指纹、配置来源与 ntmcp 状态。这里不提供编辑。" />
            <NtBadge v-if="security?.effectiveOrder.length" tone="neutral">
              优先级：{{ security.effectiveOrder.map(sourceLabel).join(' → ') }}
            </NtBadge>
          </div>
          <p v-if="securityError" class="cfg-schema-error" role="alert">{{ securityError }}</p>
          <div v-if="security" class="ops-grid">
            <article class="ops-card">
              <header>
                <strong>令牌签名密钥 NT_AUTH_KEY</strong>
                <NtBadge :tone="security.authKey.ok ? 'success' : 'danger'">{{ security.authKey.ok ? '可用' : '不达标' }}</NtBadge>
                <NtHint v-if="security.authKey.hint" :text="security.authKey.hint" />
              </header>
              <p>来源：{{ sourceLabel(security.authKey.source) }} · 长度 {{ security.authKey.length }} · 不可在界面修改</p>
            </article>
            <article class="ops-card">
              <header>
                <strong>配置加密密钥</strong>
                <NtBadge :tone="security.configKey.ok ? 'success' : 'danger'">{{ security.configKey.ok ? '可用' : '不可用' }}</NtBadge>
                <NtHint v-if="security.configKey.hint" :text="security.configKey.hint" />
              </header>
              <p>指纹：<code>{{ security.configKey.fingerprint || '—' }}</code>（来源：{{ sourceLabel(security.configKey.source) }}）</p>
              <p v-if="security.configKey.error" class="access-card__warn">{{ security.configKey.error }}</p>
              <p>明文密钥数：{{ security.configKey.plaintextSecrets }} · 解密失败：{{ security.configKey.decryptFailures }}</p>
            </article>
            <article class="ops-card">
              <header><strong>账号来源</strong></header>
              <ul class="ops-list">
                <li v-for="u in security.users" :key="u.name">
                  <span>{{ u.name }}（{{ u.role }}）</span>
                  <span>口令来源：{{ sourceLabel(u.passwordSource) }} · 版本 {{ u.pwdEpoch }}<template v-if="u.passwordDefault"> · <b>仍为默认</b></template></span>
                </li>
              </ul>
            </article>
            <article class="ops-card">
              <header>
                <strong>指标抓取令牌</strong>
                <NtBadge :tone="security.metricsToken.set ? 'success' : 'neutral'">{{ security.metricsToken.set ? '已配置' : '未配置' }}</NtBadge>
                <NtHint text="留空时回落到 NT_METRICS_TOKEN。" />
              </header>
              <p>来源：{{ sourceLabel(security.metricsToken.source) }}</p>
            </article>
            <article class="ops-card">
              <header>
                <strong>允许来源</strong>
                <NtBadge tone="neutral">来源：{{ sourceLabel(security.allowedOrigins.source) }}</NtBadge>
                <NtHint text="白名单为空时只放行同源与回环地址。" />
              </header>
              <p v-if="!security.allowedOrigins.values.length">仅同源与回环地址</p>
              <ul v-else class="ops-list">
                <li v-for="origin in security.allowedOrigins.values" :key="origin">{{ origin }}</li>
              </ul>
            </article>
            <article class="ops-card">
              <header>
                <strong>nt-mcp</strong>
                <NtBadge :tone="security.ntmcp.enabled ? 'accent' : 'neutral'">{{ security.ntmcp.enabled ? '已启用' : '未启用' }}</NtBadge>
                <NtBadge tone="warn">需重建容器</NtBadge>
                <NtHint text="本期不在界面编辑，避免半生效。" />
              </header>
              <p>静态令牌：{{ security.ntmcp.tokenConfigured ? '已配置' : '未配置' }}</p>
            </article>
          </div>
          <p v-else-if="!securityError" class="nt-empty">正在读取运维状态。</p>
        </section>

        <section v-else-if="current" class="block">
          <div class="sec-head">
            <h2 class="sec-head__title">{{ current.title }}</h2>
            <NtHint v-if="current.note" :text="current.note" />
          </div>
          <NtSchemaForm
            v-if="ready"
            :rows="schemaRows"
            :layout="current.id === 'datasource' ? 'cards' : 'grid'"
            :disabled="auth.isViewer() || !!schemaError"
            :schema-error="schemaError"
            @update:value="onSchemaValue"
            @clear="clearSecret"
            @test="runTest"
          />
          <p v-else class="nt-empty">正在读取当前值。</p>
          <!-- 提醒分级即改即存，走通知服务自己的接口，不进配置版本。 -->
          <NotifyTierPrefs v-if="current.id === 'notify'" />
          <!-- 访问与安全：口令是独立写口（需当前口令），不混在普通字段里。 -->
          <article v-if="current.id === 'access'" class="access-card">
            <header class="access-card__head">
              <strong>登录口令</strong>
              <NtBadge tone="neutral">来源：{{ sourceLabel(currentUser?.passwordSource) }}</NtBadge>
              <NtHint
                :text="
                  currentUser?.passwordSource === 'env'
                    ? '改完本账号在所有设备上的旧登录立即失效，本窗口会自动换用新令牌。当前口令由环境变量注入（admin 是 NT_ADMIN_PASSWORD），本页修改会立即生效并写入配置版本。'
                    : '改完本账号在所有设备上的旧登录立即失效；本窗口会自动换用新令牌。'
                "
              />
            </header>
            <p v-if="currentUser?.passwordDefault" class="access-card__warn">当前仍在用内置默认口令，建议立即修改。</p>
            <div class="access-card__grid">
              <label><span>当前口令</span><NtInput v-model="pwdCurrent" type="password" autocomplete="current-password" /></label>
              <label><span>新口令（至少 8 位）</span><NtInput v-model="pwdNew" type="password" autocomplete="new-password" /></label>
              <label><span>确认新口令</span><NtInput v-model="pwdConfirm" type="password" autocomplete="new-password" /></label>
            </div>
            <div class="access-card__actions">
              <NtButton variant="primary" :disabled="auth.isViewer() || pwdBusy || !pwdCurrent || !pwdNew" @click="submitPassword">修改口令</NtButton>
            </div>
          </article>
          <template v-if="!schemaError">
            <ConfigRevisionPanel
              :snapshot="configSnapshot"
              :preview="impact"
              :dirty="dirty"
              @refresh="refreshReceipts"
              @rollback="previewRollback"
              @cancel-preview="cancelPreview"
              @discard-draft="discardDraft"
            />
            <div class="savebar">
              <NtButton variant="primary" :disabled="auth.isViewer() || saving || (!dirty && !impact)" @click="saveCurrent">
                {{ impact ? (rollbackTarget == null ? '确认保存新版本' : '确认回滚为新版本') : '预览本类变更' }}
              </NtButton>
              <NtButton :disabled="saving" @click="load">重新读取配置</NtButton>
            </div>
          </template>
        </section>
        <section v-else-if="!schemaReady" class="block">
          <p class="nt-empty">正在读取字段目录。</p>
        </section>

        <section v-else class="block">
          <div class="sec-head">
            <h2 class="sec-head__title">启动项（需重启生效）</h2>
            <NtHint text="下面这些仍由服务在启动时从 backend/configs/config.yaml 读取，改完需要重启对应服务。数据接口、模型、智能体和通知在左边的分类里。" />
            <NtBadge tone="warn">重启后生效</NtBadge>
          </div>
          <ul class="files">
            <li v-for="item in fileItems" :key="item.name">
              <strong>{{ item.name }}</strong>
              <span>{{ item.where }}</span>
            </li>
          </ul>
        </section>

        <NtErrorGuide :error="error" />
        <p v-if="hint" class="cfg-feedback" role="status">{{ hint }}</p>
      </div>
    </div>
  </div>
</template>

<style scoped>
.cfg {
  display: flex;
  flex-direction: column;
  gap: 12px;
  min-height: 0;
  height: 100%;
}

.cfg.overlay {
  width: min(1080px, 100%);
  height: min(860px, calc(100vh - 48px));
  padding: 16px 20px;
  background: var(--nt-overlay-bg); /* 浮层统一配方，见 theme/skin-obsidian.css */
  -webkit-backdrop-filter: var(--nt-overlay-filter);
  backdrop-filter: var(--nt-overlay-filter);
  border: 1px solid var(--nt-overlay-border);
  border-radius: var(--nt-radius-l);
  box-shadow: var(--nt-edge-light), var(--nt-shadow-depth);
}

.cfg__head {
  display: flex;
  justify-content: space-between;
  gap: 12px;
  align-items: center;
}

.cfg__head-left {
  display: flex;
  align-items: center;
  gap: 8px;
}

.sec-head {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px;
}

.sec-head__title {
  margin: 0;
  font-size: var(--nt-fs-panel);
  font-weight: 600;
  color: var(--nt-text-1);
}

.cfg-feedback {
  margin: 8px 0 0;
  padding: 6px 10px;
  border: 1px solid var(--nt-border-1);
  border-left: 2px solid var(--nt-accent);
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-1);
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-1);
}

.cfg-schema-error {
  margin: 0;
  padding: 12px 12px;
  color: var(--nt-warn);
  background: color-mix(in srgb, var(--nt-warn) 12%, transparent);
  border: 1px solid color-mix(in srgb, var(--nt-warn) 35%, transparent);
  border-radius: var(--nt-radius-s);
  font-size: var(--nt-fs-caption);
}

.cfg__body {
  display: grid;
  grid-template-columns: 168px minmax(0, 1fr);
  gap: 16px;
  min-height: 0;
  flex: 1;
}

.cfg__nav {
  display: flex;
  flex-direction: column;
  gap: 8px;
  align-self: start;
  position: sticky;
  top: 0;
  max-height: 100%;
  overflow-y: auto;
}

.cfg__group {
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.cfg__group-title {
  padding: 4px 12px;
  font-size: var(--nt-fs-micro);
  font-weight: 600;
  color: var(--nt-text-3);
}

.cfg__nav button {
  height: 32px;
  padding: 0 12px;
  text-align: left;
  color: var(--nt-text-2);
  background: transparent;
  border: none;
  border-radius: var(--nt-radius-s);
  font-size: var(--nt-fs-body);
}

.cfg__nav button.on,
.cfg__nav button:hover {
  color: var(--nt-text-1);
  background: var(--nt-accent-soft);
}

.cfg__nav button.on {
  box-shadow: inset 2px 0 var(--nt-accent), var(--nt-glow-soft);
}

.cfg__main {
  min-width: 0;
  overflow: auto;
  padding-right: 4px;
}

.block {
  display: flex;
  flex-direction: column;
  gap: 12px;
}

.look-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 12px;
}

.pref-card {
  display: flex;
  flex-direction: column;
  justify-content: space-between;
  gap: 8px;
  padding: 12px;
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-m);
  background: var(--nt-bg-1);
  min-width: 0;
}

.pref-card__head {
  display: flex;
  align-items: center;
  gap: 6px;
  color: var(--nt-text-2);
  font-size: var(--nt-fs-caption);
  font-weight: 500;
}

.material-preview {
  display: flex;
  align-items: center;
  gap: 12px;
  padding: 12px 16px;
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-m);
  background: var(--nt-bg-1);
}

.material-preview__rail {
  width: 3px;
  height: 32px;
  background: var(--nt-accent);
}

.material-preview b,
.material-preview small {
  display: block;
  font-size: var(--nt-fs-caption);
  font-weight: 500;
}

.material-preview small {
  margin-top: 4px;
  color: var(--nt-text-2);
  font-weight: 400;
}

.link-desktop {
  display: flex;
  align-items: center;
  gap: 8px;
}

.modes {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
}

.savebar {
  display: flex;
  align-items: center;
  gap: 12px;
}

.files {
  list-style: none;
  margin: 0;
  padding: 0;
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 12px;
}

.files li {
  display: flex;
  flex-direction: column;
  gap: 4px;
  padding: 12px;
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-m);
  background: var(--nt-bg-1);
}

.files strong {
  font-size: var(--nt-fs-body);
  font-weight: 600;
  color: var(--nt-text-1);
}

.files span {
  color: var(--nt-text-2);
  font-size: var(--nt-fs-caption);
}

.ops-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 12px;
}

.access-card,
.ops-card {
  padding: 12px 16px;
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-m);
  background: var(--nt-bg-1);
  min-width: 0;
}

.access-card {
  margin-top: 4px;
}

.access-card__head,
.ops-card header {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px;
  margin-bottom: 8px;
  color: var(--nt-text-1);
}

.access-card__grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(180px, 1fr));
  gap: 12px;
}

.access-card__grid label {
  display: flex;
  flex-direction: column;
  gap: 4px;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-2);
}

.access-card__actions {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 12px;
  margin-top: 12px;
}

.access-card__warn {
  margin: 8px 0;
  color: var(--nt-warn);
  font-size: var(--nt-fs-caption);
}

.ops-card p {
  margin: 4px 0;
  color: var(--nt-text-2);
  font-size: var(--nt-fs-body);
  line-height: 1.6;
}

.ops-card code {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
  color: var(--nt-text-1);
}

.ops-list {
  list-style: none;
  margin: 0;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.ops-list li {
  display: flex;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 8px;
  font-size: var(--nt-fs-body);
  color: var(--nt-text-2);
}

@media (max-width: 720px) {
  .cfg__body {
    grid-template-columns: 1fr;
  }

  .cfg__nav {
    flex-direction: row;
    flex-wrap: wrap;
    position: static;
  }

  .look-grid,
  .ops-grid,
  .files {
    grid-template-columns: 1fr;
  }
}
</style>

/**
 * golden 体检：同一主题×密度下，两个用例的基线不可能逐字节相同。
 * 首批 92 张基线里 88 张其实都是「设计令牌」一页（用例参数没生效就截了图），
 * 比对门禁从入库起就没绿过，看上去却像是渲染环境差异。入库前和比对前各查一次。
 */
import { createHash } from 'node:crypto'
import { readdirSync, readFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'

const dir = process.argv[2] ?? join(dirname(fileURLToPath(import.meta.url)), '..', 'graphics', 'golden')
const cases = [...readFileSync(join(dirname(fileURLToPath(import.meta.url)), '..', 'src', 'dev', 'graphics-cases.ts'), 'utf8')
  .matchAll(/\bid:\s*['"]([a-z0-9-]+)['"]/g)].map(m => m[1])
if (!cases.length || new Set(cases).size !== cases.length) throw new Error('图形登记表为空或编号重复')
const expected = new Set(cases.flatMap(id => ['dark', 'light'].flatMap(theme => ['compact', 'normal'].map(density => [id, theme, density].join('-') + '.png'))))
const groups = new Map()
let total = 0
for (const file of readdirSync(dir).filter((f) => f.endsWith('.png')).sort()) {
  const m = /^(.+)-(dark|light)-(normal|compact)\.png$/.exec(file)
  if (!m) {
    console.error(`文件名不符合 <用例>-<主题>-<密度>.png：${file}`)
    process.exitCode = 1
    continue
  }
  if (!expected.delete(file)) {
    console.error('未登记的图形基线', file)
    process.exitCode = 1
  }
  total++
  const key = `${m[2]}/${m[3]} ${createHash('sha256').update(readFileSync(join(dir, file))).digest('hex').slice(0, 12)}`
  groups.set(key, [...(groups.get(key) ?? []), m[1]])
}
for (const [key, cases] of groups) {
  if (cases.length < 2) continue
  console.error(`基线作废：${key} 被 ${cases.length} 个用例共用 → ${cases.join('、')}`)
  process.exitCode = 1
}
if (expected.size) {
  console.error('缺少图形基线', [...expected].join('、'))
  process.exitCode = 1
}
if (total === 0) {
  console.error('没有任何 golden')
  process.exitCode = 1
}
if (process.exitCode) console.error('\n请手动运行 graphics-update 工作流重刷 golden，核对后提交 web/graphics/golden/。')
else console.log(`golden 体检通过：${total} 张`)

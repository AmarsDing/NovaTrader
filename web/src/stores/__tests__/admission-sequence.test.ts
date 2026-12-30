import {vi,describe,it,expect} from 'vitest'
import {createPinia,setActivePinia} from 'pinia'
import {useAdmissionStore} from '@/stores/admission'
import {getAdmission,type AdmissionEnvelope} from '@/api/admission'
vi.mock('@/api/admission',()=>({getAdmission:vi.fn()}))
const env=(liveEnabled:boolean)=>({liveEnabled,brokerConnected:true,report:{}} as AdmissionEnvelope)
describe('audit store reconciliation',()=>{
 it('must keep newer revocation when older poll resolves',async()=>{
 setActivePinia(createPinia())
 const a=useAdmissionStore()
 let finish!:(value:AdmissionEnvelope)=>void
 vi.mocked(getAdmission).mockReturnValueOnce(new Promise(resolve=>{finish=resolve}))
 const pending=a.refresh()
 a.applyEnvelope(env(false))
 finish(env(true))
 await pending
 expect(a.liveEnabled).toBe(false)
 })
 it('must fail closed on read failure',async()=>{
 setActivePinia(createPinia())
 const a=useAdmissionStore()
 a.applyEnvelope(env(true)); vi.mocked(getAdmission).mockRejectedValueOnce(new Error('test outage'))
 await a.refresh()
 expect(a.liveEnabled).toBe(false); expect(a.brokerConnected).toBe(false);expect(a.checkedAt).toBe(0)
 })
})

it('回执不明确时独立回读，旧请求失败也不能覆盖新状态', async () => {
  setActivePinia(createPinia())
  const a = useAdmissionStore()
  let fail!: (err: Error) => void
  vi.mocked(getAdmission).mockReturnValueOnce(new Promise((_, reject) => { fail = reject }))
  const pending = a.refresh()
  vi.mocked(getAdmission).mockRejectedValueOnce(new Error('read unavailable'))
  expect(await a.recheckMutation()).toBe(false)
  expect(a.uncertain).toBe(true)
  expect(a.liveEnabled).toBe(false)
  vi.mocked(getAdmission).mockResolvedValueOnce(env(true))
  expect(await a.refresh()).toBe(true)
  fail(new Error('stale'))
  await pending
  expect(a.liveEnabled).toBe(true)
  expect(a.uncertain).toBe(false)
  expect(a.checkedAt).toBeGreaterThan(0)
})

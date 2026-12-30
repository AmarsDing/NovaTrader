import { loadPanelPrefs, savePanelPrefs } from '@/utils/panel-prefs'

export const evolutionPrefsKey = 'nt.prefs.evolution.v1'
export const evolutionPrefsAllow = { tab: ['shadow', 'arena', 'intro', 'proposal', 'admission'], strategy: '*' } as const

/** 从复盘打开指定页签，保留现有策略筛选。 */
export function selectEvolutionTab(tab: 'shadow' | 'proposal') {
  const prefs = loadPanelPrefs(evolutionPrefsKey, evolutionPrefsAllow)
  savePanelPrefs(evolutionPrefsKey, evolutionPrefsAllow, { ...prefs, tab })
}

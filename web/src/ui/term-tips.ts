/**
 * 术语小提示总开关。ui / display 层不许引 store，所以开关放在这个叶子模块里，
 * 由 stores/settings 在加载与修改时写入；关掉后 NtTerm 退回普通文字。
 */
import { ref } from 'vue'

export const termTipsEnabled = ref(true)

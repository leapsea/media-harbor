<script setup lang="ts">
import { t, locale } from '../i18n'
import { computed, onMounted, onUnmounted, ref, toRaw, watch } from 'vue'
import { api, useMediaStore } from '../stores/media'
import type { Settings } from '../types'
import YouTubeOptions from './YouTubeOptions.vue'
import UISettingsOptions from './UISettingsOptions.vue'
import StorageManagement from './StorageManagement.vue'
import ToggleSwitch from 'primevue/toggleswitch'
import PlatformScheduling from './PlatformScheduling.vue'
import { formatDate } from '../utils/formatDate'
import { useHashNavigation } from '../composables/useHashNavigation'
import { platformLabel, platforms } from '../utils/platform'
/**
 * 系统设置以本地表单副本编辑，后台轮询不会覆盖尚未保存的输入。
 */
const props = defineProps<{ settings: Settings | null }>()
const store = useMediaStore()
const form = ref<Settings | null>(null)
const debugEnabled = ref(false)
const debugLimit = ref('10')
/** 导航先挂载，真实配置返回后只初始化一次，轮询不覆盖未保存输入。 */
watch(() => props.settings, settings => {
 if (!settings || form.value) return
 form.value = structuredClone(toRaw(settings))
 form.value.ui.language = locale.value
 if (store.directories.length && !store.archiveMounted) form.value.auto_archive = false
 debugEnabled.value = settings.debug.test_item_limit > 0
 debugLimit.value = String(settings.debug.test_item_limit || 10)
}, { immediate: true })
/** 未知目录状态不当作卸载；首次读取保留后端默认，后续挂载变化才调整。 */
let directoriesKnown = store.directories.length > 0
watch(() => [store.archiveMounted, store.directories.length] as const, ([mounted, count], [previous]) => {
 if (!count || !form.value) return
 if (!mounted) form.value.auto_archive = false
 else if (directoriesKnown && previous === false) form.value.auto_archive = true
 directoriesKnown = true
})
/** 过滤键入及粘贴中的非数字字符，避免科学计数法、小数或负数。 */
function setDebugLimit(event: Event) {
 const input = event.target as HTMLInputElement
 input.value = input.value.replace(/[^0-9]/g, '')
 debugLimit.value = input.value
}
/** 总开关关闭时保存不限；其他分类保存也使用同一份调试配置。 */
async function saveSettings() {
 if (!form.value) return
 const limit = Number(debugLimit.value)
 // 切换分类后也校验编辑值，避免空值或超出整数精度的值被保存为关闭状态。
 if (debugEnabled.value && (!Number.isSafeInteger(limit) || limit < 1)) {
  store.reportError(new Error(t('测试条目限制必须为正整数')))
  return
 }
 await store.mutate(() => api('/settings', 'PUT', {
  ...form.value, debug: { test_item_limit: debugEnabled.value ? limit : 0 },
 }))
}
/** 分类切换只控制展示，本地表单副本持续保留编辑内容。 */
const { category } = useHashNavigation()
const categories = [
 { id: 'display', label: '界面' }, { id: 'files', label: '文件与归档' },
 { id: 'youtube', label: '下载选项' }, { id: 'scheduling', label: '并发调度' },
 { id: 'cookies', label: 'Cookie' }, { id: 'engines', label: '引擎' },
 { id: 'storage', label: '存储' }, { id: 'debug', label: '调试' },
] as const
const galleryConfig = ref('{}')
const cookies = computed(() => store.cookieStatuses)
/** 状态文案明确区分保存成功与认证可用；YouTube保留匿名使用。 */
const cookieStateLabel = (p:string) => !cookiesReady.value[p] ? t('加载中') : t(({missing:'未配置',unverified:'未验证',valid:'可用',disabled:'已停用'} as Record<string,string>)[cookies.value[p].state] || '未配置')
async function loadCookieStatus(platform:string) { await store.loadCookieStatus(platform) }

const cookiePlatform = ref<string | null>(null)
const cookieText = ref('')
/** 抖音签名会哈希 UA，Cookie 必须与导出它的浏览器 UA 一起保存。 */
const cookieUserAgent = ref('')
/* 历史资产：function useBrowserUserAgent() { cookieUserAgent.value = navigator.userAgent } */
const cookieLoading = ref(false)
const cookieLoaded = ref(false)
const cookiesReady = computed(() => store.cookieReady)
const galleryReady = ref(false)
const versionsLoading = ref(false)
let cookieRequestId = 0
const versions = ref<Record<string, string>>({})
/**
 * 引擎版本按需读取，避免 Dashboard 轮询反复创建进程。
 */
async function loadVersions() {
 versionsLoading.value = true
 try {
  const result = await api<{ versions: Record<string, string> }>('/engines')
  versions.value = result.versions
 } finally { versionsLoading.value = false }
}
type EngineStatus = { current: string; latest?: string; update: boolean; error?: string }
const engineStatus = ref<Record<string, EngineStatus>>({})
/** 最新版本来自 PyPI，只在用户点击时查询。 */
async function checkEngineUpdates() {
 const result = await api<{ engines: Record<string, EngineStatus> }>('/engines/status')
 engineStatus.value = result.engines
 await loadVersions()
}
/** 新版本只影响之后启动的下载进程，运行中的任务不中断。 */
async function updateEngine(name: string) {
 await api(`/engines/${name}/update`, 'POST')
 await checkEngineUpdates()
}
/** 分类附属数据分别读取，一个慢接口不会延后其他分类的内容。 */
onMounted(() => {
 void api<{ config: string }>('/gallery-config').then(result => { galleryConfig.value = result.config; galleryReady.value = true }).catch(store.reportError)
 for (const platform of platforms) void loadCookieStatus(platform).catch(store.reportError)

 void loadVersions().catch(store.reportError)
})
/** 弹窗立即打开，响应只填入当前窗口；关闭或改选平台后忽略旧响应。 */
async function editCookie(platform: string) {
 void loadCookieStatus(platform).catch(store.reportError)
 const requestId = ++cookieRequestId
 cookiePlatform.value = platform
 cookieText.value = ''
 cookieLoading.value = true
 cookieLoaded.value = false
 try {
  const result = await api<{ content: string; user_agent?: string }>(`/cookies/${platform}/content`)
  if (requestId === cookieRequestId) { cookieText.value = result.content; cookieUserAgent.value = result.user_agent || ''; cookieLoaded.value = true }
 } catch (e) { if (requestId === cookieRequestId) store.reportError(e) }
 finally { if (requestId === cookieRequestId) cookieLoading.value = false }
}
function closeCookie() { ++cookieRequestId; cookiePlatform.value = null; cookieText.value = ''; cookieUserAgent.value = ''; cookieLoading.value = false; cookieLoaded.value = false }
onUnmounted(closeCookie)
/** 粘贴的 Netscape 文本以 JSON 提交，状态标签仅用于显示。 */
async function saveCookie() {
 const platform = cookiePlatform.value
 if (!platform || !cookieLoaded.value) return
 if (await store.mutate(() => api(`/cookies/${platform}`, 'PUT', platform === 'douyin' ? { content: cookieText.value, user_agent: cookieUserAgent.value } : { content: cookieText.value }), 'Cookie 已保存')) {
  await loadCookieStatus(platform); closeCookie()
 }
}
async function removeCookie(platform: string) {
 if (await store.mutate(() => api(`/cookies/${platform}`, 'DELETE'), 'Cookie 已删除')) await loadCookieStatus(platform)
}
/* 历史模板：每日休眠曾位于平台配置之外，使用 form.sleep 的全局窗口。
   <!-- 每日休眠以24小时弹框选择小时分钟，保存仍沿用HH:mm与原时区。 -->
   <div class="settings-group"><h3>{{ t('每日休眠') }}</h3>
    <div class="form-row"><label for="sleep-enabled">{{ t('启用休眠') }}</label><ToggleSwitch v-model="form.sleep.enabled" input-id="sleep-enabled" :disabled="store.busy" /></div>
    <div class="form-grid">
     <label for="sleep-start-time">{{ t('开始时间') }}<HourMinutePicker v-model="form.sleep.start" input-id="sleep-start-time" :label="t('开始时间')" :required="form.sleep.enabled" :disabled="!form.sleep.enabled || store.busy" /></label>
     <label for="sleep-end-time">{{ t('结束时间') }}<HourMinutePicker v-model="form.sleep.end" input-id="sleep-end-time" :label="t('结束时间')" :required="form.sleep.enabled" :disabled="!form.sleep.enabled || store.busy" /></label>
     <!-- 历史资产：原生time控件的弹框及12/24小时显示取决于系统地区。
     <label>{{ t('开始时间') }}<input v-model="form.sleep.start" type="time" :required="form.sleep.enabled" :disabled="!form.sleep.enabled || store.busy"></label>
     <label>{{ t('结束时间') }}<input v-model="form.sleep.end" type="time" :required="form.sleep.enabled" :disabled="!form.sleep.enabled || store.busy"></label>
     -->
     <label>{{ t('休眠时区') }}<select v-model="form.sleep.timezone" :disabled="!form.sleep.enabled || store.busy"><option v-for="zone in [...new Set([form.sleep.timezone, ...sleepTimezones])]" :key="zone" :value="zone">{{ zone }}</option></select></label>
    </div>
    <small class="help">{{ t('支持跨午夜；休眠时暂停采集和新下载，当前媒体完成后停止，结束后自动继续。') }}</small>
   </div>
   <!-- 各平台分别编辑解析预算，下载名额只约束消费者。 -->
   <div v-for="platform in (['instagram', 'youtube'] as const)" :key="platform" class="settings-group">
    <h3>{{ platform === 'instagram' ? 'Instagram' : 'YouTube' }}</h3>
    <div class="form-grid">
     <label>{{ t('下载并发') }}<input v-model.number="form[platform === 'instagram' ? 'instagram_concurrent' : 'youtube_concurrent']" type="number" min="1" step="1" required></label>
     <label>{{ t('请求窗口（秒）') }}<input v-model.number="form.pipeline[platform].window_seconds" type="number" min="1" step="1" required></label>
     <label>{{ t('窗口请求上限') }}<input v-model.number="form.pipeline[platform].max_requests" type="number" min="1" step="1" required></label>
     <label>{{ t('最小请求间隔（秒）') }}<input v-model.number="form.pipeline[platform].min_interval_seconds" type="number" min="0" step="0.1" required></label>
     <label>{{ t('429 冷却（秒）') }}<input v-model.number="form.pipeline[platform].cooldown_seconds" type="number" min="0" step="0.1" required></label>
    </div>
   </div>
   <div class="settings-group"><h3>{{ t('队列与缓存') }}</h3><div class="form-grid">
    <label>{{ t('待下载队列上限') }}<input v-model.number="form.pipeline.queue_capacity" type="number" min="1" step="1" required></label>
    <label>{{ t('Instagram 缓存有效期（分钟）') }}<input v-model.number="form.pipeline.instagram_source_cache_ttl_minutes" type="number" min="1" step="1" required></label>
    <label>{{ t('Instagram 缓存条数') }}<input v-model.number="form.pipeline.instagram_source_cache_capacity" type="number" min="1" step="1" required></label>
   </div></div>
*/
</script>
<template>
 <nav class="settings-categories" :aria-label="t('设置分类')">
  <button v-for="item in categories" :key="item.id" :aria-pressed="category === item.id" :class="{ selected: category === item.id }" @click="category = item.id">{{ t(item.label) }}</button>
 </nav>
 <!-- 分类导航已标明内容，卡片不重复显示分类标题。 -->
 <!-- 通用设置共用保存接口；分类切换不销毁控件或覆盖编辑副本。 -->
 <p v-if="!form && !['cookies', 'engines', 'storage'].includes(category)" class="empty">{{ t('加载中') }}</p>
 <form v-if="form" v-show="!['cookies', 'engines', 'storage'].includes(category)" class="settings-form" @submit.prevent="saveSettings">
  <section v-show="category === 'display'" class="panel settings-panel" :aria-label="t('界面设置')">
   <UISettingsOptions v-model="form.ui" />
  </section>
  <section v-show="category === 'files'" class="panel settings-panel" :aria-label="t('文件与归档设置')">
   <div class="settings-group"><h3>{{ t("目录规则") }}</h3>
   <div class="form-grid"><label class="wide">{{ t("默认目录模板") }}<input v-model="form.template" required></label></div>
   <label class="check"><input v-model="form.use_upload_date" type="checkbox">{{ t("按 UP 主的上传 / 发布时间创建日期目录") }}</label>
   </div>
   <div class="settings-group"><h3>{{ t("自动归档") }}</h3>
   <label class="check"><input v-model="form.auto_archive" type="checkbox" :disabled="!store.archiveMounted">{{ t("新任务默认开启自动归档") }}</label></div>
  </section>
  <section v-show="category === 'youtube'" class="panel settings-panel" :aria-label="t('YouTube 默认下载设置')">
   <YouTubeOptions v-model="form.youtube" />
  </section>
  <section v-show="category === 'scheduling'" class="panel settings-panel" :aria-label="t('并发调度设置')">
   <!-- 队列容量按平台分别统计，下载并发、每日休眠和请求预算分别在平台卡片中编辑。 -->
   <div class="scheduling-queue">
    <div class="form-row"><label for="scheduling-queue-capacity">{{ t('待下载队列上限') }}</label><input id="scheduling-queue-capacity" v-model.number="form.pipeline.queue_capacity" type="number" min="1" step="1" required :disabled="store.busy"></div>
    <small class="help">{{ t('每个平台单独计算，达到上限后暂停生产。') }}</small>
   </div>
   <div class="scheduling-platforms">
    <PlatformScheduling v-for="platform in (['instagram', 'youtube', 'douyin'] as const)" :key="platform" v-model="form" :platform="platform" :disabled="store.busy" />
   </div>
  </section>
  <section v-show="category === 'debug'" class="panel settings-panel" :aria-label="t('调试设置')">
   <div class="debug-settings">
    <div class="form-row"><label for="debug-enabled">{{ t('调试总开关') }}</label><ToggleSwitch v-model="debugEnabled" input-id="debug-enabled" :disabled="store.busy" /></div>
    <div class="form-row"><label for="debug-limit">{{ t('测试条目限制') }}</label>
     <div class="debug-limit-control"><span>{{ t('仅处理：') }}</span><span class="debug-limit-input">
      <input id="debug-limit" :value="debugLimit" type="text" inputmode="numeric" pattern="0*[1-9][0-9]*" :required="debugEnabled" :disabled="!debugEnabled || store.busy || category !== 'debug'" @input="setDebugLimit">
      <span class="debug-limit-suffix" aria-hidden="true">{{ t('条') }}</span>
     </span></div>
    </div>
   </div>
  </section>
 <div class="settings-save"><button class="primary" :disabled="store.busy">{{ store.busy ? t("正在保存…") : t("保存设置") }}</button></div>
 </form>
 <section v-show="category === 'cookies'" class="panel settings-panel" :aria-label="t('Cookie 配置')">
  <!-- 与通用设置复用两列表单和标签列，状态与操作作为一个控件组紧邻排列。 -->
  <div class="form-grid">
  <div v-for="p in platforms" :key="p" class="form-row settings-cookie-row">
   <span class="settings-cookie-name">{{ t(platformLabel(p)) }}</span>
   <div class="settings-cookie-content"><div class="settings-cookie-controls">
   <!-- 状态图标使用相同 SVG 坐标，文字使用独立行框，避免字符图标影响上下对齐。 -->
   <span class="cookie-status" :class="{ configured: cookies[p].usable }">
    <svg class="cookie-status-icon" viewBox="0 0 16 16" aria-hidden="true"><circle cx="8" cy="8" r="7.5" :fill="cookies[p].usable ? 'currentColor' : 'none'" stroke="currentColor" />
     <path v-if="cookies[p].usable" d="M4.5 8 7 10.5 11.5 5.5" fill="none" stroke="white" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" />
     <path v-else d="M5 8h6" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" />
    </svg><span class="cookie-status-label">{{ cookieStateLabel(p) }}</span>
   </span>
   <div class="settings-row-actions"><button :disabled="store.busy" @click="editCookie(p)">{{ t("编辑") }}</button>
   <button :disabled="store.busy || !cookiesReady[p] || !cookies[p].configured" @click="removeCookie(p)">{{ t("删除") }}</button></div>
   </div>
   <small class="help">{{ cookies[p].platform_enabled ? p === 'douyin' && !cookies[p].usable ? t('单集可用 · 订阅更新需导入访客 Cookie') : p === 'youtube' && !cookies[p].usable ? t('匿名使用') : t('平台可运行') : t('平台已停用') }}<template v-if="cookies[p].reason"> · {{ t(cookies[p].reason) }}</template></small>
   <small v-if="cookies[p].state === 'disabled' && cookies[p].disabled_at && !cookies[p].disabled_at?.startsWith('0001')" class="help">{{ t('停用 {time}', {time:formatDate(cookies[p].disabled_at)}) }}</small>
   </div>
  </div>
  </div>
 </section>
 <section v-show="category === 'engines'" class="panel settings-panel" :aria-label="t('运行引擎')">
  <div class="settings-engine-actions"><button :disabled="store.busy" @click="store.mutate(checkEngineUpdates, t('版本已刷新'))">{{ t("检查更新") }}</button></div>
  <p v-if="versionsLoading && !Object.keys(versions).length" class="empty">{{ t('加载中') }}</p>
  <div v-for="(version, name) in versions" :key="name" class="settings-row settings-version-row"><strong>{{ name }}</strong><span>{{ version }}<template v-if="engineStatus[name]"> · <em v-if="engineStatus[name].error" class="error">{{ engineStatus[name].error }}</em><template v-else-if="engineStatus[name].update">{{ t('可更新至') }} {{ engineStatus[name].latest }} <button :disabled="store.busy" @click="store.mutate(() => updateEngine(String(name)), t('引擎已更新'))">{{ t('更新') }}</button></template><template v-else>{{ t('已是最新') }}</template></template></span></div>
  <details class="settings-details"><summary>{{ t("Instagram 引擎高级配置") }}</summary>
   <div class="settings-detail-content"><textarea :disabled="!galleryReady" v-model="galleryConfig" class="code" rows="8" spellcheck="false" :aria-label="t('gallery-dl JSON 配置')"></textarea>
   <div class="settings-inline-actions"><button :disabled="store.busy || !galleryReady" @click="store.mutate(() => api('/gallery-config', 'PUT', { config: galleryConfig }), t('引擎配置已保存'))">{{ t("保存引擎配置") }}</button></div></div>
  </details>
 </section>
 <StorageManagement v-if="category === 'storage'" />
 <div v-if="cookiePlatform" class="modal-backdrop"><section class="modal" role="dialog" aria-modal="true" aria-labelledby="cookie-title">
  <div class="section-top"><h2 id="cookie-title">{{ t(platformLabel(cookiePlatform || "")) }} Cookie</h2><button class="icon-button" :aria-label="t('关闭 Cookie 编辑')" @click="closeCookie">×</button></div>
  <form class="settings-cookie-form" @submit.prevent="saveCookie"><textarea :disabled="!cookieLoaded" :placeholder="cookieLoading ? t('加载中') : cookiePlatform === 'douyin' ? 'UIFID=...; s_v_web_id=...; ttwid=...' : 'sessionid=...; csrftoken=...'" v-model="cookieText" class="code" rows="10" spellcheck="false" :aria-label="t('Cookie 内容')" required></textarea>
   <!-- 抖音：UA 与 Cookie 来自同一浏览器；未登录的访客 Cookie 也可用，关键字段为 UIFID。 -->
   <template v-if="cookiePlatform === 'douyin'">
    <div class="form-row cookie-ua-row"><label for="cookie-ua">User-Agent</label><div class="cookie-ua-control"><input id="cookie-ua" v-model="cookieUserAgent" :disabled="!cookieLoaded" :placeholder="t('建议留空，使用内置 UA')" spellcheck="false"></div></div>
    <!-- 历史资产：提供“使用当前浏览器”按钮并要求 UA 与 Cookie 同源；2026-12 实测内置 UA 更稳定，浏览器 UA 反被拒绝。 -->
    <small class="help">{{ t('在浏览器打开 douyin.com，开发者工具 → 网络 → 任一 douyin.com 请求，复制请求头中的 Cookie。UA 建议留空；检查更新返回空响应时再尝试填写。') }}</small>
   </template>
   <div class="form-actions"><button type="button" @click="closeCookie">{{ t("取消") }}</button><button class="primary" :disabled="store.busy || !cookieLoaded">{{ cookieLoading ? t("加载中") : store.busy ? t("正在保存…") : t("保存") }}</button></div>
  </form>
 </section></div>
</template>

<style scoped>
/* 顶部队列参数与平台卡片分开；桌面并列，窄屏顺序展示独立平台。 */
.scheduling-queue{display:grid;gap:4px;margin-bottom:12px}
.scheduling-queue .form-row{max-width:360px}
.scheduling-platforms{display:grid;grid-template-columns:repeat(3,minmax(0,1fr));gap:12px}
@media(max-width:1500px){.scheduling-platforms{grid-template-columns:repeat(2,minmax(0,1fr))}}
.cookie-ua-control{display:flex;flex-wrap:wrap;gap:8px;min-width:0}.cookie-ua-control input{flex:1 1 180px;min-width:0}
.settings-cookie-form .help{display:block;margin-top:4px}
@media(max-width:1100px){.scheduling-platforms{grid-template-columns:minmax(0,1fr)}}
</style>

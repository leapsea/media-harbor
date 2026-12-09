import type { Platform } from '../types'

/** 平台展示名统一收口，新增平台无需在各组件中重复三元判断。 */
export const platforms: readonly Platform[] = ['youtube', 'instagram', 'douyin']
export const platformLabels: Record<Platform, string> = { youtube: 'YouTube', instagram: 'Instagram', douyin: '抖音' }
export function platformLabel(platform: string): string {
 return platformLabels[platform as Platform] ?? platform
}

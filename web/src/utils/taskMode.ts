/** 地址决定执行方式；单条详情不提供周期执行选项。 */
export function taskMode(platform: string, address: string): 'profile' | 'content' {
 let url: URL
 try { url = new URL(address) } catch { return 'profile' }
 const parts = url.pathname.split('/').filter(Boolean)
 if (platform === 'youtube' && (url.searchParams.get('v') || (url.hostname === 'youtu.be' && parts[0]) || (parts[1] && ['shorts', 'live', 'embed'].includes(parts[0] || '')))) return 'content'
 if (platform === 'instagram' && parts[1] && (['p', 'reel', 'reels', 'tv'].includes(parts[0] || '') || (parts[0] === 'stories' && parts[2]))) return 'content'
 // 抖音作品地址（含 modal_id）为单集；作者主页与未展开的短链接需要用户选择或由服务端解析。
 if (platform === 'douyin' && ((parts[1] && ['video', 'note', 'slides'].includes(parts[0] || '')) || url.searchParams.get('modal_id'))) return 'content'
 return 'profile'
}

/** 从抖音分享文案中取出第一个地址，用户可以直接粘贴整段口令。 */
export function extractShareUrl(text: string): string {
 return (/https?:\/\/[^\s，。！？、“”"'<>（）()【】]+/.exec(text)?.[0] || '').replace(/[.,;:!?]+$/, '')
}

/** 抖音作者主页只能订阅，不能作为单集下载。 */
export function isDouyinAuthor(address: string): boolean {
 try { return /\/user\/(?!self)[^/]+/.test(new URL(address).pathname) } catch { return false }
}

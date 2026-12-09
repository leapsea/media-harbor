package douyin

import (
	"regexp"
	"strconv"

	"media-harbor/internal/douyin/sign"
)

// Web 客户端版本参数沿用上游实测值；抖音大版本升级后若接口拒绝，应先更新这里。
const (
	webAID               = "6383"
	webChannel           = "channel_pc_web"
	webVersionCode       = "290100"
	webVersionName       = "29.1.0"
	webUpdateVersionCode = "170400"
	// DefaultUserAgent 在用户未提供 UA 时使用；与 Cookie 搭配时应换成导出 Cookie 的浏览器 UA。
	DefaultUserAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/130.0.0.0 Safari/537.36"
	// mobileUserAgent 只用于分享页兜底，分享页按移动端渲染作品数据。
	mobileUserAgent = "Mozilla/5.0 (iPhone; CPU iPhone OS 17_5 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.5 Mobile/15E148 Safari/604.1"
)

// clientProfile 是查询参数中的浏览器描述，必须从实际 UA 推导，与请求头自相一致。
type clientProfile struct {
	browserName, browserVersion, engineName, engineVersion string
	osName, osVersion, platform                            string
}

var (
	osTable = []struct {
		pattern     *regexp.Regexp
		name, value string
	}{
		{regexp.MustCompile(`Windows 10\.0|Windows NT 10\.0|Windows NT 10\.1`), "Windows", "10"},
		{regexp.MustCompile(`Windows 8\.1|Windows NT 6\.3`), "Windows", "8.1"},
		{regexp.MustCompile(`Windows 7|Windows NT 6\.1`), "Windows", "7"},
		// 2026-12 实测页面在 macOS 上上报 os_name=Mac OS，与上游表中的 Mac OS X 不同，以实测为准。
		{regexp.MustCompile(`Mac OS X|Macintosh`), "Mac OS", ""},
		{regexp.MustCompile(`Linux|X11`), "Linux", ""},
	}
	macVersion = regexp.MustCompile(`Mac OS X (\d+(?:[._]\d+)*)`)
	browserRE  = map[string]*regexp.Regexp{
		"Chrome":  regexp.MustCompile(`Chrome/([\d.]+)`),
		"Firefox": regexp.MustCompile(`Firefox/([\d.]+)`),
		"Safari":  regexp.MustCompile(`Version/([\d.]+).*Safari/`),
	}
	engines = map[string]string{"Chrome": "Blink", "Firefox": "Gecko", "Safari": "WebKit"}
)

// profileFor 按抖音自身的识别顺序解析浏览器与系统；无法识别的字段保留 Chrome/Windows 默认值。
func profileFor(userAgent string) clientProfile {
	p := clientProfile{"Chrome", "130.0.0.0", "Blink", "130.0.0.0", "Windows", "10", "Win32"}
	for _, row := range osTable {
		if !row.pattern.MatchString(userAgent) {
			continue
		}
		p.osName, p.osVersion = row.name, row.value
		switch row.name {
		case "Mac OS":
			p.platform = "MacIntel"
			if m := macVersion.FindStringSubmatch(userAgent); m != nil {
				p.osVersion = regexpReplaceUnderscore(m[1])
			}
		case "Linux":
			p.platform = "Linux x86_64"
		}
		break
	}
	for _, name := range []string{"Chrome", "Firefox", "Safari"} {
		if m := browserRE[name].FindStringSubmatch(userAgent); m != nil {
			p.browserName, p.browserVersion, p.engineName, p.engineVersion = name, m[1], engines[name], m[1]
			break
		}
	}
	return p
}

func regexpReplaceUnderscore(v string) string {
	out := []byte(v)
	for i := range out {
		if out[i] == '_' {
			out[i] = '.'
		}
	}
	return string(out)
}

// device 是查询参数与 a_bogus 共用的设备描述；必须与 Cookie 记录的浏览器一致，否则带 Cookie 的请求会被静默拒绝。
type device struct {
	userAgent           string
	width, height       int
	cpuCores, memoryGiB int
}

// deviceFor 从 Cookie 中读取页面写入的屏幕、CPU 与内存（dy_swidth 等），缺失时使用 1080p 桌面默认值。
// 2026-12 实测：Mac UA 搭配完整 Cookie 而查询与签名仍报告 Win32 1920×1080 时，接口返回空响应。
func deviceFor(s Session) device {
	d := device{userAgent: s.UserAgent, width: 1920, height: 1080, cpuCores: 12, memoryGiB: 8}
	read := func(name string, target *int) {
		if v, err := strconv.Atoi(s.Cookies[name]); err == nil && v > 0 {
			*target = v
		}
	}
	read("dy_swidth", &d.width)
	read("dy_sheight", &d.height)
	read("device_web_cpu_core", &d.cpuCores)
	read("device_web_memory_size", &d.memoryGiB)
	return d
}

// browserInfo 按上游规则由屏幕尺寸推导九段窗口几何：可用高度扣除任务栏，视口再扣除浏览器界面。
func (d device) browserInfo() string {
	platform := profileFor(d.userAgent).platform
	avail := max(d.height-48, 1)
	return strconv.Itoa(d.width) + "|" + strconv.Itoa(max(avail-85, 1)) + "|" + strconv.Itoa(d.width) + "|" + strconv.Itoa(avail) + "|" +
		strconv.Itoa(d.width) + "|" + strconv.Itoa(avail) + "|" + strconv.Itoa(d.width) + "|" + strconv.Itoa(d.height) + "|" + platform
}

// baseParams 是所有 Web 接口共有的参数，msToken 由签名层追加。
func baseParams(d device) []sign.Pair {
	p := profileFor(d.userAgent)
	return pairs(
		"device_platform", "webapp",
		"aid", webAID,
		"channel", webChannel,
		"pc_client_type", "1",
		"version_code", webVersionCode,
		"version_name", webVersionName,
		"cookie_enabled", "true",
		"screen_width", strconv.Itoa(d.width),
		"screen_height", strconv.Itoa(d.height),
		"browser_language", "zh-CN",
		"browser_platform", p.platform,
		"browser_name", p.browserName,
		"browser_version", p.browserVersion,
		"browser_online", "true",
		"engine_name", p.engineName,
		"engine_version", p.engineVersion,
		"os_name", p.osName,
		"os_version", p.osVersion,
		"cpu_core_num", strconv.Itoa(d.cpuCores),
		"device_memory", strconv.Itoa(d.memoryGiB),
		"platform", "PC",
		"downlink", "10",
		"effective_type", "4g",
		"round_trip_time", "0",
		"update_version_code", webUpdateVersionCode,
	)
}

// pairs 把交替出现的键值转为有序参数，避免跨包结构体字面量。
func pairs(kv ...string) []sign.Pair {
	out := make([]sign.Pair, 0, len(kv)/2)
	for i := 0; i+1 < len(kv); i += 2 {
		out = append(out, sign.Pair{Key: kv[i], Value: kv[i+1]})
	}
	return out
}

// detailParams 对应 /aweme/v1/web/aweme/detail/。
func detailParams(d device, awemeID string) []sign.Pair {
	return append(baseParams(d), sign.Pair{Key: "aweme_id", Value: awemeID})
}

// latestPostsParams 只请求作者作品第一页（max_cursor=0），不翻页，游客身份即可获取。
func latestPostsParams(d device, secUID string, count int) []sign.Pair {
	return append(baseParams(d),
		sign.Pair{Key: "sec_user_id", Value: secUID}, sign.Pair{Key: "max_cursor", Value: "0"},
		sign.Pair{Key: "count", Value: strconv.Itoa(count)}, sign.Pair{Key: "publish_video_strategy_type", Value: "2"},
		sign.Pair{Key: "from_user_page", Value: "1"}, sign.Pair{Key: "locate_query", Value: "false"},
		sign.Pair{Key: "need_time_list", Value: "1"}, sign.Pair{Key: "show_live_replay_strategy", Value: "1"},
		sign.Pair{Key: "time_list_query", Value: "0"}, sign.Pair{Key: "pc_libra_divert", Value: libraDivert(profileFor(d.userAgent).osName)},
		sign.Pair{Key: "whale_cut_token", Value: ""})
}

// profileParams 对应 /aweme/v1/web/user/profile/other/，该接口不受 web 签名保护。
func profileParams(d device, secUID string) []sign.Pair {
	return append(baseParams(d),
		sign.Pair{Key: "sec_user_id", Value: secUID}, sign.Pair{Key: "publish_video_strategy_type", Value: "2"},
		sign.Pair{Key: "personal_center_strategy", Value: "1"})
}

// libraDivert 对应页面请求中的 pc_libra_divert，取值为系统简称。
func libraDivert(osName string) string {
	switch osName {
	case "Mac OS":
		return "Mac"
	case "Linux":
		return "Linux"
	default:
		return "Windows"
	}
}

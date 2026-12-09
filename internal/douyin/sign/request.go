package sign

import (
	"crypto/md5"
	"encoding/hex"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// webSignSalt 来自 www.douyin.com 加载的 secsdk runtime_bundler_34.js（project-id 34）。
const webSignSalt = "A96D855A08C0A9707F8BEF0D9A527E4E"

// msTokenAlphabet 与本地生成 msToken 的长度沿用上游实测：抖音接受本地生成值。
const (
	msTokenAlphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"
	msTokenLength   = 126
)

// UIFIDCookieNames 按 SDK 查找顺序列出访客 ID 的写法，浏览器导出的登录态使用 UIFID。
var UIFIDCookieNames = []string{"uifid", "uifid_temp", "uifidtemp", "UIFID", "UIFID_TEMP", "UIFIDTEMP"}

// Pair 保持查询参数顺序；签名覆盖的是实际发送的字节序列，顺序不能交给 map 决定。
type Pair struct{ Key, Value string }

// Signed 是最终查询串与需要随请求发送的签名头。
type Signed struct {
	Query   string
	Headers map[string]string
	// WebSigned 表示已附加 x-secsdk-web-signature；缺少 UIFID 时为 false，受保护接口会被拒绝。
	WebSigned bool
}

// PickUIFID 返回 Cookie 中的访客 ID，未配置时为空。
func PickUIFID(cookies map[string]string) string {
	for _, name := range UIFIDCookieNames {
		if v := cookies[name]; v != "" {
			return v
		}
	}
	return ""
}

// FakeMSToken 在 Cookie 中没有 msToken 时生成本地值；上游实测抖音详情接口接受该值。
func FakeMSToken(rng Rand) string {
	var b strings.Builder
	for i := 0; i < msTokenLength; i++ {
		b.WriteByte(msTokenAlphabet[int(rng.Float64()*float64(len(msTokenAlphabet)))])
	}
	return b.String() + "=="
}

// formEncode 等价于 Python urllib.parse.urlencode：空格转 +，仅保留字母数字与 -_.~。
func formEncode(pairs []Pair) string {
	parts := make([]string, len(pairs))
	for i, p := range pairs {
		parts[i] = url.QueryEscape(p.Key) + "=" + url.QueryEscape(p.Value)
	}
	return strings.Join(parts, "&")
}

// quoteSafe 等价于 Python quote(v, safe=extra)：字母数字与 _.-~ 恒不转义，空格转 %20。
func quoteSafe(v, extra string) string {
	var b strings.Builder
	for i := 0; i < len(v); i++ {
		c := v[i]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte("_.-~", c) >= 0 || strings.IndexByte(extra, c) >= 0 {
			b.WriteByte(c)
			continue
		}
		b.WriteString("%" + strings.ToUpper(hex.EncodeToString([]byte{c})))
	}
	return b.String()
}

// encodeSearchParams 模拟 SDK 使用的 URLSearchParams 序列化，web 签名对该字符串做 md5。
func encodeSearchParams(pairs []Pair) string {
	parts := make([]string, len(pairs))
	for i, p := range pairs {
		parts[i] = quoteSafe(p.Key, "*") + "=" + quoteSafe(p.Value, "*")
	}
	return strings.Join(parts, "&")
}

// WebSignature 追加 uifid、timestamp 并计算 x-secsdk-web-signature；已有 uifid 时保留原位置。
func WebSignature(pairs []Pair, uifid string, unix int64) (string, string, map[string]string) {
	stamp := strconv.FormatInt(unix, 10)
	covered := append([]Pair{}, pairs...)
	present := false
	for _, p := range covered {
		if p.Key == "uifid" {
			present = true
			break
		}
	}
	if !present {
		covered = append(covered, Pair{"uifid", uifid})
	}
	covered = append(covered, Pair{"timestamp", stamp})
	query := encodeSearchParams(covered)
	sum := md5.Sum([]byte(uifid + "_" + stamp + "_" + webSignSalt + "_" + query))
	signature := hex.EncodeToString(sum[:])
	headers := map[string]string{"uifid": uifid, "x-secsdk-web-signature": signature, "x-secsdk-web-expire": stamp}
	return query + "&x-secsdk-web-signature=" + signature, signature, headers
}

// SignRequest 依次附加 msToken、a_bogus 与 web 签名，顺序与抖音页面发出的请求一致。
// browserInfo 为窗口几何，须与查询中的屏幕参数及 UA 平台一致；为空时使用默认 1080p Win32。
// 缺少 UIFID 时只返回 a_bogus 签名，受保护接口会返回 403，由调用方提示导入 Cookie。
func SignRequest(params []Pair, userAgent, browserInfo string, cookies map[string]string, now time.Time, rng Rand) (Signed, error) {
	pairs := append([]Pair{}, params...)
	hasToken := false
	for _, p := range pairs {
		if p.Key == "msToken" && p.Value != "" {
			hasToken = true
		}
	}
	if !hasToken {
		token := cookies["msToken"]
		if token == "" {
			token = FakeMSToken(rng)
		}
		pairs = append(pairs, Pair{"msToken", token})
	}
	query := formEncode(pairs)
	bogus, err := ABogus{UserAgent: userAgent, BrowserInfo: browserInfo, Rand: rng}.Value(query, "", now.UnixMilli())
	if err != nil {
		return Signed{}, err
	}
	query += "&a_bogus=" + quoteSafe(bogus, "")
	uifid := PickUIFID(cookies)
	if uifid == "" {
		return Signed{Query: query, Headers: map[string]string{}}, nil
	}
	// web 签名覆盖重新序列化的完整查询，必须先解码再统一编码，保证哈希与发送字节一致。
	signedPairs := []Pair{}
	for _, part := range strings.Split(query, "&") {
		if part == "" {
			continue
		}
		key, value, _ := strings.Cut(part, "=")
		k, _ := url.PathUnescape(key)
		v, _ := url.PathUnescape(value)
		signedPairs = append(signedPairs, Pair{k, v})
	}
	if fp := cookies["s_v_web_id"]; fp != "" {
		signedPairs = append(signedPairs, Pair{"verifyFp", fp}, Pair{"fp", fp})
	}
	final, _, headers := WebSignature(signedPairs, uifid, now.Unix())
	return Signed{Query: final, Headers: headers, WebSigned: true}, nil
}

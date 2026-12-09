package sign

import (
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
)

// Rand 提供 [0,1) 浮点随机数；生产使用 math/rand，测试注入固定序列与上游实现对拍。
type Rand interface{ Float64() float64 }

// 抖音 bdms.js v1.0.1.19-fix.01 的固定参数，取值与上游逆向结果一致，不得按需调整。
const (
	alphabetS3 = "ckdp1h4ZKsUB80/Mfvw36XIgR25+WQAlEi7NLboqYTOPuzmFjJnryx9HVGDaStCe"
	alphabetS4 = "Dkdpgh2ZmsQB80/MfvV36XI1R45-WUAlEixNLwoqYTOPuzKFjJnry79HbGcaStCe"
	abogusSalt = "dhzx"
	payloadKey = 0xD3
	// fortnightEpochMS 为 2024-07-24T16:00:00Z，签名中有一个字段按双周计数。
	fortnightEpochMS = 1_721_836_800_000
	pageID           = 6241
	aid              = 6383
	envFlags         = 1
	detectFlags      = 14
	nrFlags          = 0x21
	tripwireLocked   = 3
	callBucket       = 6
	tripwireSet      = 0xB2
	tripwireFree     = 0x4D
	// DefaultBrowserInfo 是 1080p 桌面 Chrome 的窗口几何；固定值比每次随机更像真实浏览器。
	DefaultBrowserInfo = "1920|947|1920|1032|1920|1032|1920|1080|Win32"
)

var (
	headerMagic = [2]int{3, 82}
	sdkVersion  = [4]int{1, 0, 1, 0}
	noiseMasks  = [3]byte{0x91, 0x42, 0x2C}
	dataMasks   = [3]byte{0x6E, 0xBD, 0xD3}
	// fieldOrder 是 50 个标量写入正文的固定置换顺序。
	fieldOrder = [50]int{
		34, 44, 56, 61, 73, 29, 70, 45, 35, 49,
		38, 66, 51, 68, 28, 48, 64, 47, 30, 71,
		26, 55, 31, 69, 59, 40, 62, 63, 27, 72,
		41, 74, 57, 52, 42, 39, 33, 67, 53, 43,
		65, 46, 36, 24, 60, 32, 79, 80, 84, 85,
	}
	// headerNoiseBands 是 SDK 按浏览器族上报的噪声区间起点，均匀随机会与 UA 自相矛盾。
	headerNoiseBands = map[string]int{"chrome": 0, "firefox": 40, "safari": 81, "edge": 125, "huawei": 170, "other": 210}
)

// digestChain 描述一个哈希输入在 50 个标量中留下的三个字节位置。
type digestChain struct {
	slots   [3]int
	indices [2]int
	canary  [3]int // offset、sentinel、fallback
}

var (
	chainQuery = digestChain{[3]int{48, 49, 51}, [2]int{9, 18}, [3]int{3, 11, 12}}
	chainBody  = digestChain{[3]int{52, 53, 55}, [2]int{10, 19}, [3]int{4, 8, 9}}
	chainUA    = digestChain{[3]int{56, 57, 59}, [2]int{11, 21}, [3]int{5, 12, 13}}
)

// rc4 是 SDK 的变体：S 盒降序初始化且密钥编排含乘法，标准 RC4 无法复现。
func rc4(key, data []byte) []byte {
	var box [256]int
	for i := 0; i < 256; i++ {
		box[255-i] = i
	}
	j := 0
	for i := 0; i < 256; i++ {
		j = (j*box[i] + j + int(key[i%len(key)])) % 256
		box[i], box[j] = box[j], box[i]
	}
	out := make([]byte, len(data))
	i := 0
	j = 0
	for index, b := range data {
		i = (i + 1) % 256
		j = (j + box[i]) % 256
		box[i], box[j] = box[j], box[i]
		out[index] = b ^ byte(box[(box[i]+box[j])%256])
	}
	return out
}

// encodeBase64 使用 SDK 自带字母表，补位规则与标准 base64 相同。
func encodeBase64(data []byte, alphabet string) string {
	var out strings.Builder
	digits := 0
	for offset := 0; offset < len(data); offset += 3 {
		end := min(offset+3, len(data))
		chunk := data[offset:end]
		block := 0
		for k := 0; k < 3; k++ {
			block <<= 8
			if k < len(chunk) {
				block |= int(chunk[k])
			}
		}
		for k, shift := range []int{18, 12, 6, 0} {
			if k > len(chunk) {
				break
			}
			out.WriteByte(alphabet[(block>>shift)&0x3F])
			digits++
		}
	}
	out.WriteString(strings.Repeat("=", (4-digits%4)%4))
	return out.String()
}

// jsBytes 按 SDK 规则把 JS 字符串转字节：每个 UTF-16 码元低于 U+0100 输出一字节，否则两字节大端。
func jsBytes(text string) []byte {
	out := []byte{}
	for _, code := range utf16.Encode([]rune(text)) {
		if code&0xFF00 != 0 {
			out = append(out, byte(code>>8))
		}
		out = append(out, byte(code&0xFF))
	}
	return out
}

func leBytes(value int64, count int) []int {
	out := make([]int, count)
	for i := range out {
		out[i] = int((value >> (8 * i)) & 0xFF)
	}
	return out
}

// canaryByte 返回 offset 之后第一个不等于哨兵值的摘要字节；写入哨兵会被平台视为环境异常。
func canaryByte(digest []byte, c [3]int) int {
	for _, b := range digest[c[0]:] {
		if int(b) != c[1] {
			return int(b)
		}
	}
	return c[2]
}

func digestOf(text string) []byte { return SM3(SM3([]byte(text + abogusSalt))) }

// userAgentDigest 先用环境探针构成的三字节密钥加密 UA，再按 s3 字母表编码后做一次 SM3。
func userAgentDigest(userAgent string) []byte {
	key := []byte{envFlags / 256, envFlags % 256, detectFlags % 256}
	sealed := rc4(key, jsBytes(strings.TrimSpace(userAgent)))
	return SM3([]byte(encodeBase64(sealed, alphabetS3)))
}

func familyOf(userAgent string) string {
	ua := strings.ToLower(userAgent)
	for _, name := range []string{"edg", "huawei", "firefox", "chrome", "safari"} {
		if strings.Contains(ua, name) {
			if name == "edg" {
				return "edge"
			}
			return name
		}
	}
	return "other"
}

// maskPair 把两个字节分散到四个字节，另一半位由噪声或调用方提供的环境报告填充。
func maskPair(pair [2]int, rng Rand, low, high *int) []int {
	noise := int(rng.Float64() * 65535)
	l, h := noise&0xFF, (noise>>8)&0xFF
	if low != nil {
		l = *low & 0xFF
	}
	if high != nil {
		h = *high & 0xFF
	}
	return []int{(l & 0xAA) | (pair[0] & 0x55), (l & 0x55) | (pair[0] & 0xAA), (h & 0xAA) | (pair[1] & 0x55), (h & 0x55) | (pair[1] & 0xAA)}
}

// expandNoise 将每三个正文字节与一个噪声字节扩展为四个载体字节，层本身可逆。
func expandNoise(body []byte, rng Rand) []byte {
	out := []byte{}
	for offset := 0; offset < len(body); offset += 3 {
		group := body[offset:min(offset+3, len(body))]
		if len(group) < 3 {
			out = append(out, group[0])
			if len(group) > 1 && group[1] != 0 {
				out = append(out, group[1])
			}
			continue
		}
		noise := byte(int(rng.Float64()*1000) & 0xFF)
		for k := 0; k < 3; k++ {
			out = append(out, (noise&noiseMasks[k])|(group[k]&dataMasks[k]))
		}
		out = append(out, (group[0]&noiseMasks[0])|(group[1]&noiseMasks[1])|(group[2]&noiseMasks[2]))
	}
	return out
}

// ABogus 为一个浏览器身份计算 a_bogus；UA 与窗口几何在请求间保持不变。
type ABogus struct {
	UserAgent   string
	BrowserInfo string
	Rand        Rand
}

// fields 计算 50 个标量，键为上游解码器使用的 L 编号。
func (a ABogus) fields(query, body string, nowMS int64) map[int]int {
	ink := nowMS - 1
	fortnights := (nowMS - fortnightEpochMS) / (1000 * 60 * 60 * 24 * 14)
	info := jsBytes(a.browserInfo())
	tail := jsBytes(strconv.FormatInt((nowMS+3)&0xFF, 10) + ",")
	f := map[int]int{
		24: 41, 26: int(fortnights), 27: callBucket, 28: 3,
		35: envFlags & 0xFF, 36: (envFlags / 256) & 0xFF,
		38: nrFlags & 0xFF, 39: (nrFlags >> 8) & 0xFF,
		66: tripwireLocked,
		79: len(info) & 0xFF, 80: (len(info) >> 8) & 0xFF,
		84: len(tail) & 0xFF, 85: (len(tail) >> 8) & 0xFF,
		40: 0, 41: 0, 42: 0, 43: 0,
	}
	for i, b := range leBytes(nowMS, 6) {
		f[29+i] = b
	}
	for i, b := range leBytes(detectFlags, 4) {
		f[44+i] = b
	}
	for i, b := range leBytes(ink, 6) {
		f[60+i] = b
	}
	for i, b := range leBytes(pageID, 4) {
		f[67+i] = b
	}
	for i, b := range leBytes(aid, 4) {
		f[71+i] = b
	}
	for _, item := range []struct {
		chain  digestChain
		digest []byte
	}{{chainQuery, digestOf(query)}, {chainBody, digestOf(body)}, {chainUA, userAgentDigest(a.UserAgent)}} {
		f[item.chain.slots[0]] = int(item.digest[item.chain.indices[0]])
		f[item.chain.slots[1]] = int(item.digest[item.chain.indices[1]])
		f[item.chain.slots[2]] = canaryByte(item.digest, item.chain.canary)
	}
	return f
}

func (a ABogus) browserInfo() string {
	if a.BrowserInfo == "" {
		return DefaultBrowserInfo
	}
	return a.BrowserInfo
}

// Value 返回一个 GET 请求的 a_bogus；query 为将要发送的查询串（不含 a_bogus），body 为空字符串。
// 随机数调用顺序与上游 Python 一致，测试据此用固定序列验证逐字节输出。
func (a ABogus) Value(query, body string, nowMS int64) (string, error) {
	if nowMS == 0 {
		nowMS = time.Now().UnixMilli()
	}
	if nowMS < fortnightEpochMS {
		return "", fmt.Errorf("a_bogus 时钟早于算法纪元：%d", nowMS)
	}
	rng := a.Rand
	f := a.fields(query, body, nowMS)
	version := maskPair([2]int{sdkVersion[0], sdkVersion[1]}, rng, nil, nil)
	probe := int(rng.Float64() * 240)
	if probe > 109 {
		probe = probe + probe%2 + 1
	}
	tripwire := (int(rng.Float64()*255) & tripwireFree) | tripwireSet
	version = append(version, maskPair([2]int{sdkVersion[2], sdkVersion[3]}, rng, &probe, &tripwire)...)
	checksum := 0
	for _, b := range version {
		checksum ^= b
	}
	body2 := make([]byte, 0, 128)
	for _, name := range fieldOrder {
		checksum ^= f[name]
		body2 = append(body2, byte(f[name]))
	}
	body2 = append(body2, jsBytes(a.browserInfo())...)
	body2 = append(body2, jsBytes(strconv.FormatInt((nowMS+3)&0xFF, 10)+",")...)
	body2 = append(body2, byte(checksum))
	base, ok := headerNoiseBands[familyOf(a.UserAgent)]
	if !ok {
		base = headerNoiseBands["other"]
	}
	headerNoise := (base + int(rng.Float64()*40)) & 0xFF
	header := maskPair(headerMagic, rng, nil, &headerNoise)
	frame := expandNoise(body2, rng)
	plain := make([]byte, 0, len(version)+len(frame))
	for _, b := range version {
		plain = append(plain, byte(b))
	}
	plain = append(plain, frame...)
	sealed := rc4([]byte{payloadKey}, plain)
	out := make([]byte, 0, 4+len(sealed))
	for _, b := range header {
		out = append(out, byte(b))
	}
	return encodeBase64(append(out, sealed...), alphabetS4), nil
}

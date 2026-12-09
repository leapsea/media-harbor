package douyin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"media-harbor/internal/douyin/sign"
)

// 接口地址与访客注册地址；均来自上游项目实测，抖音改版时集中在此调整。
const (
	webOrigin         = "https://www.douyin.com"
	shareOrigin       = "https://www.iesdouyin.com"
	pathDetail        = "/aweme/v1/web/aweme/detail/"
	pathLatestPosts   = "/aweme/v1/web/aweme/post/"
	pathProfile       = "/aweme/v1/web/user/profile/other/"
	ttwidRegisterURL  = "https://ttwid.bytedance.com/ttwid/union/register/"
	ttwidRegisterBody = `{"region":"cn","aid":1768,"needFid":false,"service":"www.ixigua.com","migrate_info":{"ticket":"","source":"node"},"cbUrlProtocol":"https","union":true}`
	// guestTTL 是本地缓存访客 ttwid 的时长；分享页兜底只需要它，不需要登录态。
	guestTTL = 6 * time.Hour
	// maxBody 限制接口响应读取上限，异常页面不会耗尽内存。
	maxBody = 16 << 20
)

// Session 是一次请求使用的凭据快照；UA 必须与导出 Cookie 的浏览器一致，否则签名与指纹自相矛盾。
type Session struct {
	Cookies   map[string]string
	UserAgent string
}

// Limiter 由引擎注入，统一平台请求间隔、滑动窗口、休眠与 429 冷却。
type Limiter interface {
	Wait(ctx context.Context, stage string, log func(string)) (func(), error)
	RateLimited(retryAfter string)
}

// Client 封装抖音 Web 接口、分享页兜底与媒体下载；不访问数据库，也不持有任务状态。
type Client struct {
	HTTP    *http.Client
	Session func() Session
	Limiter Limiter

	mu      sync.Mutex
	rng     *rand.Rand
	guest   string
	guestAt time.Time
}

// New 创建客户端；session 每次请求重新读取，保存新 Cookie 后无需重启。
func New(httpClient *http.Client, session func() Session, limiter Limiter) *Client {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 30 * time.Second}
	}
	if session == nil {
		session = func() Session { return Session{} }
	}
	return &Client{HTTP: httpClient, Session: session, Limiter: limiter, rng: rand.New(rand.NewSource(time.Now().UnixNano()))}
}

// lockedRand 让签名在并发请求间共享同一随机源，math/rand.Rand 本身不是并发安全的。
type lockedRand struct{ c *Client }

func (r lockedRand) Float64() float64 {
	r.c.mu.Lock()
	defer r.c.mu.Unlock()
	return r.c.rng.Float64()
}

func (c *Client) session() Session {
	s := c.Session()
	if strings.TrimSpace(s.UserAgent) == "" {
		s.UserAgent = DefaultUserAgent
	}
	cookies := make(map[string]string, len(s.Cookies))
	for k, v := range s.Cookies {
		cookies[k] = v
	}
	s.Cookies = cookies
	return s
}

// HasVisitorID 表示当前凭据可以访问受签名保护的接口（作品详情、作者最新作品）。
func (c *Client) HasVisitorID() bool { return sign.PickUIFID(c.session().Cookies) != "" }

var chromeMajor = regexp.MustCompile(`Chrome/(\d+)`)

// browserHeaders 与真实页面的 XHR 头保持一致；缺少这些头时平台会以 504 拒绝请求。
func browserHeaders(req *http.Request, userAgent string) {
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "application/json, text/plain, */*")
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9")
	req.Header.Set("Referer", webOrigin+"/")
	req.Header.Set("sec-fetch-site", "same-origin")
	req.Header.Set("sec-fetch-mode", "cors")
	req.Header.Set("sec-fetch-dest", "empty")
	if m := chromeMajor.FindStringSubmatch(userAgent); m != nil && !strings.Contains(userAgent, "Firefox") {
		req.Header.Set("sec-ch-ua", fmt.Sprintf(`"Chromium";v="%s", "Google Chrome";v="%s", "Not?A_Brand";v="99"`, m[1], m[1]))
		req.Header.Set("sec-ch-ua-mobile", "?0")
		platform := "Windows"
		switch profileFor(userAgent).osName {
		case "Mac OS":
			platform = "macOS"
		case "Linux":
			platform = "Linux"
		}
		req.Header.Set("sec-ch-ua-platform", `"`+platform+`"`)
	}
}

func cookieHeader(cookies map[string]string) string {
	parts := make([]string, 0, len(cookies))
	for k, v := range cookies {
		if k != "" && v != "" {
			parts = append(parts, k+"="+v)
		}
	}
	return strings.Join(parts, "; ")
}

// guestTTWID 注册并缓存访客 ttwid；分享页在无 ttwid 时会删去作品数据。
func (c *Client) guestTTWID(ctx context.Context) (string, error) {
	c.mu.Lock()
	if c.guest != "" && time.Since(c.guestAt) < guestTTL {
		value := c.guest
		c.mu.Unlock()
		return value, nil
	}
	c.mu.Unlock()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, ttwidRegisterURL, strings.NewReader(ttwidRegisterBody))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "text/plain")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return "", fmt.Errorf("注册抖音访客 ttwid 失败：%w", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxBody))
	for _, cookie := range resp.Cookies() {
		if cookie.Name == "ttwid" && cookie.Value != "" {
			c.mu.Lock()
			c.guest, c.guestAt = cookie.Value, time.Now()
			c.mu.Unlock()
			return cookie.Value, nil
		}
	}
	return "", fmt.Errorf("%w：访客注册未返回 ttwid（HTTP %d）", ErrLayoutChanged, resp.StatusCode)
}

// withGuest 在用户 Cookie 缺少 ttwid 时补入访客值，用户已有值优先。
func (c *Client) withGuest(ctx context.Context, cookies map[string]string) map[string]string {
	if cookies["ttwid"] != "" {
		return cookies
	}
	if guest, err := c.guestTTWID(ctx); err == nil {
		cookies["ttwid"] = guest
	}
	return cookies
}

func (c *Client) wait(ctx context.Context, stage string, log func(string)) (func(), error) {
	if c.Limiter == nil {
		return func() {}, nil
	}
	return c.Limiter.Wait(ctx, stage, log)
}

// envelope 是抖音接口的公共外层，status_code 非零时 status_msg 说明原因。
type envelope struct {
	StatusCode   flexInt           `json:"status_code"`
	StatusMsg    string            `json:"status_msg"`
	AwemeDetail  json.RawMessage   `json:"aweme_detail"`
	AwemeList    []json.RawMessage `json:"aweme_list"`
	User         json.RawMessage   `json:"user"`
	FilterDetail *struct {
		FilterReason string `json:"filter_reason"`
		DetailMsg    string `json:"detail_msg"`
	} `json:"filter_detail"`
	Captcha              json.RawMessage `json:"captcha"`
	VerifyCenterDecision json.RawMessage `json:"verify_center_decision_conf"`
}

// getJSON 签名并发送一个 Web 接口请求；protected 接口在缺少 UIFID 时直接返回错误，避免无效请求触发风控。
func (c *Client) getJSON(ctx context.Context, endpoint, path string, params []sign.Pair, protected bool, log func(string)) (envelope, error) {
	s := c.session()
	if protected && sign.PickUIFID(s.Cookies) == "" {
		return envelope{}, &APIError{Endpoint: endpoint, Message: "请在「系统设置 → Cookie」导入浏览器中的抖音 Cookie 与对应 User-Agent", Kind: ErrVisitorCookie}
	}
	cookies := c.withGuest(ctx, s.Cookies)
	release, err := c.wait(ctx, endpoint, log)
	if err != nil {
		return envelope{}, err
	}
	defer release()
	signed, err := sign.SignRequest(params, s.UserAgent, deviceFor(s).browserInfo(), cookies, time.Now(), lockedRand{c})
	if err != nil {
		return envelope{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, webOrigin+path+"?"+signed.Query, nil)
	if err != nil {
		return envelope{}, err
	}
	browserHeaders(req, s.UserAgent)
	req.Header.Set("Cookie", cookieHeader(cookies))
	for k, v := range signed.Headers {
		req.Header.Set(k, v)
	}
	started := time.Now()
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return envelope{}, fmt.Errorf("请求抖音 %s 失败：%w", endpoint, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return envelope{}, fmt.Errorf("读取抖音 %s 响应失败：%w", endpoint, err)
	}
	if log != nil {
		log(fmt.Sprintf("[请求] 抖音 %s · HTTP %d · %d 字节 · 耗时 %s", endpoint, resp.StatusCode, len(body), time.Since(started).Round(time.Millisecond)))
	}
	return decodeEnvelope(endpoint, resp, body, c.Limiter)
}

// decodeEnvelope 把 HTTP 状态、风控页面与平台状态码归类为可判断的错误。
func decodeEnvelope(endpoint string, resp *http.Response, body []byte, limiter Limiter) (envelope, error) {
	text := strings.TrimSpace(string(body))
	switch {
	case resp.StatusCode == http.StatusTooManyRequests:
		if limiter != nil {
			limiter.RateLimited(resp.Header.Get("Retry-After"))
		}
		return envelope{}, &APIError{Endpoint: endpoint, Status: resp.StatusCode, Kind: ErrRateLimited}
	case strings.Contains(strings.ToLower(text), "uifid not found"):
		return envelope{}, &APIError{Endpoint: endpoint, Status: resp.StatusCode, Message: "平台未识别访客 UIFID", Kind: ErrVisitorCookie}
	// 已附带 web 签名仍被拒绝，说明导入的访客 ID 已失效或与 UA 不一致；凭证策略据此停用 Cookie。
	case strings.Contains(strings.ToLower(text), "argussecurityplugin") && (strings.Contains(strings.ToLower(text), "validate error") || strings.Contains(strings.ToLower(text), "sign invalid") || strings.Contains(strings.ToLower(text), "sign expired")):
		return envelope{}, &APIError{Endpoint: endpoint, Status: resp.StatusCode, Message: "平台未识别访客 UIFID：签名校验失败，访客 Cookie 已失效或与 User-Agent 不一致（" + firstLine(text) + "）", Kind: ErrVisitorCookie}
	case resp.StatusCode != http.StatusOK:
		return envelope{}, &APIError{Endpoint: endpoint, Status: resp.StatusCode, Message: firstLine(text), Kind: ErrRiskControl}
	case text == "":
		return envelope{}, &APIError{Endpoint: endpoint, Status: resp.StatusCode, Message: "空响应", Kind: ErrRiskControl}
	}
	var env envelope
	if err := json.Unmarshal(body, &env); err != nil {
		return env, &APIError{Endpoint: endpoint, Status: resp.StatusCode, Message: "响应不是 JSON：" + firstLine(text), Kind: ErrRiskControl}
	}
	if riskStatusCodes[int(env.StatusCode)] || len(env.Captcha) > 2 || len(env.VerifyCenterDecision) > 2 {
		return env, &APIError{Endpoint: endpoint, Code: int(env.StatusCode), Message: env.StatusMsg, Kind: ErrRiskControl}
	}
	if env.StatusCode != 0 {
		return env, &APIError{Endpoint: endpoint, Code: int(env.StatusCode), Message: env.StatusMsg, Kind: ErrUnavailable}
	}
	return env, nil
}

func firstLine(text string) string {
	text = strings.TrimSpace(text)
	if i := strings.IndexAny(text, "\r\n"); i >= 0 {
		text = text[:i]
	}
	if len([]rune(text)) > 120 {
		text = string([]rune(text)[:120])
	}
	return text
}

// Detail 获取单条作品；有 UIFID 时走签名详情接口，否则或签名接口受阻时退回分享页。
func (c *Client) Detail(ctx context.Context, awemeID, kind string, log func(string)) (Aweme, error) {
	var signedErr error
	if c.HasVisitorID() {
		env, err := c.getJSON(ctx, "作品详情", pathDetail, detailParams(deviceFor(c.session()), awemeID), true, log)
		if err == nil {
			if isNull(env.AwemeDetail) {
				if env.FilterDetail != nil {
					return Aweme{}, &APIError{Endpoint: "作品详情", Message: strings.TrimSpace(env.FilterDetail.FilterReason + " " + env.FilterDetail.DetailMsg), Kind: ErrUnavailable}
				}
				err = &APIError{Endpoint: "作品详情", Message: "aweme_detail 为空", Kind: ErrRiskControl}
			} else {
				return parseAweme(env.AwemeDetail)
			}
		}
		if ctx.Err() != nil || errors.Is(err, ErrUnavailable) || errors.Is(err, ErrRateLimited) {
			return Aweme{}, err
		}
		signedErr = err
		if log != nil {
			log("签名详情接口不可用，改用分享页解析：" + err.Error())
		}
	}
	a, err := c.SharePage(ctx, awemeID, kind, log)
	if err != nil && signedErr != nil && !errors.Is(err, ErrUnavailable) {
		return a, fmt.Errorf("%v；分享页兜底也失败：%w", signedErr, err)
	}
	return a, err
}

func isNull(raw json.RawMessage) bool {
	text := strings.TrimSpace(string(raw))
	return text == "" || text == "null" || text == "{}"
}

// SharePage 从 iesdouyin 分享页读取 _ROUTER_DATA；只需要访客 ttwid，不需要签名或登录。
func (c *Client) SharePage(ctx context.Context, awemeID, kind string, log func(string)) (Aweme, error) {
	paths := []string{"video", "note"}
	if kind == KindImages {
		paths = []string{"note", "video"}
	}
	var lastErr error
	for _, segment := range paths {
		a, err := c.sharePage(ctx, segment, awemeID, log)
		if err == nil || ctx.Err() != nil || errors.Is(err, ErrUnavailable) || errors.Is(err, ErrRateLimited) {
			return a, err
		}
		lastErr = err
	}
	return Aweme{}, lastErr
}

func (c *Client) sharePage(ctx context.Context, segment, awemeID string, log func(string)) (Aweme, error) {
	s := c.session()
	cookies := c.withGuest(ctx, map[string]string{"ttwid": s.Cookies["ttwid"]})
	release, err := c.wait(ctx, "分享页", log)
	if err != nil {
		return Aweme{}, err
	}
	defer release()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("%s/share/%s/%s/", shareOrigin, segment, awemeID), nil)
	if err != nil {
		return Aweme{}, err
	}
	req.Header.Set("User-Agent", mobileUserAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,*/*;q=0.8")
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9")
	req.Header.Set("Cookie", cookieHeader(cookies))
	started := time.Now()
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return Aweme{}, fmt.Errorf("请求抖音分享页失败：%w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return Aweme{}, err
	}
	if log != nil {
		log(fmt.Sprintf("[请求] 抖音分享页 /share/%s/ · HTTP %d · %d 字节 · 耗时 %s", segment, resp.StatusCode, len(body), time.Since(started).Round(time.Millisecond)))
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		if c.Limiter != nil {
			c.Limiter.RateLimited(resp.Header.Get("Retry-After"))
		}
		return Aweme{}, &APIError{Endpoint: "分享页", Status: resp.StatusCode, Kind: ErrRateLimited}
	}
	if resp.StatusCode != http.StatusOK {
		return Aweme{}, &APIError{Endpoint: "分享页", Status: resp.StatusCode, Kind: ErrRiskControl}
	}
	return parseSharePage(body)
}

// parseSharePage 解析分享页内嵌的 _ROUTER_DATA；filter_list 非空表示作品被平台过滤或已删除。
func parseSharePage(body []byte) (Aweme, error) {
	html := string(body)
	start := strings.Index(html, "window._ROUTER_DATA")
	if start < 0 {
		return Aweme{}, &APIError{Endpoint: "分享页", Message: "页面未包含 _ROUTER_DATA", Kind: ErrRiskControl}
	}
	eq := strings.Index(html[start:], "=")
	end := strings.Index(html[start:], "</script>")
	if eq < 0 || end < 0 || end <= eq {
		return Aweme{}, &APIError{Endpoint: "分享页", Message: "_ROUTER_DATA 不完整", Kind: ErrLayoutChanged}
	}
	raw := strings.TrimSuffix(strings.TrimSpace(html[start+eq+1:start+end]), ";")
	var data struct {
		LoaderData map[string]json.RawMessage `json:"loaderData"`
	}
	if err := json.Unmarshal([]byte(raw), &data); err != nil {
		return Aweme{}, &APIError{Endpoint: "分享页", Message: "_ROUTER_DATA 无法解析", Kind: ErrLayoutChanged}
	}
	for _, node := range data.LoaderData {
		var page struct {
			VideoInfoRes *struct {
				ItemList   []json.RawMessage `json:"item_list"`
				FilterList []struct {
					FilterReason string `json:"filter_reason"`
					DetailMsg    string `json:"detail_msg"`
				} `json:"filter_list"`
			} `json:"videoInfoRes"`
		}
		if json.Unmarshal(node, &page) != nil || page.VideoInfoRes == nil {
			continue
		}
		if len(page.VideoInfoRes.ItemList) > 0 {
			return parseAweme(page.VideoInfoRes.ItemList[0])
		}
		if len(page.VideoInfoRes.FilterList) > 0 {
			f := page.VideoInfoRes.FilterList[0]
			return Aweme{}, &APIError{Endpoint: "分享页", Message: strings.TrimSpace(f.FilterReason + " " + f.DetailMsg), Kind: ErrUnavailable}
		}
	}
	return Aweme{}, &APIError{Endpoint: "分享页", Message: "页面未返回作品数据", Kind: ErrRiskControl}
}

// LatestPosts 只读取作者作品第一页，不翻页；返回顺序保持平台顺序（置顶作品在前）。
func (c *Client) LatestPosts(ctx context.Context, secUID string, count int, log func(string)) ([]Aweme, error) {
	env, err := c.getJSON(ctx, "作者最新作品", pathLatestPosts, latestPostsParams(deviceFor(c.session()), secUID, count), true, log)
	if err != nil {
		return nil, err
	}
	items := make([]Aweme, 0, len(env.AwemeList))
	for _, raw := range env.AwemeList {
		a, err := parseAweme(raw)
		if err != nil {
			if log != nil {
				log("跳过无法解析的作品：" + err.Error())
			}
			continue
		}
		items = append(items, a)
	}
	return items, nil
}

// Profile 读取作者资料；该接口不受 web 签名保护，未导入 Cookie 也可使用。
func (c *Client) Profile(ctx context.Context, secUID string, log func(string)) (Author, error) {
	env, err := c.getJSON(ctx, "作者资料", pathProfile, profileParams(deviceFor(c.session()), secUID), false, log)
	if err != nil {
		return Author{}, err
	}
	var user struct {
		SecUID      string     `json:"sec_uid"`
		UID         flexString `json:"uid"`
		Nickname    string     `json:"nickname"`
		AvatarThumb *rawAddr   `json:"avatar_thumb"`
	}
	if isNull(env.User) || json.Unmarshal(env.User, &user) != nil || user.Nickname == "" {
		return Author{}, &APIError{Endpoint: "作者资料", Message: "未返回作者信息", Kind: ErrUnavailable}
	}
	author := Author{SecUID: user.SecUID, UID: string(user.UID), Nickname: user.Nickname}
	if author.SecUID == "" {
		author.SecUID = secUID
	}
	if user.AvatarThumb != nil && len(user.AvatarThumb.URLList) > 0 {
		author.AvatarURL = user.AvatarThumb.URLList[0]
	}
	return author, nil
}

// Resolve 识别地址；短链接逐跳跟随 Location，直到得到作品或作者地址。
func (c *Client) Resolve(ctx context.Context, raw string) (Link, error) {
	link, ok := ParseLink(raw)
	if !ok {
		return Link{}, fmt.Errorf("未识别到抖音链接，请粘贴作品、作者主页或分享文案")
	}
	current := link.URL
	client := *c.HTTP
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	for hop := 0; link.Type == LinkShort && hop < 6; hop++ {
		release, err := c.wait(ctx, "短链接", nil)
		if err != nil {
			return Link{}, err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, current, nil)
		if err != nil {
			release()
			return Link{}, err
		}
		req.Header.Set("User-Agent", mobileUserAgent)
		resp, err := client.Do(req)
		release()
		if err != nil {
			return Link{}, fmt.Errorf("展开抖音短链接失败：%w", err)
		}
		location := resp.Header.Get("Location")
		resp.Body.Close()
		if location == "" {
			return Link{}, fmt.Errorf("抖音短链接未跳转到作品或作者地址（HTTP %d）", resp.StatusCode)
		}
		next, err := resp.Request.URL.Parse(location)
		if err != nil {
			return Link{}, err
		}
		current = next.String()
		parsed, ok := ParseLink(current)
		if !ok {
			return Link{}, fmt.Errorf("抖音短链接跳转到了非抖音地址")
		}
		link = parsed
	}
	if link.Type == LinkShort {
		return Link{}, fmt.Errorf("抖音短链接跳转次数过多")
	}
	return link, nil
}

// ErrMediaExpired 表示全部候选地址均已失效，调用方应重新获取作品详情。
var ErrMediaExpired = errors.New("抖音媒体地址已失效")

// DownloadFile 依次尝试候选地址，写入 dst；先写 .part 再改名，未完成文件不会被视为产物。
func (c *Client) DownloadFile(ctx context.Context, urls []string, dst string, progress func(done, total int64)) error {
	var lastErr error = ErrMediaExpired
	expired := 0
	for _, address := range urls {
		err := c.downloadOne(ctx, address, dst, progress)
		if err == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var status httpStatusError
		if errors.As(err, &status) && (status == 403 || status == 404 || status == 410) {
			expired++
		}
		lastErr = err
	}
	if expired == len(urls) {
		return fmt.Errorf("%w：%v", ErrMediaExpired, lastErr)
	}
	return lastErr
}

type httpStatusError int

func (e httpStatusError) Error() string { return fmt.Sprintf("媒体服务器返回 HTTP %d", int(e)) }

func (c *Client) downloadOne(ctx context.Context, address, dst string, progress func(done, total int64)) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", c.session().UserAgent)
	req.Header.Set("Referer", webOrigin+"/")
	req.Header.Set("Accept", "*/*")
	// 媒体传输时长取决于文件大小，只使用请求上下文控制取消，不套用接口超时。
	client := *c.HTTP
	client.Timeout = 0
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusTooManyRequests && c.Limiter != nil {
		c.Limiter.RateLimited(resp.Header.Get("Retry-After"))
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		return httpStatusError(resp.StatusCode)
	}
	part := dst + ".part"
	file, err := os.Create(part)
	if err != nil {
		return err
	}
	total := resp.ContentLength
	var done int64
	buffer := make([]byte, 256<<10)
	last := time.Now()
	for {
		n, readErr := resp.Body.Read(buffer)
		if n > 0 {
			if _, err = file.Write(buffer[:n]); err != nil {
				file.Close()
				return err
			}
			done += int64(n)
			if progress != nil && time.Since(last) >= time.Second {
				progress(done, total)
				last = time.Now()
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			file.Close()
			return readErr
		}
	}
	if err = file.Close(); err != nil {
		return err
	}
	if done == 0 {
		os.Remove(part)
		return fmt.Errorf("媒体服务器返回空文件")
	}
	if progress != nil {
		progress(done, max(total, done))
	}
	return os.Rename(part, dst)
}

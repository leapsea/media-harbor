package engine

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"media-harbor/internal/domain"
	"media-harbor/internal/douyin"
)

// 抖音引擎参数：媒体地址通常数小时后失效，缓存 20 分钟内复用，超时重新获取详情。
const (
	douyinAwemeTTL      = 20 * time.Minute
	douyinPageSize      = 20
	douyinTitleBytes    = 160
	douyinDefaultName   = "抖音作品"
	douyinMediaAttempts = 2
)

// douyinEngine 持有客户端、dy_ 表仓储与本进程内的作品缓存；CLI 值复制后共享同一实例。
type douyinEngine struct {
	client *douyin.Client
	store  douyin.Store
	mu     sync.Mutex
	cache  map[string]douyinCached
}

type douyinCached struct {
	aweme douyin.Aweme
	at    time.Time
}

// douyinLimiter 把抖音请求接入平台共享时钟：请求间隔、滑动窗口、休眠窗口与 429 冷却。
type douyinLimiter struct{ requests *instagramRequests }

func (l douyinLimiter) Wait(ctx context.Context, stage string, log func(string)) (func(), error) {
	if log == nil {
		log = func(string) {}
	}
	return l.requests.wait(ctx, log, stage)
}

func (l douyinLimiter) RateLimited(after string) { l.requests.rateLimited(after) }

func newDouyinEngine(c *CLI, requests *instagramRequests) *douyinEngine {
	engine := &douyinEngine{cache: map[string]douyinCached{}}
	engine.client = douyin.New(&http.Client{Timeout: 30 * time.Second}, func() douyin.Session { return c.douyinSession() }, douyinLimiter{requests})
	return engine
}

// SetDouyinStore 由主程序注入 dy_ 表仓储；未注入时只使用进程内缓存，便于独立工具与测试。
func (c CLI) SetDouyinStore(store douyin.Store) {
	if c.douyin != nil {
		c.douyin.store = store
	}
}

// douyinSession 读取当前可用 Cookie 与 UA；Cookie 被停用后自动回退为匿名访问。
func (c CLI) douyinSession() douyin.Session {
	session := douyin.Session{Cookies: map[string]string{}}
	if c.cookies != nil {
		session.UserAgent = c.cookies.UserAgent("douyin")
	}
	path := c.activeCookie("douyin")
	if path == "" {
		return session
	}
	file, err := os.Open(path)
	if err != nil {
		return session
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64<<10), 1<<20)
	for scanner.Scan() {
		line := strings.TrimPrefix(strings.TrimSpace(scanner.Text()), "#HttpOnly_")
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.Split(line, "\t")
		if len(parts) != 7 || !douyin.IsDouyinHost(strings.TrimPrefix(parts[0], ".")) {
			continue
		}
		session.Cookies[parts[5]] = parts[6]
	}
	return session
}

func (e *douyinEngine) remember(a douyin.Aweme) {
	now := time.Now()
	e.mu.Lock()
	e.cache[a.ID] = douyinCached{a, now}
	for id, item := range e.cache {
		if now.Sub(item.at) > douyinAwemeTTL {
			delete(e.cache, id)
		}
	}
	e.mu.Unlock()
	if e.store != nil {
		if err := e.store.SaveAweme(a, now); err != nil {
			slog.Warn("保存抖音作品缓存失败", "aweme_id", a.ID, "error", err)
		}
	}
}

// aweme 按 进程缓存 → dy_ 表缓存 → 重新请求 的顺序取得作品；fresh 表示地址已失效必须重新请求。
func (e *douyinEngine) aweme(ctx context.Context, id, kind string, fresh bool, log func(string)) (douyin.Aweme, error) {
	if !fresh {
		e.mu.Lock()
		item, ok := e.cache[id]
		e.mu.Unlock()
		if ok && time.Since(item.at) < douyinAwemeTTL {
			return item.aweme, nil
		}
		if e.store != nil {
			if cached, ok, err := e.store.CachedAweme(id, douyinAwemeTTL); err == nil && ok {
				return cached, nil
			}
		}
	}
	log(fmt.Sprintf("[作品解析] 抖音 %s · 获取标题、发布时间与媒体地址", id))
	a, err := e.client.Detail(ctx, id, kind, log)
	if err != nil {
		return a, err
	}
	e.remember(a)
	return a, nil
}

// douyinTitle 取描述首行作为标题；描述为空时使用固定名称。
func douyinTitle(a douyin.Aweme) string {
	title := strings.TrimSpace(strings.SplitN(a.Desc, "\n", 2)[0])
	if title == "" {
		return douyinDefaultName
	}
	return title
}

// douyinContent 把作品转换为通用内容记录；RemoteID 为 aweme_id，URL 用于跳转原始作品。
func douyinContent(a douyin.Aweme) domain.Content {
	media := "video"
	if a.Kind == douyin.KindImages {
		media = "photo"
	}
	return domain.Content{RemoteID: a.ID, URL: a.WebURL(), Title: douyinTitle(a), Published: a.CreateTime, MediaType: media}
}

// scanDouyin 实现单集与作者订阅；incremental 为 true 时只交付未见过的新作品。
// 作者订阅只读取最新一页，不翻页，也不回溯历史。
func (c CLI) scanDouyin(ctx context.Context, s domain.Subscription, itemLimit int, incremental bool, log func(string), emit func(domain.ScanResult) error) (domain.ScanResult, error) {
	e := c.douyin
	if p := c.pipeline("douyin"); p != nil {
		release, err := p.acquireProducer(ctx, log)
		if err != nil {
			return domain.ScanResult{}, err
		}
		defer func() {
			if release != nil {
				release()
			}
		}()
		deliver := emit
		emit = func(batch domain.ScanResult) error {
			// 入队等待期间归还解析执行权，其他抖音任务的解析可以继续。
			release()
			release = nil
			if err := deliver(batch); err != nil {
				return err
			}
			var err error
			release, err = p.acquireProducer(ctx, log)
			return err
		}
	}
	link, ok := douyin.ParseLink(s.URL)
	if !ok {
		return domain.ScanResult{}, fmt.Errorf("无法识别抖音任务地址：%s", s.URL)
	}
	if link.Type == douyin.LinkContent {
		log("单集作品：" + link.AwemeID)
		a, err := e.aweme(ctx, link.AwemeID, link.Kind, true, log)
		if err != nil {
			return domain.ScanResult{}, err
		}
		result := domain.ScanResult{CurrentName: a.Author.Nickname}
		return result, emit(domain.ScanResult{CurrentName: a.Author.Nickname, Items: []domain.Content{douyinContent(a)}})
	}
	if link.Type != douyin.LinkAuthor {
		return domain.ScanResult{}, fmt.Errorf("抖音任务地址需要先解析为作品或作者主页：%s", s.URL)
	}
	return c.scanDouyinAuthor(ctx, s, link.SecUID, itemLimit, incremental, log, emit)
}

func (c CLI) scanDouyinAuthor(ctx context.Context, s domain.Subscription, secUID string, itemLimit int, incremental bool, log func(string), emit func(domain.ScanResult) error) (domain.ScanResult, error) {
	e := c.douyin
	options := domain.DouyinOptions{AlbumMusic: true}
	if s.Douyin != nil {
		options = *s.Douyin
	}
	result := domain.ScanResult{StableID: secUID, CurrentName: s.CurrentName}
	if author, err := e.client.Profile(ctx, secUID, log); err == nil {
		result.CurrentName = author.Nickname
		if e.store != nil {
			_ = e.store.SaveAuthor(author)
		}
	} else if ctx.Err() != nil {
		return result, ctx.Err()
	} else {
		log("作者资料暂不可用，继续检查最新作品：" + err.Error())
	}
	watch := douyin.Watch{SubscriptionID: s.ID, SecUID: secUID}
	seen := map[string]string{}
	if e.store != nil {
		var err error
		if watch, err = e.store.Watch(s.ID); err != nil {
			return result, err
		}
		if seen, err = e.store.WatchSeen(s.ID); err != nil {
			return result, err
		}
		watch.SecUID = secUID
	}
	saveWatch := func(found, added int, checkErr error) {
		if e.store == nil {
			return
		}
		watch.LastCheckAt, watch.LastFound, watch.LastNew, watch.LastError = time.Now(), found, added, ""
		if checkErr != nil {
			watch.LastError = checkErr.Error()
		}
		if err := e.store.SaveWatch(watch); err != nil {
			slog.Warn("保存抖音订阅检查状态失败", "subscription_id", s.ID, "error", err)
		}
	}
	posts, err := e.client.LatestPosts(ctx, secUID, douyinPageSize, log)
	if err != nil {
		if errors.Is(err, douyin.ErrVisitorCookie) {
			err = fmt.Errorf("订阅更新需要访客 Cookie：%w", err)
		}
		saveWatch(0, 0, err)
		return result, err
	}
	// 受保护接口返回成功即证明访客 Cookie 可用，状态由“未验证”转为“可用”。
	if c.cookies != nil && e.client.HasVisitorID() {
		if state, err := c.cookies.Status("douyin"); err == nil && state.Usable {
			_ = c.cookies.Confirm("douyin", state.Revision)
		}
	}
	for _, a := range posts {
		e.remember(a)
		if result.CurrentName == "" && a.Author.Nickname != "" {
			result.CurrentName = a.Author.Nickname
		}
	}
	// 最新发布按发布时间排序，置顶作品不按页面位置视为最新。
	sort.SliceStable(posts, func(i, j int) bool { return posts[i].CreateTime.After(posts[j].CreateTime) })
	log(fmt.Sprintf("作者最新一页：%d 条作品；已记录 %d 条；不翻页、不回溯历史", len(posts), len(seen)))
	// 补全只重新交付此前已入队的作品，由服务层补齐失败或缺失的文件；基线作品不会因此被下载。
	// 历史逻辑：candidates := posts，补全会把整页（含基线）全部交付。
	candidates := []douyin.Aweme{}
	for _, a := range posts {
		if seen[a.ID] == douyin.SeenQueued {
			candidates = append(candidates, a)
		}
	}
	baseline := []string{}
	if incremental {
		candidates = nil
		if watch.BaselineAt.IsZero() {
			// 首次检查只记录现有作品，按设置下载最近 N 条，之后只关注新发布。
			for i, a := range posts {
				if i < options.InitialCount {
					candidates = append(candidates, a)
				} else {
					baseline = append(baseline, a.ID)
				}
			}
			log(fmt.Sprintf("首次检查建立基线：记录 %d 条现有作品，下载最近 %d 条", len(baseline), len(candidates)))
		} else {
			for _, a := range posts {
				if seen[a.ID] != "" {
					continue
				}
				// 基线之前发布但首次未出现在第一页的作品（如新置顶的旧作品）不属于新发布。
				if !a.CreateTime.IsZero() && a.CreateTime.Before(watch.BaselineAt) {
					baseline = append(baseline, a.ID)
					continue
				}
				candidates = append(candidates, a)
			}
		}
	}
	if e.store != nil && len(baseline) > 0 {
		if err := e.store.MarkSeen(s.ID, baseline, douyin.SeenBaseline); err != nil {
			return result, err
		}
	}
	if incremental && watch.BaselineAt.IsZero() {
		watch.BaselineAt = time.Now()
	}
	if itemLimit > 0 && len(candidates) > itemLimit {
		candidates = candidates[:itemLimit]
	}
	added := 0
	for _, a := range candidates {
		if a.Unavailable {
			log("跳过不可访问的作品：" + a.ID)
			continue
		}
		if err := emit(domain.ScanResult{StableID: secUID, CurrentName: result.CurrentName, Items: []domain.Content{douyinContent(a)}}); err != nil {
			saveWatch(len(posts), added, err)
			return result, err
		}
		added++
		if e.store != nil {
			if err := e.store.MarkSeen(s.ID, []string{a.ID}, douyin.SeenQueued); err != nil {
				return result, err
			}
		}
	}
	if incremental && len(candidates) == 0 {
		log("没有新发布的作品")
	}
	saveWatch(len(posts), added, nil)
	return result, nil
}

// douyinFileTitle 截断标题到固定 UTF-8 字节数，并替换文件系统不允许的字符。
func douyinFileTitle(title string) string {
	title = strings.Map(func(r rune) rune {
		switch r {
		case '/', '\\', ':', '*', '?', '"', '<', '>', '|', '\n', '\r', '\t':
			return '_'
		}
		return r
	}, strings.TrimSpace(title))
	for len(title) > douyinTitleBytes {
		_, size := utf8.DecodeLastRuneInString(title)
		title = title[:len(title)-size]
	}
	if title == "" {
		title = douyinDefaultName
	}
	return title
}

// douyinImageExt 从地址路径取图片扩展名，tplv 变体形如 xxx~tplv-xxx.webp。
func douyinImageExt(address string) string {
	clean := strings.SplitN(address, "?", 2)[0]
	ext := strings.ToLower(path.Ext(clean))
	switch ext {
	case ".jpeg", ".jpg", ".webp", ".png", ".heic":
		return ext
	}
	return ".jpeg"
}

// douyinFile 是一次下载计划中的单个文件；文件名在重试间保持稳定，已完成文件直接复用。
type douyinFile struct {
	name string
	kind string
	urls []string
}

func douyinPlan(a douyin.Aweme, item domain.Content, options domain.DouyinOptions) []douyinFile {
	stem := douyinFileTitle(item.Title) + "-" + a.ID
	files := []douyinFile{}
	if a.Video != nil {
		files = append(files, douyinFile{stem + ".mp4", "视频", a.Video.URLs})
	}
	for i, img := range a.Images {
		index := fmt.Sprintf("_%02d", i+1)
		if len(img.URLs) > 0 {
			files = append(files, douyinFile{stem + index + douyinImageExt(img.URLs[0]), "图片", img.URLs})
		}
		if img.Live != nil && len(img.Live.URLs) > 0 {
			files = append(files, douyinFile{stem + index + ".live.mp4", "实况", img.Live.URLs})
		}
	}
	if a.Kind == douyin.KindImages && options.AlbumMusic && a.Music != nil && len(a.Music.URLs) > 0 {
		files = append(files, douyinFile{stem + ".audio.mp3", "背景音乐", a.Music.URLs})
	}
	return files
}

// downloadDouyin 在消费者名额内逐个下载作品文件；地址失效时刷新一次详情后继续剩余文件。
func (c CLI) downloadDouyin(ctx context.Context, s domain.Subscription, item domain.Content, dir string, log func(string)) error {
	e := c.douyin
	release, err := c.consumer(ctx, "douyin", log)
	if err != nil {
		return err
	}
	defer release()
	options := domain.DouyinOptions{AlbumMusic: true}
	if s.Douyin != nil {
		options = *s.Douyin
	}
	kind := douyin.KindVideo
	if item.MediaType == "photo" {
		kind = douyin.KindImages
	}
	transfer(log, domain.TransferProgress{Kind: "media", Status: "running", Phase: "解析作品"})
	fresh := false
	for attempt := 0; attempt < douyinMediaAttempts; attempt++ {
		a, err := e.aweme(ctx, item.RemoteID, kind, fresh, log)
		if err != nil {
			transfer(log, domain.TransferProgress{Kind: "media", Status: "failed", Error: err.Error()})
			return err
		}
		if a.Unavailable {
			err = fmt.Errorf("%w：作品已删除或设为私密（%s）", douyin.ErrUnavailable, a.ID)
			transfer(log, domain.TransferProgress{Kind: "media", Status: "failed", Error: err.Error()})
			return err
		}
		files := douyinPlan(a, item, options)
		if len(files) == 0 {
			return fmt.Errorf("抖音作品 %s 没有可下载的媒体", a.ID)
		}
		var total, finished int64
		expired := false
		for index, file := range files {
			dst := filepath.Join(dir, file.name)
			if info, statErr := os.Stat(dst); statErr == nil && info.Size() > 0 {
				log(fmt.Sprintf("复用已下载文件：%s", file.name))
				finished += info.Size()
				continue
			}
			if err := c.pipeline("douyin").requests.waitMedia(ctx, log); err != nil {
				return err
			}
			phase := fmt.Sprintf("传输%s %d/%d", file.kind, index+1, len(files))
			log(fmt.Sprintf("[下载] %s · %s", phase, file.name))
			started := time.Now()
			err := e.client.DownloadFile(ctx, file.urls, dst, func(done, size int64) {
				percent := 0.0
				if size > 0 {
					percent = min(99.9, float64(done)*100/float64(size))
				}
				transfer(log, domain.TransferProgress{Kind: "media", Status: "running", Phase: phase, BytesDone: finished + done, BytesTotal: finished + size, Percent: percent})
			})
			if errors.Is(err, douyin.ErrMediaExpired) && attempt+1 < douyinMediaAttempts {
				log("抖音媒体地址已失效，重新获取作品详情后继续剩余文件")
				expired = true
				break
			}
			if err != nil {
				transfer(log, domain.TransferProgress{Kind: "media", Status: "failed", Error: err.Error()})
				return fmt.Errorf("下载%s失败：%w", file.kind, err)
			}
			info, _ := os.Stat(dst)
			if info != nil {
				finished += info.Size()
				total = finished
				log(fmt.Sprintf("[完成] %s · %.1f MB · 耗时 %s", file.name, float64(info.Size())/1024/1024, time.Since(started).Round(time.Millisecond)))
			}
		}
		if expired {
			fresh = true
			continue
		}
		transfer(log, domain.TransferProgress{Kind: "media", Status: "completed", BytesDone: max(total, finished), BytesTotal: max(total, finished), Percent: 100})
		return nil
	}
	return fmt.Errorf("抖音媒体地址多次失效")
}

// DouyinCanonical 把分享文案、短链接或网页地址转换为规范地址；mode 由用户在创建时选择。
// content 只接受作品链接；profile 接受作者主页，或从作品链接取得作者后订阅其更新。
func (c CLI) DouyinCanonical(ctx context.Context, raw, mode string) (domain.CanonicalLink, error) {
	e := c.douyin
	link, err := e.client.Resolve(ctx, raw)
	if err != nil {
		return domain.CanonicalLink{}, err
	}
	discard := func(string) {}
	switch {
	case mode == "content" && link.Type == douyin.LinkContent:
		out := domain.CanonicalLink{URL: douyin.ContentURL(link.AwemeID, link.Kind), Mode: "content"}
		if a, err := e.aweme(ctx, link.AwemeID, link.Kind, false, discard); err == nil {
			out.URL, out.Name = a.WebURL(), a.Author.Nickname
		}
		return out, nil
	case mode == "content":
		return domain.CanonicalLink{}, fmt.Errorf("作者主页只能订阅更新；下载单集请粘贴作品链接")
	case link.Type == douyin.LinkAuthor:
		out := domain.CanonicalLink{URL: douyin.AuthorURL(link.SecUID), Mode: "profile", StableID: link.SecUID}
		if author, err := e.client.Profile(ctx, link.SecUID, discard); err == nil {
			out.Name = author.Nickname
			if e.store != nil {
				_ = e.store.SaveAuthor(author)
			}
		}
		return out, nil
	default:
		a, err := e.aweme(ctx, link.AwemeID, link.Kind, false, discard)
		if err != nil {
			return domain.CanonicalLink{}, fmt.Errorf("从作品取得作者失败：%w", err)
		}
		if a.Author.SecUID == "" {
			return domain.CanonicalLink{}, fmt.Errorf("作品未返回作者 sec_uid，无法订阅")
		}
		return domain.CanonicalLink{URL: douyin.AuthorURL(a.Author.SecUID), Mode: "profile", StableID: a.Author.SecUID, Name: a.Author.Nickname}, nil
	}
}

// douyinName 为新建表单解析目录名称：作者链接读资料，作品链接读作品作者。
func (c CLI) douyinName(ctx context.Context, raw string) (string, error) {
	link, err := c.douyin.client.Resolve(ctx, raw)
	if err != nil {
		return "", err
	}
	if link.Type == douyin.LinkAuthor {
		author, err := c.douyin.client.Profile(ctx, link.SecUID, nil)
		return author.Nickname, err
	}
	a, err := c.douyin.aweme(ctx, link.AwemeID, link.Kind, false, func(string) {})
	return a.Author.Nickname, err
}

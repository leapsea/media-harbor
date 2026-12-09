package domain

import (
	"context"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// PostTask 是帖子任务；清单完整且所有期望的下载资源任务完成后才标记完成。
// 生产者尚未确认资源总数时保持清单待确认，不凭已发现条目判定完成。
type PostTask struct {
	ID               int64     `json:"id"`
	SubscriptionID   int64     `json:"subscription_id"`
	RemoteID         string    `json:"remote_id"`
	URL              string    `json:"url"`
	Title            string    `json:"title"`
	Status           string    `json:"status"`
	Kinds            []string  `json:"kinds"`
	ManifestComplete bool      `json:"manifest_complete"`
	Expected         int       `json:"expected"`
	Completed        int       `json:"completed"`
	Error            string    `json:"error,omitempty"`
	UpdatedAt        time.Time `json:"updated_at"`
}

// DownloadItem 是下载资源任务；一个轮播资源或视频的一个可选产物拥有独立持久状态。
// ContentID 关联资源文件集合及其执行记录，下载路径由该集合管理。
type DownloadItem struct {
	ID        int64            `json:"id"`
	PostID    int64            `json:"post_id"`
	ContentID int64            `json:"content_id"`
	Progress  TransferProgress `json:"progress"`
	Required  bool             `json:"required"`
	Kind      string           `json:"kind"`
	Status    string           `json:"status"`
	Outcome   string           `json:"outcome,omitempty"`
	Error     string           `json:"error,omitempty"`
	Paths     []string         `json:"paths"`
	UpdatedAt time.Time        `json:"updated_at"`
}

// PostIdentity 统一 URL 的短码/视频 ID，不让轮播序号、追踪参数或 URL 别名拆散帖子任务。
func PostIdentity(platform string, item Content) string {
	u, err := url.Parse(item.URL)
	if err == nil {
		parts := strings.Split(strings.Trim(u.Path, "/"), "/")
		if platform == "instagram" && len(parts) > 1 && (parts[0] == "p" || parts[0] == "reel" || parts[0] == "reels" || parts[0] == "tv") {
			return parts[1]
		}
		if platform == "youtube" {
			if id := u.Query().Get("v"); id != "" {
				return id
			}
			if u.Hostname() == "youtu.be" && len(parts) > 0 {
				return parts[0]
			}
			if len(parts) > 1 && (parts[0] == "shorts" || parts[0] == "live" || parts[0] == "embed") {
				return parts[1]
			}
		}
	}
	if platform == "instagram" {
		return strings.TrimSuffix(item.RemoteID, "-"+strconv.Itoa(item.Asset))
	}
	return item.RemoteID
}

// ExpectedKinds 描述用户选择的产物；字幕不存在等结果由执行器显式记录 unavailable。
func ExpectedKinds(platform string, o YouTubeOptions) []string {
	// 抖音一条作品作为一个媒体集合下载，视频、图集与背景音乐共用 media 资源。
	if platform == "instagram" || platform == "douyin" {
		return []string{"media"}
	}
	kinds := []string{}
	if o.Video || o.ExtractAudio {
		kinds = append(kinds, "video")
	}
	if o.Metadata {
		kinds = append(kinds, "metadata")
	}
	if o.Comments {
		kinds = append(kinds, "comments")
	}
	if o.Subtitles || o.AutoSubtitles {
		kinds = append(kinds, "subtitles")
	}
	if o.Thumbnail {
		kinds = append(kinds, "thumbnail")
	}
	if o.ExtraAudio {
		kinds = append(kinds, "audio")
	}
	if o.ExtractAudio {
		kinds = append(kinds, "extracted")
	}
	return kinds
}

// PostGate 由应用服务核对帖子任务，SDK 只报告原始帖子身份并执行返回的 continue/skip/stop。
type PostCandidate struct {
	RemoteID string
	URL      string
}
type PostGate func(PostCandidate) (string, error)
type postGateKey struct{}

func WithPostGate(ctx context.Context, gate PostGate) context.Context {
	return context.WithValue(ctx, postGateKey{}, gate)
}
func GatePost(ctx context.Context, post PostCandidate) (string, error) {
	if gate, ok := ctx.Value(postGateKey{}).(PostGate); ok {
		return gate(post)
	}
	return "continue", nil
}

// PostScanner 声明扫描器在资源解析前支持帖子任务核对。
type PostScanner interface{ SupportsPostTasks() bool }

// PostDownloadRow 是任务详情唯一的数据源，帖子任务与下载资源任务为主体，执行账本只提供操作与排序信息。
type PostDownloadRow struct {
	// 详情投影保留完整帖子任务与下载资源任务；Content/Task 只携带媒体类型、操作 ID 与执行时间。
	// 文件集合和日志由各自页面读取，不为每个下载资源任务重复反序列化。
	Post     PostTask
	Download DownloadItem
	Content  Content
	Task     Task
}

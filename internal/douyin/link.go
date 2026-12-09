package douyin

import (
	"net/url"
	"regexp"
	"strings"
)

// 链接类型：作品、作者主页，或需要跟随跳转的短链接。
const (
	LinkContent = "content"
	LinkAuthor  = "author"
	LinkShort   = "short"
)

// Link 是分享文案中识别出的抖音地址；作品以 aweme_id、作者以 sec_uid 作为外部 ID。
type Link struct {
	Type    string
	URL     string
	AwemeID string
	Kind    string // 作品地址中可见的类型：video 或 images
	SecUID  string
}

var (
	urlPattern   = regexp.MustCompile(`https?://[^\s，。！？、“”"'<>（）()【】]+`)
	contentPath  = regexp.MustCompile(`/(?:share/)?(video|note|slides)/(\d{8,25})`)
	authorPath   = regexp.MustCompile(`/(?:share/)?user/([A-Za-z0-9_\-.]{10,})`)
	modalPattern = regexp.MustCompile(`(?:^|[?&])(?:modal_id|vid)=(\d{8,25})`)
)

// ExtractURL 从分享口令或文案中取出第一个地址，用户可直接粘贴整段分享文本。
func ExtractURL(text string) string {
	return strings.TrimRight(urlPattern.FindString(strings.TrimSpace(text)), ".,;:!?")
}

// IsDouyinHost 判断地址是否属于抖音主站、分享站或短链域名。
func IsDouyinHost(host string) bool {
	host = strings.ToLower(host)
	return host == "douyin.com" || strings.HasSuffix(host, ".douyin.com") || host == "iesdouyin.com" || strings.HasSuffix(host, ".iesdouyin.com")
}

// ParseLink 只做本地识别，不访问网络；短链接需要 Client.Expand 展开后再次识别。
func ParseLink(raw string) (Link, bool) {
	address := ExtractURL(raw)
	if address == "" {
		address = strings.TrimSpace(raw)
	}
	u, err := url.Parse(address)
	if err != nil || u.Host == "" || !IsDouyinHost(u.Hostname()) {
		return Link{}, false
	}
	link := Link{URL: address}
	if m := contentPath.FindStringSubmatch(u.Path); m != nil {
		link.Type, link.AwemeID, link.Kind = LinkContent, m[2], KindVideo
		if m[1] != "video" {
			link.Kind = KindImages
		}
		return link, true
	}
	if m := modalPattern.FindStringSubmatch(u.RawQuery); m != nil {
		link.Type, link.AwemeID, link.Kind = LinkContent, m[1], KindVideo
		return link, true
	}
	if m := authorPath.FindStringSubmatch(u.Path); m != nil && m[1] != "self" {
		link.Type, link.SecUID = LinkAuthor, m[1]
		if q := u.Query().Get("sec_uid"); q != "" {
			link.SecUID = q
		}
		return link, true
	}
	if q := u.Query().Get("sec_uid"); q != "" {
		link.Type, link.SecUID = LinkAuthor, q
		return link, true
	}
	// v.douyin.com 等短链与其他无法本地识别的抖音地址都需要跟随跳转。
	link.Type = LinkShort
	return link, true
}

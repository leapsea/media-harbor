package douyin

import (
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"time"
)

// 作品类型：视频，或图集（含静态图、实况与视频片段）。
const (
	KindVideo  = "video"
	KindImages = "images"
)

// Author 以 sec_uid 作为稳定外部 ID；数字 uid 会变化，不用于关联。
type Author struct {
	SecUID    string `json:"sec_uid"`
	UID       string `json:"uid,omitempty"`
	Nickname  string `json:"nickname"`
	AvatarURL string `json:"avatar_url,omitempty"`
}

// Stream 是一个可下载媒体的候选地址，按优先级排列，第一个失效时依次尝试后续地址。
type Stream struct {
	URLs    []string `json:"urls"`
	Width   int      `json:"width,omitempty"`
	Height  int      `json:"height,omitempty"`
	Bitrate int64    `json:"bitrate,omitempty"`
	Codec   string   `json:"codec,omitempty"`
}

// Image 是图集中的一页；Live 非空表示实况或视频片段。
type Image struct {
	URLs   []string `json:"urls"`
	Width  int      `json:"width,omitempty"`
	Height int      `json:"height,omitempty"`
	Live   *Stream  `json:"live,omitempty"`
}

// Aweme 是一条作品解析后的下载描述，与接口原始结构解耦。
type Aweme struct {
	ID          string    `json:"aweme_id"`
	Kind        string    `json:"kind"`
	Desc        string    `json:"desc"`
	CreateTime  time.Time `json:"create_time"`
	IsTop       bool      `json:"is_top"`
	Unavailable bool      `json:"unavailable"`
	Author      Author    `json:"author"`
	Video       *Stream   `json:"video,omitempty"`
	Images      []Image   `json:"images,omitempty"`
	Music       *Stream   `json:"music,omitempty"`
	MusicTitle  string    `json:"music_title,omitempty"`
}

// WebURL 是跳转原始作品的地址；图集使用 /note/，视频使用 /video/。
func (a Aweme) WebURL() string { return ContentURL(a.ID, a.Kind) }

// ContentURL 生成作品规范地址。
func ContentURL(id, kind string) string {
	if kind == KindImages {
		return "https://www.douyin.com/note/" + id
	}
	return "https://www.douyin.com/video/" + id
}

// AuthorURL 生成作者主页规范地址。
func AuthorURL(secUID string) string { return "https://www.douyin.com/user/" + secUID }

// flexString 同时接受 JSON 字符串和数字，平台对同一 ID 字段的类型并不稳定。
type flexString string

func (f *flexString) UnmarshalJSON(b []byte) error {
	if string(b) == "null" {
		return nil
	}
	if len(b) > 0 && b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		*f = flexString(s)
		return nil
	}
	*f = flexString(strings.TrimSpace(string(b)))
	return nil
}

// flexInt 同时接受数字、数字字符串与布尔值。
type flexInt int64

func (f *flexInt) UnmarshalJSON(b []byte) error {
	text := strings.Trim(string(b), `"`)
	switch text {
	case "null", "":
		return nil
	case "true":
		*f = 1
		return nil
	case "false":
		*f = 0
		return nil
	}
	var n json.Number = json.Number(text)
	v, err := n.Int64()
	if err != nil {
		fv, ferr := n.Float64()
		if ferr != nil {
			return nil
		}
		v = int64(fv)
	}
	*f = flexInt(v)
	return nil
}

type rawAddr struct {
	URI      string   `json:"uri"`
	URLList  []string `json:"url_list"`
	Width    flexInt  `json:"width"`
	Height   flexInt  `json:"height"`
	DataSize flexInt  `json:"data_size"`
}

type rawVideo struct {
	PlayAddr     *rawAddr `json:"play_addr"`
	PlayAddrH264 *rawAddr `json:"play_addr_h264"`
	BitRate      []struct {
		BitRate  flexInt `json:"bit_rate"`
		IsH265   flexInt `json:"is_h265"`
		GearName string  `json:"gear_name"`
		Format   string  `json:"format"`
		PlayAddr rawAddr `json:"play_addr"`
	} `json:"bit_rate"`
	Width  flexInt `json:"width"`
	Height flexInt `json:"height"`
}

type rawImage struct {
	URLList         []string  `json:"url_list"`
	DownloadURLList []string  `json:"download_url_list"`
	Width           flexInt   `json:"width"`
	Height          flexInt   `json:"height"`
	Video           *rawVideo `json:"video"`
	ClipType        flexInt   `json:"clip_type"`
	LivePhotoType   flexInt   `json:"live_photo_type"`
}

type rawAweme struct {
	AwemeID    flexString `json:"aweme_id"`
	Desc       string     `json:"desc"`
	CreateTime flexInt    `json:"create_time"`
	IsTop      flexInt    `json:"is_top"`
	Author     *struct {
		SecUID      string     `json:"sec_uid"`
		UID         flexString `json:"uid"`
		Nickname    string     `json:"nickname"`
		AvatarThumb *rawAddr   `json:"avatar_thumb"`
	} `json:"author"`
	Video  *rawVideo  `json:"video"`
	Images []rawImage `json:"images"`
	Music  *struct {
		Title   string   `json:"title"`
		PlayURL *rawAddr `json:"play_url"`
	} `json:"music"`
	Status *struct {
		IsDelete      flexInt `json:"is_delete"`
		PrivateStatus flexInt `json:"private_status"`
	} `json:"status"`
}

// cleanVideoURL 把带水印路径替换为无水印播放路径。
func cleanVideoURL(raw string) string {
	raw = strings.Replace(raw, "/playwm/", "/play/", 1)
	if strings.HasPrefix(raw, "//") {
		raw = "https:" + raw
	}
	return raw
}

// upgradeRatio 为 snssdk 播放地址追加 1080p 候选；原分辨率地址保留为后备。
func upgradeRatio(raw string) []string {
	u, err := url.Parse(raw)
	if err != nil || !strings.Contains(u.Path, "/aweme/v1/play/") {
		return []string{raw}
	}
	q := u.Query()
	if q.Get("ratio") == "1080p" {
		return []string{raw}
	}
	q.Set("ratio", "1080p")
	q.Del("logo_name")
	u.RawQuery = q.Encode()
	return []string{u.String(), raw}
}

func appendUnique(list []string, values ...string) []string {
	for _, v := range values {
		if v == "" {
			continue
		}
		exists := false
		for _, old := range list {
			if old == v {
				exists = true
				break
			}
		}
		if !exists {
			list = append(list, v)
		}
	}
	return list
}

// selectVideo 优先选择码率最高的 H.264 档位，保证播放器兼容；其后依次为 H.264 播放地址与默认地址。
func selectVideo(v *rawVideo) *Stream {
	if v == nil {
		return nil
	}
	stream := &Stream{Width: int(v.Width), Height: int(v.Height)}
	type gear struct {
		bitrate int64
		h265    bool
		addr    rawAddr
	}
	gears := []gear{}
	for _, g := range v.BitRate {
		if len(g.PlayAddr.URLList) > 0 {
			gears = append(gears, gear{int64(g.BitRate), g.IsH265 == 1, g.PlayAddr})
		}
	}
	sort.SliceStable(gears, func(i, j int) bool {
		if gears[i].h265 != gears[j].h265 {
			return !gears[i].h265
		}
		return gears[i].bitrate > gears[j].bitrate
	})
	for i, g := range gears {
		if g.h265 {
			continue
		}
		if i == 0 {
			stream.Bitrate, stream.Codec = g.bitrate, "h264"
			if g.addr.Width > 0 {
				stream.Width, stream.Height = int(g.addr.Width), int(g.addr.Height)
			}
		}
		for _, u := range g.addr.URLList {
			stream.URLs = appendUnique(stream.URLs, upgradeRatio(cleanVideoURL(u))...)
		}
	}
	for _, addr := range []*rawAddr{v.PlayAddrH264, v.PlayAddr} {
		if addr == nil {
			continue
		}
		for _, u := range addr.URLList {
			stream.URLs = appendUnique(stream.URLs, upgradeRatio(cleanVideoURL(u))...)
		}
	}
	if len(stream.URLs) == 0 {
		return nil
	}
	if stream.Codec == "" {
		stream.Codec = "h264"
	}
	return stream
}

// selectImage 优先 url_list 中的无水印地址；download_url_list 常带 dy-water 水印，仅作最后选择。
func selectImage(img rawImage) Image {
	clean, marked := []string{}, []string{}
	for _, u := range img.URLList {
		if strings.Contains(u, "dy-water") {
			marked = append(marked, u)
		} else {
			clean = append(clean, u)
		}
	}
	sort.SliceStable(clean, func(i, j int) bool {
		return isJPEG(clean[i]) && !isJPEG(clean[j])
	})
	urls := appendUnique(appendUnique(clean, marked...), img.DownloadURLList...)
	out := Image{URLs: urls, Width: int(img.Width), Height: int(img.Height)}
	if img.Video != nil {
		out.Live = selectVideo(img.Video)
	}
	return out
}

func isJPEG(u string) bool {
	lower := strings.ToLower(u)
	return strings.Contains(lower, ".jpeg") || strings.Contains(lower, ".jpg")
}

// parseAweme 把接口或分享页中的作品对象转换为下载描述。
func parseAweme(raw json.RawMessage) (Aweme, error) {
	var r rawAweme
	if err := json.Unmarshal(raw, &r); err != nil {
		return Aweme{}, fmt.Errorf("%w：作品 JSON 无法解析：%v", ErrLayoutChanged, err)
	}
	if r.AwemeID == "" {
		return Aweme{}, fmt.Errorf("%w：缺少 aweme_id", ErrLayoutChanged)
	}
	a := Aweme{ID: string(r.AwemeID), Desc: strings.TrimSpace(r.Desc), IsTop: r.IsTop == 1, Kind: KindVideo}
	if r.CreateTime > 0 {
		a.CreateTime = time.Unix(int64(r.CreateTime), 0)
	}
	if r.Author != nil {
		a.Author = Author{SecUID: r.Author.SecUID, UID: string(r.Author.UID), Nickname: r.Author.Nickname}
		if r.Author.AvatarThumb != nil && len(r.Author.AvatarThumb.URLList) > 0 {
			a.Author.AvatarURL = r.Author.AvatarThumb.URLList[0]
		}
	}
	if r.Status != nil && (r.Status.IsDelete == 1 || r.Status.PrivateStatus != 0) {
		a.Unavailable = true
	}
	if r.Music != nil && r.Music.PlayURL != nil && len(r.Music.PlayURL.URLList) > 0 {
		a.Music = &Stream{URLs: append([]string{}, r.Music.PlayURL.URLList...), Codec: "mp3"}
		a.MusicTitle = r.Music.Title
	}
	if len(r.Images) > 0 {
		a.Kind = KindImages
		for _, img := range r.Images {
			parsed := selectImage(img)
			if len(parsed.URLs) == 0 && parsed.Live == nil {
				continue
			}
			a.Images = append(a.Images, parsed)
		}
		if len(a.Images) == 0 && !a.Unavailable {
			return a, fmt.Errorf("%w：图集作品缺少图片地址", ErrLayoutChanged)
		}
		return a, nil
	}
	a.Video = selectVideo(r.Video)
	if a.Video == nil && !a.Unavailable {
		return a, fmt.Errorf("%w：视频作品缺少播放地址", ErrLayoutChanged)
	}
	return a, nil
}

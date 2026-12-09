package douyin

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestParseLink(t *testing.T) {
	cases := []struct {
		in, typ, id, kind, sec string
	}{
		{"7.43 复制打开抖音，看看【作者的作品】一段描述 https://v.douyin.com/iAbCdEf/ 1@2.com :8pm", LinkShort, "", "", ""},
		{"https://www.douyin.com/video/7712737964660477224?previous_page=app_code_link", LinkContent, "7712737964660477224", KindVideo, ""},
		{"https://www.douyin.com/note/7712737964660477224", LinkContent, "7712737964660477224", KindImages, ""},
		{"https://www.iesdouyin.com/share/slides/7712737964660477224/", LinkContent, "7712737964660477224", KindImages, ""},
		{"https://www.douyin.com/jingxuan?modal_id=7712737964660477224", LinkContent, "7712737964660477224", KindVideo, ""},
		{"https://www.douyin.com/user/MS4wLjABAAAAA_GQLUmv6kfmHaqOwyg3zn?from_tab_name=main", LinkAuthor, "", "", "MS4wLjABAAAAA_GQLUmv6kfmHaqOwyg3zn"},
		{"https://www.iesdouyin.com/share/user/MS4wLjABAAAAxyz1234567890", LinkAuthor, "", "", "MS4wLjABAAAAxyz1234567890"},
	}
	for _, c := range cases {
		link, ok := ParseLink(c.in)
		if !ok || link.Type != c.typ || link.AwemeID != c.id || link.Kind != c.kind || link.SecUID != c.sec {
			t.Fatalf("ParseLink(%q)=%+v %v", c.in, link, ok)
		}
	}
	if _, ok := ParseLink("https://www.youtube.com/watch?v=x"); ok {
		t.Fatal("非抖音地址不应识别")
	}
	if link, _ := ParseLink("https://www.douyin.com/user/self"); link.Type != LinkShort {
		t.Fatalf("个人中心不是作者地址：%+v", link)
	}
}

// 视频优先选择码率最高的 H.264 档位，并去除水印路径。
func TestParseAwemeVideo(t *testing.T) {
	raw := `{"aweme_id":"7001","desc":"标题行\n第二行","create_time":1795770000,"is_top":1,
"author":{"sec_uid":"MS4wSEC","uid":123,"nickname":"作者"},
"video":{"width":720,"height":1280,
 "play_addr":{"url_list":["https://aweme.snssdk.com/aweme/v1/playwm/?line=0&ratio=720p&video_id=v02"]},
 "bit_rate":[
  {"bit_rate":900000,"is_h265":1,"play_addr":{"url_list":["https://cdn/h265.mp4"]}},
  {"bit_rate":500000,"is_h265":0,"play_addr":{"url_list":["https://cdn/low.mp4"],"width":540,"height":960}},
  {"bit_rate":800000,"is_h265":0,"play_addr":{"url_list":["https://cdn/high.mp4"],"width":1080,"height":1920}}]},
"music":{"title":"原声","play_url":{"url_list":["https://cdn/music.mp3"]}}}`
	a, err := parseAweme(json.RawMessage(raw))
	if err != nil {
		t.Fatal(err)
	}
	if a.Kind != KindVideo || !a.IsTop || a.Author.UID != "123" || a.CreateTime.Unix() != 1795770000 {
		t.Fatalf("元数据错误：%+v", a)
	}
	if a.Video.URLs[0] != "https://cdn/high.mp4" || a.Video.Width != 1080 || a.Video.Bitrate != 800000 {
		t.Fatalf("应优先最高码率 H.264：%+v", a.Video)
	}
	for _, u := range a.Video.URLs {
		if strings.Contains(u, "h265") || strings.Contains(u, "playwm") {
			t.Fatalf("候选地址包含 H.265 或水印：%v", a.Video.URLs)
		}
	}
	if !strings.Contains(strings.Join(a.Video.URLs, " "), "ratio=1080p") {
		t.Fatalf("播放地址应追加 1080p 候选：%v", a.Video.URLs)
	}
	if a.WebURL() != "https://www.douyin.com/video/7001" {
		t.Fatal(a.WebURL())
	}
}

// 图集保留无水印图片与实况视频；带 dy-water 的地址只作后备。
func TestParseAwemeImages(t *testing.T) {
	raw := `{"aweme_id":"7002","desc":"","images":[
 {"url_list":["https://p/a~tplv-dy-water-v2.webp","https://p/a~tplv.webp","https://p/a~tplv.jpeg"],"download_url_list":["https://p/d.jpeg"],"width":1080,"height":1440},
 {"url_list":["https://p/b.jpeg"],"live_photo_type":1,"clip_type":5,"video":{"play_addr":{"url_list":["https://cdn/live.mp4"]}}}],
 "video":{"play_addr":{"url_list":["https://cdn/bgm.mp3"]}},
 "music":{"play_url":{"url_list":["https://cdn/music.mp3"]}}}`
	a, err := parseAweme(json.RawMessage(raw))
	if err != nil {
		t.Fatal(err)
	}
	if a.Kind != KindImages || len(a.Images) != 2 || a.Video != nil {
		t.Fatalf("图集解析错误：%+v", a)
	}
	if a.Images[0].URLs[0] != "https://p/a~tplv.jpeg" || a.Images[0].URLs[len(a.Images[0].URLs)-1] != "https://p/d.jpeg" {
		t.Fatalf("图片地址顺序错误：%v", a.Images[0].URLs)
	}
	if a.Images[1].Live == nil || a.Images[1].Live.URLs[0] != "https://cdn/live.mp4" {
		t.Fatalf("实况视频缺失：%+v", a.Images[1])
	}
	if a.Music == nil || a.WebURL() != "https://www.douyin.com/note/7002" {
		t.Fatalf("背景音乐或地址错误：%+v", a)
	}
}

func TestParseSharePage(t *testing.T) {
	page := `<html><script>window._ROUTER_DATA = {"loaderData":{"video_layout":null,"video_(id)/page":{"videoInfoRes":{"item_list":[{"aweme_id":"7003","desc":"d","author":{"sec_uid":"S"},"video":{"play_addr":{"url_list":["https://aweme.snssdk.com/aweme/v1/playwm/?video_id=v1&ratio=720p"]}}}],"filter_list":[]}}}};</script></html>`
	a, err := parseSharePage([]byte(page))
	if err != nil || a.ID != "7003" || a.Author.SecUID != "S" {
		t.Fatalf("分享页解析失败：%+v %v", a, err)
	}
	gone := `<script>window._ROUTER_DATA = {"loaderData":{"p":{"videoInfoRes":{"item_list":[],"filter_list":[{"filter_reason":"SYSTEM_ITEM_NOT_EXIST"}]}}}}</script>`
	if _, err = parseSharePage([]byte(gone)); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("被过滤作品应返回不可访问：%v", err)
	}
	if _, err = parseSharePage([]byte(`<html></html>`)); !errors.Is(err, ErrRiskControl) {
		t.Fatalf("缺少数据应归为风控：%v", err)
	}
}

func TestProfileForUserAgent(t *testing.T) {
	p := profileFor("Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36")
	if p.browserName != "Chrome" || p.browserVersion != "131.0.0.0" || p.osName != "Mac OS" || p.osVersion != "10.15.7" || p.platform != "MacIntel" {
		t.Fatalf("UA 解析错误：%+v", p)
	}
}

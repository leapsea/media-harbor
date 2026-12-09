package storage

import (
	"path/filepath"
	"testing"
	"time"

	"media-harbor/internal/config"
	"media-harbor/internal/douyin"
)

// 作品与媒体地址可完整往返，超过有效期的地址不再复用。
func TestDouyinAwemeCacheRoundTrip(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "media.db"), config.Defaults())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	a := douyin.Aweme{ID: "7002", Kind: douyin.KindImages, Desc: "图集", CreateTime: time.Unix(1795770000, 0),
		Author: douyin.Author{SecUID: "SEC", Nickname: "作者"},
		Images: []douyin.Image{{URLs: []string{"https://p/a.jpeg"}}, {URLs: []string{"https://p/b.jpeg"}, Live: &douyin.Stream{URLs: []string{"https://cdn/live.mp4"}}}},
		Music:  &douyin.Stream{URLs: []string{"https://cdn/m.mp3"}}}
	if err = s.SaveAweme(a, time.Now()); err != nil {
		t.Fatal(err)
	}
	got, ok, err := s.CachedAweme("7002", time.Hour)
	if err != nil || !ok {
		t.Fatalf("应命中缓存：%v %v", ok, err)
	}
	if got.Author.Nickname != "作者" || len(got.Images) != 2 || got.Images[1].Live == nil || got.Music == nil || !got.CreateTime.Equal(a.CreateTime) {
		t.Fatalf("往返结果不一致：%+v", got)
	}
	if err = s.SaveAweme(a, time.Now().Add(-2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ = s.CachedAweme("7002", time.Hour); ok {
		t.Fatal("过期地址不应复用")
	}
}

// 已入队的作品不会被后续基线标记降级；删除订阅同时清理订阅状态。
func TestDouyinWatchState(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "media.db"), config.Defaults())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err = s.MarkSeen(9, []string{"a"}, douyin.SeenQueued); err != nil {
		t.Fatal(err)
	}
	if err = s.MarkSeen(9, []string{"a", "b"}, douyin.SeenBaseline); err != nil {
		t.Fatal(err)
	}
	seen, err := s.WatchSeen(9)
	if err != nil || seen["a"] != douyin.SeenQueued || seen["b"] != douyin.SeenBaseline {
		t.Fatalf("已见状态错误：%v %v", seen, err)
	}
	baseline := time.Now().Truncate(time.Second)
	if err = s.SaveWatch(douyin.Watch{SubscriptionID: 9, SecUID: "SEC", BaselineAt: baseline, LastNew: 2}); err != nil {
		t.Fatal(err)
	}
	w, err := s.Watch(9)
	if err != nil || !w.BaselineAt.Equal(baseline) || w.LastNew != 2 {
		t.Fatalf("订阅状态往返错误：%+v %v", w, err)
	}
	if err = s.DeleteSubscription(9); err != nil {
		t.Fatal(err)
	}
	if seen, _ = s.WatchSeen(9); len(seen) != 0 {
		t.Fatalf("删除订阅应清理已见作品：%v", seen)
	}
	if w, _ = s.Watch(9); !w.BaselineAt.IsZero() {
		t.Fatalf("删除订阅应清理检查状态：%+v", w)
	}
}

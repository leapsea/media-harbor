package storage

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"media-harbor/internal/douyin"
)

// 本文件实现 douyin.Store；dy_ 表与通用表之间没有外键，删除订阅时由 DeleteSubscription 显式清理。

func formatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

func parseTime(v string) time.Time {
	t, _ := time.Parse(time.RFC3339Nano, v)
	return t
}

// SaveAuthor 以 sec_uid 幂等更新作者昵称与头像。
func (s *Store) SaveAuthor(a douyin.Author) error {
	if a.SecUID == "" {
		return nil
	}
	_, err := s.db.Exec(`INSERT INTO dy_authors(sec_uid,uid,nickname,avatar_url,updated_at) VALUES(?,?,?,?,?)
ON CONFLICT(sec_uid) DO UPDATE SET uid=excluded.uid,nickname=excluded.nickname,avatar_url=excluded.avatar_url,updated_at=excluded.updated_at`,
		a.SecUID, a.UID, a.Nickname, a.AvatarURL, formatTime(time.Now()))
	return err
}

type mediaRow struct {
	idx        int
	kind       string
	stream     douyin.Stream
	resolvedAt string
}

// SaveAweme 在一个事务内写入作品与全部媒体地址；重新解析时整体替换该作品的地址缓存。
func (s *Store) SaveAweme(a douyin.Aweme, resolvedAt time.Time) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if a.Author.SecUID != "" {
		if _, err = tx.Exec(`INSERT INTO dy_authors(sec_uid,uid,nickname,avatar_url,updated_at) VALUES(?,?,?,?,?)
ON CONFLICT(sec_uid) DO UPDATE SET uid=CASE WHEN excluded.uid<>'' THEN excluded.uid ELSE dy_authors.uid END,
nickname=CASE WHEN excluded.nickname<>'' THEN excluded.nickname ELSE dy_authors.nickname END,
avatar_url=CASE WHEN excluded.avatar_url<>'' THEN excluded.avatar_url ELSE dy_authors.avatar_url END,updated_at=excluded.updated_at`,
			a.Author.SecUID, a.Author.UID, a.Author.Nickname, a.Author.AvatarURL, formatTime(time.Now())); err != nil {
			return err
		}
	}
	created := int64(0)
	if !a.CreateTime.IsZero() {
		created = a.CreateTime.Unix()
	}
	if _, err = tx.Exec(`INSERT INTO dy_awemes(aweme_id,sec_uid,kind,title,create_time,is_top,unavailable,music_title,fetched_at) VALUES(?,?,?,?,?,?,?,?,?)
ON CONFLICT(aweme_id) DO UPDATE SET sec_uid=excluded.sec_uid,kind=excluded.kind,title=excluded.title,create_time=excluded.create_time,
is_top=excluded.is_top,unavailable=excluded.unavailable,music_title=excluded.music_title,fetched_at=excluded.fetched_at`,
		a.ID, a.Author.SecUID, a.Kind, a.Desc, created, boolInt(a.IsTop), boolInt(a.Unavailable), a.MusicTitle, formatTime(resolvedAt)); err != nil {
		return err
	}
	if _, err = tx.Exec("DELETE FROM dy_media WHERE aweme_id=?", a.ID); err != nil {
		return err
	}
	rows := []mediaRow{}
	if a.Video != nil {
		rows = append(rows, mediaRow{0, "video", *a.Video, ""})
	}
	for i, img := range a.Images {
		rows = append(rows, mediaRow{i, "image", douyin.Stream{URLs: img.URLs, Width: img.Width, Height: img.Height}, ""})
		if img.Live != nil {
			rows = append(rows, mediaRow{i, "live", *img.Live, ""})
		}
	}
	if a.Music != nil {
		rows = append(rows, mediaRow{0, "music", *a.Music, ""})
	}
	for _, row := range rows {
		urls, err := json.Marshal(row.stream.URLs)
		if err != nil {
			return err
		}
		if _, err = tx.Exec("INSERT INTO dy_media(aweme_id,idx,kind,urls,codec,bitrate,width,height,resolved_at) VALUES(?,?,?,?,?,?,?,?,?)",
			a.ID, row.idx, row.kind, string(urls), row.stream.Codec, row.stream.Bitrate, row.stream.Width, row.stream.Height, formatTime(resolvedAt)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

// CachedAweme 从 dy_ 表还原作品；媒体地址解析时间超过 maxAge 时视为失效，调用方重新请求详情。
func (s *Store) CachedAweme(id string, maxAge time.Duration) (douyin.Aweme, bool, error) {
	var a douyin.Aweme
	var created int64
	var top, unavailable int
	var fetched string
	err := s.db.QueryRow(`SELECT w.aweme_id,w.sec_uid,w.kind,w.title,w.create_time,w.is_top,w.unavailable,w.music_title,w.fetched_at,
COALESCE(au.nickname,''),COALESCE(au.uid,'') FROM dy_awemes w LEFT JOIN dy_authors au ON au.sec_uid=w.sec_uid WHERE w.aweme_id=?`, id).
		Scan(&a.ID, &a.Author.SecUID, &a.Kind, &a.Desc, &created, &top, &unavailable, &a.MusicTitle, &fetched, &a.Author.Nickname, &a.Author.UID)
	if errors.Is(err, sql.ErrNoRows) {
		return a, false, nil
	}
	if err != nil {
		return a, false, err
	}
	if time.Since(parseTime(fetched)) > maxAge {
		return a, false, nil
	}
	if created > 0 {
		a.CreateTime = time.Unix(created, 0)
	}
	a.IsTop, a.Unavailable = top == 1, unavailable == 1
	rows, err := s.db.Query("SELECT idx,kind,urls,codec,bitrate,width,height FROM dy_media WHERE aweme_id=? ORDER BY idx,kind", id)
	if err != nil {
		return a, false, err
	}
	defer rows.Close()
	images := map[int]*douyin.Image{}
	maxIndex := -1
	for rows.Next() {
		var idx int
		var kind, urls string
		var st douyin.Stream
		if err = rows.Scan(&idx, &kind, &urls, &st.Codec, &st.Bitrate, &st.Width, &st.Height); err != nil {
			return a, false, err
		}
		if err = json.Unmarshal([]byte(urls), &st.URLs); err != nil {
			return a, false, err
		}
		switch kind {
		case "video":
			v := st
			a.Video = &v
		case "music":
			m := st
			a.Music = &m
		case "image", "live":
			img := images[idx]
			if img == nil {
				img = &douyin.Image{}
				images[idx] = img
			}
			if kind == "image" {
				img.URLs, img.Width, img.Height = st.URLs, st.Width, st.Height
			} else {
				live := st
				img.Live = &live
			}
			maxIndex = max(maxIndex, idx)
		}
	}
	if err = rows.Err(); err != nil {
		return a, false, err
	}
	for i := 0; i <= maxIndex; i++ {
		if img := images[i]; img != nil {
			a.Images = append(a.Images, *img)
		}
	}
	return a, true, nil
}

// Watch 读取订阅检查状态；不存在时返回空状态，由首次检查建立。
func (s *Store) Watch(subscriptionID int64) (douyin.Watch, error) {
	w := douyin.Watch{SubscriptionID: subscriptionID}
	var baseline, checked string
	err := s.db.QueryRow("SELECT sec_uid,baseline_at,last_check_at,last_found,last_new,last_error FROM dy_watch WHERE subscription_id=?", subscriptionID).
		Scan(&w.SecUID, &baseline, &checked, &w.LastFound, &w.LastNew, &w.LastError)
	if errors.Is(err, sql.ErrNoRows) {
		return w, nil
	}
	w.BaselineAt, w.LastCheckAt = parseTime(baseline), parseTime(checked)
	return w, err
}

// SaveWatch 以订阅 ID 幂等写入检查结果。
func (s *Store) SaveWatch(w douyin.Watch) error {
	_, err := s.db.Exec(`INSERT INTO dy_watch(subscription_id,sec_uid,baseline_at,last_check_at,last_found,last_new,last_error) VALUES(?,?,?,?,?,?,?)
ON CONFLICT(subscription_id) DO UPDATE SET sec_uid=excluded.sec_uid,baseline_at=excluded.baseline_at,last_check_at=excluded.last_check_at,
last_found=excluded.last_found,last_new=excluded.last_new,last_error=excluded.last_error`,
		w.SubscriptionID, w.SecUID, formatTime(w.BaselineAt), formatTime(w.LastCheckAt), w.LastFound, w.LastNew, w.LastError)
	return err
}

// WatchSeen 返回订阅已见作品及其来源。
func (s *Store) WatchSeen(subscriptionID int64) (map[string]string, error) {
	rows, err := s.db.Query("SELECT aweme_id,state FROM dy_watch_items WHERE subscription_id=?", subscriptionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id, state string
		if err = rows.Scan(&id, &state); err != nil {
			return nil, err
		}
		out[id] = state
	}
	return out, rows.Err()
}

// MarkSeen 记录作品已见；已存在的基线记录在入队后升级为 queued，入队记录不会降级。
func (s *Store) MarkSeen(subscriptionID int64, ids []string, state string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := formatTime(time.Now())
	for _, id := range ids {
		if _, err = tx.Exec(`INSERT INTO dy_watch_items(subscription_id,aweme_id,state,seen_at) VALUES(?,?,?,?)
ON CONFLICT(subscription_id,aweme_id) DO UPDATE SET state=CASE WHEN dy_watch_items.state='queued' THEN 'queued' ELSE excluded.state END`,
			subscriptionID, id, state, now); err != nil {
			return err
		}
	}
	return tx.Commit()
}

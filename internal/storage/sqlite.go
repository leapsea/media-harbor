// Package storage 使用 SQLite 持久化任务状态及领域快照。
package storage

import (
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"media-harbor/internal/config"
	"media-harbor/internal/domain"
	_ "modernc.org/sqlite"
	"time"
)

// Store 保持单连接，事务中的订阅和任务关联由应用显式维护。
type Store struct {
	db *sql.DB
}

// Open 不自动重建数据库，更不会删除下载文件或 Cookie。
// WAL 与单连接适合当前单实例队列。
// 初始化采用当前 schema，默认设置仅写入一次，不改写已经保存的配置。
func Open(path string, defaults domain.Settings) (*Store, error) {
	db, e := sql.Open("sqlite", path)
	if e != nil {
		return nil, e
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db}
	_, e = db.Exec(schema)
	if e != nil {
		db.Close()
		return nil, e
	}
	b, _ := json.Marshal(defaults)
	_, e = db.Exec("INSERT OR IGNORE INTO app_settings(id,payload) VALUES(1,?)", b)
	if e != nil {
		db.Close()
		return nil, e
	}
	// 重启恢复属于当前运行生命周期，保留已下载位置与主动取消的状态。
	tasks, e := s.Tasks()
	if e != nil {
		return nil, e
	}
	for _, t := range tasks {
		if t.Status == "running" {
			t.Status = "queued"
			t.Error = "服务重启，等待继续执行"
			t.FinishedAt = time.Time{}
			// 下载索引保留文件位置，只恢复本次执行状态，不触碰已完成或主动取消任务。
			if t.ContentID != 0 {
				c, err := s.Content(t.ContentID)
				if err != nil {
					db.Close()
					return nil, err
				}
				c.Status = "queued"
				c.Error = ""
				if err = s.SaveContent(&c); err != nil {
					db.Close()
					return nil, err
				}
			}
			if e = s.SaveTask(&t); e != nil {
				return nil, e
			}
		}
	}
	if e = s.refreshUnfinishedPosts(); e != nil {
		db.Close()
		return nil, e
	}
	return s, nil
}

// Close 在服务停止后释放数据库连接。
func (s *Store) Close() error { return s.db.Close() }

// JSON 快照避免配置字段的重复转换，索引字段保留在关系列中。
//
//go:embed schema.sql
var schema string

// list 和 one 只在存储适配器内部共享序列化逻辑。
// 查询始终关闭 Rows，释放单连接供后续事务使用。
func list[T any](db *sql.DB, q string) ([]T, error) {
	return listArgs[T](db, q)
}

func listArgs[T any](db *sql.DB, q string, args ...any) ([]T, error) {
	rows, e := db.Query(q, args...)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []T{}
	for rows.Next() {
		var raw []byte
		var v T
		if e = rows.Scan(&raw); e != nil {
			return nil, e
		}
		if e = json.Unmarshal(raw, &v); e != nil {
			return nil, e
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// 查不到记录保留 sql.ErrNoRows，交由 API 映射状态。
func one[T any](db *sql.DB, q string, id int64) (T, error) {
	var v T
	var raw []byte
	e := db.QueryRow(q, id).Scan(&raw)
	if e == nil {
		e = json.Unmarshal(raw, &v)
	}
	return v, e
}

// 读取接口始终返回领域模型，HTTP 层无需了解 SQL。
// 按创建顺序倒序供订阅页面展示。
func (s *Store) Subscriptions() ([]domain.Subscription, error) {
	return list[domain.Subscription](s.db, "SELECT payload FROM subscriptions ORDER BY id DESC")
}

// 根据内部 ID 读取完整订阅配置。
func (s *Store) Subscription(id int64) (domain.Subscription, error) {
	return one[domain.Subscription](s.db, "SELECT payload FROM subscriptions WHERE id=?", id)
}

// Contents 返回完整下载索引，扫描去重和归档不受历史清空影响。
func (s *Store) Contents() ([]domain.Content, error) {
	return list[domain.Content](s.db, "SELECT payload FROM content_items ORDER BY id DESC")
}

// 工作任务只通过内部内容 ID 关联领域对象。
func (s *Store) Content(id int64) (domain.Content, error) {
	return one[domain.Content](s.db, "SELECT payload FROM content_items WHERE id=?", id)
}

// 调度器逆序遍历，使较早创建的任务先执行。
func (s *Store) Tasks() ([]domain.Task, error) {
	return list[domain.Task](s.db, "SELECT payload FROM tasks ORDER BY id DESC")
}

// TaskStatusCounts 直接聚合结构化状态列，仪表盘无需反序列化全部任务。
func (s *Store) TaskStatusCounts() (map[string]int, error) {
	rows, err := s.db.Query("SELECT status, COUNT(*) FROM tasks GROUP BY status")
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	counts := map[string]int{}
	for rows.Next() {
		var status string
		var count int
		if err := rows.Scan(&status, &count); err != nil {
			return nil, err
		}
		counts[status] = count
	}
	return counts, rows.Err()
}

// 运行完成前重新读取状态，尊重用户取消意图。
func (s *Store) Task(id int64) (domain.Task, error) {
	return one[domain.Task](s.db, "SELECT payload FROM tasks WHERE id=?", id)
}

// 单用户设置只有一条持久记录。
func (s *Store) Settings() (domain.Settings, error) {
	settings, err := one[domain.Settings](s.db, "SELECT payload FROM app_settings WHERE id=?", 1)
	// 仅为新增评论字段提供缺省值，不覆盖已有并发、休眠或下载偏好。
	settings.YouTube = config.CommentDefaults(settings.YouTube)
	// 旧设置缺少抖音字段时补默认值，已保存的其他平台配置保持原样。
	settings = config.PlatformDefaults(settings)
	// 历史资产：所有字段原样读取，新增评论字段的零值会成为无限抓取。
	return settings, err
}

// 保存整体设置快照，不与启动环境默认值合并。
func (s *Store) SaveSettings(v domain.Settings) error {
	b, e := json.Marshal(v)
	if e != nil {
		return e
	}
	_, e = s.db.Exec("UPDATE app_settings SET payload=? WHERE id=1", b)
	return e
}

// SaveSubscription 对主页使用博主稳定 ID，详情任务使用内容地址。
// 详情中返回的稳定 ID 可能属于作者，不能占用作者主页的唯一身份。
// 新记录取得主键后，把该主键写入领域快照。
// 更新身份和 JSON 在同一事务内提交。
func (s *Store) SaveSubscription(v *domain.Subscription) error {
	identity := v.URL
	if domain.TaskMode(v.Platform, v.URL) == "profile" && v.StableID != "" {
		identity = v.StableID
	}
	tx, e := s.db.Begin()
	if e != nil {
		return e
	}
	defer tx.Rollback()
	if v.ID == 0 {
		r, e := tx.Exec("INSERT INTO subscriptions(platform,identity,payload) VALUES(?,?, '{}')", v.Platform, identity)
		if e != nil {
			return e
		}
		v.ID, e = r.LastInsertId()
		if e != nil {
			return e
		}
	}
	b, e := json.Marshal(v)
	if e != nil {
		return e
	}
	_, e = tx.Exec("UPDATE subscriptions SET platform=?,identity=?,payload=? WHERE id=?", v.Platform, identity, b, v.ID)
	if e != nil {
		return e
	}
	return tx.Commit()
}

// 删除订阅只删除记录，已下载和已归档的文件继续保留。
// 无外键或触发器，相关记录在这个事务里显式清理。
func (s *Store) DeleteSubscription(id int64) error {
	tx, e := s.db.Begin()
	if e != nil {
		return e
	}
	defer tx.Rollback()
	// 抖音订阅状态与已见作品按订阅清理；作者、作品与媒体缓存可被其他订阅复用，保留。
	for _, q := range []string{"DELETE FROM download_history_cleared WHERE content_id IN (SELECT id FROM content_items WHERE subscription_id=?)", "DELETE FROM download_items WHERE post_id IN (SELECT id FROM post_tasks WHERE subscription_id=?)", "DELETE FROM post_tasks WHERE subscription_id=?", "DELETE FROM tasks WHERE subscription_id=?", "DELETE FROM content_items WHERE subscription_id=?", "DELETE FROM dy_watch_items WHERE subscription_id=?", "DELETE FROM dy_watch WHERE subscription_id=?", "DELETE FROM subscriptions WHERE id=?"} {
		// 历史资产：清理列表不含 dy_watch_items 与 dy_watch。
		if _, e = tx.Exec(q, id); e != nil {
			return e
		}
	}
	return tx.Commit()
}

// SaveContent 更新文件位置和下载状态；内容创建由事务接口完成。
func (s *Store) SaveContent(v *domain.Content) error {
	tx, e := s.db.Begin()
	if e != nil {
		return e
	}
	defer tx.Rollback()
	b, e := json.Marshal(v)
	if e != nil {
		return e
	}
	if _, e = tx.Exec("UPDATE content_items SET payload=? WHERE id=?", b, v.ID); e != nil {
		return e
	}
	if e = s.syncResources(tx, v.ID, v.Status, nil, v.Paths, v.Error); e != nil {
		return e
	}
	return tx.Commit()
}

// SaveTask 在同一事务内更新执行状态、下载资源任务和帖子任务完成聚合。
func (s *Store) SaveTask(v *domain.Task) error {
	tx, e := s.db.Begin()
	if e != nil {
		return e
	}
	defer tx.Rollback()
	b, e := json.Marshal(v)
	if e != nil {
		return e
	}
	if _, e = tx.Exec("UPDATE tasks SET status=?,payload=? WHERE id=?", v.Status, b, v.ID); e != nil {
		return e
	}
	if v.ContentID != 0 {
		if e = s.syncResources(tx, v.ContentID, v.Status, v.Progress, nil, v.Error); e != nil {
			return e
		}
	}
	return tx.Commit()
}

// insertTask 在调用者的事务中写入，扫描记录和下载任务同时提交。
// 活动任务唯一索引约束 queued 和 running，历史尝试仍保留。
func insertTask(tx *sql.Tx, t *domain.Task) error {
	r, e := tx.Exec("INSERT INTO tasks(subscription_id,content_id,kind,status,payload) VALUES(?,?,?,?, '{}')", t.SubscriptionID, t.ContentID, t.Kind, t.Status)
	if e != nil {
		return e
	}
	t.ID, e = r.LastInsertId()
	if e != nil {
		return e
	}
	b, e := json.Marshal(t)
	if e != nil {
		return e
	}
	_, e = tx.Exec("UPDATE tasks SET payload=? WHERE id=?", b, t.ID)
	return e
}

// Enqueue 为手动或定时扫描创建一条待执行记录。
func (s *Store) Enqueue(sid, cid int64, kind string) (domain.Task, error) {
	t := domain.Task{SubscriptionID: sid, ContentID: cid, Kind: kind, Status: "queued", CreatedAt: time.Now()}
	t.QueuedAt = t.CreatedAt
	tx, e := s.db.Begin()
	if e != nil {
		return t, e
	}
	defer tx.Rollback()
	if e = insertTask(tx, &t); e != nil {
		return t, e
	}
	return t, tx.Commit()
}

// AddContentAndTask 依靠内容唯一约束实现增量去重，不重下已完成内容。
// 重复内容直接返回，不更改已有失败或完成状态。
// 下载失败的重试由应用层显式操作。
func (s *Store) AddContentAndTask(sid int64, v domain.Content) error {
	_, err := s.addContentAndTask(sid, v, false)
	return err
}

// addContentAndTask 保留增量幂等性，全量则重用文件索引并创建新的覆盖下载尝试。
func (s *Store) addContentAndTask(sid int64, v domain.Content, overwrite bool) (bool, error) {
	tx, e := s.db.Begin()
	if e != nil {
		return false, e
	}
	defer tx.Rollback()
	if overwrite {
		// 初始化前的生产者即使晚到，也不能给新批次写入下载资源或执行。
		var latest int64
		if e = tx.QueryRow("SELECT COALESCE(MAX(id),0) FROM tasks WHERE subscription_id=? AND kind='full' AND content_id=0 AND json_extract(payload,'$.overwrite')=1", sid).Scan(&latest); e != nil {
			return false, e
		}
		if v.SourceTaskID == 0 || v.SourceTaskID != latest {
			return false, errors.New("全量下载不属于当前初始化批次")
		}
	}
	v.SubscriptionID = sid
	v.Status = "queued"
	v.Paths = []string{}
	r, e := tx.Exec("INSERT OR IGNORE INTO content_items(subscription_id,remote_id,payload) VALUES(?,?, '{}')", sid, v.RemoteID)
	if e != nil {
		return false, e
	}
	n, e := r.RowsAffected()
	if e != nil {
		return false, e
	}
	if n == 0 && !overwrite {
		return false, nil
	}
	if n == 0 {
		var raw []byte
		var old domain.Content
		if e = tx.QueryRow("SELECT payload FROM content_items WHERE subscription_id=? AND remote_id=?", sid, v.RemoteID).Scan(&raw); e != nil {
			return false, e
		}
		if e = json.Unmarshal(raw, &old); e != nil {
			return false, e
		}
		// 同一次扫描重复交付同一资源时，不重下也不插入第二条执行。
		var duplicate int
		if e = tx.QueryRow("SELECT COUNT(*) FROM tasks WHERE subscription_id=? AND content_id=? AND json_extract(payload,'$.source_task_id')=?", sid, old.ID, v.SourceTaskID).Scan(&duplicate); e != nil {
			return false, e
		}
		if duplicate > 0 {
			return false, nil
		}
		v.ID, v.Paths, v.Tags, v.Files, v.Archived = old.ID, old.Paths, old.Tags, old.Files, old.Archived
		if v.Published.IsZero() {
			v.Published = old.Published
		}
	} else {
		v.ID, e = r.LastInsertId()
	}
	if e != nil {
		return false, e
	}
	b, e := json.Marshal(v)
	if e != nil {
		return false, e
	}
	if _, e = tx.Exec("UPDATE content_items SET payload=? WHERE id=?", b, v.ID); e != nil {
		return false, e
	}
	// SQLite 内容编号可能复用；新内容不继承旧内容的历史清空状态。
	if _, e = tx.Exec("DELETE FROM download_history_cleared WHERE content_id=?", v.ID); e != nil {
		return false, e
	}
	t := domain.Task{SubscriptionID: sid, ContentID: v.ID, Kind: "download", Status: "queued", CreatedAt: time.Now(), Overwrite: overwrite}
	t.QueuedAt, t.SourceTaskID = t.CreatedAt, v.SourceTaskID
	if e = insertTask(tx, &t); e != nil {
		return false, e
	}
	if e = s.attachContent(tx, &v); e != nil {
		return false, e
	}
	if e = tx.Commit(); e != nil {
		return false, e
	}
	return true, nil
}

// RecordVersion 将运行依赖的版本与应用设置分开存储。
func (s *Store) RecordVersion(name, version string) error {
	_, e := s.db.Exec("INSERT INTO engine_versions VALUES(?,?,?) ON CONFLICT(name) DO UPDATE SET version=excluded.version,checked_at=excluded.checked_at", name, version, time.Now().Format(time.RFC3339))
	return e
}

// IsMissing 供 HTTP 层区分不存在的记录。
func IsMissing(e error) bool { return errors.Is(e, sql.ErrNoRows) }

// refreshUnfinishedPosts 按当前聚合规则重算未完成的帖子任务，旧版本留下的“子项全完成仍待处理”随启动修正。
func (s *Store) refreshUnfinishedPosts() error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rows, err := tx.Query("SELECT id FROM post_tasks WHERE json_extract(payload,'$.status')<>'completed'")
	if err != nil {
		return err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err = rows.Scan(&id); err != nil {
			break
		}
		ids = append(ids, id)
	}
	if err == nil {
		err = rows.Err()
	}
	rows.Close()
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err = refreshPost(tx, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

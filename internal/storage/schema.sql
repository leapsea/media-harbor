-- 当前版本的初始化结构；关系与状态聚合由仓储事务维护。
-- subscriptions 为订阅配置，post_tasks 为帖子任务，download_items 为下载资源任务。
-- content_items 保存媒体文件集合，tasks 保存队列与执行尝试。
-- 此文件不包含版本迁移、外键或触发器。
PRAGMA journal_mode=WAL;
CREATE TABLE IF NOT EXISTS subscriptions(id INTEGER PRIMARY KEY,platform TEXT NOT NULL,identity TEXT NOT NULL,payload TEXT NOT NULL,UNIQUE(platform,identity));
CREATE TABLE IF NOT EXISTS content_items(id INTEGER PRIMARY KEY,subscription_id INTEGER NOT NULL,remote_id TEXT NOT NULL,payload TEXT NOT NULL,UNIQUE(subscription_id,remote_id));
CREATE TABLE IF NOT EXISTS post_tasks(id INTEGER PRIMARY KEY,subscription_id INTEGER NOT NULL,remote_id TEXT NOT NULL,payload TEXT NOT NULL,UNIQUE(subscription_id,remote_id));
CREATE TABLE IF NOT EXISTS download_items(id INTEGER PRIMARY KEY,post_id INTEGER NOT NULL,content_id INTEGER NOT NULL,kind TEXT NOT NULL,payload TEXT NOT NULL,UNIQUE(post_id,content_id,kind));
CREATE INDEX IF NOT EXISTS download_items_content ON download_items(content_id);
CREATE TABLE IF NOT EXISTS download_history_cleared(content_id INTEGER PRIMARY KEY);
CREATE TABLE IF NOT EXISTS tasks(id INTEGER PRIMARY KEY,subscription_id INTEGER NOT NULL,content_id INTEGER NOT NULL,kind TEXT NOT NULL,status TEXT NOT NULL,payload TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS tasks_status ON tasks(status,id);
CREATE INDEX IF NOT EXISTS tasks_subscription_id ON tasks(subscription_id,id);
-- 详情按配置聚合每条媒体的最新尝试，覆盖索引避免反复扫描全站执行账本。
CREATE INDEX IF NOT EXISTS tasks_subscription_content ON tasks(subscription_id,content_id,id);
CREATE UNIQUE INDEX IF NOT EXISTS task_active ON tasks(subscription_id,content_id,kind) WHERE status IN ('queued','running');
CREATE TABLE IF NOT EXISTS app_settings(id INTEGER PRIMARY KEY,payload TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS engine_versions(name TEXT PRIMARY KEY,version TEXT NOT NULL,checked_at TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS platform_runs(platform TEXT PRIMARY KEY,payload TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS youtube_paid_blocks(channel_id TEXT PRIMARY KEY,failed_task_id INTEGER NOT NULL);
-- 抖音平台专有数据使用 dy_ 前缀，与通用订阅、内容和任务表并存；关联由仓储显式维护。
-- dy_authors 以 sec_uid 为外部 ID，dy_awemes 以 aweme_id 为外部 ID，dy_media 缓存会过期的媒体地址。
-- dy_watch 保存作者订阅的检查状态，dy_watch_items 记录订阅已见作品，只关注最新发布而不回溯历史。
CREATE TABLE IF NOT EXISTS dy_authors(sec_uid TEXT PRIMARY KEY,uid TEXT NOT NULL DEFAULT '',nickname TEXT NOT NULL DEFAULT '',avatar_url TEXT NOT NULL DEFAULT '',updated_at TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS dy_awemes(aweme_id TEXT PRIMARY KEY,sec_uid TEXT NOT NULL DEFAULT '',kind TEXT NOT NULL,title TEXT NOT NULL DEFAULT '',create_time INTEGER NOT NULL DEFAULT 0,is_top INTEGER NOT NULL DEFAULT 0,unavailable INTEGER NOT NULL DEFAULT 0,music_title TEXT NOT NULL DEFAULT '',fetched_at TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS dy_awemes_author ON dy_awemes(sec_uid,create_time DESC);
CREATE TABLE IF NOT EXISTS dy_media(aweme_id TEXT NOT NULL,idx INTEGER NOT NULL,kind TEXT NOT NULL,urls TEXT NOT NULL,codec TEXT NOT NULL DEFAULT '',bitrate INTEGER NOT NULL DEFAULT 0,width INTEGER NOT NULL DEFAULT 0,height INTEGER NOT NULL DEFAULT 0,resolved_at TEXT NOT NULL,UNIQUE(aweme_id,idx,kind));
CREATE TABLE IF NOT EXISTS dy_watch(subscription_id INTEGER PRIMARY KEY,sec_uid TEXT NOT NULL,baseline_at TEXT NOT NULL DEFAULT '',last_check_at TEXT NOT NULL DEFAULT '',last_found INTEGER NOT NULL DEFAULT 0,last_new INTEGER NOT NULL DEFAULT 0,last_error TEXT NOT NULL DEFAULT '');
CREATE INDEX IF NOT EXISTS dy_watch_author ON dy_watch(sec_uid);
CREATE TABLE IF NOT EXISTS dy_watch_items(subscription_id INTEGER NOT NULL,aweme_id TEXT NOT NULL,state TEXT NOT NULL,seen_at TEXT NOT NULL,UNIQUE(subscription_id,aweme_id));

package douyin

import "time"

// Watch 是作者订阅的检查状态；周期与随机延迟属于订阅配置，这里只保存运行结果。
type Watch struct {
	SubscriptionID int64
	SecUID         string
	BaselineAt     time.Time // 首次检查完成时间；为零表示尚未建立基线
	LastCheckAt    time.Time
	LastFound      int
	LastNew        int
	LastError      string
}

// 订阅已见作品的来源：基线时已存在，或检查发现后已加入下载队列。
const (
	SeenBaseline = "baseline"
	SeenQueued   = "queued"
)

// Store 隔离 dy_ 前缀表的持久化，引擎依赖接口而不是 SQLite 实现。
type Store interface {
	SaveAuthor(Author) error
	// SaveAweme 保存作品元数据与本次解析的媒体地址；地址会过期，resolvedAt 用于判断是否可复用。
	SaveAweme(a Aweme, resolvedAt time.Time) error
	// CachedAweme 返回在 maxAge 内解析过的作品，过期或不存在时 ok 为 false。
	CachedAweme(id string, maxAge time.Duration) (a Aweme, ok bool, err error)
	Watch(subscriptionID int64) (Watch, error)
	SaveWatch(Watch) error
	WatchSeen(subscriptionID int64) (map[string]string, error)
	MarkSeen(subscriptionID int64, ids []string, state string) error
}

package douyin

import (
	"errors"
	"fmt"
)

// 错误分类供任务日志和凭证策略区分：签名/访客 Cookie 问题、平台风控、作品不可用分别处理。
var (
	// ErrVisitorCookie 表示受保护接口要求访客 ID（UIFID），需要在系统设置导入浏览器 Cookie。
	ErrVisitorCookie = errors.New("抖音接口要求访客 Cookie（UIFID）")
	// ErrRiskControl 表示平台返回验证码、空响应或风控状态码，不代表作品不存在。
	ErrRiskControl = errors.New("抖音触发风控校验")
	// ErrUnavailable 表示作品已删除、设为私密或不对当前地区开放，重试不会改变结果。
	ErrUnavailable = errors.New("抖音作品不存在或不可访问")
	// ErrRateLimited 表示平台返回 429，由平台请求时钟统一冷却。
	ErrRateLimited = errors.New("抖音请求过于频繁")
	// ErrLayoutChanged 表示响应结构不符合预期，通常是平台前端改版。
	ErrLayoutChanged = errors.New("抖音响应结构变化")
)

// APIError 保留接口名、HTTP 状态与平台状态码，日志可以说明具体失败原因。
type APIError struct {
	Endpoint string
	Status   int
	Code     int
	Message  string
	Kind     error
}

func (e *APIError) Error() string {
	text := fmt.Sprintf("%s：%s", e.Kind.Error(), e.Endpoint)
	if e.Status != 0 {
		text += fmt.Sprintf("；HTTP %d", e.Status)
	}
	if e.Code != 0 {
		text += fmt.Sprintf("；status_code %d", e.Code)
	}
	if e.Message != "" {
		text += "；" + e.Message
	}
	return text
}

// Unwrap 使调用方可以用 errors.Is 判断分类。
func (e *APIError) Unwrap() error { return e.Kind }

// riskStatusCodes 是上游实测的风控状态码；作品删除使用其他码，不能混为风控。
var riskStatusCodes = map[int]bool{8: true, 2154: true, 2156: true, 10000: true, 10001: true}

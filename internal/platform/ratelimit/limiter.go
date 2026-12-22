// Package ratelimit 提供进程内滑动窗口计数，用于敏感路由限流。
package ratelimit

import (
	"sync"
	"time"
)

// Limiter 按 key 统计 window 内次数；limit<=0 时始终放行。
type Limiter struct {
	mu       sync.Mutex
	limit    int
	window   time.Duration
	hits     map[string][]time.Time
	now      func() time.Time
	disabled bool
}

// New 创建限流器。limit<=0 或 window<=0 视为关闭。
func New(limit int, window time.Duration) *Limiter {
	l := &Limiter{
		limit:  limit,
		window: window,
		hits:   make(map[string][]time.Time),
		now:    time.Now,
	}
	if limit <= 0 || window <= 0 {
		l.disabled = true
	}
	return l
}

// Disabled 报告该限流器是否关闭。
func (l *Limiter) Disabled() bool {
	return l == nil || l.disabled
}

// Allow 在未超限时记一次并返回 true；超限返回 false 且不记账。
func (l *Limiter) Allow(key string) bool {
	if l.Disabled() {
		return true
	}
	if key == "" {
		key = "_"
	}
	now := l.now()
	cutoff := now.Add(-l.window)

	l.mu.Lock()
	defer l.mu.Unlock()
	prev := l.hits[key]
	kept := prev[:0]
	for _, t := range prev {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	if len(kept) >= l.limit {
		l.hits[key] = kept
		return false
	}
	l.hits[key] = append(kept, now)
	return true
}

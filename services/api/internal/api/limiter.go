package api

import (
	"sync"
	"time"
)

// rateLimiter 是进程内的全局令牌桶。契约只约定 300 次/分钟的上限，
// 窗口实现由服务端决定；这里按每分钟额度补充令牌，容量等于每分钟额度。
type rateLimiter struct {
	mu       sync.Mutex
	capacity float64
	refill   float64
	tokens   float64
	last     time.Time
}

func newRateLimiter(perMinute int) *rateLimiter {
	capacity := float64(perMinute)
	return &rateLimiter{
		capacity: capacity,
		refill:   capacity / 60,
		tokens:   capacity,
		last:     time.Now(),
	}
}

func (l *rateLimiter) allow(now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()

	elapsed := now.Sub(l.last).Seconds()
	if elapsed > 0 {
		l.tokens += elapsed * l.refill
		if l.tokens > l.capacity {
			l.tokens = l.capacity
		}
		l.last = now
	}
	if l.tokens < 1 {
		return false
	}
	l.tokens--
	return true
}

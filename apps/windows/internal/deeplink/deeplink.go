// Package deeplink 解析 todo:// 深链并映射为 Web 内部路由（D-7 §1.1）。
package deeplink

import (
	"net/url"
	"regexp"
	"strings"
)

// Result 是深链解析结果。Route 在 Valid=false 时固定为 /today。
type Result struct {
	Valid bool
	URL   string
	Route string
}

const fallbackRoute = "/today"

// 正式 id 仅接受 URL 安全字符；临时 id 使用 tmp_ / temp_ 前缀，深链拒绝。
var idPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)

// Resolve 解析深链。未知协议、未知路径、缺参数或非法 id 均返回 Invalid，
// 由壳层统一打开 /today 并投递 deeplink_invalid notice（D-7 §1.1）。
func Resolve(raw string) Result {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return Result{URL: raw, Route: fallbackRoute}
	}

	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme != "todo" || parsed.Opaque != "" {
		return Result{URL: raw, Route: fallbackRoute}
	}
	if parsed.RawQuery != "" || parsed.Fragment != "" {
		return Result{URL: raw, Route: fallbackRoute}
	}

	host := strings.ToLower(parsed.Host)
	path := strings.Trim(parsed.Path, "/")

	switch host {
	case "today":
		if path == "" {
			return ok(raw, "/today")
		}
	case "tasks":
		if path == "" {
			return ok(raw, "/tasks")
		}
	case "task":
		if path != "" && !strings.Contains(path, "/") && validTaskID(path) {
			return ok(raw, "/tasks?taskId="+url.QueryEscape(path))
		}
	case "finance":
		if path == "" {
			return ok(raw, "/finance")
		}
	case "health":
		if path == "" {
			return ok(raw, "/health")
		}
	case "capture":
		if path == "" {
			return ok(raw, "/capture")
		}
	case "settings":
		if path == "" {
			return ok(raw, "/settings")
		}
	}

	return Result{URL: raw, Route: fallbackRoute}
}

func ok(raw, route string) Result {
	return Result{Valid: true, URL: raw, Route: route}
}

func validTaskID(id string) bool {
	lower := strings.ToLower(id)
	if strings.HasPrefix(lower, "tmp_") || strings.HasPrefix(lower, "temp_") {
		return false
	}
	return idPattern.MatchString(id)
}

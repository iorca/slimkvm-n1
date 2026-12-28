package api

import "github.com/gin-gonic/gin"

// RequirePerm 校验当前请求 token 是否拥有指定权限。
//
// permissions == nil（管理员/普通用户/API key）→ 任意权限均通过。
// permissions == []  → 无权限（理论上不存在；按拒绝处理）。
// permissions == [...]（分享 token）→ 必须包含 need 或 "*"。
func RequirePerm(need string) gin.HandlerFunc {
	return func(c *gin.Context) {
		v, exists := c.Get("permissions")
		if !exists {
			c.Next()
			return
		}
		perms, ok := v.([]string)
		if !ok || perms == nil {
			c.Next()
			return
		}
		for _, p := range perms {
			if p == need || p == "*" {
				c.Next()
				return
			}
		}
		Err(c, CodeForbidden, "permission denied: requires "+need)
	}
}

// RequireAnyPerm 校验当前请求 token 是否拥有给定权限列表中的任意一项。
func RequireAnyPerm(needs ...string) gin.HandlerFunc {
	return func(c *gin.Context) {
		v, exists := c.Get("permissions")
		if !exists {
			c.Next()
			return
		}
		perms, ok := v.([]string)
		if !ok || perms == nil {
			c.Next()
			return
		}
		for _, p := range perms {
			if p == "*" {
				c.Next()
				return
			}
			for _, need := range needs {
				if p == need {
					c.Next()
					return
				}
			}
		}
		label := ""
		if len(needs) > 0 {
			label = needs[0]
		}
		Err(c, CodeForbidden, "permission denied: requires "+label)
	}
}

// RequireStream 校验当前请求 token 是否被允许使用指定视频流编码模式（如 mjpeg / h264 / webrtc）。
//
// streams == nil（管理员/普通用户/API key）→ 全部视频流均通过。
// streams == [...]（分享 token）→ 必须包含 mode。
func RequireStream(mode string) gin.HandlerFunc {
	return func(c *gin.Context) {
		v, exists := c.Get("streams")
		if !exists {
			c.Next()
			return
		}
		streams, ok := v.([]string)
		if !ok || streams == nil {
			c.Next()
			return
		}
		for _, s := range streams {
			if s == mode || s == "*" {
				c.Next()
				return
			}
		}
		Err(c, CodeForbidden, "stream mode "+mode+" not allowed for this share")
	}
}

// RequireFullUser 拒绝所有受限 token（仅普通用户/API key 可访问）。
// 用于敏感操作：视频全局参数修改、用户管理、API key 管理、分享管理、系统重启等。
func RequireFullUser() gin.HandlerFunc {
	return func(c *gin.Context) {
		v, exists := c.Get("permissions")
		if !exists {
			c.Next()
			return
		}
		perms, ok := v.([]string)
		if !ok || perms == nil {
			c.Next()
			return
		}
		Err(c, CodeForbidden, "share token cannot perform this action")
	}
}

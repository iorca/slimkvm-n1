package auth

import (
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/slimkvm/slimkvm/internal/api"
	"github.com/slimkvm/slimkvm/internal/share"
)

// Middleware 同时支持：
//   - Authorization: Bearer <jwt>
//   - X-API-Key: sk_<id>.<secret>      （仅当 apiKeyStore 非 nil）
//   - query ?token=<jwt>               （用于 WebSocket）
//   - query ?api_key=<full>            （脚本场景的 WebSocket）
//
// 若为分享链接兑换得到的 JWT（ShareID 非空），会同步校验 share 是否仍有效并加载其允许的视频流列表。
// shareStore 可为 nil（功能关闭时跳过此检查）。
func Middleware(authSvc *AuthService, apiKeyStore *APIKeyStore, shareStore *share.Store) gin.HandlerFunc {
	return func(c *gin.Context) {
		// 1) X-API-Key 头
		if apiKeyStore != nil {
			if k := c.GetHeader("X-API-Key"); k != "" {
				if user, err := apiKeyStore.Validate(k); err == nil {
					c.Set("username", user)
					c.Set("auth_kind", "apikey")
					c.Set("permissions", []string(nil))
					c.Set("streams", []string(nil))
					c.Next()
					return
				}
				api.Err(c, api.CodeUnauthorized, "invalid api key")
				return
			}
			if k := c.Query("api_key"); k != "" {
				if user, err := apiKeyStore.Validate(k); err == nil {
					c.Set("username", user)
					c.Set("auth_kind", "apikey")
					c.Set("permissions", []string(nil))
					c.Set("streams", []string(nil))
					c.Next()
					return
				}
				api.Err(c, api.CodeUnauthorized, "invalid api key")
				return
			}
		}

		// 2) Bearer 头 / query token
		header := c.GetHeader("Authorization")
		if header == "" {
			if t := c.Query("token"); t != "" {
				header = "Bearer " + t
			}
		}
		if !strings.HasPrefix(header, "Bearer ") {
			api.Err(c, api.CodeUnauthorized, "missing token")
			return
		}
		tokenStr := strings.TrimPrefix(header, "Bearer ")
		if tokenStr == "" {
			api.Err(c, api.CodeUnauthorized, "missing token")
			return
		}
		claims, err := authSvc.ValidateToken(tokenStr)
		if err != nil {
			api.Err(c, api.CodeUnauthorized, "invalid token")
			return
		}

		// 3) 若是分享 token，校验源 share 仍存在且未过期
		//    （IsExhausted 仅用于拦截再次 claim，不影响已签发的 token）
		var allowedStreams []string
		if claims.ShareID != "" && shareStore != nil {
			sh, ok := shareStore.Get(claims.ShareID)
			if !ok || sh.IsExpired() {
				api.Err(c, api.CodeUnauthorized, "share revoked")
				return
			}
			c.Set("share_id", claims.ShareID)
			allowedStreams = sh.EffectiveStreams()
		} else if len(claims.Permissions) > 0 {
			if len(claims.Streams) > 0 {
				allowedStreams = claims.Streams
			} else {
				allowedStreams = share.DefaultShareStreams()
			}
		}

		c.Set("username", claims.Username)
		c.Set("auth_kind", "jwt")
		c.Set("permissions", claims.Permissions)
		c.Set("streams", allowedStreams)
		if len(claims.Permissions) > 0 {
			c.Set("auth_kind", "share")
		}
		c.Next()
	}
}

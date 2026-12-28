package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"

	"github.com/slimkvm/slimkvm/internal/api"
	"github.com/slimkvm/slimkvm/internal/atx"
	"github.com/slimkvm/slimkvm/internal/audio"
	"github.com/slimkvm/slimkvm/internal/auth"
	"github.com/slimkvm/slimkvm/internal/config"
	"github.com/slimkvm/slimkvm/internal/hid"
	"github.com/slimkvm/slimkvm/internal/mdns"
	"github.com/slimkvm/slimkvm/internal/share"
	"github.com/slimkvm/slimkvm/internal/storage"
	"github.com/slimkvm/slimkvm/internal/system"
	"github.com/slimkvm/slimkvm/internal/video"
	"github.com/slimkvm/slimkvm/internal/vmedia"
	"github.com/slimkvm/slimkvm/internal/ws"
)

func main() {
	cfgPath := flag.String("config", "config.yaml", "配置文件路径")
	flag.Parse()

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		log.Fatalf("加载配置失败: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// ========== Auth ==========
	userStore, err := auth.NewUserStore(cfg.UsersFile, cfg.DefaultUser, cfg.DefaultPassword)
	if err != nil {
		log.Fatalf("初始化用户存储失败: %v", err)
	}
	authSvc := auth.NewAuthService(userStore, cfg.JWTSecret)

	apiKeyPath := filepath.Join(filepath.Dir(cfg.UsersFile), "apikeys.json")
	apiKeyStore, err := auth.NewAPIKeyStore(apiKeyPath)
	if err != nil {
		log.Fatalf("初始化 API key 存储失败: %v", err)
	}

	sharePath := filepath.Join(filepath.Dir(cfg.UsersFile), "shares.json")
	shareStore, err := share.NewStore(sharePath)
	if err != nil {
		log.Fatalf("初始化分享存储失败: %v", err)
	}
	shareRevocations := share.NewRevocations()
	shareStore.OnRevoke(shareRevocations.Revoke)
	// 注意：不自动清理已过期的分享，保留在列表里显示"已过期"状态，
	// 由用户手动撤销以避免悄悄消失造成困惑。

	// ========== Video ==========
	var frameSource video.FrameSource
	capturer, err := video.NewCapturer(cfg.VideoDevice, cfg.VideoWidth, cfg.VideoHeight, cfg.VideoFPS)
	if err != nil {
		log.Printf("警告: 无法打开视频设备 %s: %v，使用模拟视频源", cfg.VideoDevice, err)
		frameSource = video.NewDummySource(cfg.VideoFPS)
	} else {
		frameSource = capturer
	}
	streamMgr := video.NewStreamManager(frameSource, cfg.VideoFPS)
	if err := streamMgr.Start(ctx); err != nil {
		log.Fatalf("启动视频流失败: %v", err)
	}

	// ========== Audio ==========
	audioMgr := audio.NewManager(cfg.AudioDevice)

	// ========== HID ==========
	kb, err := hid.NewKeyboard(cfg.HIDKeyboard)
	if err != nil {
		log.Printf("警告: 无法打开键盘设备 %s: %v，HID键盘不可用", cfg.HIDKeyboard, err)
	}
	mouse, err := hid.NewMouse(cfg.HIDMouse, cfg.MouseAbsolute)
	if err != nil {
		log.Printf("警告: 无法打开鼠标设备 %s: %v，HID鼠标不可用", cfg.HIDMouse, err)
	}
	var mouseButtons byte // 共享按键状态，REST 调用之间保持

	// ========== ATX ==========
	var atxCtrl *atx.ATXController
	if cfg.ATX.Enabled {
		atxCtrl, err = atx.NewATXController(cfg.ATX.Chip, cfg.ATX.PowerPin, cfg.ATX.ResetPin, cfg.ATX.LEDPowerPin, cfg.ATX.LEDHddPin)
		if err != nil {
			log.Printf("警告: ATX控制初始化失败: %v，ATX功能不可用", err)
		}
	} else {
		log.Printf("ATX控制已在配置中禁用")
	}

	// ========== Storage ==========
	mountMode := cfg.Storage.MountMode
	localEnabled := mountMode == "local" || mountMode == "both"
	onlineEnabled := mountMode == "online" || mountMode == "both"
	log.Printf("存储挂载模式: %s (local=%v, online=%v)", mountMode, localEnabled, onlineEnabled)

	var massStor *storage.MassStorage
	if localEnabled {
		massStor, err = storage.NewMassStorage(cfg.Storage.GadgetLun, cfg.Storage.ISODir, cfg.Storage.MaxUploadSize)
		if err != nil {
			log.Printf("警告: 存储初始化失败: %v，本地镜像挂载功能不可用", err)
		}
	}

	// ========== Router ==========
	r := gin.Default()

	// 公开端点
	r.POST("/api/auth/login", func(c *gin.Context) {
		var req struct {
			Username string `json:"username" binding:"required"`
			Password string `json:"password" binding:"required"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			api.Err(c, api.CodeBadRequest, "invalid request")
			return
		}
		token, err := authSvc.Login(req.Username, req.Password)
		if err != nil {
			api.Err(c, api.CodeUnauthorized, err.Error())
			return
		}
		// 解析 exp
		var exp int64
		if claims, perr := authSvc.ValidateToken(token); perr == nil {
			if claims.ExpiresAt != nil {
				exp = claims.ExpiresAt.Unix()
			}
		}
		api.OK(c, gin.H{"token": token, "expires_at": exp})
	})

	api.MountDocs(r)

	// 公开：分享链接元信息（用于前端在登录前展示）
	r.GET("/api/shares/:id", func(c *gin.Context) {
		sh, ok := shareStore.Get(c.Param("id"))
		if !ok {
			api.Err(c, api.CodeNotFound, "share not found")
			return
		}
		api.OK(c, gin.H{
			"id":            sh.ID,
			"name":          sh.Name,
			"creator":       sh.Creator,
			"permissions":   sh.Permissions,
			"streams":       sh.EffectiveStreams(),
			"expires_at":    sh.ExpiresAt,
			"max_uses":      sh.MaxUses,
			"used_count":    sh.UsedCount,
			"token_ttl_sec": sh.TokenTTL,
			"expired":       sh.IsExpired(),
			"exhausted":     sh.IsExhausted(),
		})
	})

	// 公开:兑换分享链接为受限 token
	r.POST("/api/shares/:id/claim", func(c *gin.Context) {
		var req struct {
			Key string `json:"key" binding:"required"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			api.Err(c, api.CodeBadRequest, "invalid request")
			return
		}
		// key 形式 "id.secret" 或仅 secret
		secret := req.Key
		if dot := strings.IndexByte(secret, '.'); dot >= 0 {
			secret = secret[dot+1:]
		}
		sh, err := shareStore.Claim(c.Param("id"), secret)
		if err != nil {
			api.Err(c, api.CodeUnauthorized, err.Error())
			return
		}
		ttl := time.Duration(sh.TokenTTL) * time.Second
		// token 不能超过分享本身的剩余有效期
		if remaining := time.Until(time.Unix(sh.ExpiresAt, 0)); remaining > 0 && remaining < ttl {
			ttl = remaining
		}
		username := "share:" + sh.Creator
		streams := sh.EffectiveStreams()
		token, exp, err := authSvc.IssueToken(username, sh.Permissions, streams, sh.ID, ttl)
		if err != nil {
			api.Err(c, api.CodeInternalError, err.Error())
			return
		}
		api.OK(c, gin.H{
			"token":       token,
			"expires_at":  exp,
			"permissions": sh.Permissions,
			"streams":     streams,
			"share":       sh.Public(),
		})
	})

	// 需要认证的路由组
	authorized := r.Group("/")
	authorized.Use(auth.Middleware(authSvc, apiKeyStore, shareStore))
	authorized.Use(func(c *gin.Context) {
		c.Set("share_revocations", shareRevocations)
		c.Next()
	})

	// ========== /api/auth ==========
	authorized.POST("/api/auth/logout", func(c *gin.Context) {
		// JWT 无状态，前端清除 token 即可。预留接口用于未来加 denylist。
		api.OK(c, gin.H{"ok": true})
	})

	authorized.GET("/api/auth/me", func(c *gin.Context) {
		v, _ := c.Get("permissions")
		perms, _ := v.([]string)
		sv, _ := c.Get("streams")
		streams, _ := sv.([]string)
		api.OK(c, gin.H{
			"username":    c.GetString("username"),
			"auth_kind":   c.GetString("auth_kind"),
			"permissions": perms,   // null = 完全访问
			"streams":     streams, // null = 全部视频流
			"server_now":  time.Now().Unix(),
		})
	})

	// 兼容旧前端
	authorized.GET("/api/auth/user", func(c *gin.Context) {
		api.OK(c, gin.H{"username": c.GetString("username")})
	})

	authorized.POST("/api/auth/password", api.RequireFullUser(), func(c *gin.Context) {
		var req struct {
			OldPassword string `json:"old_password" binding:"required"`
			NewPassword string `json:"new_password" binding:"required"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			api.Err(c, api.CodeBadRequest, "invalid request")
			return
		}
		username := c.GetString("username")
		if !userStore.Validate(username, req.OldPassword) {
			api.Err(c, api.CodeUnauthorized, "old password mismatch")
			return
		}
		if err := userStore.ChangePassword(username, req.NewPassword); err != nil {
			api.Err(c, api.CodeInternalError, err.Error())
			return
		}
		api.OK(c, gin.H{"ok": true})
	})

	authorized.POST("/api/auth/username", api.RequireFullUser(), func(c *gin.Context) {
		var req struct {
			NewUsername string `json:"new_username" binding:"required"`
			Password    string `json:"password" binding:"required"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			api.Err(c, api.CodeBadRequest, "invalid request")
			return
		}
		newName := strings.TrimSpace(req.NewUsername)
		if len(newName) < 2 || len(newName) > 32 || strings.HasPrefix(strings.ToLower(newName), "share:") {
			api.Err(c, api.CodeBadRequest, "invalid username")
			return
		}
		oldName := c.GetString("username")
		if !userStore.Validate(oldName, req.Password) {
			api.Err(c, api.CodeUnauthorized, "old password mismatch")
			return
		}
		if newName != oldName {
			if userStore.Exists(newName) {
				api.Err(c, api.CodeConflict, "user already exists")
				return
			}
			if err := userStore.RenameUser(oldName, newName); err != nil {
				api.Err(c, api.CodeInternalError, err.Error())
				return
			}
			apiKeyStore.RenameOwner(oldName, newName)
			shareStore.RenameCreator(oldName, newName)
		}
		tok, exp, err := authSvc.IssueToken(newName, nil, nil, "", 24*time.Hour)
		if err != nil {
			api.Err(c, api.CodeInternalError, err.Error())
			return
		}
		api.OK(c, gin.H{"ok": true, "username": newName, "token": tok, "expires_at": exp})
	})

	authorized.GET("/api/auth/users", api.RequireFullUser(), func(c *gin.Context) {
		api.OK(c, gin.H{"users": userStore.ListUsers(), "current": c.GetString("username")})
	})

	authorized.POST("/api/auth/users", api.RequireFullUser(), func(c *gin.Context) {
		var req struct {
			Username string `json:"username" binding:"required"`
			Password string `json:"password" binding:"required"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			api.Err(c, api.CodeBadRequest, "invalid request")
			return
		}
		uname := strings.TrimSpace(req.Username)
		if len(uname) < 2 || len(uname) > 32 || strings.HasPrefix(strings.ToLower(uname), "share:") {
			api.Err(c, api.CodeBadRequest, "invalid username")
			return
		}
		if userStore.Exists(uname) {
			api.Err(c, api.CodeConflict, "user already exists")
			return
		}
		if err := userStore.CreateUser(uname, req.Password); err != nil {
			api.Err(c, api.CodeInternalError, err.Error())
			return
		}
		api.Created(c, gin.H{"username": uname})
	})

	authorized.DELETE("/api/auth/users/:name", api.RequireFullUser(), func(c *gin.Context) {
		name := c.Param("name")
		if name == c.GetString("username") {
			api.Err(c, api.CodeForbidden, "cannot delete current user")
			return
		}
		if err := userStore.DeleteUser(name); err != nil {
			if os.IsNotExist(err) {
				api.Err(c, api.CodeNotFound, "user not found")
				return
			}
			api.Err(c, api.CodeInternalError, err.Error())
			return
		}
		api.OK(c, gin.H{"ok": true})
	})

	authorized.POST("/api/auth/users/:name/password", api.RequireFullUser(), func(c *gin.Context) {
		name := c.Param("name")
		var req struct {
			NewPassword string `json:"new_password" binding:"required"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			api.Err(c, api.CodeBadRequest, "invalid request")
			return
		}
		if !userStore.Exists(name) {
			api.Err(c, api.CodeNotFound, "user not found")
			return
		}
		if err := userStore.ChangePassword(name, req.NewPassword); err != nil {
			api.Err(c, api.CodeInternalError, err.Error())
			return
		}
		api.OK(c, gin.H{"ok": true})
	})

	// API Keys
	authorized.GET("/api/auth/apikeys", api.RequireFullUser(), func(c *gin.Context) {
		api.OK(c, gin.H{
			"keys":       apiKeyStore.List(c.GetString("username")),
			"server_now": time.Now().Unix(),
		})
	})

	authorized.POST("/api/auth/apikeys", api.RequireFullUser(), func(c *gin.Context) {
		var req struct {
			Name string `json:"name" binding:"required"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			api.Err(c, api.CodeBadRequest, "invalid request")
			return
		}
		id, full, err := apiKeyStore.Create(c.GetString("username"), req.Name)
		if err != nil {
			api.Err(c, api.CodeInternalError, err.Error())
			return
		}
		api.Created(c, gin.H{
			"id":   id,
			"key":  full, // 仅本次返回
			"hint": "save this key now; it will not be shown again",
		})
	})

	authorized.DELETE("/api/auth/apikeys/:id", api.RequireFullUser(), func(c *gin.Context) {
		if err := apiKeyStore.Delete(c.Param("id"), c.GetString("username")); err != nil {
			if os.IsNotExist(err) {
				api.Err(c, api.CodeNotFound, "key not found")
				return
			}
			if err == os.ErrPermission {
				api.Err(c, api.CodeForbidden, "key belongs to another user")
				return
			}
			api.Err(c, api.CodeInternalError, err.Error())
			return
		}
		api.OK(c, gin.H{"ok": true})
	})

	// ========== /api/shares （创建/管理；分享 token 自身不能再创建分享） ==========
	// availablePerms 根据 mount_mode 动态过滤：关闭的挂载模式对应权限不可选
	availablePerms := func() []string {
		out := make([]string, 0, len(share.AllPermissions()))
		for _, p := range share.AllPermissions() {
			if p == share.PermStorage && !localEnabled {
				continue
			}
			if (p == share.PermVMedia || p == share.PermUDisk) && !onlineEnabled {
				continue
			}
			out = append(out, p)
		}
		return out
	}

	authorized.GET("/api/shares", api.RequireFullUser(), func(c *gin.Context) {
		shares := shareStore.List(c.GetString("username"))
		out := make([]map[string]any, 0, len(shares))
		for _, sh := range shares {
			out = append(out, sh.Public())
		}
		api.OK(c, gin.H{
			"shares":                out,
			"available_permissions": availablePerms(),
			"available_streams":     share.AllStreams(),
			"default_streams":       share.DefaultShareStreams(),
			"server_now":            time.Now().Unix(),
		})
	})

	authorized.POST("/api/shares", api.RequireFullUser(), func(c *gin.Context) {
		var req struct {
			Name        string   `json:"name"`
			Permissions []string `json:"permissions" binding:"required"`
			Streams     []string `json:"streams"`
			TTLSec      int64    `json:"ttl_sec"`
			MaxUses     int      `json:"max_uses"`
			TokenTTLSec int64    `json:"token_ttl_sec"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			api.Err(c, api.CodeBadRequest, "invalid request")
			return
		}
		if req.MaxUses == 0 {
			req.MaxUses = 1 // 默认一次性
		}
		// 拒绝申请已在配置中关闭的权限
		for _, p := range req.Permissions {
			if p == share.PermStorage && !localEnabled {
				api.Err(c, api.CodeBadRequest, "storage permission disabled by config")
				return
			}
			if p == share.PermVMedia && !onlineEnabled {
				api.Err(c, api.CodeBadRequest, "vmedia permission disabled by config")
				return
			}
			if p == share.PermUDisk && !onlineEnabled {
				api.Err(c, api.CodeBadRequest, "udisk permission disabled by config")
				return
			}
		}
		id, full, sh, err := shareStore.Create(share.CreateOpts{
			Name:        req.Name,
			Creator:     c.GetString("username"),
			Permissions: req.Permissions,
			Streams:     req.Streams,
			TTLSec:      req.TTLSec,
			MaxUses:     req.MaxUses,
			TokenTTLSec: req.TokenTTLSec,
		})
		if err != nil {
			api.Err(c, api.CodeBadRequest, err.Error())
			return
		}
		api.Created(c, gin.H{
			"id":    id,
			"key":   full,
			"path":  "/share/" + id + "?key=" + full,
			"share": sh.Public(),
		})
	})

	authorized.DELETE("/api/shares/:id", api.RequireFullUser(), func(c *gin.Context) {
		if err := shareStore.Delete(c.Param("id"), c.GetString("username")); err != nil {
			if os.IsNotExist(err) {
				api.Err(c, api.CodeNotFound, "share not found")
				return
			}
			if err == os.ErrPermission {
				api.Err(c, api.CodeForbidden, "share belongs to another user")
				return
			}
			api.Err(c, api.CodeInternalError, err.Error())
			return
		}
		api.OK(c, gin.H{"ok": true})
	})

	// Rotate: 重新生成 secret。复制链接时调用，旧链接立即失效。
	authorized.POST("/api/shares/:id/rotate", api.RequireFullUser(), func(c *gin.Context) {
		full, sh, err := shareStore.Rotate(c.Param("id"), c.GetString("username"))
		if err != nil {
			if os.IsNotExist(err) {
				api.Err(c, api.CodeNotFound, "share not found")
				return
			}
			if err == os.ErrPermission {
				api.Err(c, api.CodeForbidden, "share belongs to another user")
				return
			}
			api.Err(c, api.CodeBadRequest, err.Error())
			return
		}
		api.OK(c, gin.H{
			"id":    sh.ID,
			"key":   full,
			"path":  "/share/" + sh.ID + "?key=" + full,
			"share": sh.Public(),
		})
	})

	// ========== /api/system ==========
	authorized.GET("/api/system/info", api.RequireFullUser(), func(c *gin.Context) {
		api.OK(c, system.Info())
	})

	authorized.POST("/api/system/restart", api.RequireFullUser(), func(c *gin.Context) {
		api.OK(c, gin.H{"ok": true, "hint": "process will exit; supervisor must restart"})
		go func() {
			time.Sleep(200 * time.Millisecond)
			os.Exit(0)
		}()
	})

	h264Broadcaster := video.NewH264Broadcaster(streamMgr, cfg.EncoderThreads)
	var vmediaHandler *vmedia.VMediaHandler
	var udiskHandler *vmedia.UDiskHandler
	eventHub := ws.NewEventHub(func() map[string]any {
		w, h := 0, 0
		hasSignal := capturer != nil
		if hasSignal {
			w, h = capturer.Resolution()
		}
		snap := map[string]any{
			"video_params": gin.H{
				"width":  w,
				"height": h,
				"fps":    streamMgr.GetFPS(),
				"signal": hasSignal,
			},
		}
		if vmediaHandler != nil {
			mounted, name, dev := vmediaHandler.CurrentStatus()
			snap["vmedia_status"] = gin.H{
				"online_mounted": mounted,
				"name":           name,
				"device":         dev,
			}
		}
		if udiskHandler != nil {
			mounted, label, size, dev := udiskHandler.CurrentStatus()
			snap["udisk_status"] = gin.H{
				"mounted": mounted,
				"label":   label,
				"size":    size,
				"device":  dev,
			}
		}
		return snap
	})
	authorized.GET("/ws/events", api.RequirePerm(share.PermView), eventHub.Handler())

	// ========== /api/video ==========
	authorized.GET("/api/video/params", api.RequirePerm(share.PermView), func(c *gin.Context) {
		w, h := 0, 0
		hasSignal := capturer != nil
		if hasSignal {
			w, h = capturer.Resolution()
		}
		api.OK(c, gin.H{"width": w, "height": h, "fps": streamMgr.GetFPS(), "signal": hasSignal})
	})

	authorized.GET("/api/video/capabilities", api.RequirePerm(share.PermView), func(c *gin.Context) {
		if capturer == nil {
			api.OK(c, gin.H{
				"available":   false,
				"resolutions": []any{},
				"current":     gin.H{"width": 0, "height": 0, "fps": streamMgr.GetFPS()},
			})
			return
		}
		caps := capturer.EnumCapabilities()
		w, h := capturer.Resolution()
		api.OK(c, gin.H{
			"available":   true,
			"resolutions": caps,
			"current":     gin.H{"width": w, "height": h, "fps": streamMgr.GetFPS()},
		})
	})

	authorized.POST("/api/video/params", api.RequireFullUser(), func(c *gin.Context) {
		var req struct {
			Width  int `json:"width"`
			Height int `json:"height"`
			FPS    int `json:"fps"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			api.Err(c, api.CodeBadRequest, "invalid request")
			return
		}
		prevW, prevH := 0, 0
		if capturer != nil {
			prevW, prevH = capturer.Resolution()
		}
		if capturer != nil && req.Width > 0 && req.Height > 0 {
			curW, curH := prevW, prevH
			// 仅在分辨率实际变化（或当前硬件帧率低于目标帧率）时才重新配置 V4L2，
			// 纯降帧/切帧率仅通过 streamMgr.SetFPS 软件限频，彻底避免频繁 STREAMOFF 触发 Rockchip dwc2 等时通道挂死
			needReconfig := req.Width != curW || req.Height != curH || (req.FPS > capturer.FPS())
			if needReconfig {
				// 始终以不低于 60fps 请求硬件（uvcvideo 会自动钳位到该分辨率支持的最高离散帧率：720p->60, 1080p->30），
				// 后续在同一分辨率下任意切换 5~60fps 均无需再执行 V4L2 STREAMOFF
				hwFPS := 60
				if req.FPS > hwFPS {
					hwFPS = req.FPS
				}
				if err := audioMgr.Suspend(func() error {
					return capturer.Reconfigure(req.Width, req.Height, hwFPS)
				}); err != nil {
					api.Err(c, api.CodeInternalError, err.Error())
					return
				}
			}
		}
		if req.FPS > 0 && req.FPS <= 240 {
			streamMgr.SetFPS(req.FPS)
		}
		w, h := 0, 0
		if capturer != nil {
			w, h = capturer.Resolution()
		}
		resChanged := w != prevW || h != prevH
		if resChanged {
			h264Broadcaster.RequestIDR()
		}
		curFPS := streamMgr.GetFPS()
		eventHub.Broadcast("video_params", gin.H{
			"width":       w,
			"height":      h,
			"fps":         curFPS,
			"signal":      capturer != nil,
			"res_changed": resChanged,
		})
		api.OK(c, gin.H{"width": w, "height": h, "fps": curFPS})
	})

	authorized.GET("/api/video/snapshot", api.RequirePerm(share.PermView), func(c *gin.Context) {
		frame, err := streamMgr.Snapshot(2 * time.Second)
		if err != nil {
			api.Err(c, api.CodeUnavailable, err.Error())
			return
		}
		c.Data(http.StatusOK, "image/jpeg", frame)
	})

	authorized.GET("/api/video/streams", api.RequirePerm(share.PermView), func(c *gin.Context) {
		allModes := []gin.H{
			{"name": "mjpeg", "ws": "/ws/video/mjpeg"},
			{"name": "h264", "ws": "/ws/video/h264"},
			{"name": "webrtc", "signaling": "/api/webrtc/offer"},
		}
		sv, _ := c.Get("streams")
		allowed, _ := sv.([]string)
		if allowed == nil {
			api.OK(c, gin.H{"modes": allModes})
			return
		}
		filtered := make([]gin.H, 0, len(allowed))
		for _, m := range allModes {
			name, _ := m["name"].(string)
			for _, a := range allowed {
				if a == name || a == "*" {
					filtered = append(filtered, m)
					break
				}
			}
		}
		api.OK(c, gin.H{"modes": filtered})
	})

	// ========== /api/hid ==========
	authorized.GET("/api/hid/mode", api.RequirePerm(share.PermView), func(c *gin.Context) {
		abs := false
		if mouse != nil {
			abs = mouse.IsAbsolute()
		}
		api.OK(c, gin.H{"absolute": abs})
	})

	authorized.POST("/api/hid/mode", api.RequirePerm(share.PermControl), func(c *gin.Context) {
		var req struct {
			Absolute bool `json:"absolute"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			api.Err(c, api.CodeBadRequest, "invalid request")
			return
		}
		if mouse != nil {
			mouse.SetAbsolute(req.Absolute)
		}
		api.OK(c, gin.H{"absolute": req.Absolute})
	})

	authorized.POST("/api/hid/keyboard", api.RequirePerm(share.PermControl), func(c *gin.Context) {
		if kb == nil {
			api.Err(c, api.CodeUnavailable, "keyboard not available")
			return
		}
		var req struct {
			Modifiers byte   `json:"modifiers"`
			Key       byte   `json:"key"`
			Keys      []byte `json:"keys"`
			HoldMS    int    `json:"hold_ms"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			api.Err(c, api.CodeBadRequest, "invalid request")
			return
		}
		keys := req.Keys
		if len(keys) == 0 && req.Key != 0 {
			keys = []byte{req.Key}
		}
		if err := kb.SendKey(req.Modifiers, keys); err != nil {
			api.Err(c, api.CodeInternalError, err.Error())
			return
		}
		if req.HoldMS > 0 {
			go func(d time.Duration) {
				time.Sleep(d)
				_ = kb.Release()
			}(time.Duration(req.HoldMS) * time.Millisecond)
		}
		api.OK(c, gin.H{"ok": true})
	})

	authorized.POST("/api/hid/keyboard/release", api.RequirePerm(share.PermControl), func(c *gin.Context) {
		if kb == nil {
			api.Err(c, api.CodeUnavailable, "keyboard not available")
			return
		}
		if err := kb.Release(); err != nil {
			api.Err(c, api.CodeInternalError, err.Error())
			return
		}
		api.OK(c, gin.H{"ok": true})
	})

	authorized.POST("/api/hid/text", api.RequireAnyPerm(share.PermClipboard, share.PermControl), func(c *gin.Context) {
		if kb == nil {
			api.Err(c, api.CodeUnavailable, "keyboard not available")
			return
		}
		var req struct {
			Text string `json:"text" binding:"required"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			api.Err(c, api.CodeBadRequest, "invalid request")
			return
		}
		if err := kb.SendText(req.Text); err != nil {
			api.Err(c, api.CodeInternalError, err.Error())
			return
		}
		api.OK(c, gin.H{"sent": len(req.Text)})
	})

	authorized.POST("/api/hid/mouse/move", api.RequirePerm(share.PermControl), func(c *gin.Context) {
		if mouse == nil {
			api.Err(c, api.CodeUnavailable, "mouse not available")
			return
		}
		var req struct {
			X        int  `json:"x"`
			Y        int  `json:"y"`
			Buttons  *int `json:"buttons"`
			Wheel    int  `json:"wheel"`
			Relative bool `json:"relative"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			api.Err(c, api.CodeBadRequest, "invalid request")
			return
		}
		buttons := mouseButtons
		if req.Buttons != nil {
			buttons = byte(*req.Buttons)
			mouseButtons = buttons
		}
		wheel := int8(clampInt(req.Wheel, -127, 127))
		var derr error
		if req.Relative || !mouse.IsAbsolute() {
			derr = mouse.MoveRelative(buttons, req.X, req.Y, wheel)
		} else {
			derr = mouse.MoveAbsolute(buttons, req.X, req.Y, wheel)
		}
		if derr != nil {
			api.Err(c, api.CodeInternalError, derr.Error())
			return
		}
		api.OK(c, gin.H{"ok": true})
	})

	authorized.POST("/api/hid/mouse/button", api.RequirePerm(share.PermControl), func(c *gin.Context) {
		if mouse == nil {
			api.Err(c, api.CodeUnavailable, "mouse not available")
			return
		}
		var req struct {
			Button  int  `json:"button" binding:"required"`
			Pressed bool `json:"pressed"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			api.Err(c, api.CodeBadRequest, "invalid request")
			return
		}
		if req.Pressed {
			mouseButtons |= byte(req.Button)
		} else {
			mouseButtons &^= byte(req.Button)
		}
		var derr error
		if mouse.IsAbsolute() {
			derr = mouse.MoveAbsolute(mouseButtons, 0, 0, 0)
		} else {
			derr = mouse.MoveRelative(mouseButtons, 0, 0, 0)
		}
		if derr != nil {
			api.Err(c, api.CodeInternalError, derr.Error())
			return
		}
		api.OK(c, gin.H{"buttons": mouseButtons})
	})

	authorized.POST("/api/hid/mouse/scroll", api.RequirePerm(share.PermControl), func(c *gin.Context) {
		if mouse == nil {
			api.Err(c, api.CodeUnavailable, "mouse not available")
			return
		}
		var req struct {
			Delta int `json:"delta" binding:"required"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			api.Err(c, api.CodeBadRequest, "invalid request")
			return
		}
		wheel := int8(clampInt(req.Delta, -127, 127))
		var derr error
		if mouse.IsAbsolute() {
			derr = mouse.MoveAbsolute(mouseButtons, 0, 0, wheel)
		} else {
			derr = mouse.MoveRelative(mouseButtons, 0, 0, wheel)
		}
		if derr != nil {
			api.Err(c, api.CodeInternalError, derr.Error())
			return
		}
		api.OK(c, gin.H{"ok": true})
	})

	// ========== /api/atx ==========
	authorized.GET("/ws/atx", api.RequirePerm(share.PermView), atx.WSHandler(func() (bool, bool, error) {
		if atxCtrl == nil {
			return false, false, fmt.Errorf("ATX not available")
		}
		return atxCtrl.GetLEDState()
	}, 20))

	authorized.GET("/api/atx/state", api.RequirePerm(share.PermView), func(c *gin.Context) {
		if atxCtrl == nil {
			api.Err(c, api.CodeUnavailable, "ATX not available")
			return
		}
		power, hdd, err := atxCtrl.GetLEDState()
		if err != nil {
			api.Err(c, api.CodeInternalError, err.Error())
			return
		}
		api.OK(c, gin.H{"power_led": power, "hdd_led": hdd})
	})

	authorized.POST("/api/atx/power", api.RequirePerm(share.PermATX), func(c *gin.Context) {
		if atxCtrl == nil {
			api.Err(c, api.CodeUnavailable, "ATX not available")
			return
		}
		var req struct {
			Action string `json:"action" binding:"required"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			api.Err(c, api.CodeBadRequest, "invalid request")
			return
		}
		var derr error
		switch req.Action {
		case "short":
			derr = atxCtrl.PowerShort()
		case "long":
			derr = atxCtrl.PowerLong()
		default:
			api.Err(c, api.CodeBadRequest, "unknown action")
			return
		}
		if derr != nil {
			api.Err(c, api.CodeInternalError, derr.Error())
			return
		}
		api.OK(c, gin.H{"ok": true})
	})

	authorized.POST("/api/atx/reset", api.RequirePerm(share.PermATX), func(c *gin.Context) {
		if atxCtrl == nil {
			api.Err(c, api.CodeUnavailable, "ATX not available")
			return
		}
		if err := atxCtrl.Reset(); err != nil {
			api.Err(c, api.CodeInternalError, err.Error())
			return
		}
		api.OK(c, gin.H{"ok": true})
	})

	// ========== /api/storage ==========
	authorized.GET("/api/storage/mode", func(c *gin.Context) {
		api.OK(c, gin.H{"mode": mountMode, "local": localEnabled, "online": onlineEnabled})
	})

	if localEnabled {
		authorized.GET("/api/storage/list", api.RequirePerm(share.PermStorage), func(c *gin.Context) {
			if massStor == nil {
				api.Err(c, api.CodeUnavailable, "storage not available")
				return
			}
			files, err := massStor.ListISOs()
			if err != nil {
				api.Err(c, api.CodeInternalError, err.Error())
				return
			}
			mounted, _ := massStor.GetMounted()
			api.OK(c, gin.H{"files": files, "mounted": mounted})
		})

		authorized.POST("/api/storage/mount", api.RequirePerm(share.PermStorage), func(c *gin.Context) {
			if massStor == nil {
				api.Err(c, api.CodeUnavailable, "storage not available")
				return
			}
			var req struct {
				Filename string `json:"filename" binding:"required"`
			}
			if err := c.ShouldBindJSON(&req); err != nil {
				api.Err(c, api.CodeBadRequest, "invalid request")
				return
			}
			if err := massStor.Mount(req.Filename); err != nil {
				api.Err(c, api.CodeInternalError, err.Error())
				return
			}
			eventHub.Broadcast("storage_changed", gin.H{"ok": true})
			api.OK(c, gin.H{"ok": true})
		})

		authorized.POST("/api/storage/unmount", api.RequirePerm(share.PermStorage), func(c *gin.Context) {
			if massStor == nil {
				api.Err(c, api.CodeUnavailable, "storage not available")
				return
			}
			if err := massStor.Unmount(); err != nil {
				api.Err(c, api.CodeInternalError, err.Error())
				return
			}
			eventHub.Broadcast("storage_changed", gin.H{"ok": true})
			api.OK(c, gin.H{"ok": true})
		})

		authorized.POST("/api/storage/upload", api.RequirePerm(share.PermStorage), func(c *gin.Context) {
			if massStor == nil {
				api.Err(c, api.CodeUnavailable, "storage not available")
				return
			}
			file, err := c.FormFile("file")
			if err != nil {
				api.Err(c, api.CodeBadRequest, "no file provided")
				return
			}
			f, err := file.Open()
			if err != nil {
				api.Err(c, api.CodeInternalError, err.Error())
				return
			}
			defer f.Close()
			if err := massStor.Upload(f, file.Filename, file.Size); err != nil {
				api.Err(c, api.CodeInternalError, err.Error())
				return
			}
			eventHub.Broadcast("storage_changed", gin.H{"ok": true})
			api.OK(c, gin.H{"name": file.Filename, "size": file.Size})
		})

		authorized.POST("/api/storage/delete", api.RequirePerm(share.PermStorage), func(c *gin.Context) {
			if massStor == nil {
				api.Err(c, api.CodeUnavailable, "storage not available")
				return
			}
			var req struct {
				Filename string `json:"filename" binding:"required"`
			}
			if err := c.ShouldBindJSON(&req); err != nil {
				api.Err(c, api.CodeBadRequest, "invalid request")
				return
			}
			if err := massStor.Delete(req.Filename); err != nil {
				api.Err(c, api.CodeInternalError, err.Error())
				return
			}
			eventHub.Broadcast("storage_changed", gin.H{"ok": true})
			api.OK(c, gin.H{"ok": true})
		})
	}

	// ========== Video & Audio WebSocket ==========
	authorized.GET("/ws/video/mjpeg", api.RequirePerm(share.PermView), api.RequireStream(share.StreamMJPEG), video.MJPEGHandler(streamMgr))
	authorized.GET("/ws/video/h264", api.RequirePerm(share.PermView), api.RequireStream(share.StreamH264), video.H264Handler(h264Broadcaster))
	authorized.GET("/ws/audio", api.RequirePerm(share.PermAudio), audioMgr.WSHandler())
	authorized.GET("/api/audio/status", api.RequirePerm(share.PermAudio), func(c *gin.Context) {
		api.OK(c, audioMgr.Status())
	})

	// WebRTC 信令（基于共享 H264Broadcaster 提供真 H.264 WebRTC 流）
	webrtcMgr := video.NewWebRTCManager(h264Broadcaster)
	authorized.POST("/api/webrtc/offer", api.RequirePerm(share.PermView), api.RequireStream(share.StreamWebRTC), webrtcMgr.HandleOffer())
	authorized.POST("/api/webrtc/candidate", api.RequirePerm(share.PermView), api.RequireStream(share.StreamWebRTC), webrtcMgr.HandleCandidate())

	// HID WebSocket
	if kb != nil && mouse != nil {
		authorized.GET("/ws/hid", api.RequirePerm(share.PermControl), ws.HIDHandler(kb, mouse))
	}

	// VMedia (lun.0 在线虚拟光驱 + lun.1 在线双向共享虚拟U盘)
	if onlineEnabled {
		nbdSrv := vmedia.NewNBDServer(cfg.Storage.GadgetLun)
		vmediaHandler = vmedia.NewVMediaHandler(nbdSrv)
		vmediaHandler.SetOnChange(func(mounted bool, name, dev string) {
			eventHub.Broadcast("vmedia_status", gin.H{
				"online_mounted": mounted,
				"name":           name,
				"device":         dev,
			})
		})
		authorized.GET("/ws/vmedia", api.RequirePerm(share.PermVMedia), vmediaHandler.HandleWS())
		authorized.GET("/api/vmedia/status", api.RequirePerm(share.PermVMedia), vmediaHandler.GetStatus())
		authorized.POST("/api/vmedia/unmount", api.RequirePerm(share.PermVMedia), vmediaHandler.HandleUnmount())

		sharedLun := cfg.Storage.SharedGadgetLun
		if sharedLun == "" && cfg.Storage.GadgetLun != "" {
			sharedLun = filepath.Join(filepath.Dir(filepath.Dir(cfg.Storage.GadgetLun)), "lun.1", "file")
		}
		udiskNbdSrv := vmedia.NewNBDServer(sharedLun)
		udiskHandler = vmedia.NewUDiskHandler(udiskNbdSrv)
		udiskHandler.SetOnChange(func(mounted bool, label string, size int64, dev string) {
			eventHub.Broadcast("udisk_status", gin.H{
				"mounted": mounted,
				"label":   label,
				"size":    size,
				"device":  dev,
			})
		})
		authorized.GET("/ws/udisk", api.RequirePerm(share.PermUDisk), udiskHandler.HandleWS())
		authorized.GET("/api/udisk/status", api.RequirePerm(share.PermUDisk), udiskHandler.GetStatus())
		authorized.POST("/api/udisk/unmount", api.RequirePerm(share.PermUDisk), udiskHandler.HandleUnmount())
	}

	// 前端静态文件
	if _, err := os.Stat("web/dist"); err == nil {
		r.StaticFS("/assets", http.Dir("web/dist/assets"))
		r.NoRoute(func(c *gin.Context) {
			// API 路径不存在时给 JSON 错误，否则回退 SPA index.html
			if strings.HasPrefix(c.Request.URL.Path, "/api/") || strings.HasPrefix(c.Request.URL.Path, "/ws/") {
				api.Err(c, api.CodeNotFound, "endpoint not found")
				return
			}
			// 板卡无 RTC 时系统时间为 1970 年，必须清除条件请求头并禁用 index.html 缓存，防止浏览器永远命中 304 旧入口
			c.Header("Cache-Control", "no-store, no-cache, must-revalidate")
			c.Header("Pragma", "no-cache")
			c.Header("Expires", "0")
			c.Request.Header.Del("If-Modified-Since")
			c.Request.Header.Del("If-None-Match")
			c.File("web/dist/index.html")
		})
	}

	// 启动局域网 mDNS / DNS-SD / LLMNR 发现服务 (默认 slimkvm.local)
	if err := mdns.Start(ctx, cfg.MDNSHostname, cfg.Listen); err != nil {
		log.Printf("警告: mDNS局域网发现启动失败: %v", err)
	}

	// 启动服务
	log.Printf("SlimKVM 启动在 %s", cfg.Listen)
	srv := &http.Server{Addr: cfg.Listen, Handler: r}
	go func() {
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("HTTP服务启动失败: %v", err)
		}
	}()

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit
	log.Println("正在关闭SlimKVM...")
	cancel()
	srv.Shutdown(context.Background())

	if capturer != nil {
		capturer.Close()
	}
	if kb != nil {
		kb.Close()
	}
	if mouse != nil {
		mouse.Close()
	}
	if atxCtrl != nil {
		atxCtrl.Close()
	}
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// 静默使用，避免占位
var _ = bytes.Buffer{}
var _ = io.Discard
var _ = json.RawMessage{}
var _ = jwt.RegisteredClaims{}

// Package share 管理一次性分享链接：受限权限 + 允许视频流 + TTL + 使用次数。
//
// 创建时返回一次完整 key（id.secret）；服务器只持久化 bcrypt(secret)。
// Claim 时校验 secret，扣减剩余次数；剩余 0 或过期则记为消费/过期。
package share

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"
)

// Permission 标识可授予分享 token 的能力集合。
const (
	PermView      = "view"      // 视频流、能力查询、快照、ATX LED 状态
	PermAudio     = "audio"     // HDMI 实时音频监听
	PermControl   = "control"   // 键盘鼠标实时输入与虚拟键盘
	PermClipboard = "clipboard" // 远程粘贴板文本发送
	PermATX       = "atx"       // 电源/重启控制
	PermStorage   = "storage"   // 本地 ISO 列表/上传/挂载
	PermVMedia    = "vmedia"    // 在线（NBD）只读镜像挂载 (lun.0)
	PermUDisk     = "udisk"     // 在线双向共享虚拟U盘文件互传 (lun.1)
)

// Stream 标识可授予分享 token 的视频流编码类型（默认仅开放 H.264 与 WebRTC，MJPEG 需手动勾选）。
const (
	StreamH264   = "h264"
	StreamWebRTC = "webrtc"
	StreamMJPEG  = "mjpeg"
)

// AllPermissions 返回当前支持的全部权限名（前端枚举用）。
func AllPermissions() []string {
	return []string{PermView, PermAudio, PermControl, PermClipboard, PermATX, PermStorage, PermVMedia, PermUDisk}
}

// AllStreams 返回当前支持的全部视频流模式名（前端枚举用）。
func AllStreams() []string {
	return []string{StreamH264, StreamWebRTC, StreamMJPEG}
}

// DefaultShareStreams 返回分享链接默认开放的视频流模式（不含高带宽 MJPEG）。
func DefaultShareStreams() []string {
	return []string{StreamH264, StreamWebRTC}
}

// Share 分享链接元数据。
type Share struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Creator     string   `json:"creator"`
	HashSecret  string   `json:"hash_secret"`
	Permissions []string `json:"permissions"`
	Streams     []string `json:"streams,omitempty"`
	CreatedAt   int64    `json:"created_at"`
	ExpiresAt   int64    `json:"expires_at"`    // unix 秒
	MaxUses     int      `json:"max_uses"`      // 0 表示无限
	UsedCount   int      `json:"used_count"`
	TokenTTL    int64    `json:"token_ttl_sec"` // claim 后 token 有效秒数
}

// EffectiveStreams 返回该分享实际允许的视频流列表（兼容旧数据缺省回落为 h264 + webrtc）。
func (s *Share) EffectiveStreams() []string {
	if len(s.Streams) == 0 {
		return DefaultShareStreams()
	}
	out := make([]string, len(s.Streams))
	copy(out, s.Streams)
	return out
}

// Public 返回脱敏视图（隐藏 hash_secret）。
func (s *Share) Public() map[string]any {
	return map[string]any{
		"id":            s.ID,
		"name":          s.Name,
		"creator":       s.Creator,
		"permissions":   s.Permissions,
		"streams":       s.EffectiveStreams(),
		"created_at":    s.CreatedAt,
		"expires_at":    s.ExpiresAt,
		"max_uses":      s.MaxUses,
		"used_count":    s.UsedCount,
		"token_ttl_sec": s.TokenTTL,
		"expired":       s.IsExpired(),
		"exhausted":     s.IsExhausted(),
	}
}

func (s *Share) IsExpired() bool {
	return s.ExpiresAt > 0 && time.Now().Unix() >= s.ExpiresAt
}

func (s *Share) IsExhausted() bool {
	return s.MaxUses > 0 && s.UsedCount >= s.MaxUses
}

// Store 持久化到 JSON 文件。
type Store struct {
	mu       sync.RWMutex
	filePath string
	shares   map[string]*Share
	onRevoke []func(id string) // Delete 或 CleanupExpired 时触发
}

// OnRevoke 注册分享撤销回调（用于广播给活跃 WebSocket 等）。
func (s *Store) OnRevoke(f func(id string)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.onRevoke = append(s.onRevoke, f)
}

func (s *Store) emitRevoke(ids []string) {
	s.mu.RLock()
	cbs := append([]func(string){}, s.onRevoke...)
	s.mu.RUnlock()
	for _, id := range ids {
		for _, f := range cbs {
			f(id)
		}
	}
}

func NewStore(filePath string) (*Store, error) {
	s := &Store{filePath: filePath, shares: make(map[string]*Share)}
	data, err := os.ReadFile(filePath)
	if err != nil {
		if os.IsNotExist(err) {
			return s, nil
		}
		return nil, err
	}
	var list []*Share
	if err := json.Unmarshal(data, &list); err != nil {
		return nil, err
	}
	for _, sh := range list {
		s.shares[sh.ID] = sh
	}
	return s, nil
}

func (s *Store) save() error {
	list := make([]*Share, 0, len(s.shares))
	for _, sh := range s.shares {
		list = append(list, sh)
	}
	data, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(s.filePath, data, 0600)
}

func randomHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// CreateOpts 创建参数。
type CreateOpts struct {
	Name        string
	Creator     string
	Permissions []string
	Streams     []string
	TTLSec      int64 // 链接本身有效期（秒）
	MaxUses     int   // 最大兑换次数；0 = 不限
	TokenTTLSec int64 // 兑换出 token 的有效秒数
}

// Create 返回 (id, fullKey, share, err)。fullKey 形如 "id.secret"。
func (s *Store) Create(opts CreateOpts) (string, string, *Share, error) {
	if len(opts.Permissions) == 0 {
		return "", "", nil, errors.New("at least one permission required")
	}
	for _, p := range opts.Permissions {
		ok := false
		for _, valid := range AllPermissions() {
			if p == valid {
				ok = true
				break
			}
		}
		if !ok {
			return "", "", nil, fmt.Errorf("unknown permission: %s", p)
		}
	}

	rawStreams := opts.Streams
	if len(rawStreams) == 0 {
		rawStreams = DefaultShareStreams()
	}
	seenStream := make(map[string]bool)
	for _, st := range rawStreams {
		ok := false
		for _, valid := range AllStreams() {
			if st == valid {
				ok = true
				break
			}
		}
		if !ok {
			return "", "", nil, fmt.Errorf("unknown stream mode: %s", st)
		}
		seenStream[st] = true
	}
	orderedStreams := make([]string, 0, len(seenStream))
	for _, valid := range AllStreams() {
		if seenStream[valid] {
			orderedStreams = append(orderedStreams, valid)
		}
	}

	if opts.TTLSec <= 0 {
		opts.TTLSec = 3600
	}
	if opts.MaxUses < 0 {
		opts.MaxUses = 0
	}
	if opts.TokenTTLSec <= 0 {
		opts.TokenTTLSec = opts.TTLSec
	}

	id, err := randomHex(4)
	if err != nil {
		return "", "", nil, err
	}
	secret, err := randomHex(16)
	if err != nil {
		return "", "", nil, err
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(secret), bcrypt.DefaultCost)
	if err != nil {
		return "", "", nil, err
	}

	now := time.Now().Unix()
	sh := &Share{
		ID:          id,
		Name:        opts.Name,
		Creator:     opts.Creator,
		HashSecret:  string(hash),
		Permissions: opts.Permissions,
		Streams:     orderedStreams,
		CreatedAt:   now,
		ExpiresAt:   now + opts.TTLSec,
		MaxUses:     opts.MaxUses,
		TokenTTL:    opts.TokenTTLSec,
	}

	s.mu.Lock()
	s.shares[id] = sh
	if err := s.save(); err != nil {
		delete(s.shares, id)
		s.mu.Unlock()
		return "", "", nil, err
	}
	s.mu.Unlock()

	return id, fmt.Sprintf("%s.%s", id, secret), sh, nil
}

// Claim 校验并扣减次数；返回 share 副本。失败时不修改。
func (s *Store) Claim(id, secret string) (*Share, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	sh, ok := s.shares[id]
	if !ok {
		return nil, errors.New("share not found")
	}
	if sh.IsExpired() {
		return nil, errors.New("share expired")
	}
	if sh.IsExhausted() {
		return nil, errors.New("share exhausted")
	}
	if err := bcrypt.CompareHashAndPassword([]byte(sh.HashSecret), []byte(secret)); err != nil {
		return nil, errors.New("invalid share key")
	}
	sh.UsedCount++
	if err := s.save(); err != nil {
		sh.UsedCount--
		return nil, err
	}
	cp := *sh
	return &cp, nil
}

// Get 仅查询，不计次。
func (s *Store) Get(id string) (*Share, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	sh, ok := s.shares[id]
	if !ok {
		return nil, false
	}
	cp := *sh
	return &cp, true
}

// List 按创建者过滤；creator == "" 返回全部。
func (s *Store) List(creator string) []*Share {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]*Share, 0, len(s.shares))
	for _, sh := range s.shares {
		if creator != "" && sh.Creator != creator {
			continue
		}
		cp := *sh
		out = append(out, &cp)
	}
	return out
}

// Delete 删除分享；creator 非空时强制校验所有者。
func (s *Store) Delete(id, creator string) error {
	s.mu.Lock()
	sh, ok := s.shares[id]
	if !ok {
		s.mu.Unlock()
		return os.ErrNotExist
	}
	if creator != "" && sh.Creator != creator {
		s.mu.Unlock()
		return os.ErrPermission
	}
	delete(s.shares, id)
	err := s.save()
	s.mu.Unlock()
	s.emitRevoke([]string{id})
	return err
}

// Rotate 重新生成 secret。旧链接立即失效，返回新的完整 key 字符串。
// 保留 permissions / streams / max_uses / used_count / expires_at 等所有其它字段。
func (s *Store) Rotate(id, creator string) (string, *Share, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sh, ok := s.shares[id]
	if !ok {
		return "", nil, os.ErrNotExist
	}
	if creator != "" && sh.Creator != creator {
		return "", nil, os.ErrPermission
	}
	if sh.IsExpired() {
		return "", nil, errors.New("share expired")
	}
	if sh.IsExhausted() {
		return "", nil, errors.New("share exhausted")
	}
	secret, err := randomHex(16)
	if err != nil {
		return "", nil, err
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(secret), bcrypt.DefaultCost)
	if err != nil {
		return "", nil, err
	}
	oldHash := sh.HashSecret
	sh.HashSecret = string(hash)
	if err := s.save(); err != nil {
		sh.HashSecret = oldHash
		return "", nil, err
	}
	cp := *sh
	return fmt.Sprintf("%s.%s", id, secret), &cp, nil
}

// RenameCreator 在用户修改登录名时同步迁移其名下分享链接归属。
func (s *Store) RenameCreator(oldUsername, newUsername string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	changed := false
	for _, sh := range s.shares {
		if sh.Creator == oldUsername {
			sh.Creator = newUsername
			changed = true
		}
	}
	if changed {
		_ = s.save()
	}
}

// CleanupExpired 清理已自然过期的分享。
// 已用完但未过期的分享会保留，以维持已签发 token 的会话有效性。
func (s *Store) CleanupExpired() int {
	s.mu.Lock()
	var revoked []string
	for id, sh := range s.shares {
		if sh.IsExpired() {
			delete(s.shares, id)
			revoked = append(revoked, id)
		}
	}
	if len(revoked) > 0 {
		_ = s.save()
	}
	s.mu.Unlock()
	s.emitRevoke(revoked)
	return len(revoked)
}

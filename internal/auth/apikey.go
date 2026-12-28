package auth

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"
)

// APIKey 长期 API Token，面向脚本/CI 调用。
// 创建时返回一次完整 key（user_xxx.<secret>）；服务器只持久化 bcrypt(secret)。
type APIKey struct {
	ID         string `json:"id"`         // 短前缀，用于 lookup（创建时返回，不敏感）
	Name       string `json:"name"`       // 用户备注
	Username   string `json:"username"`   // 拥有者
	HashSecret string `json:"hash_secret"` // bcrypt(secret)
	CreatedAt  int64  `json:"created_at"`
	LastUsed   int64  `json:"last_used,omitempty"`
}

// APIKeyStore 持久化 API Token，文件 JSON。
type APIKeyStore struct {
	mu       sync.RWMutex
	filePath string
	keys     map[string]*APIKey // by ID
}

func NewAPIKeyStore(filePath string) (*APIKeyStore, error) {
	s := &APIKeyStore{filePath: filePath, keys: make(map[string]*APIKey)}
	data, err := os.ReadFile(filePath)
	if err != nil {
		if os.IsNotExist(err) {
			return s, nil
		}
		return nil, err
	}
	var list []*APIKey
	if err := json.Unmarshal(data, &list); err != nil {
		return nil, err
	}
	for _, k := range list {
		s.keys[k.ID] = k
	}
	return s, nil
}

func (s *APIKeyStore) save() error {
	list := make([]*APIKey, 0, len(s.keys))
	for _, k := range s.keys {
		list = append(list, k)
	}
	data, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	return atomicWriteFile(s.filePath, data, 0600)
}

func randomHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// Create 生成一个新 token；返回 (id, fullKey, err)。fullKey 仅本次返回，不再可恢复。
func (s *APIKeyStore) Create(username, name string) (string, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	id, err := randomHex(4) // 8 hex 字符
	if err != nil {
		return "", "", err
	}
	secret, err := randomHex(24) // 48 hex 字符
	if err != nil {
		return "", "", err
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(secret), bcrypt.DefaultCost)
	if err != nil {
		return "", "", err
	}
	k := &APIKey{
		ID:         id,
		Name:       name,
		Username:   username,
		HashSecret: string(hash),
		CreatedAt:  time.Now().Unix(),
	}
	s.keys[id] = k
	if err := s.save(); err != nil {
		delete(s.keys, id)
		return "", "", err
	}
	full := fmt.Sprintf("sk_%s.%s", id, secret)
	return id, full, nil
}

// Validate 通过完整 key 字符串校验，命中则返回所属用户名并更新 LastUsed。
func (s *APIKeyStore) Validate(full string) (string, error) {
	if len(full) < 6 || full[:3] != "sk_" {
		return "", errors.New("invalid api key format")
	}
	rest := full[3:]
	dot := -1
	for i := 0; i < len(rest); i++ {
		if rest[i] == '.' {
			dot = i
			break
		}
	}
	if dot < 0 {
		return "", errors.New("invalid api key format")
	}
	id := rest[:dot]
	secret := rest[dot+1:]

	s.mu.RLock()
	k, ok := s.keys[id]
	s.mu.RUnlock()
	if !ok {
		return "", errors.New("api key not found")
	}
	if err := bcrypt.CompareHashAndPassword([]byte(k.HashSecret), []byte(secret)); err != nil {
		return "", errors.New("api key invalid")
	}

	s.mu.Lock()
	k.LastUsed = time.Now().Unix()
	_ = s.save()
	s.mu.Unlock()
	return k.Username, nil
}

// List 返回不含敏感字段的元数据（按创建时间新->旧排序）。
func (s *APIKeyStore) List(username string) []map[string]any {
	s.mu.RLock()
	defer s.mu.RUnlock()
	items := make([]*APIKey, 0, len(s.keys))
	for _, k := range s.keys {
		if username != "" && k.Username != username {
			continue
		}
		cp := *k
		items = append(items, &cp)
	}
	sort.Slice(items, func(i, j int) bool {
		return items[i].CreatedAt > items[j].CreatedAt
	})
	out := make([]map[string]any, 0, len(items))
	for _, k := range items {
		out = append(out, map[string]any{
			"id":         k.ID,
			"name":       k.Name,
			"username":   k.Username,
			"created_at": k.CreatedAt,
			"last_used":  k.LastUsed,
		})
	}
	return out
}

func (s *APIKeyStore) RenameOwner(oldUsername, newUsername string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	changed := false
	for _, k := range s.keys {
		if k.Username == oldUsername {
			k.Username = newUsername
			changed = true
		}
	}
	if changed {
		_ = s.save()
	}
}

func (s *APIKeyStore) Delete(id, username string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	k, ok := s.keys[id]
	if !ok {
		return os.ErrNotExist
	}
	if username != "" && k.Username != username {
		return os.ErrPermission
	}
	delete(s.keys, id)
	return s.save()
}

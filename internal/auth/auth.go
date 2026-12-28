package auth

import (
	"time"

	"github.com/golang-jwt/jwt/v5"
)

type Claims struct {
	Username    string   `json:"username"`
	Permissions []string `json:"permissions,omitempty"` // nil = 完全访问；非 nil = 仅这些权限
	Streams     []string `json:"streams,omitempty"`     // nil = 全部视频流；非 nil = 仅允许这些视频流模式
	ShareID     string   `json:"share_id,omitempty"`    // 分享链接兑换的 token 会带上源 share ID
	jwt.RegisteredClaims
}

type AuthService struct {
	store     *UserStore
	jwtSecret []byte
}

func NewAuthService(store *UserStore, jwtSecret string) *AuthService {
	return &AuthService{
		store:     store,
		jwtSecret: []byte(jwtSecret),
	}
}

// Login 校验密码后签发完整权限 token（24h）。
func (a *AuthService) Login(username, password string) (string, error) {
	if !a.store.Validate(username, password) {
		return "", ErrInvalidCredentials
	}
	tok, _, err := a.IssueToken(username, nil, nil, "", 24*time.Hour)
	return tok, err
}

// IssueToken 签发 JWT。perms == nil 表示完全访问；shareID 非空表示分享 token。
func (a *AuthService) IssueToken(username string, perms []string, streams []string, shareID string, ttl time.Duration) (string, int64, error) {
	exp := time.Now().Add(ttl)
	claims := &Claims{
		Username:    username,
		Permissions: perms,
		Streams:     streams,
		ShareID:     shareID,
		RegisteredClaims: jwt.RegisteredClaims{
			ExpiresAt: jwt.NewNumericDate(exp),
			IssuedAt:  jwt.NewNumericDate(time.Now()),
		},
	}
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	s, err := token.SignedString(a.jwtSecret)
	return s, exp.Unix(), err
}

func (a *AuthService) ValidateToken(tokenStr string) (*Claims, error) {
	claims := &Claims{}
	token, err := jwt.ParseWithClaims(tokenStr, claims, func(token *jwt.Token) (interface{}, error) {
		return a.jwtSecret, nil
	})
	if err != nil {
		return nil, err
	}
	if !token.Valid {
		return nil, ErrInvalidToken
	}
	return claims, nil
}

func (a *AuthService) Store() *UserStore {
	return a.store
}

type AuthError string

func (e AuthError) Error() string { return string(e) }

const (
	ErrInvalidCredentials AuthError = "invalid username or password"
	ErrInvalidToken       AuthError = "invalid token"
)

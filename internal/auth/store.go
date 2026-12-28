package auth

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"sync"

	"golang.org/x/crypto/bcrypt"
)

func atomicWriteFile(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, path)
}

type User struct {
	Username     string `json:"username"`
	PasswordHash string `json:"password_hash"`
}

type UserStore struct {
	mu       sync.RWMutex
	filePath string
	users    map[string]*User
}

func NewUserStore(filePath, defaultUser, defaultPassword string) (*UserStore, error) {
	s := &UserStore{
		filePath: filePath,
		users:    make(map[string]*User),
	}
	if err := s.load(); err != nil {
		if os.IsNotExist(err) {
			if err := s.CreateUser(defaultUser, defaultPassword); err != nil {
				return nil, err
			}
			return s, nil
		}
		return nil, err
	}
	return s, nil
}

func (s *UserStore) load() error {
	data, err := os.ReadFile(s.filePath)
	if err != nil {
		return err
	}
	var users []*User
	if err := json.Unmarshal(data, &users); err != nil {
		return err
	}
	for _, u := range users {
		s.users[u.Username] = u
	}
	return nil
}

func (s *UserStore) save() error {
	names := make([]string, 0, len(s.users))
	for name := range s.users {
		names = append(names, name)
	}
	sort.Strings(names)
	users := make([]*User, 0, len(names))
	for _, name := range names {
		users = append(users, s.users[name])
	}
	data, err := json.MarshalIndent(users, "", "  ")
	if err != nil {
		return err
	}
	return atomicWriteFile(s.filePath, data, 0600)
}

func (s *UserStore) Validate(username, password string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	u, ok := s.users[username]
	if !ok {
		return false
	}
	return bcrypt.CompareHashAndPassword([]byte(u.PasswordHash), []byte(password)) == nil
}

func (s *UserStore) CreateUser(username, password string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	s.users[username] = &User{Username: username, PasswordHash: string(hash)}
	return s.save()
}

func (s *UserStore) ChangePassword(username, newPassword string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.users[username]
	if !ok {
		return os.ErrNotExist
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(newPassword), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	u.PasswordHash = string(hash)
	return s.save()
}

func (s *UserStore) RenameUser(oldUsername, newUsername string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if oldUsername == newUsername {
		return nil
	}
	u, ok := s.users[oldUsername]
	if !ok {
		return os.ErrNotExist
	}
	if _, exists := s.users[newUsername]; exists {
		return errors.New("user already exists")
	}
	delete(s.users, oldUsername)
	s.users[newUsername] = &User{
		Username:     newUsername,
		PasswordHash: u.PasswordHash,
	}
	if err := s.save(); err != nil {
		delete(s.users, newUsername)
		s.users[oldUsername] = u
		return err
	}
	return nil
}

func (s *UserStore) ListUsers() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	names := make([]string, 0, len(s.users))
	for name := range s.users {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func (s *UserStore) DeleteUser(username string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.users[username]; !ok {
		return os.ErrNotExist
	}
	delete(s.users, username)
	return s.save()
}

func (s *UserStore) Exists(username string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	_, ok := s.users[username]
	return ok
}

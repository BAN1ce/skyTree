package auth

import (
	"context"
	"fmt"
	"os"
	"strings"

	packets "github.com/BAN1ce/skyTree/pkg/mqtt5"
	"golang.org/x/crypto/bcrypt"
	"gopkg.in/yaml.v3"
)

type staticUsersFile struct {
	Users []staticUser `yaml:"users"`
}

type staticUser struct {
	Username     string `yaml:"username"`
	Password     string `yaml:"password"`
	PasswordHash string `yaml:"password_hash"`
}

// StaticConnectProvider validates CONNECT against a YAML users file.
type StaticConnectProvider struct {
	users map[string]string
}

func NewStaticConnectProvider(path string) (*StaticConnectProvider, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil, fmt.Errorf("users_file is empty")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read users_file failed: %w", err)
	}
	var file staticUsersFile
	if err := yaml.Unmarshal(raw, &file); err != nil {
		return nil, fmt.Errorf("parse users_file failed: %w", err)
	}
	if len(file.Users) == 0 {
		return nil, fmt.Errorf("users_file contains no users")
	}
	users := make(map[string]string, len(file.Users))
	for _, user := range file.Users {
		username := strings.TrimSpace(user.Username)
		if username == "" {
			return nil, fmt.Errorf("users_file contains empty username")
		}
		if strings.TrimSpace(user.Password) != "" {
			return nil, fmt.Errorf("users_file contains plaintext password for username %q; use password_hash", username)
		}
		passwordHash := strings.TrimSpace(user.PasswordHash)
		if passwordHash == "" {
			return nil, fmt.Errorf("users_file contains empty password_hash for username %q", username)
		}
		if _, err := bcrypt.Cost([]byte(passwordHash)); err != nil {
			return nil, fmt.Errorf("users_file contains invalid bcrypt password_hash for username %q: %w", username, err)
		}
		if _, exists := users[username]; exists {
			return nil, fmt.Errorf("duplicate username in users_file")
		}
		users[username] = passwordHash
	}
	return &StaticConnectProvider{users: users}, nil
}

func (p *StaticConnectProvider) AuthenticateConnect(_ context.Context, _ string, connect *packets.Connect) error {
	if p == nil || connect == nil {
		return errAuthenticationFailed
	}
	if !connect.UsernameFlag || !connect.PasswordFlag {
		return errAuthenticationFailed
	}
	username := string(connect.Username)
	expected, ok := p.users[username]
	if !ok {
		return errAuthenticationFailed
	}
	if bcrypt.CompareHashAndPassword([]byte(expected), connect.Password) != nil {
		return errAuthenticationFailed
	}
	return nil
}

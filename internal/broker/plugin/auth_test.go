package plugin

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/BAN1ce/skyTree/config"
	"github.com/BAN1ce/skyTree/internal/broker/auth"
	brokerauth "github.com/BAN1ce/skyTree/internal/broker/auth"
	"github.com/BAN1ce/skyTree/logger"
	packets "github.com/BAN1ce/skyTree/pkg/mqtt5"
	"github.com/rs/zerolog"
	"golang.org/x/crypto/bcrypt"
	"io"
)

func TestNewAuthPluginRequiresCredentialSource(t *testing.T) {
	_, err := NewAuthPlugin(config.AuthPlugin{Enabled: true})
	if err == nil {
		t.Fatal("expected error when auth enabled without credential source")
	}
}

func TestAuthPluginRejectsAnonymousWhenDisabled(t *testing.T) {
	logger.Logger = &logger.SkyLogger{Logger: zerolog.New(io.Discard)}
	dir := t.TempDir()
	path := filepath.Join(dir, "users.yaml")
	if err := writeStaticUserHash(path, "alice", "secret"); err != nil {
		t.Fatalf("write users file: %v", err)
	}
	plugin, err := NewAuthPlugin(config.AuthPlugin{
		Enabled:        true,
		AllowAnonymous: false,
		UsersFile:      path,
	})
	if err != nil {
		t.Fatalf("NewAuthPlugin: %v", err)
	}
	err = plugin.OnReceivedConnect(context.Background(), "c1", &packets.Connect{})
	if err != brokerauth.ErrAuthenticationFailed {
		t.Fatalf("expected auth failure, got %v", err)
	}
}

func TestAuthPluginAcceptsValidStaticCredentials(t *testing.T) {
	logger.Logger = &logger.SkyLogger{Logger: zerolog.New(io.Discard)}
	dir := t.TempDir()
	path := filepath.Join(dir, "users.yaml")
	if err := writeStaticUserHash(path, "alice", "secret"); err != nil {
		t.Fatalf("write users file: %v", err)
	}
	plugin, err := NewAuthPlugin(config.AuthPlugin{
		Enabled:   true,
		UsersFile: path,
	})
	if err != nil {
		t.Fatalf("NewAuthPlugin: %v", err)
	}
	connect := &packets.Connect{
		UsernameFlag: true,
		PasswordFlag: true,
		Username:     "alice",
		Password:     []byte("secret"),
	}
	if err := plugin.OnReceivedConnect(context.Background(), "c1", connect); err != nil {
		t.Fatalf("expected auth success, got %v", err)
	}
}

var _ = auth.ErrAuthenticationFailed

func writeStaticUserHash(path, username, password string) error {
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
	if err != nil {
		return err
	}
	return os.WriteFile(path, []byte("users:\n  - username: "+username+"\n    password_hash: "+string(hash)+"\n"), 0o600)
}

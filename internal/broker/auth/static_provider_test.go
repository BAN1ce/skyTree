package auth

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	packets "github.com/BAN1ce/skyTree/pkg/mqtt5"
	"golang.org/x/crypto/bcrypt"
)

func TestStaticConnectProviderRejectsPlaintextPassword(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "users.yaml")
	if err := os.WriteFile(path, []byte("users:\n  - username: alice\n    password: secret\n"), 0o600); err != nil {
		t.Fatalf("write users file: %v", err)
	}

	_, err := NewStaticConnectProvider(path)
	if err == nil {
		t.Fatal("expected plaintext static password to be rejected")
	}
}

func TestStaticConnectProviderAcceptsBcryptPasswordHash(t *testing.T) {
	hash, err := bcrypt.GenerateFromPassword([]byte("secret"), bcrypt.MinCost)
	if err != nil {
		t.Fatalf("generate hash: %v", err)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "users.yaml")
	raw := []byte("users:\n  - username: alice\n    password_hash: " + string(hash) + "\n")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatalf("write users file: %v", err)
	}

	provider, err := NewStaticConnectProvider(path)
	if err != nil {
		t.Fatalf("NewStaticConnectProvider: %v", err)
	}
	connect := &packets.Connect{
		UsernameFlag: true,
		PasswordFlag: true,
		Username:     "alice",
		Password:     []byte("secret"),
	}
	if err := provider.AuthenticateConnect(context.Background(), "c1", connect); err != nil {
		t.Fatalf("expected auth success, got %v", err)
	}
	connect.Password = []byte("wrong")
	if err := provider.AuthenticateConnect(context.Background(), "c1", connect); !errors.Is(err, ErrAuthenticationFailed) {
		t.Fatalf("expected authentication failure for wrong password, got %v", err)
	}
}

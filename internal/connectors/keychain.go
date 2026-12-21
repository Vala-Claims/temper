package connectors

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

const keychainService = "dev.temper.connectors"

// KeychainStore stores credentials in the macOS login Keychain as generic
// passwords. The token never touches a file on disk. The platform
// requirement is enforced by NewKeychainStore; the methods themselves are
// platform-agnostic so their logic is testable on any OS.
type KeychainStore struct {
	// Account is the keychain entry name, e.g. "slack".
	Account string
	// KeychainPath overrides the keychain file; empty uses the default login
	// keychain search. Overridable for tests.
	KeychainPath string
	// Command runs `security`; tests substitute a recorder.
	Command func(name string, args ...string) ([]byte, error)
}

// NewKeychainStore builds the default store for one connector account.
// It fails on non-Darwin platforms: the Keychain does not exist there, and
// silently falling back to a file store would put a token on disk.
func NewKeychainStore(account string) (*KeychainStore, error) {
	if runtime.GOOS != "darwin" {
		return nil, fmt.Errorf("keychain store requires macOS (got %s)", runtime.GOOS)
	}
	return &KeychainStore{
		Account: account,
		Command: func(name string, args ...string) ([]byte, error) {
			return exec.Command(name, args...).Output()
		},
	}, nil
}

func (s *KeychainStore) run(args ...string) ([]byte, error) {
	run := s.Command
	if run == nil {
		run = func(name string, args ...string) ([]byte, error) {
			return exec.Command(name, args...).Output()
		}
	}
	full := args
	if s.KeychainPath != "" {
		full = append(args, s.KeychainPath)
	}
	return run("security", full...)
}

// Save replaces the stored credential. Keychain add fails when the entry
// exists, so delete first — delete-then-add is not atomic but a failure
// between them surfaces as "not connected", never as a stale token.
func (s *KeychainStore) Save(token SlackToken) error {
	data, err := json.Marshal(token)
	if err != nil {
		return err
	}
	_ = s.Delete()
	if _, err := s.run("add-generic-password", "-U",
		"-s", keychainService,
		"-a", s.Account,
		"-w", string(data)); err != nil {
		return fmt.Errorf("keychain write: %w", err)
	}
	return nil
}

// Load reads the stored credential, returning ErrNotConnected when absent.
func (s *KeychainStore) Load() (SlackToken, error) {
	out, err := s.run("find-generic-password", "-w",
		"-s", keychainService,
		"-a", s.Account)
	if err != nil {
		// security exits non-zero with empty output when the item is missing.
		if strings.TrimSpace(string(out)) == "" {
			return SlackToken{}, ErrNotConnected
		}
		return SlackToken{}, fmt.Errorf("keychain read: %w", err)
	}
	var token SlackToken
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(out))), &token); err != nil {
		return SlackToken{}, fmt.Errorf("decode stored credential: %w", err)
	}
	if token.Auth == "" {
		return SlackToken{}, ErrNotConnected
	}
	return token, nil
}

// Delete removes the stored credential; absent is a no-op.
func (s *KeychainStore) Delete() error {
	if runtime.GOOS != "darwin" {
		return nil // nothing was ever stored
	}
	_, err := s.run("delete-generic-password",
		"-s", keychainService,
		"-a", s.Account)
	if err != nil {
		// "could not be found" is the success case for delete.
		if strings.Contains(err.Error(), "could not be found") || strings.Contains(err.Error(), "SecKeychainItemNotFound") {
			return nil
		}
		return fmt.Errorf("keychain delete: %w", err)
	}
	return nil
}

// FakeStore is an in-memory CredentialStore for tests and non-macOS
// fallbacks where no platform store exists. It intentionally refuses to
// persist to disk: on non-Darwin the CLI reports "not connected" instead
// of silently writing a token to a file.
type FakeStore struct {
	Token   *SlackToken
	Saved   int
	Deleted int
}

func (f *FakeStore) Save(token SlackToken) error {
	cp := token
	f.Token = &cp
	f.Saved++
	return nil
}

func (f *FakeStore) Load() (SlackToken, error) {
	if f.Token == nil {
		return SlackToken{}, ErrNotConnected
	}
	return *f.Token, nil
}

func (f *FakeStore) Delete() error {
	if f.Token != nil {
		f.Deleted++
	}
	f.Token = nil
	return nil
}

// ConfigDir returns the per-user connector config directory (non-secret
// settings like client ID), creating nothing.
func ConfigDir() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "temper", "connectors"), nil
}

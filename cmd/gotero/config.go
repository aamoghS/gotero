package main

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// userConfigDir is replaced by tests.
var userConfigDir = os.UserConfigDir

// settings is what login and publications sync remember. The keys are stored
// as plain text in a file only the user can read.
type settings struct {
	APIKey   string   `json:"apiKey,omitempty"`
	UserID   string   `json:"userID,omitempty"`
	Username string   `json:"username,omitempty"`
	OAuth    bool     `json:"oauth,omitempty"` // gotero made APIKey, so it may revoke it
	LocalKey string   `json:"localKey,omitempty"`
	ORCID    string   `json:"orcid,omitempty"`
	URLs     []string `json:"urls,omitempty"`
	Author   string   `json:"author,omitempty"`
	Library  string   `json:"library,omitempty"` // the library ORCID, URLs and Author are for
	Known    []string `json:"known,omitempty"`   // PublicationReport.Known
}

func settingsPath() (string, error) {
	dir, err := userConfigDir()
	if err != nil {
		return "", fmt.Errorf("no config directory: %w", err)
	}
	return filepath.Join(dir, "gotero", "config.json"), nil
}

// loadSettings reads the saved settings. With no file, or no config directory
// to hold one, they are empty.
func loadSettings() (settings, error) {
	var s settings
	path, err := settingsPath()
	if err != nil {
		return s, nil
	}
	b, err := os.ReadFile(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return s, nil
	case err != nil:
		return s, fmt.Errorf("read saved settings: %w", err)
	}
	if err := json.Unmarshal(b, &s); err != nil {
		// The parse error is left out: it can quote the file, which holds keys.
		return settings{}, fmt.Errorf("%s is damaged; run 'gotero logout' to delete it", path)
	}
	return s, nil
}

// saveSettings replaces the file in one step, readable only by the user.
func saveSettings(s settings) error {
	path, err := settingsPath()
	if err != nil {
		return err
	}
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("save settings: %w", err)
	}
	f, err := os.CreateTemp(dir, "config-*.tmp") // created with mode 0600
	if err != nil {
		return fmt.Errorf("save settings: %w", err)
	}
	defer os.Remove(f.Name())
	_, err = f.Write(append(b, '\n'))
	if err = errors.Join(err, f.Sync(), f.Close()); err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		return fmt.Errorf("save settings: %w", err)
	}
	return nil
}

// useSaved fills what no flag or environment variable gave from the saved
// settings. The saved local key is used only in local mode, and the saved
// zotero.org key never is.
func (g *globals) useSaved() error {
	s, err := loadSettings()
	if err != nil {
		return err
	}
	if g.local {
		g.localKey = cmp.Or(g.localKey, s.LocalKey)
		return nil
	}
	g.apiKey = cmp.Or(g.apiKey, s.APIKey)
	if g.group == "" {
		g.user = cmp.Or(g.user, s.UserID)
	}
	return nil
}

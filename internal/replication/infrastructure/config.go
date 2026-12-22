package infrastructure

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

// Config は、この PC の tomonari の設定です。AWS の認証情報は書きません（環境変数か AWS のプロファイルから読む。AC-0006-04）。
type Config struct {
	Bucket string `json:"bucket"`
	Region string `json:"region"`
}

// Paths は、この PC の中の tomonari のファイルの置き場所です。
type Paths struct{ Dir string }

// DefaultPaths は、OS の設定のフォルダーの下の tomonari のフォルダーです。TOMONARI_HOME で変えられます。
func DefaultPaths() (Paths, error) {
	if d := os.Getenv("TOMONARI_HOME"); d != "" {
		return Paths{Dir: d}, nil
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return Paths{}, err
	}
	return Paths{Dir: filepath.Join(base, "tomonari")}, nil
}

// Config ほかは、それぞれのファイルのパスです。
func (p Paths) Config() string     { return filepath.Join(p.Dir, "config.json") }
func (p Paths) Key() string        { return filepath.Join(p.Dir, "key") }
func (p Paths) State() string      { return filepath.Join(p.Dir, "state.json") }
func (p Paths) Lock() string       { return filepath.Join(p.Dir, "state.lock") }
func (p Paths) Entries() string    { return filepath.Join(p.Dir, "entries") }
func (p Paths) Locations() string  { return filepath.Join(p.Dir, "locations.json") }
func (p Paths) Notified() string   { return filepath.Join(p.Dir, "notified.json") }
func (p Paths) Reviews() string    { return filepath.Join(p.Dir, "reviews.json") }
func (p Paths) Update() string     { return filepath.Join(p.Dir, "update.json") }
func (p Paths) DaemonLock() string { return filepath.Join(p.Dir, "daemon.lock") }
func (p Paths) Log() string        { return filepath.Join(p.Dir, "daemon.log") }

// LoadConfig は設定を読みます。無ければ ok=false です。
func LoadConfig(path string) (Config, bool, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return Config{}, false, nil
	}
	if err != nil {
		return Config{}, false, err
	}
	var c Config
	return c, true, json.Unmarshal(b, &c)
}

// SaveConfig は設定を書きます。
func SaveConfig(path string, c Config) error {
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, append(b, '\n'), 0o600)
}

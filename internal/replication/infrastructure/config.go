package infrastructure

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/perorin0418/tomonari/internal/replication/application"
)

// Config は、この PC の tomonari の設定です。AWS の認証情報は書きません（環境変数か AWS のプロファイルから読む。AC-0006-04）。
type Config struct {
	Bucket string `json:"bucket"`
	Region string `json:"region"`
	// Profile は、AWS のプロファイル名です。空なら AWS の標準の探し方です（REQ-0006-11）。
	Profile string `json:"profile,omitempty"`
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
func (p Paths) WorkLock() string   { return filepath.Join(p.Dir, "work.lock") }
func (p Paths) Entries() string    { return filepath.Join(p.Dir, "entries") }
func (p Paths) Locations() string  { return filepath.Join(p.Dir, "locations.json") }
func (p Paths) Folders() string    { return filepath.Join(p.Dir, "folder-locations.json") }
func (p Paths) Excludes() string   { return filepath.Join(p.Dir, "excludes") }
func (p Paths) Kinds() string      { return filepath.Join(p.Dir, "kinds.json") }
func (p Paths) Notified() string   { return filepath.Join(p.Dir, "notified.json") }
func (p Paths) Update() string     { return filepath.Join(p.Dir, "update.json") }
func (p Paths) DaemonLock() string { return filepath.Join(p.Dir, "daemon.lock") }
func (p Paths) Log() string        { return filepath.Join(p.Dir, "daemon.log") }
func (p Paths) Quit() string       { return filepath.Join(p.Dir, "quit.json") }
func (p Paths) Link() string       { return filepath.Join(p.Dir, "link.json") }

// WebView は、画面の部品（WebView2）が自分のファイルを置くフォルダーです。ほかの PC へ移すものではないので、
// 利用者のフォルダーのうち、この PC だけのもの（%LocalAppData%）に置きます。
func (p Paths) WebView() string {
	if base, err := os.UserCacheDir(); err == nil && os.Getenv("TOMONARI_HOME") == "" {
		return filepath.Join(base, "tomonari", "webview")
	}
	return filepath.Join(p.Dir, "webview")
}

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

// SettingsFile は、保管庫の設定をこの PC のファイルに置き、設定から AWS の部品を作ります（application.Opener）。
type SettingsFile struct {
	Paths Paths
	Ring  KeyringAPI // OS の資格情報の保管の仕組み（無ければ、利用者だけが読めるファイルに鍵を置く）
}

// Settings は、残した設定を読みます。
func (f SettingsFile) Settings() (application.Settings, bool, error) {
	c, ok, err := LoadConfig(f.Paths.Config())
	return application.Settings{Bucket: c.Bucket, Region: c.Region, Profile: c.Profile}, ok, err
}

// Save は、設定を書きます。
func (f SettingsFile) Save(s application.Settings) error {
	return SaveConfig(f.Paths.Config(), Config{Bucket: s.Bucket, Region: s.Region, Profile: s.Profile})
}

// Open は、設定から保管庫と鍵の部品を作ります。
func (f SettingsFile) Open(s application.Settings) (*application.KeyService, error) {
	vault, notices, err := NewAWSProfile(context.Background(), s.Bucket, s.Region, s.Profile)
	if err != nil {
		return nil, err
	}
	k := f.KeysOnly(s)
	k.Vault, k.Notices = vault, notices
	return k, nil
}

// KeysOnly は、AWS の部品を持たない、この PC の鍵を読むだけの部品を作ります。
func (f SettingsFile) KeysOnly(s application.Settings) *application.KeyService {
	return &application.KeyService{Factory: DefaultArgon2(),
		Store: KeyStore{Keyring: f.Ring, Service: "tomonari", User: s.Bucket, FilePath: f.Paths.Key()}}
}

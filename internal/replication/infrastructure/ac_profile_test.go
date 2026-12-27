package infrastructure_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/perorin0418/tomonari/internal/replication/application"
	"github.com/perorin0418/tomonari/internal/replication/domain"
	rinfra "github.com/perorin0418/tomonari/internal/replication/infrastructure"
	"github.com/perorin0418/tomonari/internal/replication/presentation"
)

// TestProfileHelper は、別のプロセスとして動かし、残した設定（前に設定を書くときはその値も）から AWS へつなぎます。
func TestProfileHelper(t *testing.T) {
	dir := os.Getenv("TOMONARI_TEST_DIR")
	if dir == "" {
		t.Skip("ほかのテストが、別のプロセスとして動かします")
	}
	f := rinfra.SettingsFile{Paths: rinfra.Paths{Dir: dir}}
	if s := os.Getenv("TOMONARI_TEST_SETUP"); s != "" {
		up := &application.VaultSetup{Engine: &application.Engine{Store: &application.MemoryStateStore{}}, Opener: f}
		set, err := up.Fill("tomonari-test", "ap-northeast-1", &s)
		if err == nil {
			err = f.Save(set)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	set, _, err := f.Settings()
	if err != nil {
		t.Fatal(err)
	}
	k, err := f.Open(set)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = k.Vault.Get("x")
	_ = k.Notices.EnsureTopicAndBucketNotification()
	_, _ = k.Notices.CreateQueue("q")
	_, _ = k.Notices.SameAccount("https://sqs.example/123456789012/q")
}

// awsPC は、AWS の設定ファイルだけがある PC です。別のプロセスから、手元の HTTP サーバーを AWS としてつなぎます。
type awsPC struct {
	t    *testing.T
	home string
	dir  string
	mu   sync.Mutex
	used map[string]string // サービス → 使ったアクセスキー
}

func newAWSPC(t *testing.T) *awsPC {
	t.Helper()
	p := &awsPC{t: t, home: t.TempDir(), dir: t.TempDir(), used: map[string]string{}}
	cred := regexp.MustCompile(`Credential=([^/]+)/[^/]+/[^/]+/([^/]+)/`)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		if m := cred.FindStringSubmatch(r.Header.Get("Authorization")); m != nil {
			p.mu.Lock()
			p.used[m[2]] = m[1]
			p.mu.Unlock()
		}
		w.WriteHeader(http.StatusForbidden)
	}))
	t.Cleanup(srv.Close)
	_ = os.MkdirAll(filepath.Join(p.home, ".aws"), 0o700)
	var conf, creds strings.Builder
	for _, name := range []string{"default", "work", "other"} {
		head := "profile " + name
		if name == "default" {
			head = name
		}
		fmt.Fprintf(&conf, "[%s]\nendpoint_url = %s\n", head, srv.URL)
		fmt.Fprintf(&creds, "[%s]\naws_access_key_id = AKIA%s\naws_secret_access_key = secret-%s\n", name, strings.ToUpper(name), name)
	}
	for f, s := range map[string]string{"config": conf.String(), "credentials": creds.String()} {
		if err := os.WriteFile(filepath.Join(p.home, ".aws", f), []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return p
}

// connect は、AWS の環境変数を env だけにした別のプロセスでつなぎ、サービスごとに使ったアクセスキーを返します。
func (p *awsPC) connect(env ...string) map[string]string {
	p.t.Helper()
	p.mu.Lock()
	p.used = map[string]string{}
	p.mu.Unlock()
	cmd := exec.Command(os.Args[0], "-test.run=^TestProfileHelper$")
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(strings.ToUpper(kv), "AWS_") {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	cmd.Env = append(cmd.Env, "HOME="+p.home, "USERPROFILE="+p.home, "TOMONARI_TEST_DIR="+p.dir)
	cmd.Env = append(cmd.Env, env...)
	if out, err := cmd.CombinedOutput(); err != nil {
		p.t.Fatalf("別のプロセス：%v\n%s", err, out)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.used
}

func allUse(used map[string]string, key string) bool {
	for _, s := range []string{"s3", "sns", "sqs", "sts"} {
		if used[s] != key {
			return false
		}
	}
	return true
}

// AC-0006-30-PROFILE
func TestAC_0006_30_Profile(t *testing.T) {
	p := newAWSPC(t)
	used := p.connect("TOMONARI_TEST_SETUP= work ", "AWS_PROFILE=other", "AWS_ACCESS_KEY_ID=AKIAENV", "AWS_SECRET_ACCESS_KEY=secret-env")
	cfg, _, err := rinfra.LoadConfig(rinfra.Paths{Dir: p.dir}.Config())
	b, _ := os.ReadFile(rinfra.Paths{Dir: p.dir}.Config())
	leaked := strings.Contains(string(b), "AKIA") || strings.Contains(string(b), "secret-")
	t.Logf("実際: 残った名前=%q（誤り=%v）、使ったアクセスキー=%v、設定ファイルに認証情報=%v", cfg.Profile, err, used, leaked)
	check(t, cfg.Profile == "work" && allUse(used, "AKIAWORK") && !leaked, "指定したプロファイルが使われないか、認証情報が書かれました")
}

// AC-0006-31-PROFILE-EMPTY
func TestAC_0006_31_ProfileEmpty(t *testing.T) {
	p := newAWSPC(t)
	old := `{"bucket":"tomonari-test","region":"ap-northeast-1"}`
	if err := os.WriteFile(rinfra.Paths{Dir: p.dir}.Config(), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	byProfile := p.connect("AWS_PROFILE=other")
	byKey := p.connect("AWS_ACCESS_KEY_ID=AKIAENV", "AWS_SECRET_ACCESS_KEY=secret-env", "AWS_ENDPOINT_URL=")
	none := p.connect()
	t.Logf("実際: AWS_PROFILE=other のとき=%v、アクセスキーがあるとき=%v、環境変数が無いとき=%v", byProfile, byKey, none)
	check(t, allUse(byProfile, "AKIAOTHER") && allUse(byKey, "AKIAENV") && allUse(none, "AKIADEFAULT"), "標準の探し方と違う認証情報が使われました")
}

// AC-0006-36-PROFILE-AUTOSTART
func TestAC_0006_36_ProfileAutostart(t *testing.T) {
	p := newAWSPC(t)
	if err := rinfra.SaveConfig(rinfra.Paths{Dir: p.dir}.Config(), rinfra.Config{Bucket: "tomonari-test", Region: "ap-northeast-1", Profile: "work"}); err != nil {
		t.Fatal(err)
	}
	used := p.connect()
	t.Logf("実際: AWS の環境変数なしで使ったアクセスキー=%v", used)
	check(t, allUse(used, "AKIAWORK"), "指定したプロファイルが使われません")
}

// AC-0006-32（本物の AWS の部品：無い名前は、その名前を示して断る）
func TestMissingProfileMessage(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(dir, "config"))
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(dir, "credentials"))
	_, _, err := rinfra.NewAWSProfile(context.Background(), "b", "ap-northeast-1", "wrok")
	t.Logf("実際: 誤り=%v", err)
	check(t, err != nil && strings.Contains(err.Error(), "「wrok」が見つかりません"), "無いプロファイル名を示しません")
}

// AC-0006-40（本物の AWS の部品：キューの URL のアカウントと、STS の答えを比べる）
func TestSameAccount(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/xml")
		fmt.Fprint(w, `<GetCallerIdentityResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><GetCallerIdentityResult><Arn>arn:aws:iam::111122223333:user/u</Arn><UserId>U</UserId><Account>111122223333</Account></GetCallerIdentityResult></GetCallerIdentityResponse>`)
	}))
	defer srv.Close()
	hangingS3(t, srv.URL)
	_, n, err := rinfra.NewAWS(context.Background(), "b", "ap-northeast-1")
	if err != nil {
		t.Fatal(err)
	}
	same, e1 := n.SameAccount("https://sqs.ap-northeast-1.amazonaws.com/111122223333/q")
	other, e2 := n.SameAccount("https://sqs.ap-northeast-1.amazonaws.com/999900001111/q")
	_, e3 := n.SameAccount("壊れた URL")
	t.Logf("実際: 同じアカウント=%v（%v）、別のアカウント=%v（%v）、読めない URL の誤り=%v", same, e1, other, e2, e3)
	check(t, same && !other && e1 == nil && e2 == nil && e3 != nil, "アカウントの比べ方が違います")
}

type profiles = map[string]*rinfra.FakeProfile

// profiled は、プロファイル now で加わり、項目 a を L1・L2 で同期している PC を作ります。
func profiled(t *testing.T, now string, ps profiles) (*rinfra.World, *rinfra.Device) {
	t.Helper()
	w := rinfra.NewWorld()
	d := w.AddDevice("desk", "P1")
	d.Settings.Profiles = ps
	set := rinfra.TestSettings()
	set.Profile = now
	_ = d.Settings.Save(set)
	d.Engine.Reconnect, d.Tolerant = d.Vault.Connect, true
	d.Write(L1, "v1")
	d.AddItem("a", L1, L2)
	w.Settle()
	if h := d.Engine.Health(); h.Offline || !d.Has(L2, "v1") {
		t.Fatalf("前提：同期していません：%+v", h)
	}
	return w, d
}

func with(profile string) application.Settings {
	s := rinfra.TestSettings()
	s.Profile = profile
	return s
}

// setupCLI は、d と同じ PC の別の端末で setup を打ちます。
func setupCLI(w *rinfra.World, d *rinfra.Device, args ...string) (string, error) {
	term := w.Terminal(d)
	term.Vault.Opener = d.Vault.Opener
	out := &bytes.Buffer{}
	c := &presentation.CLI{Engine: term.Engine, Vault: term.Vault, Out: out, In: bufio.NewReader(strings.NewReader("")),
		ReadSecret: func(string) (string, error) { return "P1", nil }}
	err := c.Run("setup", args)
	return out.String(), err
}

// AC-0006-32-PROFILE-MISSING
func TestAC_0006_32_ProfileMissing(t *testing.T) {
	w, d := profiled(t, "work", profiles{"work": {}})
	_, err := setupCLI(w, d, "--profile", "wrok")
	fresh := w.NewBlankDevice("new")
	fresh.Settings.Profiles = profiles{"work": {}}
	err2 := fresh.Vault.Setup(with("wrok"), "P1", "")
	t.Logf("実際: 設定済みの PC=%v（残った名前=%q）、設定していない PC=%v（設定した=%v）", err, d.Settings.Saved.Profile, err2, fresh.Settings.Set)
	check(t, err != nil && err2 != nil && strings.Contains(err.Error(), "wrok") && strings.Contains(err2.Error(), "wrok") &&
		d.Settings.Saved.Profile == "work" && !fresh.Settings.Set, "断らないか、設定が変わりました")
}

// AC-0006-37-PROFILE-LOST
func TestAC_0006_37_ProfileLost(t *testing.T) {
	other := &rinfra.FakeProfile{}
	ps := profiles{"work": {}, "": other}
	w, d := profiled(t, "work", ps)
	work := ps["work"]
	delete(ps, "work")
	w.Restart(d)
	d.Engine.Vault, d.Engine.Notices, d.Engine.Cipher = nil, nil, nil
	attach := d.Vault.Attach()
	w.Settle()
	d.Write(L1, "v2")
	w.Settle()
	h, local := d.Engine.Health(), d.Has(L2, "v2")
	for _, name := range d.Settings.Opened[1:] {
		check(t, name == "work", "ほかの認証情報でつなごうとしました："+name)
	}
	ps["work"] = work
	took, ok := w.Until(10*time.Second, func() bool { return !d.Engine.Health().Offline && d.Engine.QueueLength() == 0 })
	t.Logf("実際: 様子=%v「%s」、起動を続けられる誤り=%v、同じ PC の中の写し=%v、ほかの認証情報で書いた回数=%d、戻してからつながるまで=%s（%v）",
		h.Offline, h.OfflineText, application.IsBlocked(attach), local, other.Used.Load(), took, ok)
	check(t, h.Offline && strings.Contains(h.OfflineText, "「work」が見つかりません") && application.IsBlocked(attach) && local && other.Used.Load() == 0 && ok, "理由を示さないか、直りません")
}

// AC-0006-33-PROFILE-CHANGE
func TestAC_0006_33_ProfileChange(t *testing.T) {
	work := &rinfra.FakeProfile{}
	w, d := profiled(t, "", profiles{"": {}, "work": work})
	q := d.Engine.QueueRef()
	out, err := setupCLI(w, d, "--bucket", "tomonari-test", "--region", "ap-northeast-1", "--profile", "work")
	if err != nil {
		t.Fatal(err)
	}
	opened := len(d.Settings.Opened)
	took, ok := w.Until(10*time.Second, func() bool { return len(d.Settings.Opened) > opened && !d.Engine.Health().Offline })
	before := work.Used.Load()
	d.Write(L1, "v2")
	w.Settle()
	m := d.Engine.Membership()
	t.Logf("実際: 替わるまで=%s（%v）、開いたプロファイル=%v、参加=%s、キューが同じ=%v、その後 work で送った回数=%d、端末の出力=%q",
		took, ok, d.Settings.Opened, m.State, m.QueueRef == q, work.Used.Load()-before, out)
	check(t, ok && m.State == domain.Joined && m.QueueRef == q && work.Used.Load() > before && d.Engine.QueueLength() == 0 && strings.Contains(out, "もう同期に加わっています"), "常駐の接続が替わりません")
}

// AC-0006-35-PROFILE-ONLY
func TestAC_0006_35_ProfileOnly(t *testing.T) {
	w, d := profiled(t, "", profiles{"": {}, "work": {}})
	_, err := setupCLI(w, d, "--profile", "work")
	blank := w.NewBlankDevice("new")
	_, err2 := setupCLI(w, blank, "--profile", "work")
	t.Logf("実際: 誤り=%v、設定=%+v、参加=%s、設定していない PC=%v", err, d.Settings.Saved, d.Engine.Membership().State, err2)
	check(t, err == nil && d.Settings.Saved == with("work") && d.Engine.Joined() && err2 == application.ErrNotSetUp, "プロファイル名だけを変えられません")
}

// AC-0006-39-PROFILE-KEEP（端末。画面は internal/desktop の TestAC_0006_39_Screen）
func TestAC_0006_39_ProfileKeep(t *testing.T) {
	w, d := profiled(t, "work", profiles{"": {}, "work": {}})
	_, err := setupCLI(w, d, "--bucket", "tomonari-test", "--region", "ap-northeast-1")
	first := d.Settings.Saved.Profile
	out, err2 := setupCLI(w, d, "--profile", " ")
	t.Logf("実際: 省いた後=%q（%v）、空を明示した後=%q（%v）、出力=%q", first, err, d.Settings.Saved.Profile, err2, out)
	check(t, err == nil && err2 == nil && first == "work" && d.Settings.Saved == with("") && strings.Contains(out, "常駐には端末の環境変数が渡らない"), "省いたときか、取り消したときの扱いが違います")
}

// AC-0006-40-PROFILE-REJECT
func TestAC_0006_40_ProfileReject(t *testing.T) {
	deny := &rinfra.FakeProfile{Deny: func(string) bool { return true }}
	other := &rinfra.FakeProfile{OtherAccount: true}
	w, d := profiled(t, "work", profiles{"work": {}, "noread": deny, "other": other, "second": {}})
	for _, name := range []string{"noread", "other", "second"} {
		if name == "second" {
			d.Offline()
		}
		_, err := setupCLI(w, d, "--profile", name)
		d.Online()
		t.Logf("実際: %s=%v、残った名前=%q", name, err, d.Settings.Saved.Profile)
		why := map[string]string{"noread": "読めない", "other": "別の AWS アカウント", "second": "つながりません"}[name]
		check(t, err != nil && strings.Contains(err.Error(), name) && strings.Contains(err.Error(), why) && strings.Contains(err.Error(), "今の設定のまま") && d.Settings.Saved.Profile == "work", "断らないか、設定が変わりました")
	}
	d.Write(L1, "v2")
	w.Settle()
	t.Logf("実際: 別のアカウントで作ろうとした回数=%d、送り待ち=%d、様子=%+v", other.Made.Load(), d.Engine.QueueLength(), d.Engine.Health())
	check(t, other.Made.Load() == 0 && !d.Engine.Health().Offline && vaultContent(w, d, "a") == "v2", "作ったか、同期が続きません")
}

// termEnv は、端末の環境変数で見つかる認証情報が、常駐とは違うことを表します。
type termEnv struct {
	*rinfra.MemorySettings
	env *rinfra.FakeProfile
}

func (e termEnv) Open(s application.Settings) (*application.KeyService, error) {
	if s.Profile != "" {
		return e.MemorySettings.Open(s)
	}
	return (&rinfra.MemorySettings{Keys: e.Keys, Profiles: profiles{"": e.env}}).Open(s)
}

// AC-0006-41-PROFILE-CLEAR-ACCOUNT
func TestAC_0006_41_ClearAccount(t *testing.T) {
	def := &rinfra.FakeProfile{OtherAccount: true}
	w, d := profiled(t, "work", profiles{"": def, "work": {}})
	q := d.Engine.QueueRef()
	term := w.Terminal(d)
	term.Vault.Opener = termEnv{d.Settings, &rinfra.FakeProfile{}}
	err := term.Vault.Setup(with(""), "P1", "")
	w.Step(time.Minute)
	h := d.Engine.Health()
	t.Logf("実際: 設定=%v（残った名前=%q）、常駐の様子=%v「%s」、別のアカウントで作ろうとした回数=%d、キューが同じ=%v", err, d.Settings.Saved.Profile, h.Offline, h.OfflineText, def.Made.Load(), d.Engine.QueueRef() == q)
	check(t, err == nil && d.Settings.Saved.Profile == "" && h.Offline && strings.Contains(h.OfflineText, "別の AWS アカウント") && def.Made.Load() == 0 && d.Engine.QueueRef() == q, "理由を示さないか、別のアカウントに作りました")
}

// AC-0006-42-PROFILE-RENEW
func TestAC_0006_42_ProfileRenew(t *testing.T) {
	work := &rinfra.FakeProfile{}
	w, d := profiled(t, "work", profiles{"work": work})
	work.Expired.Store(1)
	d.Write(L1, "v2")
	w.Settle()
	h := d.Engine.Health()
	work.Cred.Store(1)
	took, ok := w.Until(10*time.Second, func() bool { return !d.Engine.Health().Offline })
	w.Settle()
	t.Logf("実際: 期限切れの様子=%v「%s」、書き直してからつながるまで=%s（%v）、送り待ち=%d", h.Offline, h.OfflineText, took, ok, d.Engine.QueueLength())
	check(t, h.Offline && h.Auth && ok && vaultContent(w, d, "a") == "v2", "起動し直さないとつながりません")
}

// AC-0006-43-ACCOUNT-UNKNOWN
func TestAC_0006_43_AccountUnknown(t *testing.T) {
	p := &rinfra.FakeProfile{NoIdentity: true}
	w, d := profiled(t, "", profiles{"": p})
	w.Restart(d)
	d.Tolerant = true
	d.Write(L1, "v2")
	w.Settle()
	h := d.Engine.Health()
	t.Logf("実際: つながっていない=%v、保管庫の中身=%q、作ろうとした回数=%d", h.Offline, vaultContent(w, d, "a"), p.Made.Load())
	check(t, !h.Offline && vaultContent(w, d, "a") == "v2" && p.Made.Load() == 0, "確かめられないだけで止まるか、作りました")
}

// AC-0006-44-LOCAL-COPY-CONTINUES
func TestAC_0006_44_LocalCopy(t *testing.T) {
	for _, offline := range []bool{true, false} {
		p := &rinfra.FakeProfile{}
		w, d := profiled(t, "work", profiles{"work": p})
		if offline {
			d.Offline()
		} else {
			p.OtherAccount = true
		}
		w.Restart(d)
		d.Vault = &application.VaultSetup{Engine: d.Engine, Opener: d.Settings}
		d.Engine.Reconnect = d.Vault.Connect
		w.Settle()
		h := d.Engine.Health()
		d.Write(L1, "v2")
		took, ok := w.Until(5*time.Second, func() bool { return d.Has(L2, "v2") })
		t.Logf("実際: ネットが切れている=%v → 様子=%v「%s」、L2 に写るまで=%s（%v）", offline, h.Offline, h.OfflineText, took, ok)
		check(t, h.Offline && ok, "同じ PC の中の写しが止まりました")
	}
}

// pollNotices は、受け取りを長く待つ知らせです。
type pollNotices struct {
	domain.Notices
	ctx  context.Context
	long chan bool // 長い待ちを始めた
}

func (n pollNotices) WithContext(ctx context.Context) domain.Notices { n.ctx = ctx; return n }

func (n pollNotices) Receive(q string, wait time.Duration) ([]string, error) {
	keys, err := n.Notices.Receive(q, 0)
	if err != nil || len(keys) > 0 || wait == 0 {
		return keys, err
	}
	select {
	case n.long <- true:
	default:
	}
	select {
	case <-n.ctx.Done():
		return nil, n.ctx.Err()
	case <-time.After(wait):
		return nil, nil
	}
}

// lockedSettings は、別の goroutine から読み書きできる設定です（本物では、設定のファイルに当たる）。
type lockedSettings struct {
	*rinfra.MemorySettings
	mu sync.Mutex
}

func (l *lockedSettings) Settings() (application.Settings, bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.MemorySettings.Settings()
}

func (l *lockedSettings) Save(s application.Settings) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.MemorySettings.Save(s)
}

// AC-0006-33（本物の常駐：20 秒の長いポーリングの途中でも、待たずに新しい接続に替わる）
func TestSwitchDuringLongPoll(t *testing.T) {
	work := &rinfra.FakeProfile{}
	w, d := profiled(t, "", profiles{"": {}, "work": work})
	d.Stopped = true
	long := make(chan bool, 1)
	d.Keys.Notices = pollNotices{Notices: d.Keys.Notices, ctx: context.Background(), long: long}
	d.Engine.Clock = wallClock{}
	set := &lockedSettings{MemorySettings: d.Settings}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	w.Restart(d)
	d.Vault = &application.VaultSetup{Engine: d.Engine, Opener: set}
	d.Engine.Reconnect = d.Vault.Connect
	go func() { done <- (&application.Daemon{Engine: d.Engine}).Run(ctx) }()
	defer func() { cancel(); <-done }()
	select {
	case <-long:
	case <-time.After(15 * time.Second):
		t.Fatal("前提：長い待ちが始まりません")
	}
	start := time.Now()
	if err := set.Save(with("work")); err != nil {
		t.Fatal(err)
	}
	<-long // 新しい接続で、受け取りの待ちを始めた
	took := time.Since(start)
	h := d.Engine.Health()
	t.Logf("実際: 新しい接続で受け取り始めるまで=%s、つながっていない=%v", took, h.Offline)
	check(t, took < 10*time.Second && !h.Offline, "長い待ちが終わるまで替わりません")
}

// AC-0006-42（本物の常駐：認証の失敗から戻るとき、受け取りの答えが作り直しの間隔より遅くても、途中で打ち切らずにつながる）
func TestRenewOnSlowLine(t *testing.T) {
	work := &rinfra.FakeProfile{}
	w, d := profiled(t, "work", profiles{"work": work})
	d.Stopped = true
	d.Engine.Clock = wallClock{}
	w.Restart(d)
	set := &lockedSettings{MemorySettings: d.Settings}
	d.Vault = &application.VaultSetup{Engine: d.Engine, Opener: set}
	d.Engine.Reconnect = d.Vault.Connect
	work.Expired.Store(1)
	work.Slow = 2500 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- (&application.Daemon{Engine: d.Engine}).Run(ctx) }()
	defer func() { cancel(); <-done }()
	wait := func(max time.Duration, cond func() bool) (time.Duration, bool) {
		start := time.Now()
		for time.Since(start) < max {
			if cond() {
				return time.Since(start), true
			}
			time.Sleep(50 * time.Millisecond)
		}
		return max, false
	}
	if _, ok := wait(15*time.Second, func() bool { return d.Engine.Health().Auth }); !ok {
		t.Fatal("前提：認証の失敗になりません")
	}
	work.Cred.Store(1)
	took, ok := wait(10*time.Second, func() bool { return !d.Engine.Health().Offline })
	t.Logf("実際: 受け取りに 2.5 秒かかる回線で、書き直してからつながるまで=%s（%v）", took, ok)
	check(t, ok, "作り直しが受け取りを打ち切り続けて、つながりません")
}

// AC-0006-40・AC-0006-41（プロファイル名が同じままの入れ直しでも、別のアカウントなら断り、確かめられないだけなら作らずに受け付ける）
func TestSameNameSetupChecksAccount(t *testing.T) {
	for _, c := range []struct {
		env *rinfra.FakeProfile
		ok  bool
	}{{&rinfra.FakeProfile{OtherAccount: true}, false}, {&rinfra.FakeProfile{NoIdentity: true}, true}} {
		w, d := profiled(t, "", profiles{"": {}})
		term := w.Terminal(d)
		term.Vault.Opener = termEnv{d.Settings, c.env}
		err := term.Vault.Setup(with(""), "P1", "")
		t.Logf("実際: 別のアカウント=%v、確かめられない=%v → 誤り=%v、作ろうとした回数=%d", c.env.OtherAccount, c.env.NoIdentity, err, c.env.Made.Load())
		check(t, (err == nil) == c.ok && c.env.Made.Load() == 0, "断り方が違うか、確かめる前に作りました")
	}
}

// AC-0006-43（キューが無くなっても、アカウントを確かめられるまで作り直さず、変更は 1 分ごとの突き合わせで届く）
func TestQueueNotRecreatedUntilAccountKnown(t *testing.T) {
	p := &rinfra.FakeProfile{}
	w, d := profiled(t, "", profiles{"": p})
	other := w.AddDevice("laptop", "P1")
	w.Settle()
	if err := other.SetLocation("a", L1); err != nil {
		t.Fatal(err)
	}
	w.Settle()
	p.NoIdentity = true
	q := d.Engine.QueueRef()
	w.Cloud.DeleteQueueOutside(q)
	w.Settle()
	other.Write(L1, "v2")
	took, got := w.Until(90*time.Second, func() bool { return d.Has(L1, "v2") })
	made, kept := p.Made.Load(), d.Engine.QueueRef() == q
	p.NoIdentity = false
	_, again := w.Until(2*time.Minute, func() bool { return p.Made.Load() > 0 && d.Engine.QueueRef() != q })
	t.Logf("実際: 確かめられない間に作ろうとした回数=%d（キューの記録はそのまま=%v）、変更が届くまで=%s（%v）、確かめられた後に作り直した=%v", made, kept, took, got, again)
	check(t, made == 0 && kept && got && again, "確かめる前に作ったか、変更が届かないか、作り直しません")
}

// REQ-0006-15（案内する手順：参加をやめ、別の AWS アカウントで設定して、加え直せる。片付けられない記録を残さない）
func TestMoveToOtherAccount(t *testing.T) {
	w, d := profiled(t, "work", profiles{"work": {}, "other": {OtherAccount: true}})
	if err := d.Engine.Leave(false); err != nil {
		t.Fatal(err)
	}
	left := len(w.Cloud.Objects())
	err := d.Vault.Setup(with("other"), "P1", "")
	jerr := d.Engine.Join("desk")
	w.Settle()
	records := 0
	for k := range w.Cloud.Objects() {
		if strings.HasPrefix(k, "l/") || strings.HasPrefix(k, "left/") {
			records++
		}
	}
	h := d.Engine.Health()
	t.Logf("実際: 設定=%v、加え直し=%v、つながっていない=%v「%s」、片付けの記録=%d、保管庫の中身=%d→%d 件", err, jerr, h.Offline, h.OfflineText, records, left, len(w.Cloud.Objects()))
	check(t, err == nil && jerr == nil && !h.Offline && records == 0, "案内した手順で移れないか、記録が残りました")
}

// REQ-0006-02・REQ-0006-15（プロファイルが AWS の設定から消えた PC でも、端末から参加をやめて、別のプロファイルで加え直せる）
func TestLeaveWithLostProfile(t *testing.T) {
	ps := profiles{"work": {}, "other": {OtherAccount: true}}
	w, d := profiled(t, "work", ps)
	delete(ps, "work")
	d.Stopped = true
	term := w.Terminal(d)
	term.Engine.Vault, term.Engine.Notices, term.Engine.Cipher = nil, nil, nil
	attach := term.Vault.Attach()
	asked := term.Engine.Leave(false)
	left := term.Engine.Leave(true)
	state := term.Engine.Membership().State
	setup := term.Vault.Setup(with("other"), "P1", "")
	join := term.Engine.Join("desk")
	t.Logf("実際: 部品=%v、確かめる前=%v、やめる=%v（%s）、別のプロファイルの設定=%v、加え直し=%v", attach, asked, left, state, setup, join)
	check(t, application.IsBlocked(attach) && errors.Is(asked, application.ErrLeaveOffline) && left == nil && state == domain.Left && setup == nil && join == nil, "参加をやめられないか、加え直せません")
}

// REQ-0006-02・REQ-0006-12（プロファイルが無いまま動き出した、加わっていない PC の常駐も、プロファイルを戻せば起動し直さずにつながる）
func TestLostProfileNotJoined(t *testing.T) {
	for _, leaving := range []bool{true, false} {
		ps := profiles{"work": {}}
		w, d := profiled(t, "work", ps)
		work := ps["work"]
		if !leaving {
			if err := d.Engine.Leave(false); err != nil {
				t.Fatal(err)
			}
		}
		delete(ps, "work")
		d.Stopped = true
		if leaving {
			term := w.Terminal(d)
			_ = term.Vault.Attach()
			if err := term.Engine.Leave(true); err != nil {
				t.Fatal(err)
			}
		}
		w.Restart(d)
		d.Engine.Vault, d.Engine.Notices, d.Engine.Cipher = nil, nil, nil
		d.Vault = &application.VaultSetup{Engine: d.Engine, Opener: d.Settings}
		d.Engine.Reconnect = d.Vault.Connect
		attach := d.Vault.Attach()
		d.Stopped, d.Tolerant = false, true
		w.Settle()
		waiting := d.Engine.State().PendingLeave
		ps["work"] = work
		took, written := w.Until(2*time.Minute, func() bool { return !d.Engine.State().PendingLeave }) // やり直しは間を空けて試す
		w.Settle()
		join := d.Engine.Join("desk")
		t.Logf("実際: やめたことの書き残しあり=%v、部品=%v → 戻す前の書き残し=%v、戻した後に書けた=%v（%s）、加え直し=%v", leaving, attach, waiting, written, took, join)
		check(t, application.IsBlocked(attach) && waiting == leaving && written && join == nil, "プロファイルを戻しても、つながりません")
	}
}

// AC-0006-41（別のアカウントで止まった後、認証情報の用意に時間がかかる正しいものに直しても、つながる）
func TestSlowIdentityAfterOtherAccount(t *testing.T) {
	p := &rinfra.FakeProfile{}
	w, d := profiled(t, "work", profiles{"work": p})
	p.OtherAccount = true
	w.Restart(d)
	d.Vault = &application.VaultSetup{Engine: d.Engine, Opener: d.Settings}
	d.Engine.Reconnect = d.Vault.Connect
	w.Settle()
	stopped := d.Engine.Health().OfflineText
	p.OtherAccount, p.SlowIdentity = false, 3
	took, ok := w.Until(20*time.Second, func() bool { return !d.Engine.Health().Offline })
	t.Logf("実際: 止まった理由=%q、直してからつながるまで=%s（%v）", stopped, took, ok)
	check(t, strings.Contains(stopped, "別の AWS アカウント") && ok, "止まらないか、直してもつながりません")
}

type wallClock struct{}

func (wallClock) Now() time.Time { return time.Now() }

// 前の版の tomonari が読めるように、指定が無ければ config.json に profile を書きません。
func TestConfigWithoutProfile(t *testing.T) {
	b, err := json.Marshal(rinfra.Config{Bucket: "b", Region: "r"})
	t.Logf("実際: %s（%v、%s）", b, err, runtime.GOOS)
	check(t, err == nil && !strings.Contains(string(b), "profile"), "指定が無いのに profile を書きました")
}

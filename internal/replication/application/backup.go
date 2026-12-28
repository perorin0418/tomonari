package application

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/perorin0418/tomonari/internal/replication/domain"
)

func isPrecondition(err error) bool { return errors.Is(err, domain.ErrPrecondition) }

func (e *Engine) queueOf(rf *domain.ReplicaFile) *QueueEntry {
	k := replicaKey(rf.Kind, rf.Name)
	q := e.st.Queue[k]
	if q == nil {
		q = &QueueEntry{Kind: rf.Kind, Name: rf.Name}
		e.st.Queue[k] = q
	}
	return q
}

func (e *Engine) queueBackup(rf *domain.ReplicaFile, b BackupToSend) {
	if rf.Kind == domain.ExcludeEntry {
		return // 除外の記載は、戻す対象にしない（POL-0148）
	}
	b.Content = append([]byte{}, b.Content...)
	q := e.queueOf(rf)
	q.Backups = append(q.Backups, b)
}

func (e *Engine) queueNote(rf *domain.ReplicaFile, n NoteToSend) {
	if rf.Kind == domain.ExcludeEntry {
		return // 除外の記載は、上書きされても知らせない（POL-0148）
	}
	q := e.queueOf(rf)
	q.Notes = append(q.Notes, n)
}

// hasTentative は、書けたかをまだ確かめていない、残す中身か知らせがあるかを返します。
func (e *Engine) hasTentative(k string) bool {
	q := e.st.Queue[k]
	if q == nil {
		return false
	}
	for _, b := range q.Backups {
		if b.For != "" {
			return true
		}
	}
	for _, n := range q.Notes {
		if n.For != "" {
			return true
		}
	}
	return false
}

// settleTentative は、書けたかを確かめずに終わった書き込みを、保管庫の今の版で確かめます。届いていれば送り、
// 届いていなければ捨てます。版の付随情報で確かめられない版に替わっていたら、残す中身だけは残します（失うと戻せないため）。
func (e *Engine) settleTentative(t target, v vaultSide) {
	k := replicaKey(t.kind, t.name)
	if !e.hasTentative(k) {
		return
	}
	put := map[string]bool{v.env.ID: v.Known}
	for _, id := range v.env.Prev {
		put[id] = true
	}
	unsure := !v.Known || v.env.ID == ""
	q := e.st.Queue[k]
	var bs []BackupToSend
	for _, b := range q.Backups {
		if b.For == "" || put[b.For] || unsure {
			b.For = ""
			bs = append(bs, b)
		}
	}
	var ns []NoteToSend
	for _, n := range q.Notes {
		if n.For == "" || put[n.For] {
			n.For = ""
			ns = append(ns, n)
		}
	}
	q.Backups, q.Notes = bs, ns
	e.dropEmpty(k)
}

func (e *Engine) confirm(t target, id string) {
	if q := e.st.Queue[replicaKey(t.kind, t.name)]; q != nil {
		for i := range q.Backups {
			if q.Backups[i].For == id {
				q.Backups[i].For = ""
			}
		}
		for i := range q.Notes {
			if q.Notes[i].For == id {
				q.Notes[i].For = ""
			}
		}
	}
}

func (e *Engine) dropTentative(t target, id string) {
	k := replicaKey(t.kind, t.name)
	q := e.st.Queue[k]
	if q == nil {
		return
	}
	var bs []BackupToSend
	for _, b := range q.Backups {
		if b.For != id {
			bs = append(bs, b)
		}
	}
	var ns []NoteToSend
	for _, n := range q.Notes {
		if n.For != id {
			ns = append(ns, n)
		}
	}
	q.Backups, q.Notes = bs, ns
	e.dropEmpty(k)
}

func (e *Engine) dropEmpty(k string) {
	if q := e.st.Queue[k]; q != nil && len(q.Backups) == 0 && len(q.Notes) == 0 {
		delete(e.st.Queue, k)
	}
}

// sendQueue は、残した中身と負けた知らせを、1 つずつ送ります。30 日を過ぎたものは送りません（INV-0107）。
func (e *Engine) sendQueue(t target) error {
	k := replicaKey(t.kind, t.name)
	q := e.st.Queue[k]
	if q == nil {
		return nil
	}
	defer e.dropEmpty(k)
	var bs []BackupToSend
	for i, b := range q.Backups {
		if b.For != "" {
			bs = append(bs, b)
			continue
		}
		if e.now().Sub(b.DeletedAt) > domain.Retention {
			continue
		}
		if err := e.putBackup(t.name, b); err != nil {
			q.Backups = append(bs, q.Backups[i:]...)
			return err
		}
	}
	q.Backups = bs
	var ns []NoteToSend
	for i, n := range q.Notes {
		if n.For != "" {
			ns = append(ns, n)
			continue
		}
		if err := e.putNote(t.name, n); err != nil {
			q.Notes = append(ns, q.Notes[i:]...)
			return err
		}
	}
	q.Notes = ns
	return nil
}

// resendQueues は、送れずに残った中身と知らせを送り直します。選び待ちと形の誤った項目の分は送りません。
func (e *Engine) resendQueues() error { // 選び待ちと形の誤りの間も、残すと決めた負けた中身は送る（INV-0105）
	for k, q := range e.st.Queue {
		rf := e.st.Replicas[k]
		if q.Kind != domain.ConfigFile || rf != nil && !e.sendable(rf, k) {
			continue
		}
		if rf != nil && rf.State == domain.Untracked && e.hasTentative(k) {
			// 置き場所がもう無く、比べることも無い：書けたかを、ここで確かめる。
			v, err := e.getVault(q.Kind, q.Name)
			if err != nil {
				return err
			}
			e.settleTentative(target{kind: q.Kind, name: q.Name}, v)
		}
		if err := e.sendQueue(target{kind: q.Kind, name: q.Name}); err != nil {
			return err
		}
	}
	return nil
}

func (e *Engine) putBackup(name domain.ItemName, b BackupToSend) error {
	if err := e.ensureNotRemovedForWrite(); err != nil {
		return err
	}
	w, err := e.backupWrite(name, b)
	if err != nil {
		return err
	}
	_, err = e.Vault.Put(w.key, w.data, w.opt)
	return err
}

// vaultWrite は、保管庫へ書く 1 つの中身です（暗号化して名前を決めたもの。ロックの外で書くために前もって作る）。
type vaultWrite struct {
	key  string
	data []byte
	opt  domain.PutOptions
	kind string // 残した版なら、種類と中身の指紋（この操作で置いたかを見分ける）
}

// backupWrite は、残す中身を、保管庫へ書く形にします。
func (e *Engine) backupWrite(name domain.ItemName, b BackupToSend) (vaultWrite, error) {
	kind := b.Kind
	if kind == "" {
		kind = domain.BeforeDelete
	}
	key, data, opt, err := e.backupObject(name, b, kind)
	if err != nil {
		return vaultWrite{}, err
	}
	return vaultWrite{key: key, data: data, opt: opt, kind: string(kind) + hashOf(b.Content)}, nil
}

func (e *Engine) backupObject(name domain.ItemName, b BackupToSend, kind domain.BackupKind) (key string, data []byte, opt domain.PutOptions, err error) {
	rec := backupRecord{Kind: domain.ConfigFile, Name: name, DeletedAt: b.DeletedAt, Content: b.Content, Why: kind, Maker: b.Maker}
	if item, path, ok := domain.SplitMember(name); ok {
		rec.Kind, rec.Name, rec.Path, rec.Exec, rec.By, rec.ErasedAt = domain.FolderMember, item, path, b.Exec, b.By, b.ErasedAt
	}
	if data, err = e.sealJSON(rec); err != nil {
		return "", nil, opt, err
	}
	key = e.backupPrefix(name) + e.objectName("backup", fmt.Sprintf("%s|%d|%s|%s", name, b.DeletedAt.UnixNano(), kind, hashOf(b.Content)))
	return key, data, domain.PutOptions{Tags: map[string]string{ExpireTagKey: expireTag(b.DeletedAt, e.now())}}, nil
}

func (e *Engine) notePrefix(device string) string {
	return prefixNote + e.objectName("notes", device) + "/"
}

func (e *Engine) putNote(name domain.ItemName, n NoteToSend) error {
	if err := e.ensureNotRemovedForWrite(); err != nil {
		return err
	}
	key, data, opt, err := e.noteObject(name, n)
	if err != nil {
		return err
	}
	_, err = e.Vault.Put(key, data, opt)
	return err
}

func (e *Engine) noteObject(name domain.ItemName, n NoteToSend) (key string, data []byte, opt domain.PutOptions, err error) {
	rec := noteRecord{Item: name, Kind: n.Kind, At: n.At}
	if item, path, ok := domain.SplitMember(name); ok {
		rec.Item, rec.Path = item, path
	}
	data, err = e.sealJSON(rec)
	return e.notePrefix(n.To) + newID(), data, domain.PutOptions{Tags: map[string]string{ExpireTagKey: expireTag(n.At, e.now())}}, err
}

// readNotes は、自分あての負けた知らせを読み、通知を頼んでから保管庫から消します（INV-0132）。
// 消す前に止まっても 2 回知らせないよう、知らせた識別を先に覚えます。
func (e *Engine) readNotes(noticed map[string]bool, full bool) error {
	own := e.notePrefix(e.st.Membership.Name)
	var keys []string
	for k := range noticed {
		if strings.HasPrefix(k, own) {
			keys = append(keys, k)
		}
	}
	if full {
		all, err := e.Vault.List(own)
		if err != nil {
			return err
		}
		keys = all
	}
	sort.Strings(keys)
	folders := map[domain.OverwriteNoticeRequested]int{} // フォルダーの項目の分は、1 度に読んだ分を、項目と種類ごとに 1 回にまとめる（REQ-0013-04）
	defer func() {
		for _, n := range sortedNotices(folders) {
			e.events().OverwriteNoticeRequested(n)
		}
	}()
	for _, k := range keys {
		obj, err := e.Vault.Get(k)
		if errors.Is(err, domain.ErrNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		if _, told := e.st.Noted[k]; !told {
			e.st.Noted[k] = e.now()
			var n noteRecord
			if err := e.openJSON(obj.Data, &n); err == nil {
				if err := e.save(); err != nil {
					return err
				}
				if n.Path != "" {
					folders[domain.OverwriteNoticeRequested{Item: n.Item, Kind: n.Kind}]++
				} else {
					e.events().OverwriteNoticeRequested(domain.OverwriteNoticeRequested{Item: n.Item, Kind: n.Kind})
				}
			}
		}
		if err := e.ensureNotRemovedForWrite(); err != nil {
			return err
		}
		if err := e.Vault.Delete(k); err != nil && !errors.Is(err, domain.ErrNotFound) {
			return err
		}
	}
	for k, at := range e.st.Noted {
		if e.now().Sub(at) > domain.Retention+48*time.Hour {
			delete(e.st.Noted, k)
		}
	}
	return nil
}

// sendable は、送り待ちの負けた中身を、いま送ってよいかです。書けたかを確かめる途中のものは、写しているときか、
// 置き場所がもう無いときだけ片付けられます。
func (e *Engine) sendable(rf *domain.ReplicaFile, k string) bool {
	return rf.State == domain.Syncing || rf.State == domain.Untracked || !e.hasTentative(k)
}

// pendingCount は、送り待ちの件数です。選び待ちのファイルは、選ぶまで送らないので数えません。
// 項目の記載は、中身が変わったものだけを数えます（設定ファイルの変更を映しただけのものは、設定ファイルの方で数える）。
func (e *Engine) pendingCount() int {
	n := 0
	for k, rf := range e.st.Replicas {
		if rf.State != domain.Syncing {
			if e.st.Queue[k] != nil && e.sendable(rf, k) {
				n++ // 置き場所を外した・選び待ち・形の誤りの項目の、残すと決めた負けた中身
			}
			continue
		}
		unsent := rf.Unsent != nil && !(rf.Kind == domain.ItemEntry && rf.Unsent.Resent)
		if unsent || e.st.Queue[k] != nil {
			n++
		}
	}
	for item, f := range e.st.Folders {
		if f.State == domain.Syncing {
			n += f.Out
		}
		for k := range e.st.Queue {
			_, unsent := f.Members[strings.TrimPrefix(k, replicaKey(domain.FolderMember, item+"/"))]
			if strings.HasPrefix(k, replicaKey(domain.FolderMember, item+"/")) && !(unsent && f.State == domain.Syncing) {
				n++
			}
		}
	}
	return n
}

// QueueLength は、送り待ちの件数を返します。
func (e *Engine) QueueLength() int {
	if done, err := e.begin(); err == nil {
		defer done()
	} else if e.st == nil {
		e.st = NewState()
	}
	return e.pendingCount()
}

// fullHousekeeping は、全体の突き合わせのときの片付けです（期限切れ・やめた PC のキュー・配ったことのある印・PC の一覧の時刻）。
func (e *Engine) fullHousekeeping() error {
	// 誤りの後の拾い直しは 1 分ごとに来るので、保管庫の中身を全部読む片付けは 1 時間に 1 回までにする。
	now := e.Clock.Now()
	chores := !e.retrying || now.Sub(e.lastChores) >= ExpiryInterval
	if chores {
		e.lastChores = now // 片付けが誤りで終わっても間引く
		if err := e.expireOld(); err != nil {
			return err
		}
		if err := e.cleanupQueues(); err != nil {
			return err
		}
	}
	shared, err := e.Vault.List(prefixShared)
	if err != nil {
		return err
	}
	have := map[string]bool{}
	for _, k := range shared {
		have[k] = true
	}
	for _, rf := range e.st.Replicas {
		if rf.Kind != domain.ConfigFile || rf.State == domain.Untracked {
			continue
		}
		if rf.Marked && !have[e.sharedKey(rf.Name)] {
			rf.Marked = false
		}
		if err := e.markShared(rf); err != nil {
			return err
		}
	}
	if e.HoldForUpdate && !e.noticeEnsured {
		// 前の版で加わった PC の保管庫にも、印と負けた知らせの場所の変更の知らせを足す（POL-0144）。
		// 足せなくても、30 秒ごとの読み直しで 1 分以内を守る（POL-0140）。
		err := e.mayCreate()
		if err == nil {
			err = e.notices().EnsureTopicAndBucketNotification()
		}
		if err != nil {
			e.warn(fmt.Errorf("変更の知らせの設定を足せません（30 秒ごとに読み直します）：%w", err))
		} else {
			e.noticeEnsured = true
		}
	}
	e.st.LastFull = e.now()
	if !chores {
		return nil
	}
	return e.touchDeviceRecord()
}

// expireOld は、30 日を過ぎた消す前の版・上書きされた版・消した印・負けた知らせを、保管庫から消します（INV-0107・AC-0004-03）。
func (e *Engine) expireOld() error {
	now := e.now()
	e.st.LastExpiry = e.Clock.Now()
	expire := func(prefix string, at func(data []byte) (time.Time, bool)) error {
		keys, err := e.Vault.List(prefix)
		if err != nil {
			return err
		}
		for _, k := range keys {
			obj, err := e.Vault.Get(k)
			if errors.Is(err, domain.ErrOffline) {
				return err
			}
			if err != nil {
				continue
			}
			if t, ok := at(obj.Data); !ok || now.Sub(t) <= domain.Retention {
				continue
			}
			if err := e.ensureNotRemovedForWrite(); err != nil {
				return err
			}
			if err := e.Vault.Delete(k); err != nil && !errors.Is(err, domain.ErrNotFound) {
				return err
			}
		}
		return nil
	}
	if err := expire(prefixBackup, func(data []byte) (time.Time, bool) {
		var b backupRecord
		err := e.openJSON(data, &b)
		return b.DeletedAt, err == nil
	}); err != nil {
		return err
	}
	if err := e.expireMembers(); err != nil {
		return err
	}
	if err := expire(prefixNote, func(data []byte) (time.Time, bool) {
		var n noteRecord
		err := e.openJSON(data, &n)
		return n.At, err == nil
	}); err != nil {
		return err
	}
	return expire(prefixConfig, func(data []byte) (time.Time, bool) {
		var env envelope
		if err := e.openJSON(data, &env); err != nil || env.Exists || now.Sub(env.DeletedAt) <= domain.Retention {
			return time.Time{}, false
		}
		// 消した印が消えると、残っていた古いファイルを見分けられなくなるので、配ったことのある印を置いてから消す（INV-0129）。
		if shared, err := e.isShared(env.Name); err != nil || !shared {
			rf := e.replica(domain.ConfigFile, env.Name)
			if rf.VaultVersion == "" {
				rf.VaultVersion = "tombstone"
				defer func() { rf.VaultVersion = "" }()
			}
			rf.Marked = false
			delete(e.markTry, string(env.Name))
			if err := e.markShared(rf); err != nil || !rf.Marked {
				return time.Time{}, false
			}
		}
		return env.DeletedAt, true
	})
}

// BackupView は、戻せる版の 1 つです（REQ-0004-05）。
type BackupView struct {
	ID      string // 戻すときに指定する識別
	Kind    domain.BackupKind
	At      time.Time // 消した時刻か、上書きした時刻
	Maker   string
	Expires time.Time
	Size    int
	Path    string // フォルダーの項目での、中のファイルのパス
	By      string // 消した PC（フォルダーの項目の、消す前の版だけ）
}

type storedBackup struct {
	domain.DeletedBackup
	keys []string // 同じ中身・同じ種類のもの（いちばん新しいものにまとめる）
}

func (b storedBackup) id() string { return shortID(b.keys[0]) }

func shortID(key string) string {
	id := key[strings.LastIndex(key, "/")+1:]
	if len(id) > 10 {
		id = id[:10]
	}
	return id
}

// backups は、残した版を新しい順に返します。同じ中身を 2 台の PC が残したものは、1 つにまとめます。
func (e *Engine) backups(name domain.ItemName) ([]storedBackup, error) {
	keys, err := e.Vault.List(e.backupPrefix(name))
	if err != nil {
		return nil, err
	}
	var all []storedBackup
	for _, k := range keys {
		obj, err := e.Vault.Get(k)
		if errors.Is(err, domain.ErrOffline) {
			return nil, err // 読めていないだけなので、「戻せる版が無い」とは言わない
		}
		if err != nil {
			continue
		}
		var b backupRecord
		if err := e.openJSON(obj.Data, &b); err != nil {
			continue
		}
		if b.Why == "" {
			b.Why = domain.BeforeDelete
		}
		all = append(all, storedBackup{keys: []string{k}, DeletedBackup: domain.DeletedBackup{
			Item: name, Kind: b.Why, DeletedAt: b.DeletedAt, Maker: b.Maker, Content: b.Content, State: domain.Kept, Key: k}})
	}
	sort.Slice(all, func(i, j int) bool {
		if !all[i].DeletedAt.Equal(all[j].DeletedAt) {
			return all[i].DeletedAt.After(all[j].DeletedAt)
		}
		return all[i].Key < all[j].Key
	})
	var out []storedBackup
	at := map[string]int{}
	for _, b := range all {
		id := string(b.Kind) + hashOf(b.Content)
		if i, ok := at[id]; ok {
			out[i].keys = append(out[i].keys, b.Key)
			continue
		}
		at[id] = len(out)
		out = append(out, b)
	}
	return out, nil
}

func (e *Engine) restorable(name domain.ItemName) (usable []storedBackup, expired bool, err error) {
	all, err := e.backups(name)
	if err != nil {
		return nil, false, err
	}
	for _, b := range all {
		if b.Restorable(e.now()) {
			usable = append(usable, b)
		} else {
			expired = true
		}
	}
	return usable, expired, nil
}

// Versions は、30 日以内に戻せる版を、新しい順に返します（REQ-0004-05）。
func (e *Engine) Versions(name domain.ItemName) ([]BackupView, error) {
	done, err := e.begin()
	if err != nil {
		return nil, err
	}
	defer done()
	if e.st.Membership.State != domain.Joined {
		return nil, ErrNotJoined
	}
	if e.Cipher == nil {
		return nil, domain.ErrNotVerified
	}
	bs, _, err := e.restorable(name)
	if err != nil {
		return nil, err
	}
	return viewsOf(bs), nil
}

func viewsOf(bs []storedBackup) []BackupView {
	var out []BackupView
	for _, b := range bs {
		out = append(out, BackupView{ID: b.id(), Kind: b.Kind, At: b.DeletedAt, Maker: b.Maker, Expires: b.DeletedAt.Add(domain.Retention), Size: len(b.Content)})
	}
	return out
}

// CompareVersion は、戻せる版の中身と、いまの共有の中身を返します。どちらも変えません。
func (e *Engine) CompareVersion(name domain.ItemName, id string) (old, now PendingSide, err error) {
	done, err := e.begin()
	if err != nil {
		return old, now, err
	}
	defer done()
	if e.st.Membership.State != domain.Joined {
		return old, now, ErrNotJoined
	}
	if e.Cipher == nil {
		return old, now, domain.ErrNotVerified
	}
	if e.folderNamed(name) != nil {
		return e.compareMember(name, id)
	}
	bs, _, err := e.restorable(name)
	if err != nil {
		return old, now, err
	}
	for _, b := range bs {
		if id != "" && b.id() == id {
			v, err := e.getVault(domain.ConfigFile, name)
			return PendingSide{Exists: true, Content: b.Content, Maker: b.Maker}, e.sharedSide(v), err
		}
	}
	return old, now, fmt.Errorf("%s：%w", name, ErrNoBackup)
}

// ErrChooseVersion は、版を選ばずに戻そうとして、どれを戻すかを決められないことを表します（AC-0004-15）。
type ErrChooseVersion struct{ Versions []BackupView }

func (ErrChooseVersion) Error() string {
	return "消していないので、どの版に戻すかを --version で選んでください"
}

// Restore は、消したか上書きされた版を、新しい変更として戻します（REQ-0004・INV-0108）。
// version が空なら、消してあればいちばん新しい消す前の版を戻し、消していなければ、版を選ぶよう ErrChooseVersion を返します。
func (e *Engine) Restore(name domain.ItemName, version string) error {
	done, err := e.begin()
	if err != nil {
		return err
	}
	defer done()
	if e.st.Membership.State != domain.Joined {
		return ErrNotJoined
	}
	if err := e.refuse(); err != nil {
		return err
	}
	if e.folderNamed(name) != nil {
		return ErrChooseMember // フォルダーの項目は RestoreMember で戻す
	}
	it, err := e.listedItem(name)
	if err != nil {
		return err
	}
	t := configTarget(it)
	e.migrate(t)
	rf := e.replica(domain.ConfigFile, name)
	e.syncPlaces(rf, t.locs)
	if rf.Pending != nil {
		return fmt.Errorf("%s は%w", name, ErrPending)
	}
	if err := e.ensureNotRemovedForWrite(); err != nil {
		return err
	}
	usable, expired, err := e.restorable(name)
	if err != nil {
		return err
	}
	if len(usable) == 0 && expired {
		return fmt.Errorf("%s：%w", name, ErrExpired)
	}
	v, err := e.getVault(t.kind, t.name)
	if err != nil {
		return err
	}
	var pick *storedBackup
	for i := range usable {
		b := &usable[i]
		if version == "" && !v.Exists && b.Kind == domain.BeforeDelete || version != "" && strings.HasPrefix(b.id(), version) {
			pick = b
			break
		}
	}
	switch {
	case pick == nil && version != "":
		return fmt.Errorf("%s：%w（%s という版はありません。tomonari versions %s で確かめてください）", name, ErrNoBackup, version, name)
	case pick == nil && len(usable) > 0:
		return ErrChooseVersion{Versions: viewsOf(usable)}
	case pick == nil:
		return fmt.Errorf("%s：%w", name, ErrNoBackup)
	}
	locals, err := e.observe(t.locs)
	if err != nil {
		return err
	}
	win := domain.Version{Exists: true, Hash: hashOf(pick.Content), At: domain.OperationTime(e.now(), v.At), Maker: e.st.Membership.Name}
	// まだ送っていない手元の変更も、上書きされた版として残す。
	mine := domain.Conflict{Winner: win}
	for _, c := range e.candidates(rf, locals) {
		if c.Exists && !c.Same(win) && !(v.Known && c.Same(v.Version)) {
			mine.Lost = append(mine.Lost, c)
		}
	}
	if err := e.keepLost(rf, locals, mine); err != nil {
		return err
	}
	over := v.Exists && !v.Same(win)
	if err := e.deliver(t, rf, locals, v, delivery{win: win, content: pick.Content, over: over, tell: over, kind: domain.NoticeRestoredOver, ask: true}); err != nil {
		return err
	}
	for _, ls := range locals {
		if rf.Place(ls.loc).Stale != nil {
			return fmt.Errorf("%w（%s）", domain.ErrLocalWrite, ls.loc)
		}
	}
	// 戻した版を消す（消した印は、版で置き換わった）。選ばなかったほかの版は、それぞれの期限まで残す（INV-0108）。
	for _, k := range pick.keys {
		if err := e.Vault.Delete(k); err != nil && !errors.Is(err, domain.ErrNotFound) {
			return err
		}
	}
	return nil
}

// listedItem は、使う状態の項目を返します。外した項目と形の誤った項目は、理由を示して断ります。
func (e *Engine) listedItem(name domain.ItemName) (domain.SyncItem, error) {
	items, err := e.items()
	if err != nil {
		return domain.SyncItem{}, err
	}
	for _, it := range items {
		if domain.ItemName(it.Name) != name {
			continue
		}
		switch string(it.State) {
		case "removed":
			return it, fmt.Errorf("%s は%w", name, ErrItemRemoved)
		case "invalid":
			return it, fmt.Errorf("%s の記載の形が誤っています。tomonari item add %s で直してください", name, name)
		}
		return it, nil
	}
	return domain.SyncItem{}, fmt.Errorf("%s は%w", name, ErrItemRemoved)
}

package application

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/perorin0418/tomonari/internal/replication/domain"
)

// ErrNameTaken は、PC の名前がほかの PC に使われていることを表します（AC-0006-15）。
var ErrNameTaken = errors.New("その PC の名前はほかの PC が使っています。--name でほかの名前を指定してください")

// ErrLeaveOffline は、送り待ちは無いが、やめたことを今は保管庫に書けないことを表します（続けるなら、つながってから書く。INV-0122）。
var ErrLeaveOffline = errors.New("保管庫につながらないので、やめたことは、つながったときに保管庫へ書きます")

// ErrPendingQueue は、送り待ちがあって送れないことを表します（AC-0006-10）。
type ErrPendingQueue struct {
	Count int
	Slow  bool // つながっているのに、送り終えられない
}

// Why は、送れない理由です。
func (e ErrPendingQueue) Why() string {
	if e.Slow {
		return "保管庫への送りが終わらない"
	}
	return "保管庫につながらない"
}

func (e ErrPendingQueue) Error() string {
	return fmt.Sprintf("%sので、送り待ちが %d 件あります。やめると送り待ちは捨てられます", e.Why(), e.Count)
}

// DeviceInfo は、PC の一覧の 1 行です（AC-0006-09）。
type DeviceInfo struct {
	Name     string
	LastFull time.Time
	Self     bool
}

func newID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (e *Engine) deviceKey(name string) string {
	return prefixDevice + e.objectName("device", name)
}
func (e *Engine) removedKey(id string) string {
	return prefixRemove + e.objectName("removed", id)
}
func (e *Engine) leftKey(id string) string { return prefixLeft + e.objectName("left", id) }

// verifyKey は、鍵で確かめ用の中身を復号できるかを確かめます（INV-0113）。
func (e *Engine) verifyKey() error {
	if e.Cipher == nil {
		return domain.ErrNotVerified
	}
	obj, err := e.Vault.Get(CheckKey)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return domain.ErrNotVerified
		}
		return err
	}
	b, err := e.Cipher.Open(obj.Data)
	if err != nil || string(b) != CheckPlaintext {
		return domain.ErrNotVerified
	}
	return nil
}

// checkRemoved は、ほかの PC から外された記録があるかを見ます（INV-0121）。あれば left にします。
func (e *Engine) checkRemoved() (bool, error) {
	m := &e.st.Membership
	if m.DeviceID == "" {
		return false, nil
	}
	_, err := e.Vault.Get(e.removedKey(m.DeviceID))
	if errors.Is(err, domain.ErrNotFound) {
		e.removedCheck = true
		return false, nil
	}
	if err != nil {
		return false, err
	}
	m.State = domain.Left
	m.RemovedBy = true
	_ = e.save()
	return true, nil
}

// ensureNotRemovedForWrite は、保管庫へ書く前に、外された記録が無いことを確かめます。
func (e *Engine) ensureNotRemovedForWrite() error {
	if e.removedCheck {
		return nil
	}
	removed, err := e.checkRemoved()
	if err != nil {
		return err
	}
	if removed {
		return domain.ErrRemoved
	}
	return nil
}

// recreateQueue は、無くなったキューを作り直して購読させます。キューを作り終えていれば、購読から続けます。
func (e *Engine) recreateQueue() error {
	m := &e.st.Membership
	if err := e.mayCreate(); err != nil {
		return err
	}
	if e.needQueue {
		q, err := e.notices().CreateQueue(domain.QueueName(m.DeviceID) + "-" + newID()[:6])
		if err != nil {
			return err
		}
		if m.SubRef != "" {
			_ = e.notices().Unsubscribe(m.SubRef) // 無くなったキューの購読を残さない
		}
		m.QueueRef, m.SubRef = q, "" // 途中で打ち切られても、作ったキューを使い回せるよう先に覚える
		e.needQueue = false
		_ = e.save()
	}
	sub, err := e.notices().Subscribe(m.QueueRef)
	if err != nil {
		return err
	}
	m.SubRef = sub
	_ = e.save()
	return e.writeDeviceRecord(false)
}

func (e *Engine) readDevice(key string) (deviceRecord, string, error) {
	obj, err := e.Vault.Get(key)
	if err != nil {
		return deviceRecord{}, "", err
	}
	var r deviceRecord
	if err := e.openJSON(obj.Data, &r); err != nil {
		return deviceRecord{}, "", err
	}
	return r, obj.Version, nil
}

// writeDeviceRecord は、PC の一覧の自分の中身を書きます（INV-0120）。
func (e *Engine) writeDeviceRecord(create bool) error {
	m := e.st.Membership
	rec := deviceRecord{DeviceID: m.DeviceID, Name: m.Name, QueueRef: m.QueueRef, SubRef: m.SubRef, LastFull: e.st.LastFull}
	data, err := e.sealJSON(rec)
	if err != nil {
		return err
	}
	key := e.deviceKey(m.Name)
	if create {
		_, err := e.Vault.Put(key, data, domain.PutOptions{IfNoneMatch: true})
		if errors.Is(err, domain.ErrPrecondition) {
			return ErrNameTaken
		}
		return err
	}
	cur, ver, err := e.readDevice(key)
	if err != nil {
		return err
	}
	if cur.DeviceID != m.DeviceID {
		return nil // 自分の中身ではない
	}
	_, err = e.Vault.Put(key, data, domain.PutOptions{IfMatch: ver})
	return err
}

func (e *Engine) touchDeviceRecord() error {
	if err := e.ensureNotRemovedForWrite(); err != nil {
		return err
	}
	return e.writeDeviceRecord(false)
}

// deleteOwnDeviceRecord は、PC の一覧から、PC の識別が一致する中身だけを取り下げます。
func (e *Engine) deleteDeviceRecord(name, deviceID string) error {
	key := e.deviceKey(name)
	cur, _, err := e.readDevice(key)
	if errors.Is(err, domain.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if cur.DeviceID != deviceID {
		return nil
	}
	return e.Vault.Delete(key)
}

func (e *Engine) putQueueRecord(key string, r queueRecord) error {
	data, err := e.sealJSON(r)
	if err != nil {
		return err
	}
	_, err = e.Vault.Put(key, data, domain.PutOptions{})
	return err
}

// Join は、この PC を同期に加えます（REQ-0006・INV-0112・INV-0113・INV-0124）。
func (e *Engine) Join(name string) error {
	e.joining = true
	done, err := e.begin()
	e.joining = false
	if err != nil {
		return err
	}
	defer done()
	if err := e.verifyKey(); err != nil {
		return err // 鍵が確かめられるまで加われない（キューも購読も作らない）
	}
	old := e.st.Membership
	if old.State == domain.Joined {
		return errors.New("この PC はもう加わっています")
	}
	if name == "" {
		name = old.Name
	}
	if name == "" {
		return errors.New("PC の名前を指定してください")
	}
	if old.DeviceID != "" {
		// 加え直す（INV-0124）：残したやめたことの書き込みを捨て、古いキューと購読・記録を片付ける。
		e.st.PendingLeave = false
		if old.QueueRef != "" {
			qerr := e.notices().DeleteQueue(old.QueueRef)
			serr := e.notices().Unsubscribe(old.SubRef)
			if qerr != nil || serr != nil {
				_ = e.putQueueRecord(e.leftKey(newID()), queueRecord{DeviceID: "cleanup", QueueRef: old.QueueRef, SubRef: old.SubRef})
			}
		}
		if old.Name != "" {
			if err := e.deleteDeviceRecord(old.Name, old.DeviceID); err != nil {
				return err
			}
		}
		for _, k := range []string{e.removedKey(old.DeviceID), e.leftKey(old.DeviceID)} {
			if err := e.Vault.Delete(k); err != nil && !errors.Is(err, domain.ErrNotFound) {
				return err
			}
		}
		if err := e.resetForRejoin(); err != nil {
			return err
		}
	}
	m := domain.DeviceMembership{State: domain.Joining, DeviceID: newID(), Name: name}
	e.st.Membership = m
	if err := e.writeDeviceRecord(true); err != nil {
		e.st.Membership = old
		e.st.Membership.State = domain.Left
		if old.DeviceID == "" {
			e.st.Membership = domain.DeviceMembership{}
		}
		return err
	}
	if err := e.notices().EnsureTopicAndBucketNotification(); err != nil {
		return err
	}
	if err := e.Vault.EnsureExpiryRules(ExpiryRules()); err != nil {
		return err
	}
	q, err := e.notices().CreateQueue(domain.QueueName(m.DeviceID))
	if err != nil {
		return err
	}
	sub, err := e.notices().Subscribe(q)
	if err != nil {
		return err
	}
	e.st.Membership.QueueRef, e.st.Membership.SubRef = q, sub
	if err := e.writeDeviceRecord(false); err != nil {
		return err
	}
	if e.Autostart != nil {
		if err := e.Autostart.Register(); err != nil {
			return err
		}
	}
	e.st.Membership.State = domain.Joined
	if e.Autostart != nil && (e.DaemonRunning == nil || !e.DaemonRunning()) {
		if err := e.Autostart.Start(); err != nil {
			e.warn(fmt.Errorf("加わりましたが、常駐を起動できません（次のログインで起動します）：%w", err))
		}
	}
	e.online, e.linkErr, e.st.Link = false, nil, Link{} // 次の見回りで、保管庫の全体と突き合わせる
	e.st.LastFull = time.Time{}
	e.st.Gate = domain.SyncGate{Number: e.st.Gate.Number}
	if e.HoldForUpdate {
		e.st.Gate.SelfHold() // 求める版の印を確かめるまで、停止して始める（POL-0142）
	}
	return nil
}

// resetForRejoin は、加え直すときに、送り待ちとそろった版を捨てます（INV-0121）。
// 写していた置き場所からファイルが無くなっていれば、保管庫に版があるときに選ばせるよう覚えます（INV-0127 の (3)）。
func (e *Engine) resetForRejoin() error {
	items, err := e.Items()
	if err != nil {
		return err
	}
	missing := map[string][]string{}
	for _, it := range items {
		t := configTarget(it)
		e.migrate(t)
		rf := e.replica(t.kind, t.name)
		undelivered := rf.Unsent != nil && !rf.Unsent.Exists
		for _, l := range t.locs {
			p := rf.Places[l]
			if p == nil || rf.Removed || !(p.Missing || undelivered || p.Base != nil && p.Base.Exists) {
				continue
			}
			if fi, err := e.FS.Stat(l); err == nil && !fi.Exists {
				missing[replicaKey(t.kind, t.name)] = append(missing[replicaKey(t.kind, t.name)], l)
			}
		}
	}
	e.st.Legacy = nil
	for k, rf := range e.st.Replicas {
		rf.Forget()
		for _, l := range missing[k] {
			rf.Place(l).Missing = true
		}
	}
	for _, f := range e.st.Folders {
		f.Rejoin()
	}
	e.fruns = nil
	e.st.Unreadable, e.st.Broken = map[string]string{}, nil
	e.asked = nil
	e.st.Queue = map[string]*QueueEntry{}
	e.st.Observed = map[string]Observation{}
	return nil
}

// Leave は、この PC の参加をやめます（REQ-0006-03・INV-0122）。force は、送れない送り待ちを捨てて続けるかです。
func (e *Engine) Leave(force bool) error {
	err := e.leave(force, false)
	if errors.Is(err, errSendFolders) {
		e.sendFolders()
		err = e.leave(force, true)
	}
	if err == nil {
		e.waitWork() // 進んでいる中のファイルの送り受けは、打ち切って、済んでから返す
	}
	return err
}

// errSendFolders は、参加をやめる前に、中のファイルの送り待ちを送ることを表します。
var errSendFolders = errors.New("中のファイルの送り待ちを、先に送ります")

const sendBeforeLeave = 20 * time.Second

// sendFolders は、中のファイルの送り待ちを、長くても SendWait の間だけ送ります。常駐が送っていれば、終わるのを待ちます。
func (e *Engine) sendFolders() {
	wait := e.SendWait
	if wait == 0 {
		wait = sendBeforeLeave
	}
	ctx, cancel := context.WithTimeout(context.Background(), wait)
	defer cancel()
	for ctx.Err() == nil {
		if more, _ := e.workFolders(ctx); more {
			continue
		}
		if !e.working.Load() {
			return
		}
		select {
		case <-ctx.Done():
		case <-time.After(5 * time.Millisecond):
		}
	}
}

func (e *Engine) foldersOut() (n int) {
	for _, f := range e.st.Folders {
		if f.State == domain.Syncing {
			n += f.Out
		}
	}
	return n
}

func (e *Engine) leave(force, sent bool) error {
	done, err := e.begin()
	if err != nil {
		return err
	}
	defer done()
	m := e.st.Membership
	if m.State != domain.Joined {
		return errors.New("この PC は加わっていません")
	}
	if err := e.refuse(); err != nil {
		return err
	}
	if removed, err := e.checkRemoved(); err == nil && removed {
		return domain.ErrRemoved
	}
	e.dropFirstMarks()
	if e.pendingCount() > 0 {
		e.online = true
		e.removedCheck = false
		err := e.run(nil, false, true)
		if e.interrupted() {
			return cutShort() // つながらないのではない：送り待ちを捨てず、参加もやめない（REQ-0007-16・17）
		}
		if err != nil && !errors.Is(err, domain.ErrOffline) && !(force && isLocalRead(err)) {
			return err
		}
	}
	if e.online && !sent && e.foldersOut() > 0 {
		return errSendFolders
	}
	if e.pendingCount() > 0 {
		if !force {
			return ErrPendingQueue{Count: e.pendingCount(), Slow: e.online}
		}
		e.st.Queue = map[string]*QueueEntry{}
		for _, rf := range e.st.Replicas {
			if rf.Unsent != nil && rf.Unsent.Exists {
				rf.Unsent = nil // 捨てた消したことは、加え直したときに選ばせるために残す
			}
		}
		for _, f := range e.st.Folders {
			f.Out, f.Left = 0, 0 // 中のファイルは、加え直したときに、最初の突き合わせからやり直す
		}
		e.st.Membership.State = domain.Left
		e.st.PendingLeave = true
		return e.finishPendingLeave()
	}
	// つながっている：自分でキューと購読を消し、一覧から取り下げる。
	if err := e.notices().DeleteQueue(m.QueueRef); err != nil && !errors.Is(err, domain.ErrQueueMissing) {
		if e.interrupted() {
			return cutShort()
		}
		if errors.Is(err, domain.ErrOffline) {
			if !force {
				return ErrLeaveOffline
			}
			e.st.Membership.State = domain.Left
			e.st.PendingLeave = true
			e.wentOffline(err)
			return nil
		}
		return err
	}
	cleaned := true
	if err := e.notices().Unsubscribe(m.SubRef); err != nil {
		cleaned = false
		// 購読を消せなかった：ほかの PC が片付けられるよう、やめた記録を残す（INV-0122）。
		_ = e.putQueueRecord(e.leftKey(m.DeviceID), queueRecord{DeviceID: m.DeviceID, Name: m.Name, QueueRef: m.QueueRef, SubRef: m.SubRef})
	}
	err = e.deleteDeviceRecord(m.Name, m.DeviceID)
	if e.interrupted() && err != nil {
		return cutShort()
	}
	if err != nil {
		return err
	}
	e.st.Membership.State = domain.Left
	if cleaned {
		// もう無いので、加え直すときに片付けない（別の AWS アカウントで加え直すと、片付けられない記録が残るため）。
		e.st.Membership.QueueRef, e.st.Membership.SubRef = "", ""
	}
	if e.Autostart != nil {
		return e.Autostart.Unregister()
	}
	return nil
}

// leaveTryTimeout は、やめたことの書き込みをやり直すときに待つ長さの上限です。
const leaveTryTimeout = 10 * time.Second

// retryPendingLeave は、10 秒に 1 回まで、やめたことの書き込みをやり直します（応答の無い回線で、操作のたびに待たせないため。POL-0106）。
func (e *Engine) retryPendingLeave() error {
	now := e.Clock.Now()
	if !e.lastLeaveTry.IsZero() && now.Sub(e.lastLeaveTry) < 10*time.Second {
		return nil
	}
	base := e.ending
	if base == nil {
		base = context.Background()
	}
	ctx, cancel := context.WithTimeout(base, leaveTryTimeout) // ロックを取ったまま長く待たせない。常駐を終えるときも打ち切る
	e.wrapCalls(ctx, domain.ErrOffline)
	defer func() {
		cancel()
		e.unwrapCalls()
		e.lastLeaveTry = e.Clock.Now() // 終わった時刻から数える：応答の無い回線で、続けて待たせない
	}()
	return e.finishPendingLeave()
}

// finishPendingLeave は、PC の中に残したやめたことの書き込みを保管庫に書きます（AC-0006-18）。
func (e *Engine) finishPendingLeave() error {
	m := e.st.Membership
	err := e.putQueueRecord(e.leftKey(m.DeviceID), queueRecord{DeviceID: m.DeviceID, Name: m.Name, QueueRef: m.QueueRef, SubRef: m.SubRef})
	if errors.Is(err, domain.ErrOffline) {
		return nil // つながってから書く。自動起動の登録は残す
	}
	if err != nil {
		return err
	}
	if err := e.deleteDeviceRecord(m.Name, m.DeviceID); errors.Is(err, domain.ErrOffline) {
		return nil // 一覧からまだ取り下げていない：つながってから、もう一度書く
	} else if err != nil {
		return err
	}
	e.st.PendingLeave = false
	if e.Autostart != nil {
		return e.Autostart.Unregister()
	}
	return nil
}

// RemoveOther は、別の PC の参加をやめさせます（INV-0123。記録を先に書き、その後でキューを消す）。
func (e *Engine) RemoveOther(name string) error {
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
	e.removedCheck = false
	if err := e.ensureNotRemovedForWrite(); err != nil {
		return err
	}
	if name == e.st.Membership.Name {
		return errors.New("この PC 自身は tomonari leave でやめてください")
	}
	rec, _, err := e.readDevice(e.deviceKey(name))
	if errors.Is(err, domain.ErrNotFound) {
		return fmt.Errorf("PC %s は一覧にありません", name)
	}
	if err != nil {
		return err
	}
	if err := e.putQueueRecord(e.removedKey(rec.DeviceID), queueRecord{DeviceID: rec.DeviceID, Name: rec.Name, QueueRef: rec.QueueRef, SubRef: rec.SubRef}); err != nil {
		return err
	}
	_ = e.notices().DeleteQueue(rec.QueueRef)
	_ = e.notices().Unsubscribe(rec.SubRef)
	return e.deleteDeviceRecord(name, rec.DeviceID)
}

// cleanupQueues は、やめた記録・外された記録にあるキューと購読を片付けます。
func (e *Engine) cleanupQueues() error {
	for _, prefix := range []string{prefixLeft, prefixRemove} {
		keys, err := e.Vault.List(prefix)
		if err != nil {
			return err
		}
		for _, k := range keys {
			obj, err := e.Vault.Get(k)
			if err != nil {
				continue
			}
			var r queueRecord
			if err := e.openJSON(obj.Data, &r); err != nil {
				continue
			}
			if r.QueueRef == e.st.Membership.QueueRef {
				continue
			}
			qerr, serr := e.notices().DeleteQueue(r.QueueRef), e.notices().Unsubscribe(r.SubRef)
			gone := (qerr == nil || errors.Is(qerr, domain.ErrQueueMissing)) && serr == nil
			if prefix == prefixLeft && gone { // 片付けられなければ、次の突き合わせでまた試す
				_ = e.Vault.Delete(k) // 外された記録は、相手が加え直すまで残す
			}
		}
	}
	return nil
}

// Devices は、加わっている PC の一覧を返します（AC-0006-09）。
func (e *Engine) Devices() ([]DeviceInfo, error) {
	done, err := e.begin()
	if err != nil {
		return nil, err
	}
	defer done()
	if e.Cipher == nil {
		return nil, domain.ErrNotVerified
	}
	keys, err := e.Vault.List(prefixDevice)
	if err != nil {
		return nil, err
	}
	var out []DeviceInfo
	for _, k := range keys {
		r, _, err := e.readDevice(k)
		if err != nil {
			continue
		}
		out = append(out, DeviceInfo{Name: r.Name, LastFull: r.LastFull, Self: r.DeviceID == e.st.Membership.DeviceID})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// Membership は、この PC の参加の状態を返します。
func (e *Engine) Membership() domain.DeviceMembership {
	if done, err := e.begin(); err == nil {
		defer done()
	} else if e.st == nil {
		e.st = NewState()
	}
	return e.st.Membership
}

// ExpiryRules は、S3 の期限切れの設定です（タグ expire-in-N → N 日。spec/detail/model-replication.md）。
func ExpiryRules() map[string]int {
	rules := map[string]int{}
	for n := 1; n <= domain.RetentionDays; n++ {
		rules[fmt.Sprintf("expire-in-%d", n)] = n
	}
	return rules
}

// DeviceName は、加えるときの PC の名前です。指定が無ければ、前に加わっていた名前、それも無ければホスト名を使います
// （AC-0006-16・AC-0006-19）。
func (e *Engine) DeviceName(name string, hostname func() (string, error)) (string, error) {
	if name = strings.TrimSpace(name); name != "" {
		return name, nil
	}
	if name = e.Membership().Name; name != "" {
		return name, nil
	}
	h, err := hostname()
	if err != nil {
		return "", fmt.Errorf("ホスト名を読めないので、PC の名前を指定してください：%w", err)
	}
	return h, nil
}

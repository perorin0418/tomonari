package application

import (
	"time"

	"github.com/perorin0418/tomonari/internal/replication/domain"
)

// reconcileEntry は、項目の記載を写します。選び待ちにはせず、いつも比べる時刻の新しい方を使います。中身が同じでも、
// 設定ファイルの変更を映した比べる時刻が進んでいれば送ります。上書きされても、残さず、知らせません（INV-0128）。
func (e *Engine) reconcileEntry(t target, needVault bool) error {
	e.migrate(t)
	k := replicaKey(t.kind, t.name)
	rf := e.replica(t.kind, t.name)
	locals, err := e.observe(t.locs)
	if err != nil {
		return err
	}
	ls := locals[0]
	p := rf.Place(ls.loc)
	rf.State = domain.Syncing
	c := e.classify(rf, ls)
	if c == stale {
		return e.refill(rf, locals)
	}
	if c == changed || c == fresh {
		// 記載は別名で書いてから置き換えるので、書きかけを待たない。
		v := e.changeOf(rf, ls)
		if p.Base != nil && v.At.Before(p.Base.At) {
			e.writeLocals(rf, locals, *p.Base, rf.Contents[p.Base.Hash], nil) // 古い更新時刻の中身は使わない
			return nil
		}
		b, err := e.contentOf(ls)
		if err != nil {
			return err
		}
		rf.Unsent = copyOf(v)
		e.writeLocals(rf, locals, v, b, nil)
	}
	if p.Base != nil && rf.Touch.After(p.Base.At) {
		touched := *p.Base
		touched.At, touched.Maker = rf.Touch, e.st.Membership.Name
		touched.Resent = rf.Unsent == nil || rf.Unsent.Resent // 中身は変わっていない
		p.Base, rf.Unsent = copyOf(touched), copyOf(touched)
	}
	rf.Touch = time.Time{}
	if !e.online || !needVault && rf.Unsent == nil && p.Compared {
		return nil
	}
	v, err := e.getVault(t.kind, t.name)
	if err != nil {
		return err
	}
	p.Compared = true
	if p.Base != nil && p.Base.At.IsZero() && v.Known && p.Base.Same(v.Version) {
		p.Base.At, p.Base.Maker = v.At, v.Maker
	}
	mine := rf.Unsent
	if mine == nil && p.Base != nil && p.Base.Exists && (!v.Known || !v.Same(*p.Base) && v.At.Before(p.Base.At)) {
		mine = p.Base
	}
	send := mine != nil && (!v.Known || mine.At.After(v.At))
	if mine != nil && v.Known && mine.At.Equal(v.At) && !mine.Same(v.Version) {
		send = mine.Maker >= v.Maker
	}
	if !send {
		if !v.Known {
			return nil
		}
		rf.Unsent, rf.VaultVersion = nil, v.tag
		e.writeLocals(rf, locals, v.Version, v.env.Content, &v.Version)
		p.Vault = copyOf(v.Version)
		return nil
	}
	if t.kind == domain.ItemEntry && e.heldEntries[t.name] {
		return nil // 除外の記載がすべて届くまで、この項目の記載は送らない（POL-0148）。比べるのは続ける
	}
	env := envelope{Kind: t.kind, Name: t.name, Exists: mine.Exists, Content: rf.Contents[mine.Hash], At: atOf(mine.At), Maker: mine.Maker, ID: newID()}
	if !mine.Exists {
		env.Content, env.DeletedAt = nil, mine.At
	}
	win := *mine
	tag, err := e.putEnvelope(t, env, v)
	if err != nil {
		rf.Unsent = &win // 届くまで送り待ちに残す
		return err
	}
	rf.Unsent, rf.VaultVersion, p.Vault = nil, tag, &win
	delete(e.asked, k)
	return nil
}

// sendTouch は、設定ファイルの変更を送る前に、項目の記載の比べる時刻を進めて送ります。
// 記載がほかの PC の新しい記載に置き換わったら、設定ファイルは次の見回りで判定し直すので、false を返します。
func (e *Engine) sendTouch(name domain.ItemName, at time.Time) (bool, error) {
	file, ok := e.entryFiles[name]
	if !ok {
		return false, nil
	}
	t := e.entryTarget(file)
	rf := e.replica(t.kind, t.name)
	p := rf.Place(t.locs[0])
	if p.Base == nil {
		return false, nil
	}
	if !at.After(p.Base.At) && rf.Unsent == nil && rf.VaultVersion != "" {
		return true, nil
	}
	before := *p.Base
	e.touchEntry(name, at)
	for attempt := 0; ; attempt++ {
		err := e.reconcileEntry(t, true)
		if err == nil {
			break
		}
		if attempt >= 3 || !isPrecondition(err) {
			return false, err
		}
	}
	return p.Base.Same(before), nil
}

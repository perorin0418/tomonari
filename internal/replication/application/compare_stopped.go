package application

import (
	"errors"
	"slices"

	"github.com/perorin0418/tomonari/internal/replication/domain"
	ssdomain "github.com/perorin0418/tomonari/internal/syncset/domain"
)

// compareStopped は、常駐が動いていないときに、names の項目（空ならすべて）を保管庫と比べ、利用者が選ぶものがあれば
// 選び待ちにします（REQ-0009-11・INV-0127）。同期はしません：置き場所にも保管庫にも書きません。選ぶものが無い項目は、
// まだ比べていないままにして、常駐が比べます。retry は、書きかけか、つながらないので、後でもう一度比べることです。
func (e *Engine) compareStopped(names []domain.ItemName) (retry bool, err error) {
	done, err := e.begin()
	if err != nil {
		return false, err
	}
	defer done()
	if e.st.Membership.State != domain.Joined || e.Cipher == nil {
		return false, nil
	}
	items, err := e.items()
	if err != nil {
		return false, err
	}
	wanted := func(it domain.SyncItem) bool {
		return it.State == ssdomain.Listed && len(configTarget(it).locs) > 0 &&
			(len(names) == 0 || slices.Contains(names, domain.ItemName(it.Name)))
	}
	folders := slices.Clone(e.folders)
	for _, it := range items {
		if !wanted(it) {
			continue
		}
		again, err := e.compareFileStopped(configTarget(it))
		if errors.Is(err, domain.ErrOffline) {
			return true, nil
		}
		if err != nil && !isLocalRead(err) {
			return false, err
		}
		retry = retry || again
	}
	for _, it := range folders {
		if !wanted(it) {
			continue
		}
		again, err := e.compareFolderStopped(domain.ItemName(it.Name))
		if errors.Is(err, domain.ErrOffline) {
			return true, nil
		}
		if err != nil {
			return false, err
		}
		retry = retry || again
	}
	return retry, e.save()
}

func (e *Engine) compareFileStopped(t target) (retry bool, err error) {
	e.migrate(t)
	rf := e.replica(t.kind, t.name)
	e.syncPlaces(rf, t.locs)
	e.backOnList(rf, t.locs)
	if rf.State == domain.Untracked || rf.State == domain.Suspended {
		rf.Resume()
	}
	if rf.Pending != nil || !e.uncompared(rf, t) {
		return false, nil
	}
	var sides []domain.LocalSide
	for _, ls := range e.observeConfig(t) {
		if ls.blocked != "" {
			return false, nil // 読めない置き場所がある：常駐に任せる（INV-0150）
		}
		p := rf.Place(ls.loc)
		if c := e.classify(rf, ls); (c == changed || c == fresh) && !ls.settled {
			return true, nil // 書きかけ（INV-0104）
		}
		sides = append(sides, domain.LocalSide{Loc: ls.loc, Place: p, Now: ls.version()})
	}
	v, err := e.vaultState(t, rf)
	if err != nil {
		return false, err
	}
	if reason := domain.PendingReasonOf(sides, v.VaultSide, rf.Migrated, ""); reason != "" {
		for _, s := range sides {
			s.Place.Compared = true
		}
		e.startPending(rf, reason)
	}
	return false, nil
}

func (e *Engine) compareFolderStopped(name domain.ItemName) (retry bool, err error) {
	f, r, online, err := e.openFolder(name)
	if err != nil || !online {
		return err == nil, err
	}
	if f.Choice != nil {
		return false, nil
	}
	differs := map[string]domain.PendingReason{}
	for _, root := range r.usable(f) {
		if f.Places[root].First {
			continue
		}
		for path, ls := range r.trees[root].files {
			if r.excluded(path, false) {
				continue
			}
			if !ls.settled {
				retry = true
				continue
			}
			key := e.keyOf(f, r, path)
			m := f.Member(path)
			switch {
			case r.tags[key] == "":
				m.Meta = &domain.VaultMeta{Shared: r.shared[key]}
			case m.Meta == nil || m.Meta.Tag != r.tags[key]:
				if err := e.fetchNow(f, r, path); err != nil {
					return false, err
				}
			}
			if why := askReason(false, m, m.Place(root), ls, metaSide(m)); why != "" {
				differs[path] = why
			}
		}
	}
	if len(differs) > 0 {
		f.Choice = &domain.FolderChoice{Since: e.now(), Differs: differs}
		f.Settle(len(r.roots), false)
		e.st.touchFolder(name)
		return false, nil
	}
	return retry, nil
}

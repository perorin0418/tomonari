package infrastructure

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/perorin0418/tomonari/internal/replication/application"
	"github.com/perorin0418/tomonari/internal/replication/domain"
)

// ここは、フォルダーの写しを、項目ごとの別のファイルに覚えるところです（spec/detail/model-replication.md「状態の覚え方」）。
// ファイルの名前は中身の指紋で、state.json がどれを使うかを指します。新しいファイルを置いてから state.json を置き換えるので、
// 途中で止まっても、前の組のまま残ります。送っていない書き換えの中身と、送り待ちの残す中身も、指紋を名前にした別のファイルです。

func (s *StateFile) folderDir() string { return filepath.Join(filepath.Dir(s.Path), "folders") }

func (s *StateFile) put(b []byte, ext string) (string, error) {
	sum := sha256.Sum256(b)
	id := hex.EncodeToString(sum[:])
	full := filepath.Join(s.folderDir(), id+ext)
	if fi, err := os.Stat(full); err == nil && fi.Size() == int64(len(b)) {
		return id, nil
	}
	if err := os.MkdirAll(s.folderDir(), 0o700); err != nil {
		return "", err
	}
	tmp := full + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return "", err
	}
	return id, os.Rename(tmp, full)
}

func (s *StateFile) get(id, ext string) ([]byte, error) {
	b, err := os.ReadFile(filepath.Join(s.folderDir(), id+ext))
	if err != nil {
		return nil, err
	}
	if sum := sha256.Sum256(b); hex.EncodeToString(sum[:]) != id {
		return nil, errors.New("覚えの中身が壊れています")
	}
	return b, nil
}

const (
	folderExt  = ".json"
	contentExt = ".bin"
)

// saveFolders は、変わったフォルダーの写しと、その中身を書きます。
func (s *StateFile) saveFolders(st *application.State) (err error) {
	touched := st.TakeTouched()
	defer func() {
		if err != nil { // 書けなかったものは、次に書くときに書き直す
			for name := range touched {
				st.Touch(name)
			}
		}
	}()
	for name, f := range st.Folders {
		if f.Damaged != "" || !touched[name] && st.FolderIDs[name] != "" {
			continue
		}
		c := *f
		c.Members = make(map[string]*domain.ReplicaFile, len(f.Members))
		for p, m := range f.Members {
			if len(m.Contents) > 0 {
				light := *m
				light.Contents = map[string][]byte{}
				for h, b := range m.Contents {
					if _, err := s.put(b, contentExt); err != nil {
						return err
					}
					light.Contents[h] = nil
				}
				m = &light
			}
			c.Members[p] = m
		}
		b, err := json.Marshal(&c)
		if err != nil {
			return err
		}
		if st.FolderIDs[name], err = s.put(b, folderExt); err != nil {
			return err
		}
	}
	for name := range st.FolderIDs {
		if st.Folders[name] == nil {
			delete(st.FolderIDs, name)
		}
	}
	return nil
}

// lighten は、中のファイルの送り待ちの中身を別のファイルに移した、書き出し用の状態を作ります。
func (s *StateFile) lighten(st *application.State) (*application.State, error) {
	out := *st
	out.Queue = make(map[string]*application.QueueEntry, len(st.Queue))
	for k, q := range st.Queue {
		if q.Kind == domain.FolderMember && len(q.Backups) > 0 {
			c := *q
			c.Backups = append([]application.BackupToSend{}, q.Backups...)
			for i := range c.Backups {
				if q.Backups[i].Ref == "" {
					ref, err := s.put(c.Backups[i].Content, contentExt)
					if err != nil {
						return nil, err
					}
					q.Backups[i].Ref, c.Backups[i].Ref = ref, ref
				}
				c.Backups[i].Content = nil
			}
			q = &c
		}
		out.Queue[k] = q
	}
	return &out, nil
}

// loadFolders は、state.json が指すフォルダーの写しと中身を読みます。読めない項目は、写さずに誤りを示します
// （空の状態から始めると、最初の突き合わせをやり直して選ばせることになるため）。
func (s *StateFile) loadFolders(st *application.State) {
	for name, id := range st.FolderIDs {
		f, err := s.loadFolder(id)
		if err != nil {
			f = &domain.FolderReplica{Item: name, State: domain.Suspended, Damaged: err.Error()}
		}
		st.Folders[name] = f
	}
	for _, q := range st.Queue {
		for i := range q.Backups {
			b := &q.Backups[i]
			if b.Ref == "" {
				continue
			}
			content, err := s.get(b.Ref, contentExt)
			if err != nil {
				item, _, _ := domain.SplitMember(q.Name)
				if f := st.Folders[item]; f != nil && f.Damaged == "" {
					st.Folders[item] = &domain.FolderReplica{Item: item, State: domain.Suspended, Damaged: fmt.Sprintf("送り待ちの中身を読めません：%v", err)}
				}
				continue
			}
			b.Content = content
		}
	}
}

func (s *StateFile) loadFolder(id string) (*domain.FolderReplica, error) {
	b, err := s.get(id, folderExt)
	if err != nil {
		return nil, err
	}
	f := &domain.FolderReplica{}
	if err := json.Unmarshal(b, f); err != nil {
		return nil, err
	}
	for _, m := range f.Members {
		for h := range m.Contents {
			if m.Contents[h], err = s.get(h, contentExt); err != nil {
				return nil, err
			}
		}
	}
	return f, nil
}

// sweep は、もう使わないファイルを片付けます。読めなかった項目があれば、消さずに残します。
func (s *StateFile) sweep(st *application.State) {
	used := map[string]bool{}
	for name, f := range st.Folders {
		if f.Damaged != "" {
			return
		}
		used[st.FolderIDs[name]+folderExt] = true
		for _, m := range f.Members {
			for h := range m.Contents {
				used[h+contentExt] = true
			}
		}
	}
	for _, q := range st.Queue {
		for _, b := range q.Backups {
			if b.Ref != "" {
				used[b.Ref+contentExt] = true
			}
		}
	}
	ents, err := os.ReadDir(s.folderDir())
	if err != nil {
		return
	}
	for _, d := range ents {
		if !used[d.Name()] {
			_ = os.Remove(filepath.Join(s.folderDir(), d.Name()))
		}
	}
}

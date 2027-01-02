package application

import "fmt"

// ReadStatus は、PC の中の覚えから、tomonari status と同じ様子を読みます。何も書きません（INV-0XFAMEAB）。
// version は、覚えが無いときに示す、呼ぶ側の版です。
func ReadStatus(store MemoryStore, alive func() bool, version string) (Status, error) {
	m, err := store.Load()
	if err != nil {
		return Status{}, err
	}
	s := m.Status
	if s.Version == "" {
		return Status{Version: version, Progress: "常駐がまだ動いていない"}, nil
	}
	if !alive() {
		s.Progress = fmt.Sprintf("常駐が動いていない（最後の様子：%s、%s）", s.Progress, s.At.Local().Format("2006-01-02 15:04"))
	}
	return s, nil
}

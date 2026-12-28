package presentation_test

import (
	"bufio"
	"bytes"
	"strings"
	"testing"

	rinfra "github.com/perorin0418/tomonari/internal/replication/infrastructure"
	"github.com/perorin0418/tomonari/internal/replication/presentation"
)

// AC-0006-16-NAME-DEFAULT
func TestAC_0006_16_NameDefault(t *testing.T) {
	w := rinfra.NewWorld()
	d := w.NewDevice("")
	if err := d.Setup("P1"); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	c := &presentation.CLI{Engine: d.Engine, Vault: d.Vault, Sleep: w.Step, Out: &out, In: bufio.NewReader(strings.NewReader("")),
		Hostname: func() (string, error) { return "laptop", nil }}
	err := c.Join("")
	t.Logf("実際: 誤り=%v、PC の名前=%s、表示=%q", err, d.Engine.Membership().Name, out.String())
	if err != nil || d.Engine.Membership().Name != "laptop" {
		t.Fatal("名前がホスト名になりません")
	}
}

// AC-0006-08-REMOVED-RETURNS（状態を見るコマンドの表示）
func TestAC_0006_08_RemovedStatus(t *testing.T) {
	w := rinfra.NewWorld()
	a := w.AddDevice("desk", "P1")
	b := w.AddDevice("laptop", "P1")
	_ = a.Engine.RemoveOther("laptop")
	w.Settle()
	var out bytes.Buffer
	c := &presentation.CLI{Engine: b.Engine, Out: &out}
	_ = c.Status(false)
	t.Logf("実際: 状態の表示=%q", out.String())
	if !strings.Contains(out.String(), "ほかの PC から外されました") {
		t.Fatal("ほかの PC から外されたと示されません")
	}
}

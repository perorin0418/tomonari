package infrastructure_test

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/perorin0418/tomonari/internal/replication/domain"
	rinfra "github.com/perorin0418/tomonari/internal/replication/infrastructure"
)

// hangingS3 は、つながるのに応答しない S3 を立て、そこへつなぐ保管庫を作ります（AWS は使いません）。
func hangingS3(t *testing.T, endpoint string) *rinfra.S3Vault {
	t.Helper()
	dir := t.TempDir()
	for k, v := range map[string]string{
		"AWS_ENDPOINT_URL": endpoint, "AWS_ACCESS_KEY_ID": "dummy", "AWS_SECRET_ACCESS_KEY": "dummy", "AWS_SESSION_TOKEN": "",
		"AWS_PROFILE": "", "AWS_CONFIG_FILE": dir + "/config", "AWS_SHARED_CREDENTIALS_FILE": dir + "/credentials", "AWS_EC2_METADATA_DISABLED": "true",
	} {
		t.Setenv(k, v)
	}
	v, _, err := rinfra.NewAWS(context.Background(), "tomonari-hang-test", "us-east-1")
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// AC-0007-81-COMMAND-NO-ANSWER（本物の S3 の部品：つながったのに応答が無いことと、つながらないことを見分け、期限どおりにやめる）
func TestS3NoAnswer(t *testing.T) {
	release := make(chan bool)
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		<-release
	}))
	defer srv.Close()
	defer close(release)
	v := hangingS3(t, srv.URL)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := v.WithContext(ctx).Get("u/x")
	took := time.Since(start)
	t.Logf("実際: 応答しない保管庫の Get=%v（%s）", err, took)
	if !errors.Is(err, domain.ErrOffline) || !errors.Is(err, domain.ErrNoAnswer) || took > 3*time.Second {
		t.Fatal("応答が無いことを見分けないか、期限を過ぎて待ちました")
	}

	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closed := "http://" + l.Addr().String()
	_ = l.Close()
	ctx2, cancel2 := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel2()
	_, err = hangingS3(t, closed).WithContext(ctx2).Get("u/x")
	t.Logf("実際: つながらない保管庫の Get=%v", err)
	if !errors.Is(err, domain.ErrOffline) || errors.Is(err, domain.ErrNoAnswer) {
		t.Fatal("つながらないことを、応答が無いことと取り違えました")
	}
}

// AC-0012-42（本物の S3 の部品：見せたときの版のときだけ消す）
func TestS3DeleteIf(t *testing.T) {
	var asked string
	status := http.StatusNoContent
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		asked = r.Method + " " + r.Header.Get("If-Match")
		rw.WriteHeader(status)
	}))
	defer srv.Close()
	v := hangingS3(t, srv.URL)
	for _, c := range []struct {
		status int
		want   error
	}{{http.StatusNoContent, nil}, {http.StatusPreconditionFailed, domain.ErrPrecondition}} {
		status = c.status
		err := v.DeleteIf("x/y", "abc")
		t.Logf("実際: 返事 %d → 誤り=%v、頼んだ条件=%q", c.status, err, asked)
		if !errors.Is(err, c.want) || asked != `DELETE "abc"` {
			t.Fatal("条件付きの削除になっていません")
		}
	}
}

// AC-0007-72-INTERRUPT-RAISED（本物の S3 の部品：長引く送りを、合図ですぐにやめる）
func TestS3PutInterrupted(t *testing.T) {
	release, got := make(chan bool), make(chan bool, 8)
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		got <- true
		<-release
	}))
	defer srv.Close()
	defer close(release)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	v := hangingS3(t, srv.URL).WithContext(ctx)
	done := make(chan error, 1)
	go func() { _, err := v.Put("f/x", []byte("x"), domain.PutOptions{IfNoneMatch: true}); done <- err }()
	<-got
	cancel()
	start := time.Now()
	select {
	case err := <-done:
		t.Logf("実際: 合図から %s で Put が戻った。誤り=%v", time.Since(start), err)
		if err == nil {
			t.Fatal("送り終えていないのに成功と返りました")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("合図をしても Put が戻りません")
	}
}

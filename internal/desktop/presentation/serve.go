package presentation

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"time"
)

// DefaultPort は、gui-serve の --port を指定しないときのポート番号です。
const DefaultPort = 8750

// ParsePort は、gui-serve の引数から、待ち受けるポート番号を読みます。
func ParsePort(args []string) (int, error) {
	fs := flag.NewFlagSet("gui-serve", flag.ContinueOnError)
	port := fs.Int("port", DefaultPort, "待ち受けるポート番号")
	if err := fs.Parse(args); err != nil {
		return 0, err
	}
	if fs.NArg() > 0 {
		return 0, fmt.Errorf("余分な指定があります：%s", fs.Arg(0))
	}
	if *port < 1 || *port > 65535 {
		return 0, fmt.Errorf("ポート番号は 1 から 65535 の数で指定してください：%d", *port)
	}
	return *port, nil
}

// Unsupported は、Windows で gui-serve を実行したときの答えです（REQ-0XFB3YT0-02）。
func Unsupported() error {
	return errors.New("gui-serve は Linux の PC のコマンドです。Windows では、tomonari を起動して、タスクトレイのアイコンから画面を開いてください")
}

// Console は、画面を配る間の受け持ち（desktop の application 層の WebConsole の口）です。
type Console interface {
	Serve() error
	RefuseStart() error
	Handle(message []byte) string
	Run(ctx context.Context) error
}

// Server は、画面を配る先の指定です。
type Server struct {
	Port      int
	Hostname  string   // OS のホスト名
	Addresses []string // LAN の IP アドレス
}

// Serve は、全インターフェースで待ち受けて、console が終わるまで画面を配り、開き方を out に出します。
func (s Server) Serve(ctx context.Context, console Console, out io.Writer) error {
	ln, err := net.Listen("tcp", ":"+strconv.Itoa(s.Port))
	if err != nil {
		return errors.Join(fmt.Errorf("ポート %d で待ち受けられません（ほかのプログラムが使っていれば、--port で別の番号を指定してください）：%w", s.Port, err), console.RefuseStart())
	}
	srv := &http.Server{Handler: Handler(s.Hostname, s.Port, console.Handle), ReadHeaderTimeout: 10 * time.Second}
	defer srv.Close()
	if err := console.Serve(); err != nil {
		_ = ln.Close()
		return err
	}
	failed := make(chan error, 1)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
			failed <- err
			cancel()
		}
	}()
	fmt.Fprintln(out, "次の URL をブラウザーで開いてください。")
	for _, host := range append([]string{"localhost", s.Hostname}, s.Addresses...) {
		fmt.Fprintf(out, "  http://%s/\n", net.JoinHostPort(host, strconv.Itoa(s.Port)))
	}
	fmt.Fprintln(out, "認証はありません。同じ LAN の誰でも、この画面から操作できます。")
	fmt.Fprintln(out, "終了するには Ctrl+C を押してください。")
	if err := console.Run(ctx); err != nil {
		return err
	}
	grace, done := context.WithTimeout(context.Background(), 5*time.Second)
	defer done()
	_ = srv.Shutdown(grace) // 済んだ操作の答えを送り終える
	select {
	case err := <-failed:
		return fmt.Errorf("画面を配れなくなりました：%w", err)
	default:
		return nil
	}
}

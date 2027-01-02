package presentation

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
)

// ここは、ブラウザーの画面（gui-serve）の HTTP です。認証はしません。代わりに、要求を操作の口へ渡す前に、
// Host・Origin・方法を確かめます（INV-0XFAMD1X）。

// OpPath は、画面の操作を受けるパスです。
const OpPath = "/op"

// webPolicy は、ブラウザーの画面の指定です。操作を呼ぶために、同じオリジンへの接続を足します。
const webPolicy = policy + "; connect-src 'self'"

// maxRequest は、操作の要求の大きさの上限です。
const maxRequest = 1 << 20

// Handler は、画面の中身と操作の口を配ります。hostname はこの PC の OS のホスト名、call は操作の口です
// （読めない頼みには空を返す）。要求の中身は、どこにも残しません。
func Handler(hostname string, port int, call func(message []byte) string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", webPolicy)
		h.Set("X-Frame-Options", "DENY")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Cache-Control", "no-store")
		if !allowedHost(r.Host, hostname) {
			refuse(w, http.StatusForbidden, howToOpen(hostname, port))
			return
		}
		if r.URL.Path == OpPath {
			operate(w, r, hostname, port, call)
			return
		}
		if r.Method != http.MethodGet {
			h.Set("Allow", http.MethodGet)
			refuse(w, http.StatusMethodNotAllowed, "この URL は GET で開いてください")
			return
		}
		body, kind, ok := asset(r.URL.Path)
		if !ok {
			refuse(w, http.StatusNotFound, "ありません")
			return
		}
		h.Set("Content-Type", kind)
		_, _ = w.Write(body)
	})
}

func operate(w http.ResponseWriter, r *http.Request, hostname string, port int, call func([]byte) string) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		refuse(w, http.StatusMethodNotAllowed, "操作は POST で呼んでください")
		return
	}
	// 別のサイトのページからの呼び出しは、Origin が違うか、付かない。
	if !strings.EqualFold(r.Header.Get("Origin"), "http://"+r.Host) {
		refuse(w, http.StatusForbidden, howToOpen(hostname, port))
		return
	}
	message, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxRequest))
	if err != nil {
		refuse(w, http.StatusBadRequest, "画面からの頼みを読めません")
		return
	}
	reply := call(message)
	if reply == "" {
		refuse(w, http.StatusBadRequest, "画面からの頼みを読めません")
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_, _ = io.WriteString(w, reply)
}

func refuse(w http.ResponseWriter, status int, text string) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, text+"\n")
}

func howToOpen(hostname string, port int) string {
	return fmt.Sprintf("この開き方は受け付けません。IP アドレスか、localhost か、%s（%s.local）の URL を、ブラウザーのアドレス欄に入れて開いてください（例：http://localhost:%d/）", hostname, hostname, port)
}

// allowedHost は、Host が IP アドレスか、localhost か、この PC の名前かを返します。別の名前で開かせる攻撃を断ります。
func allowedHost(hostport, hostname string) bool {
	host, _, err := net.SplitHostPort(hostport)
	if err != nil {
		host = strings.TrimSuffix(strings.TrimPrefix(hostport, "["), "]")
	}
	return net.ParseIP(host) != nil || strings.EqualFold(host, "localhost") ||
		hostname != "" && (strings.EqualFold(host, hostname) || strings.EqualFold(host, hostname+".local"))
}

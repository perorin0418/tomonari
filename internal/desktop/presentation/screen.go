// Package presentation は、デスクトップの操作（desktop）の画面です。画面の中身は実行ファイルに埋め込み、ネットからは読みません。
package presentation

import (
	"embed"
	"net/url"
	"path"
	"strings"
)

//go:embed screen
var files embed.FS

var types = map[string]string{
	".html": "text/html; charset=utf-8",
	".css":  "text/css; charset=utf-8",
	".js":   "text/javascript; charset=utf-8",
	".svg":  "image/svg+xml",
}

// policy は、画面が読んでよいものです。埋め込んだ中身だけに限ります。
const policy = "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"

// asset は、画面の中身のファイルと、その種類を返します。
func asset(uri string) (body []byte, kind string, ok bool) {
	u, err := url.Parse(uri)
	if err != nil {
		return nil, "", false
	}
	name := strings.TrimPrefix(path.Clean("/"+u.Path), "/")
	if name == "" {
		name = "index.html"
	}
	kind, ok = types[path.Ext(name)]
	b, err := files.ReadFile("screen/" + name)
	if err != nil || !ok {
		return nil, "", false
	}
	return b, kind, true
}

// Serve は、トレイの画面の窓に、画面の中身のファイルを返します。無ければ 404 です。
func Serve(uri string) (body []byte, status int, headers string) {
	b, kind, ok := asset(uri)
	if !ok {
		return nil, 404, ""
	}
	return b, 200, "Content-Type: " + kind + "\r\nContent-Security-Policy: " + policy + "\r\nCache-Control: no-store\r\nX-Content-Type-Options: nosniff"
}

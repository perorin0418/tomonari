package infrastructure

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/perorin0418/tomonari/internal/update/domain"
)

const (
	listTimeout     = 30 * time.Second
	downloadTimeout = 10 * time.Minute
	maxListBytes    = 16 << 20
	maxBinaryBytes  = 512 << 20
	maxPages        = 10
)

// GitHub は、GitHub のリリースの API です。認証なしで読みます。
type GitHub struct {
	Client *http.Client
	Base   string // https://api.github.com（試験でだけ差し替える）
}

// NewGitHub は、作者のリポジトリのリリースを読む部品を作ります。
func NewGitHub() GitHub { return GitHub{Client: &http.Client{}, Base: "https://api.github.com"} }

type releaseJSON struct {
	TagName    string `json:"tag_name"`
	Draft      bool   `json:"draft"`
	Prerelease bool   `json:"prerelease"`
	Assets     []struct {
		Name   string  `json:"name"`
		URL    string  `json:"browser_download_url"`
		Digest *string `json:"digest"`
	} `json:"assets"`
}

func (g GitHub) get(ctx context.Context, u, accept string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "tomonari")
	req.Header.Set("Accept", accept)
	return g.Client.Do(req)
}

// limited は、問い合わせの上限で断られたかを返します。
func limited(r *http.Response) bool {
	return r.StatusCode == http.StatusTooManyRequests ||
		r.StatusCode == http.StatusForbidden && (r.Header.Get("X-RateLimit-Remaining") == "0" || r.Header.Get("Retry-After") != "")
}

// List は、リリースの一覧をすべて返します。「いちばん新しいリリース」の API は、版の最大とは限らないので使いません。
func (g GitHub) List() ([]domain.Release, error) {
	ctx, cancel := context.WithTimeout(context.Background(), listTimeout)
	defer cancel()
	var out []domain.Release
	for page := 1; page <= maxPages; page++ {
		rs, more, err := g.page(ctx, page)
		if err != nil {
			return nil, err
		}
		out = append(out, rs...)
		if !more {
			break
		}
	}
	return out, nil
}

func (g GitHub) page(ctx context.Context, page int) ([]domain.Release, bool, error) {
	res, err := g.get(ctx, fmt.Sprintf("%s/repos/%s/releases?per_page=100&page=%d", g.Base, domain.Repository, page), "application/vnd.github+json")
	if err != nil {
		return nil, false, fmt.Errorf("%w：%v", domain.ErrNoGitHub, err)
	}
	defer res.Body.Close()
	if limited(res) {
		return nil, false, domain.ErrRateLimit
	}
	if res.StatusCode != http.StatusOK {
		return nil, false, fmt.Errorf("%w：%s", domain.ErrNoGitHub, res.Status)
	}
	var raw []releaseJSON
	if err := json.NewDecoder(io.LimitReader(res.Body, maxListBytes)).Decode(&raw); err != nil {
		return nil, false, fmt.Errorf("%w：%v", domain.ErrNoGitHub, err)
	}
	var out []domain.Release
	for _, r := range raw {
		rel := domain.Release{Version: domain.ParseVersion(r.TagName), Draft: r.Draft, Prerelease: r.Prerelease}
		for _, a := range r.Assets {
			as := domain.Asset{Name: a.Name, URL: a.URL}
			if a.Digest != nil {
				as.Digest = *a.Digest
			}
			rel.Assets = append(rel.Assets, as)
		}
		out = append(out, rel)
	}
	return out, strings.Contains(res.Header.Get("Link"), `rel="next"`), nil
}

// Download は、実行ファイルを取ってきます。途中で切れたら誤りにします。
func (g GitHub) Download(a domain.Asset) ([]byte, error) {
	u, err := url.Parse(a.URL)
	if err != nil {
		return nil, err
	}
	if b, _ := url.Parse(g.Base); b != nil && b.Scheme == "https" && u.Scheme != "https" {
		return nil, fmt.Errorf("https でない場所からは取ってきません：%s", a.URL)
	}
	ctx, cancel := context.WithTimeout(context.Background(), downloadTimeout)
	defer cancel()
	res, err := g.get(ctx, a.URL, "application/octet-stream")
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("実行ファイルを取ってこられません：%s", res.Status)
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, maxBinaryBytes+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxBinaryBytes {
		return nil, fmt.Errorf("実行ファイルが大きすぎます")
	}
	return b, nil
}

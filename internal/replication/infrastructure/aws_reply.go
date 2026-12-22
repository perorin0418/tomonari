package infrastructure

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/smithy-go/middleware"
	smithyhttp "github.com/aws/smithy-go/transport/http"
)

// skewMeter は、AWS の返事の Date と、受け取ったこの PC の時刻との差から、時計のずれを計ります（POL-0109）。
type skewMeter struct {
	now  func() time.Time
	mu   sync.Mutex
	skew time.Duration
	ok   bool
}

func (m *skewMeter) get() (time.Duration, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.skew, m.ok
}

// record は、返事 1 つから計ります。Date は秒に切り捨てられているので、真ん中（0.5 秒後）とみなします。
func (m *skewMeter) record(h http.Header) {
	at, err := http.ParseTime(h.Get("Date"))
	if err != nil {
		return
	}
	m.mu.Lock()
	m.skew, m.ok = m.now().Round(0).Sub(at.Add(500*time.Millisecond)), true
	m.mu.Unlock()
}

// install は、すべての呼び出しの返事（誤りの返事を含む）を計るようにします。
func (m *skewMeter) install(s *middleware.Stack) error {
	return s.Deserialize.Add(middleware.DeserializeMiddlewareFunc("TomonariClockSkew",
		func(ctx context.Context, in middleware.DeserializeInput, next middleware.DeserializeHandler) (middleware.DeserializeOutput, middleware.Metadata, error) {
			out, md, err := next.HandleDeserialize(ctx, in)
			if resp, ok := out.RawResponse.(*smithyhttp.Response); ok && resp != nil && resp.Response != nil {
				m.record(resp.Header)
			}
			return out, md, err
		}), middleware.After)
}

// errCredentials は、認証情報を用意できなかったことを表します。
var errCredentials = errors.New("AWS の認証情報を使えません")

// checkedCredentials は、認証情報を用意できない誤りに印を付けます。
type checkedCredentials struct{ inner aws.CredentialsProvider }

func (c checkedCredentials) Retrieve(ctx context.Context) (aws.Credentials, error) {
	cred, err := c.inner.Retrieve(ctx)
	if err != nil {
		return cred, credentialError{err}
	}
	return cred, nil
}

type credentialError struct{ error }

func (c credentialError) Unwrap() []error { return []error{errCredentials, c.error} }

// isAuthFailure は、認証情報が無い・期限切れ・誤りのために使えないかを返します。権限が足りないこと（AccessDenied）は
// 含めません（保管庫にはつながっているため）。認証情報を取りに行く通信だけが届かないときは、つながらないこととして扱います。
func isAuthFailure(err error) bool {
	switch apiCode(err) {
	case "ExpiredToken", "ExpiredTokenException", "TokenRefreshRequired", "InvalidToken", "InvalidAccessKeyId",
		"InvalidClientTokenId", "UnrecognizedClientException", "SignatureDoesNotMatch", "InvalidSignatureException",
		"AuthFailure", "MissingAuthenticationToken", "MissingAuthenticationTokenException", "UnauthorizedException", "InvalidGrantException":
		return true
	}
	if !errors.Is(err, errCredentials) {
		return false
	}
	if isNetwork(err) || errors.Is(err, context.Canceled) {
		// 認証情報がどこにも無いと、最後に EC2 の中だけで使える場所を見に行って、つながらない誤りになる。
		return strings.Contains(err.Error(), "IMDS")
	}
	return true
}

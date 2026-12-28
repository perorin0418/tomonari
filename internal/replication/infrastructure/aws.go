package infrastructure

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http/httptrace"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/aws-sdk-go-v2/service/sns"
	snstypes "github.com/aws/aws-sdk-go-v2/service/sns/types"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	sqstypes "github.com/aws/aws-sdk-go-v2/service/sqs/types"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	"github.com/aws/smithy-go"
	smithyhttp "github.com/aws/smithy-go/transport/http"

	"github.com/perorin0418/tomonari/internal/replication/domain"
)

// この中の部品は、本物の AWS（S3・SNS・SQS）を使う保管庫と知らせです。
// 意味は memory.go の差し替えと同じにします。資格情報は環境変数・プロファイルからだけ読み、どこにも書きません。

// AWS への 1 回の呼び出しで待つ長さです（長いポーリングは別に足します）。中身を伴わない呼び出しは、つながらないことに
// 早く気づくために短くします（POL-0106）。
const (
	callTimeout    = 30 * time.Second
	contentTimeout = 60 * time.Second // 中身の読み書き
)

// expireTagKey は、期限切れの設定が見るタグの名前です。
const expireTagKey = "tomonari-expire"

// expiryRulePrefix は、tomonari が作る期限切れの設定の ID の頭です。
const expiryRulePrefix = "tomonari-"

// 変更の知らせの設定の ID です。S3 は 1 つの設定に接頭辞を 1 つしか持てないので、f/ と e/ に分けます。
const (
	notificationIDFiles   = NotificationName + "-f"
	notificationIDEntries = NotificationName + "-e"
	notificationIDUpdate  = NotificationName + "-u"
	notificationIDNotes   = NotificationName + "-n"
	// フォルダーの項目の、中のファイル・除外の記載・最初の分の印。
	notificationIDMembers  = NotificationName + "-m"
	notificationIDExcludes = NotificationName + "-x"
	notificationIDFirst    = NotificationName + "-i"
)

// sqsMaxWait は、SQS の長いポーリングで待てる最大の秒数です。
const sqsMaxWait = 20

var (
	_ domain.InterruptibleVault   = (*S3Vault)(nil)
	_ domain.InterruptibleNotices = (*AWSNotices)(nil)
)

// NewAWS は、既定の資格情報の探し方（環境変数・共有の設定ファイル・SSO など）で、保管庫と知らせを作ります。
func NewAWS(ctx context.Context, bucket, region string) (*S3Vault, *AWSNotices, error) {
	return NewAWSProfile(ctx, bucket, region, "")
}

// NewAWSProfile は、AWS のプロファイル名を指定して、保管庫と知らせを作ります。指定は、環境変数の AWS_PROFILE とアクセスキーより
// 優先します。空なら既定の資格情報の探し方です（REQ-0006-11）。
func NewAWSProfile(ctx context.Context, bucket, region, profile string) (*S3Vault, *AWSNotices, error) {
	if bucket == "" {
		return nil, nil, errors.New("バケットの名前がありません")
	}
	var opts []func(*awsconfig.LoadOptions) error
	if region != "" {
		opts = append(opts, awsconfig.WithRegion(region))
	}
	if profile != "" {
		opts = append(opts, awsconfig.WithSharedConfigProfile(profile))
	}
	cfg, err := awsconfig.LoadDefaultConfig(ctx, opts...)
	if missing := (awsconfig.SharedConfigProfileNotExistError{}); errors.As(err, &missing) {
		return nil, nil, fmt.Errorf("AWS のプロファイル「%s」が見つかりません。名前を確かめるか、aws configure --profile %s などで用意してください", missing.Profile, missing.Profile)
	}
	if err != nil {
		return nil, nil, fmt.Errorf("AWS の設定を読めません: %w", err)
	}
	if cfg.Credentials != nil {
		cfg.Credentials = aws.NewCredentialsCache(checkedCredentials{cfg.Credentials})
	}
	meter := &skewMeter{now: time.Now}
	cfg.APIOptions = append(cfg.APIOptions, meter.install)
	s3c := s3.NewFromConfig(cfg)
	v := &S3Vault{Client: s3c, Bucket: bucket, meter: meter}
	n := &AWSNotices{S3: s3c, SNS: sns.NewFromConfig(cfg), SQS: sqs.NewFromConfig(cfg), STS: sts.NewFromConfig(cfg), Bucket: bucket, who: &identity{}}
	return v, n, nil
}

// classify は、AWS の呼び出しのエラーを、つながらないこと（ErrOffline）とそれ以外に分けます。
// つながらないエラーは、errors.Is(err, domain.ErrOffline) が真になるように包みます。
func classify(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, domain.ErrOffline) {
		return err
	}
	if isAuthFailure(err) {
		return fmt.Errorf("%w（%w）：%w", domain.ErrOffline, domain.ErrAuth, err)
	}
	if isNetwork(err) {
		return fmt.Errorf("%w: %w", domain.ErrOffline, err)
	}
	return err
}

// isNetwork は、通信が届かなかった誤りかを返します。
func isNetwork(err error) bool {
	var sendErr *smithyhttp.RequestSendError
	var netErr net.Error
	return errors.As(err, &sendErr) || errors.As(err, &netErr) || errors.Is(err, context.DeadlineExceeded)
}

// apiCode は、AWS が返したエラーの符号です（AWS のエラーでなければ空）。
func apiCode(err error) string {
	var apiErr smithy.APIError
	if errors.As(err, &apiErr) {
		return apiErr.ErrorCode()
	}
	return ""
}

// httpStatus は、AWS が返した HTTP の状態の番号です（無ければ 0）。
func httpStatus(err error) int {
	var re *smithyhttp.ResponseError
	if errors.As(err, &re) {
		return re.HTTPStatusCode()
	}
	return 0
}

// callCtx は、ctx（無ければ合図なし）が終わるか、limit がたつとやめる ctx です。
func callCtx(ctx context.Context, limit time.Duration) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithTimeout(ctx, limit)
}

func (v *S3Vault) callCtx() (context.Context, context.CancelFunc) { return callCtx(v.ctx, callTimeout) }

func (v *S3Vault) contentCtx() (context.Context, context.CancelFunc) {
	return callCtx(v.ctx, contentTimeout)
}

func trimETag(s *string) string { return strings.Trim(aws.ToString(s), `"`) }

// S3Vault は、S3 のバケットを保管庫として使います。
type S3Vault struct {
	Client *s3.Client
	Bucket string

	meter *skewMeter      // 時計のずれ（WithContext の写しと共有する）
	ctx   context.Context // 呼び出しをやめる合図（WithContext）
}

// ClockSkew は、返事の時刻から計った、この PC の時計の進みです（POL-0109）。
func (v *S3Vault) ClockSkew() (time.Duration, bool) {
	if v.meter == nil {
		return 0, false
	}
	return v.meter.get()
}

// WithContext は、ctx が終わると呼び出しをやめる保管庫を返します。
func (v *S3Vault) WithContext(ctx context.Context) domain.Vault {
	c := *v
	c.ctx = ctx
	return &c
}

// Get は中身を読みます。無ければ ErrNotFound です。
func (v *S3Vault) Get(key string) (domain.VaultObject, error) {
	ctx, cancel := v.contentCtx()
	defer cancel()
	// 期限が来たとき、つながっていたのに応答が無いのか、つながらなかったのかを見分ける。
	var connected atomic.Bool
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{GotConn: func(httptrace.GotConnInfo) { connected.Store(true) }})
	classify := func(err error) error {
		if v.ctx == nil || !errors.Is(v.ctx.Err(), context.DeadlineExceeded) {
			return classify(err)
		}
		if connected.Load() {
			return fmt.Errorf("%w（%w）：%v", domain.ErrOffline, domain.ErrNoAnswer, err)
		}
		return fmt.Errorf("%w：%v", domain.ErrOffline, err)
	}
	out, err := v.Client.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(v.Bucket), Key: aws.String(key)})
	if err != nil {
		if isNoSuchKey(err) {
			return domain.VaultObject{}, domain.ErrNotFound
		}
		return domain.VaultObject{}, classify(err)
	}
	defer out.Body.Close()
	data, err := io.ReadAll(out.Body)
	if err != nil {
		return domain.VaultObject{}, classify(err)
	}
	// タグは書くだけで、写しは読み返さないので、ここでは取りません。
	return domain.VaultObject{Key: key, Version: trimETag(out.ETag), Data: data, ModTime: aws.ToTime(out.LastModified)}, nil
}

func isNoSuchKey(err error) bool {
	var nsk *s3types.NoSuchKey
	var nf *s3types.NotFound
	if errors.As(err, &nsk) || errors.As(err, &nf) {
		return true
	}
	switch apiCode(err) {
	case "NoSuchKey", "NotFound":
		return true
	}
	return false
}

// Put は、条件付きで中身を書きます（S3 の条件付き書き込み）。条件に合わなければ ErrPrecondition です。
func (v *S3Vault) Put(key string, data []byte, opt domain.PutOptions) (string, error) {
	in := &s3.PutObjectInput{
		Bucket: aws.String(v.Bucket),
		Key:    aws.String(key),
		Body:   bytes.NewReader(data),
	}
	if opt.IfMatch != "" {
		in.IfMatch = aws.String(`"` + strings.Trim(opt.IfMatch, `"`) + `"`)
	}
	if opt.IfNoneMatch {
		in.IfNoneMatch = aws.String("*")
	}
	if len(opt.Tags) > 0 {
		q := url.Values{}
		for k, t := range opt.Tags {
			q.Set(k, t)
		}
		in.Tagging = aws.String(q.Encode())
	}
	ctx, cancel := v.contentCtx()
	defer cancel()
	out, err := v.Client.PutObject(ctx, in)
	if err != nil {
		if isPrecondition(err) {
			return "", domain.ErrPrecondition
		}
		return "", classify(err)
	}
	return trimETag(out.ETag), nil
}

// isPrecondition は、条件付き書き込みの条件に合わなかった（412）か、同時の条件付き書き込みとぶつかった（409）かを返します。
func isPrecondition(err error) bool {
	switch apiCode(err) {
	case "PreconditionFailed", "ConditionalRequestConflict":
		return true
	}
	// IfMatch で中身が無いときは 404 NoSuchKey が返ります。版が合わないのと同じに扱います。
	if isNoSuchKey(err) {
		return true
	}
	return httpStatus(err) == 412
}

// Delete は中身を消します。無くてもエラーにしません。
func (v *S3Vault) Delete(key string) error {
	ctx, cancel := v.callCtx()
	defer cancel()
	_, err := v.Client.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: aws.String(v.Bucket), Key: aws.String(key)})
	if err != nil && !isNoSuchKey(err) {
		return classify(err)
	}
	return nil
}

// DeleteIf は、中身がこの版のときだけ消します（S3 の条件付き削除）。
func (v *S3Vault) DeleteIf(key, version string) error {
	ctx, cancel := v.callCtx()
	defer cancel()
	_, err := v.Client.DeleteObject(ctx, &s3.DeleteObjectInput{
		Bucket: aws.String(v.Bucket), Key: aws.String(key), IfMatch: aws.String(`"` + strings.Trim(version, `"`) + `"`),
	})
	switch {
	case err == nil || isNoSuchKey(err):
		return nil
	case isPrecondition(err):
		return domain.ErrPrecondition
	}
	return classify(err)
}

// List は、接頭辞で中身の名前を並べます（並べ替えて返します）。
func (v *S3Vault) List(prefix string) ([]string, error) {
	m, err := v.ListVersions(prefix)
	if err != nil {
		return nil, err
	}
	return slices.Sorted(maps.Keys(m)), nil
}

// ListVersions は、接頭辞で並べて、名前ごとの版の識別（ETag）を返します。
func (v *S3Vault) ListVersions(prefix string) (map[string]string, error) {
	ctx, cancel := v.callCtx()
	defer cancel()
	p := s3.NewListObjectsV2Paginator(v.Client, &s3.ListObjectsV2Input{Bucket: aws.String(v.Bucket), Prefix: aws.String(prefix)})
	out := map[string]string{}
	for p.HasMorePages() {
		page, err := p.NextPage(ctx)
		if err != nil {
			return nil, classify(err)
		}
		for _, o := range page.Contents {
			out[aws.ToString(o.Key)] = trimETag(o.ETag)
		}
	}
	return out, nil
}

// EnsureExpiryRules は、タグごとの期限切れの設定（タグの値 → 日数）を確かめ、違えば書き直します。
// tomonari- で始まらない、ほかの設定はそのまま残します。
func (v *S3Vault) EnsureExpiryRules(rules map[string]int) error {
	ctx, cancel := v.callCtx()
	defer cancel()
	cur, err := v.Client.GetBucketLifecycleConfiguration(ctx, &s3.GetBucketLifecycleConfigurationInput{Bucket: aws.String(v.Bucket)})
	var existing []s3types.LifecycleRule
	var minSize s3types.TransitionDefaultMinimumObjectSize
	if err != nil {
		if apiCode(err) != "NoSuchLifecycleConfiguration" {
			return classify(err)
		}
	} else {
		existing = cur.Rules
		minSize = cur.TransitionDefaultMinimumObjectSize
	}

	var keep []s3types.LifecycleRule
	have := map[string]int{} // tomonari の設定：タグの値 → 日数
	for _, r := range existing {
		id := aws.ToString(r.ID)
		if !strings.HasPrefix(id, expiryRulePrefix) {
			keep = append(keep, r)
			continue
		}
		if tv, days, ok := ownRule(r); ok && id == expiryRulePrefix+tv {
			have[tv] = days
		} else {
			have["\x00"+id] = -1 // 形の違う tomonari の設定は、書き直しの対象にします
		}
	}
	if sameRules(have, rules) {
		return nil
	}

	tvs := make([]string, 0, len(rules))
	for tv := range rules {
		tvs = append(tvs, tv)
	}
	slices.Sort(tvs)
	for _, tv := range tvs {
		keep = append(keep, s3types.LifecycleRule{
			ID:         aws.String(expiryRulePrefix + tv),
			Status:     s3types.ExpirationStatusEnabled,
			Filter:     &s3types.LifecycleRuleFilter{Tag: &s3types.Tag{Key: aws.String(expireTagKey), Value: aws.String(tv)}},
			Expiration: &s3types.LifecycleExpiration{Days: aws.Int32(int32(rules[tv]))},
		})
	}
	if len(keep) == 0 {
		// 設定が 1 つも残らないときは、空の設定を書けないので、設定そのものを消します。
		_, err := v.Client.DeleteBucketLifecycle(ctx, &s3.DeleteBucketLifecycleInput{Bucket: aws.String(v.Bucket)})
		return classify(err)
	}
	_, err = v.Client.PutBucketLifecycleConfiguration(ctx, &s3.PutBucketLifecycleConfigurationInput{
		Bucket:                             aws.String(v.Bucket),
		LifecycleConfiguration:             &s3types.BucketLifecycleConfiguration{Rules: keep},
		TransitionDefaultMinimumObjectSize: minSize,
	})
	return classify(err)
}

// ownRule は、tomonari の形（タグ 1 つで絞り、日数で消す、有効）の設定なら、タグの値と日数を返します。
func ownRule(r s3types.LifecycleRule) (string, int, bool) {
	if r.Status != s3types.ExpirationStatusEnabled || r.Filter == nil || r.Filter.Tag == nil || r.Expiration == nil || r.Expiration.Days == nil {
		return "", 0, false
	}
	if aws.ToString(r.Filter.Tag.Key) != expireTagKey {
		return "", 0, false
	}
	return aws.ToString(r.Filter.Tag.Value), int(*r.Expiration.Days), true
}

func sameRules(have map[string]int, want map[string]int) bool {
	if len(have) != len(want) {
		return false
	}
	for k, n := range want {
		if h, ok := have[k]; !ok || h != n {
			return false
		}
	}
	return true
}

// AWSNotices は、SNS のトピックと PC ごとの SQS のキューで、保管庫の変更の知らせを受けます。
type AWSNotices struct {
	S3        *s3.Client
	SNS       *sns.Client
	SQS       *sqs.Client
	STS       *sts.Client
	Bucket    string
	TopicName string // 空なら tomonari-<バケット>

	mu       sync.Mutex
	topicArn string
	who      *identity // 確かめた AWS アカウント（WithContext の写しと共有する）

	ctx context.Context // 呼び出しをやめる合図（WithContext）
}

// WithContext は、ctx が終わると呼び出しをやめる知らせを返します。
func (n *AWSNotices) WithContext(ctx context.Context) domain.Notices {
	return &AWSNotices{S3: n.S3, SNS: n.SNS, SQS: n.SQS, STS: n.STS, Bucket: n.Bucket, TopicName: n.TopicName, who: n.who, ctx: ctx}
}

func (n *AWSNotices) callCtx() (context.Context, context.CancelFunc) {
	return callCtx(n.ctx, callTimeout)
}

// topicName は、トピックの名前です。SNS の名前に使えない「.」は「-」に置き換えます。
func (n *AWSNotices) topicName() string {
	if n.TopicName != "" {
		return n.TopicName
	}
	return "tomonari-" + strings.ReplaceAll(n.Bucket, ".", "-")
}

// TopicARN は、トピックを（無ければ）作り、その ARN を返します。CreateTopic は同じ名前なら同じトピックを返します。
func (n *AWSNotices) TopicARN() (string, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.topicArn != "" {
		return n.topicArn, nil
	}
	ctx, cancel := n.callCtx()
	defer cancel()
	out, err := n.SNS.CreateTopic(ctx, &sns.CreateTopicInput{Name: aws.String(n.topicName())})
	if err != nil {
		return "", classify(err)
	}
	n.topicArn = aws.ToString(out.TopicArn)
	return n.topicArn, nil
}

// arnParts は、ARN（arn:<区画>:<サービス>:<リージョン>:<アカウント>:<名前>）を分けます。
func arnParts(arn string) (partition, region, account string, ok bool) {
	p := strings.SplitN(arn, ":", 6)
	if len(p) != 6 || p[0] != "arn" {
		return "", "", "", false
	}
	return p[1], p[3], p[4], true
}

type policyDoc struct {
	Version   string            `json:"Version"`
	Statement []policyStatement `json:"Statement"`
}

type policyStatement struct {
	Sid       string                       `json:"Sid"`
	Effect    string                       `json:"Effect"`
	Principal map[string]string            `json:"Principal"`
	Action    string                       `json:"Action"`
	Resource  string                       `json:"Resource"`
	Condition map[string]map[string]string `json:"Condition"`
}

func (d policyDoc) String() string {
	b, _ := json.Marshal(d)
	return string(b)
}

type watchedPrefix struct{ id, prefix string }

// watchedPrefixes は、変更の知らせを受ける保管庫の場所です（設定ファイル・項目の記載・求める版の印・負けた知らせと、フォルダーの
// 中のファイル・除外の記載・最初の分の印）。
var watchedPrefixes = []watchedPrefix{{notificationIDFiles, "f/"}, {notificationIDEntries, "e/"}, {notificationIDUpdate, "u/"}, {notificationIDNotes, "n/"},
	{notificationIDMembers, "m/"}, {notificationIDExcludes, "x/"}, {notificationIDFirst, "i/"}}

// addNotifications は、今の知らせの設定をすべて残したまま、足りない tomonari の分だけを足します（INV-0111・POL-0144）。
func addNotifications(cur *s3.GetBucketNotificationConfigurationOutput, topicArn string) (*s3types.NotificationConfiguration, bool) {
	conf := &s3types.NotificationConfiguration{
		EventBridgeConfiguration:     cur.EventBridgeConfiguration,
		LambdaFunctionConfigurations: cur.LambdaFunctionConfigurations,
		QueueConfigurations:          cur.QueueConfigurations,
		TopicConfigurations:          append([]s3types.TopicConfiguration(nil), cur.TopicConfigurations...),
	}
	have := map[string]bool{}
	for _, tc := range cur.TopicConfigurations {
		have[aws.ToString(tc.Id)] = true
	}
	changed := false
	for _, w := range watchedPrefixes {
		if have[w.id] {
			continue
		}
		conf.TopicConfigurations = append(conf.TopicConfigurations, s3types.TopicConfiguration{
			Id:       aws.String(w.id),
			TopicArn: aws.String(topicArn),
			Events:   []s3types.Event{"s3:ObjectCreated:*", "s3:ObjectRemoved:*"},
			Filter: &s3types.NotificationConfigurationFilter{Key: &s3types.S3KeyFilter{FilterRules: []s3types.FilterRule{
				{Name: s3types.FilterRuleNamePrefix, Value: aws.String(w.prefix)},
			}}},
		})
		changed = true
	}
	return conf, changed
}

// EnsureTopicAndBucketNotification は、トピックと、バケットからトピックへの知らせの設定を、無ければ作ります。
// バケットのほかの知らせの設定（トピック・キュー・Lambda・EventBridge）は、そのまま残します。
func (n *AWSNotices) EnsureTopicAndBucketNotification() error {
	topicArn, err := n.TopicARN()
	if err != nil {
		return err
	}
	partition, _, account, ok := arnParts(topicArn)
	if !ok {
		return fmt.Errorf("トピックの ARN の形が違います: %s", topicArn)
	}
	bucketArn := "arn:" + partition + ":s3:::" + n.Bucket
	pol := policyDoc{Version: "2012-10-17", Statement: []policyStatement{{
		Sid:       "tomonari-s3-publish",
		Effect:    "Allow",
		Principal: map[string]string{"Service": "s3.amazonaws.com"},
		Action:    "SNS:Publish",
		Resource:  topicArn,
		Condition: map[string]map[string]string{
			"ArnLike":      {"aws:SourceArn": bucketArn},
			"StringEquals": {"aws:SourceAccount": account},
		},
	}}}
	ctx, cancel := n.callCtx()
	defer cancel()
	if _, err := n.SNS.SetTopicAttributes(ctx, &sns.SetTopicAttributesInput{
		TopicArn: aws.String(topicArn), AttributeName: aws.String("Policy"), AttributeValue: aws.String(pol.String()),
	}); err != nil {
		return classify(err)
	}

	cur, err := n.S3.GetBucketNotificationConfiguration(ctx, &s3.GetBucketNotificationConfigurationInput{Bucket: aws.String(n.Bucket)})
	if err != nil {
		return classify(err)
	}
	conf, changed := addNotifications(cur, topicArn)
	if !changed {
		return nil
	}
	// トピックの許可が S3 に見えるまで少しかかることがあるので、宛先を確かめられないエラーのときは何度か試します。
	for i := 0; ; i++ {
		_, err = n.S3.PutBucketNotificationConfiguration(ctx, &s3.PutBucketNotificationConfigurationInput{
			Bucket: aws.String(n.Bucket), NotificationConfiguration: conf,
		})
		if err == nil || i >= 5 || apiCode(err) != "InvalidArgument" {
			return classify(err)
		}
		select {
		case <-ctx.Done():
			return classify(err)
		case <-time.After(3 * time.Second):
		}
	}
}

// isQueueMissing は、キューが無いエラーかを返します。
func isQueueMissing(err error) bool {
	var qne *sqstypes.QueueDoesNotExist
	if errors.As(err, &qne) {
		return true
	}
	switch apiCode(err) {
	case "QueueDoesNotExist", "AWS.SimpleQueueService.NonExistentQueue":
		return true
	}
	return false
}

// queueArn は、キューの ARN を返します。
func (n *AWSNotices) queueArn(ctx context.Context, queueURL string) (string, error) {
	out, err := n.SQS.GetQueueAttributes(ctx, &sqs.GetQueueAttributesInput{
		QueueUrl: aws.String(queueURL), AttributeNames: []sqstypes.QueueAttributeName{sqstypes.QueueAttributeNameQueueArn},
	})
	if err != nil {
		if isQueueMissing(err) {
			return "", domain.ErrQueueMissing
		}
		return "", classify(err)
	}
	return out.Attributes[string(sqstypes.QueueAttributeNameQueueArn)], nil
}

// topicArnFor は、キューと同じアカウント・リージョンのトピックの ARN を、キューの ARN から求めます（トピックは作りません）。
func (n *AWSNotices) topicArnFor(queueArn string) (string, error) {
	partition, region, account, ok := arnParts(queueArn)
	if !ok {
		return "", fmt.Errorf("キューの ARN の形が違います: %s", queueArn)
	}
	return "arn:" + partition + ":sns:" + region + ":" + account + ":" + n.topicName(), nil
}

// CreateQueue は、長いポーリング（20 秒）のキューを作り、トピックからの知らせだけを受け付ける許可を付けます。
// 返すのはキューの URL です。
func (n *AWSNotices) CreateQueue(name string) (string, error) {
	ctx, cancel := n.callCtx()
	defer cancel()
	out, err := n.SQS.CreateQueue(ctx, &sqs.CreateQueueInput{
		QueueName: aws.String(name),
		Attributes: map[string]string{
			string(sqstypes.QueueAttributeNameReceiveMessageWaitTimeSeconds): fmt.Sprint(sqsMaxWait),
		},
	})
	if err != nil {
		return "", classify(err)
	}
	qURL := aws.ToString(out.QueueUrl)
	qArn, err := n.queueArn(ctx, qURL)
	if err != nil {
		return "", err
	}
	topicArn, err := n.topicArnFor(qArn)
	if err != nil {
		return "", err
	}
	pol := policyDoc{Version: "2012-10-17", Statement: []policyStatement{{
		Sid:       "tomonari-sns-send",
		Effect:    "Allow",
		Principal: map[string]string{"Service": "sns.amazonaws.com"},
		Action:    "sqs:SendMessage",
		Resource:  qArn,
		Condition: map[string]map[string]string{"ArnEquals": {"aws:SourceArn": topicArn}},
	}}}
	if _, err := n.SQS.SetQueueAttributes(ctx, &sqs.SetQueueAttributesInput{
		QueueUrl:   aws.String(qURL),
		Attributes: map[string]string{string(sqstypes.QueueAttributeNamePolicy): pol.String()},
	}); err != nil {
		if isQueueMissing(err) {
			return "", domain.ErrQueueMissing
		}
		return "", classify(err)
	}
	return qURL, nil
}

// DeleteQueue はキューを消します。無くてもエラーにしません。
func (n *AWSNotices) DeleteQueue(queueRef string) error {
	ctx, cancel := n.callCtx()
	defer cancel()
	_, err := n.SQS.DeleteQueue(ctx, &sqs.DeleteQueueInput{QueueUrl: aws.String(queueRef)})
	if err != nil && !isQueueMissing(err) {
		return classify(err)
	}
	return nil
}

// Subscribe は、キューをトピックに購読させます（S3 の知らせをそのまま届ける RawMessageDelivery）。返すのは購読の ARN です。
func (n *AWSNotices) Subscribe(queueRef string) (string, error) {
	ctx, cancel := n.callCtx()
	defer cancel()
	qArn, err := n.queueArn(ctx, queueRef)
	if err != nil {
		return "", err
	}
	topicArn, err := n.topicArnFor(qArn)
	if err != nil {
		return "", err
	}
	out, err := n.SNS.Subscribe(ctx, &sns.SubscribeInput{
		TopicArn:              aws.String(topicArn),
		Protocol:              aws.String("sqs"),
		Endpoint:              aws.String(qArn),
		Attributes:            map[string]string{"RawMessageDelivery": "true"},
		ReturnSubscriptionArn: true,
	})
	if err != nil {
		return "", classify(err)
	}
	return aws.ToString(out.SubscriptionArn), nil
}

// Unsubscribe は購読をやめます。無くてもエラーにしません。
func (n *AWSNotices) Unsubscribe(subRef string) error {
	ctx, cancel := n.callCtx()
	defer cancel()
	_, err := n.SNS.Unsubscribe(ctx, &sns.UnsubscribeInput{SubscriptionArn: aws.String(subRef)})
	if err != nil {
		var nf *snstypes.NotFoundException
		if errors.As(err, &nf) || apiCode(err) == "NotFound" {
			return nil
		}
		return classify(err)
	}
	return nil
}

// s3Event は、S3 の変更の知らせ（イベント通知）の JSON のうち、使うところです。
type s3Event struct {
	Event   string `json:"Event"` // s3:TestEvent のときだけ入ります
	Records []struct {
		S3 struct {
			Object struct {
				Key string `json:"key"`
			} `json:"object"`
		} `json:"s3"`
	} `json:"Records"`
	// RawMessageDelivery が効いていないときの SNS の包み
	Type    string `json:"Type"`
	Message string `json:"Message"`
}

// parseS3Event は、知らせの本文から中身の名前を取り出します。試しの知らせ（s3:TestEvent）は空です。
func parseS3Event(body string) ([]string, error) {
	var ev s3Event
	if err := json.Unmarshal([]byte(body), &ev); err != nil {
		return nil, err
	}
	if ev.Type == "Notification" && ev.Message != "" && len(ev.Records) == 0 {
		return parseS3Event(ev.Message)
	}
	if ev.Event == "s3:TestEvent" {
		return nil, nil
	}
	var keys []string
	for _, r := range ev.Records {
		// S3 の知らせの名前は URL の形で符号化されています（空白は +）。
		k, err := url.QueryUnescape(r.S3.Object.Key)
		if err != nil {
			k = r.S3.Object.Key
		}
		keys = append(keys, k)
	}
	return keys, nil
}

// Receive は、キューに届いた知らせを、wait の長さ（最大 20 秒）まで待って読み、読んだ知らせを消します。
// キューが無ければ ErrQueueMissing です。
func (n *AWSNotices) Receive(queueRef string, wait time.Duration) ([]string, error) {
	secs := int32(wait / time.Second)
	if secs < 0 {
		secs = 0
	}
	if secs > sqsMaxWait {
		secs = sqsMaxWait
	}
	ctx, cancel := callCtx(n.ctx, callTimeout+time.Duration(secs)*time.Second)
	defer cancel()
	out, err := n.SQS.ReceiveMessage(ctx, &sqs.ReceiveMessageInput{
		QueueUrl:            aws.String(queueRef),
		MaxNumberOfMessages: 10,
		WaitTimeSeconds:     secs,
	})
	if err != nil {
		if isQueueMissing(err) {
			return nil, domain.ErrQueueMissing
		}
		return nil, classify(err)
	}
	var keys []string
	var entries []sqstypes.DeleteMessageBatchRequestEntry
	for i, m := range out.Messages {
		// 読めない本文の知らせも、何度も届かないように消します。
		if ks, err := parseS3Event(aws.ToString(m.Body)); err == nil {
			keys = append(keys, ks...)
		}
		entries = append(entries, sqstypes.DeleteMessageBatchRequestEntry{Id: aws.String(fmt.Sprint(i)), ReceiptHandle: m.ReceiptHandle})
	}
	if len(entries) > 0 {
		if _, err := n.SQS.DeleteMessageBatch(ctx, &sqs.DeleteMessageBatchInput{QueueUrl: aws.String(queueRef), Entries: entries}); err != nil {
			if isQueueMissing(err) {
				return nil, domain.ErrQueueMissing
			}
			// 消せなかった知らせはまた届きますが、写しは同じ名前を何度読んでも同じ結果になるので、読んだ名前は返します。
			return keys, nil
		}
	}
	return keys, nil
}

// QueueExists は、キューがあるかを返します。
func (n *AWSNotices) QueueExists(queueRef string) (bool, error) {
	ctx, cancel := n.callCtx()
	defer cancel()
	_, err := n.queueArn(ctx, queueRef)
	if errors.Is(err, domain.ErrQueueMissing) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// identity は、認証情報の AWS アカウントです。同じ部品では変わらないので、1 度確かめたら覚えます。
type identity struct {
	mu      sync.Mutex
	account string
}

// accountTimeout は、AWS アカウントを確かめるのを待つ長さです。確かめられなくても同期は続くので、短くします。
// 動き出した常駐が初めの受け取りを待つ 3 秒より短くし、違うアカウントなら保管庫に触れる前に分かるようにします。
const accountTimeout = 2 * time.Second

// SameAccount は、使っている認証情報が、キューのある AWS アカウントのものかを返します。
func (n *AWSNotices) SameAccount(queueRef string) (bool, error) {
	want, err := queueAccount(queueRef)
	if err != nil {
		return false, err
	}
	n.who.mu.Lock()
	defer n.who.mu.Unlock()
	if n.who.account == "" {
		ctx, cancel := callCtx(n.ctx, accountTimeout)
		defer cancel()
		out, err := n.STS.GetCallerIdentity(ctx, &sts.GetCallerIdentityInput{})
		if err != nil {
			return false, classify(err)
		}
		n.who.account = aws.ToString(out.Account)
	}
	return n.who.account == want, nil
}

// queueAccount は、キューの URL（https://<入口>/<アカウント>/<名前>）から、アカウントを取り出します。
func queueAccount(queueURL string) (string, error) {
	u, err := url.Parse(queueURL)
	if err == nil {
		if p := strings.Split(strings.Trim(u.Path, "/"), "/"); len(p) == 2 && p[0] != "" {
			return p[0], nil
		}
	}
	return "", fmt.Errorf("キューの URL から AWS アカウントを読めません: %s", queueURL)
}

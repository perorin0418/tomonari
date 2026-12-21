package infrastructure_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/aws-sdk-go-v2/service/sns"

	"github.com/perorin0418/tomonari/internal/replication/domain"
	rinfra "github.com/perorin0418/tomonari/internal/replication/infrastructure"
)

// この中の試験は、本物の AWS を使います。環境変数 TOMONARI_IT_BUCKET と TOMONARI_IT_REGION が無ければ飛ばします。
// 資格情報は既定の探し方（環境変数・プロファイル）で読みます。試験用のバケットを使ってください。

func awsIT(t *testing.T) (*rinfra.S3Vault, *rinfra.AWSNotices, string) {
	t.Helper()
	bucket, region := os.Getenv("TOMONARI_IT_BUCKET"), os.Getenv("TOMONARI_IT_REGION")
	if bucket == "" || region == "" {
		t.Skip("TOMONARI_IT_BUCKET と TOMONARI_IT_REGION が無いので、AWS の試験を飛ばします")
	}
	v, n, err := rinfra.NewAWS(context.Background(), bucket, region)
	if err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 6)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return v, n, "it-" + hex.EncodeToString(b)
}

// TestAWSOfflineIsErrOffline は、つながらない宛先へ呼んだとき ErrOffline になることを確かめます（AWS は使いません）。
func TestAWSOfflineIsErrOffline(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("AWS_ENDPOINT_URL", "http://127.0.0.1:1")
	t.Setenv("AWS_ACCESS_KEY_ID", "dummy")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "dummy")
	t.Setenv("AWS_SESSION_TOKEN", "")
	t.Setenv("AWS_PROFILE", "")
	t.Setenv("AWS_CONFIG_FILE", dir+"/config")
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", dir+"/credentials")
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	t.Setenv("AWS_MAX_ATTEMPTS", "1")
	v, n, err := rinfra.NewAWS(context.Background(), "tomonari-offline-test", "us-east-1")
	if err != nil {
		t.Fatal(err)
	}
	_, err = v.Put("f/x", []byte("x"), domain.PutOptions{IfNoneMatch: true})
	t.Logf("実際: Put → %v", err)
	if !errors.Is(err, domain.ErrOffline) {
		t.Fatalf("つながらないときは ErrOffline のはずです")
	}
	_, err = v.Get("f/x")
	t.Logf("実際: Get → %v", err)
	if !errors.Is(err, domain.ErrOffline) {
		t.Fatalf("つながらないときは ErrOffline のはずです")
	}
	_, err = n.Receive("http://127.0.0.1:1/000000000000/q", time.Second)
	t.Logf("実際: Receive → %v", err)
	if !errors.Is(err, domain.ErrOffline) {
		t.Fatalf("つながらないときは ErrOffline のはずです")
	}
}

func cleanupPrefix(t *testing.T, v *rinfra.S3Vault, prefix string) {
	t.Helper()
	keys, err := v.List(prefix)
	if err != nil {
		t.Logf("後片付け：一覧を取れません: %v", err)
		return
	}
	for _, k := range keys {
		if err := v.Delete(k); err != nil {
			t.Logf("後片付け：%s を消せません: %v", k, err)
		}
	}
}

func TestAWSVaultConditionalPut(t *testing.T) {
	v, _, id := awsIT(t)
	prefix := id + "/"
	t.Cleanup(func() { cleanupPrefix(t, v, prefix) })
	key := prefix + "a"

	ver1, err := v.Put(key, []byte("one"), domain.PutOptions{IfNoneMatch: true, Tags: map[string]string{"tomonari-expire": "it"}})
	t.Logf("実際: 1 回目の IfNoneMatch → 版 %q, err %v", ver1, err)
	if err != nil || ver1 == "" || strings.Contains(ver1, `"`) {
		t.Fatalf("1 回目の IfNoneMatch で書けるはずです")
	}
	_, err = v.Put(key, []byte("two"), domain.PutOptions{IfNoneMatch: true})
	t.Logf("実際: 2 回目の IfNoneMatch → err %v", err)
	if !errors.Is(err, domain.ErrPrecondition) {
		t.Fatalf("2 回目の IfNoneMatch は ErrPrecondition のはずです")
	}
	ver2, err := v.Put(key, []byte("three"), domain.PutOptions{IfMatch: ver1})
	t.Logf("実際: 今の版で IfMatch → 版 %q, err %v", ver2, err)
	if err != nil || ver2 == ver1 {
		t.Fatalf("今の版の IfMatch で書けるはずです")
	}
	_, err = v.Put(key, []byte("four"), domain.PutOptions{IfMatch: ver1})
	t.Logf("実際: 古い版で IfMatch → err %v", err)
	if !errors.Is(err, domain.ErrPrecondition) {
		t.Fatalf("古い版の IfMatch は ErrPrecondition のはずです")
	}
	_, err = v.Put(prefix+"missing", []byte("x"), domain.PutOptions{IfMatch: ver1})
	t.Logf("実際: 無い中身に IfMatch → err %v", err)
	if !errors.Is(err, domain.ErrPrecondition) {
		t.Fatalf("無い中身への IfMatch は ErrPrecondition のはずです")
	}
}

func TestAWSVaultGetDeleteList(t *testing.T) {
	v, _, id := awsIT(t)
	prefix := id + "/"
	t.Cleanup(func() { cleanupPrefix(t, v, prefix) })

	for _, k := range []string{"b", "a", "c/d"} {
		if _, err := v.Put(prefix+k, []byte("data-"+k), domain.PutOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	keys, err := v.List(prefix)
	t.Logf("実際: 一覧 %v, err %v", keys, err)
	want := []string{prefix + "a", prefix + "b", prefix + "c/d"}
	if err != nil || strings.Join(keys, ",") != strings.Join(want, ",") {
		t.Fatalf("一覧は %v のはずです", want)
	}
	o, err := v.Get(prefix + "a")
	t.Logf("実際: Get → key %q 版 %q 中身 %q, err %v", o.Key, o.Version, o.Data, err)
	if err != nil || string(o.Data) != "data-a" || o.Version == "" || strings.Contains(o.Version, `"`) {
		t.Fatalf("Get で中身と版が返るはずです")
	}
	if err := v.Delete(prefix + "a"); err != nil {
		t.Fatal(err)
	}
	_, err = v.Get(prefix + "a")
	t.Logf("実際: 消した後の Get → err %v", err)
	if !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("消した後は ErrNotFound のはずです")
	}
	err = v.Delete(prefix + "a")
	t.Logf("実際: 無い中身の Delete → err %v", err)
	if err != nil {
		t.Fatalf("無い中身を消してもエラーにしないはずです")
	}
}

func TestAWSVaultEnsureExpiryRules(t *testing.T) {
	v, _, _ := awsIT(t)
	rules := map[string]int{"it-backup": 30, "it-mark": 31}
	for i := 0; i < 2; i++ {
		if err := v.EnsureExpiryRules(rules); err != nil {
			t.Fatal(err)
		}
	}
	out, err := v.Client.GetBucketLifecycleConfiguration(context.Background(), &s3.GetBucketLifecycleConfigurationInput{Bucket: aws.String(v.Bucket)})
	if err != nil {
		t.Fatal(err)
	}
	count := map[string]int{}
	for _, r := range out.Rules {
		id := aws.ToString(r.ID)
		count[id]++
		if strings.HasPrefix(id, "tomonari-") && r.Expiration != nil {
			t.Logf("実際: 設定 %s 日数 %d", id, aws.ToInt32(r.Expiration.Days))
		}
	}
	for tv := range rules {
		if count["tomonari-"+tv] != 1 {
			t.Fatalf("tomonari-%s はちょうど 1 つのはずです（実際: %d）", tv, count["tomonari-"+tv])
		}
	}
}

func topicCount(t *testing.T, n *rinfra.AWSNotices, arn string) int {
	t.Helper()
	p := sns.NewListTopicsPaginator(n.SNS, &sns.ListTopicsInput{})
	c := 0
	for p.HasMorePages() {
		page, err := p.NextPage(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		for _, tp := range page.Topics {
			if aws.ToString(tp.TopicArn) == arn {
				c++
			}
		}
	}
	return c
}

func TestAWSNoticesEnsureKeepsOthers(t *testing.T) {
	_, n, id := awsIT(t)
	ctx := context.Background()
	if err := n.EnsureTopicAndBucketNotification(); err != nil {
		t.Fatal(err)
	}
	arn, err := n.TopicARN()
	if err != nil {
		t.Fatal(err)
	}
	// ほかの知らせの設定を置き、tomonari の設定を外しておく（前からあったほかの設定を表す）
	foreignID := "it-foreign-" + id
	cur, err := n.S3.GetBucketNotificationConfiguration(ctx, &s3.GetBucketNotificationConfigurationInput{Bucket: aws.String(n.Bucket)})
	if err != nil {
		t.Fatal(err)
	}
	var tcs []s3types.TopicConfiguration
	for _, tc := range cur.TopicConfigurations {
		if !strings.HasPrefix(aws.ToString(tc.Id), rinfra.NotificationName) {
			tcs = append(tcs, tc)
		}
	}
	tcs = append(tcs, s3types.TopicConfiguration{
		Id: aws.String(foreignID), TopicArn: aws.String(arn), Events: []s3types.Event{"s3:ObjectCreated:*"},
		Filter: &s3types.NotificationConfigurationFilter{Key: &s3types.S3KeyFilter{FilterRules: []s3types.FilterRule{
			{Name: s3types.FilterRuleNamePrefix, Value: aws.String(id + "/")},
		}}},
	})
	put := func(tcs []s3types.TopicConfiguration) {
		_, err := n.S3.PutBucketNotificationConfiguration(ctx, &s3.PutBucketNotificationConfigurationInput{
			Bucket: aws.String(n.Bucket),
			NotificationConfiguration: &s3types.NotificationConfiguration{
				EventBridgeConfiguration: cur.EventBridgeConfiguration, LambdaFunctionConfigurations: cur.LambdaFunctionConfigurations,
				QueueConfigurations: cur.QueueConfigurations, TopicConfigurations: tcs,
			},
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	put(tcs)
	t.Cleanup(func() {
		now, err := n.S3.GetBucketNotificationConfiguration(ctx, &s3.GetBucketNotificationConfigurationInput{Bucket: aws.String(n.Bucket)})
		if err != nil {
			t.Logf("後片付け：%v", err)
			return
		}
		var rest []s3types.TopicConfiguration
		for _, tc := range now.TopicConfigurations {
			if aws.ToString(tc.Id) != foreignID {
				rest = append(rest, tc)
			}
		}
		cur = now
		put(rest)
	})

	for i := 0; i < 2; i++ {
		if err := n.EnsureTopicAndBucketNotification(); err != nil {
			t.Fatal(err)
		}
	}
	got, err := n.S3.GetBucketNotificationConfiguration(ctx, &s3.GetBucketNotificationConfigurationInput{Bucket: aws.String(n.Bucket)})
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]int{}
	for _, tc := range got.TopicConfigurations {
		ids[aws.ToString(tc.Id)]++
	}
	t.Logf("実際: トピックの知らせの設定 %v", ids)
	if ids[foreignID] != 1 || ids[rinfra.NotificationName+"-f"] != 1 || ids[rinfra.NotificationName+"-e"] != 1 {
		t.Fatalf("ほかの設定が残り、tomonari の設定が 1 つずつのはずです")
	}
	c := topicCount(t, n, arn)
	t.Logf("実際: トピック %s の数 %d", arn, c)
	if c != 1 {
		t.Fatalf("トピックは 1 つのはずです")
	}
}

func TestAWSNoticesQueueReceive(t *testing.T) {
	v, n, id := awsIT(t)
	if err := n.EnsureTopicAndBucketNotification(); err != nil {
		t.Fatal(err)
	}
	q, err := n.CreateQueue("tomonari-" + id)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = n.DeleteQueue(q) })
	sub, err := n.Subscribe(q)
	t.Logf("実際: キュー %s 購読 %s", q, sub)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = n.Unsubscribe(sub) })
	ok, err := n.QueueExists(q)
	if err != nil || !ok {
		t.Fatalf("作ったキューはあるはずです（%v, %v）", ok, err)
	}

	// 知らせは f/ と e/ の下だけなので、f/ の下に試験の名前で置く
	prefix := "f/" + id + "/"
	t.Cleanup(func() { cleanupPrefix(t, v, prefix) })
	key := prefix + "a b"
	if _, err := v.Put(key, []byte("x"), domain.PutOptions{}); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	found := false
	for !found && time.Since(start) < 60*time.Second {
		keys, err := n.Receive(q, 20*time.Second)
		t.Logf("実際: Receive → %v, err %v（%s 経過）", keys, err, time.Since(start).Round(time.Second))
		if err != nil {
			t.Fatal(err)
		}
		for _, k := range keys {
			if k == key {
				found = true
			}
		}
	}
	if !found {
		t.Fatalf("60 秒以内に %q の知らせが届くはずです", key)
	}

	if err := n.Unsubscribe(sub); err != nil {
		t.Fatal(err)
	}
	if err := n.DeleteQueue(q); err != nil {
		t.Fatal(err)
	}
	// キューを消したことが見えるまで、少しかかることがあります
	var rerr error
	for start := time.Now(); time.Since(start) < 90*time.Second; {
		_, rerr = n.Receive(q, 0)
		if errors.Is(rerr, domain.ErrQueueMissing) {
			break
		}
		time.Sleep(5 * time.Second)
	}
	t.Logf("実際: 消した後の Receive → err %v", rerr)
	if !errors.Is(rerr, domain.ErrQueueMissing) {
		t.Fatalf("消したキューは ErrQueueMissing のはずです")
	}
	if err := n.DeleteQueue(q); err != nil {
		t.Fatalf("無いキューを消してもエラーにしないはずです: %v", err)
	}
	ok, err = n.QueueExists(q)
	t.Logf("実際: 消した後の QueueExists → %v, err %v", ok, err)
	if err != nil || ok {
		t.Fatalf("消したキューは無いはずです")
	}
}

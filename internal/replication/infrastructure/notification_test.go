package infrastructure

import (
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
)

// 今の知らせの設定（ほかの用途のもの・前の版の tomonari のもの）を消さずに、印の場所 u/・負けた知らせの場所 n/・フォルダーの項目の場所 m/ x/ i/ の分だけを足す（POL-0144）。
func TestAddNotificationsKeepsExisting(t *testing.T) {
	cur := &s3.GetBucketNotificationConfigurationOutput{
		EventBridgeConfiguration: &s3types.EventBridgeConfiguration{},
		QueueConfigurations:      []s3types.QueueConfiguration{{Id: aws.String("other-queue")}},
		TopicConfigurations:      []s3types.TopicConfiguration{{Id: aws.String("other")}, {Id: aws.String(notificationIDFiles)}, {Id: aws.String(notificationIDEntries)}},
	}
	conf, changed := addNotifications(cur, "arn:topic")
	var ids []string
	for _, c := range conf.TopicConfigurations {
		ids = append(ids, aws.ToString(c.Id))
	}
	prefix := ""
	for _, c := range conf.TopicConfigurations[3:] {
		prefix += aws.ToString(c.Filter.Key.FilterRules[0].Value) + " "
	}
	t.Logf("実際: 足した=%v、トピックの設定=%v、足した場所=%s", changed, ids, prefix)
	if !changed || len(ids) != 8 || ids[0] != "other" || prefix != "u/ n/ m/ x/ i/ " || len(conf.QueueConfigurations) != 1 || conf.EventBridgeConfiguration == nil {
		t.Fatal("今の設定が残っていないか、u/・n/・m/・x/・i/ が足されていません")
	}
	cur.TopicConfigurations = conf.TopicConfigurations
	if _, again := addNotifications(cur, "arn:topic"); again {
		t.Fatal("もうあるのに、また足しました")
	}
}

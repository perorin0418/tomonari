---
format: sdh/detail@1
derives_from:
  - { id: FEAT-0001-ITEM-LIST, blob: 709002be374b239a0aaeada1631af7f052374859 }
  - { id: FEAT-0002-PROPAGATE, blob: 5e30e1385457635a5d99e95a9295d4e7e958ccca }
  - { id: FEAT-0003-CONFLICT, blob: 34550aa27fe3b4fa52056a4b8d2be8d2ebaf44ac }
  - { id: FEAT-0004-RESTORE, blob: ed5ad72d5c657343a5fcf1fdb3b5cde0b5fecc95 }
  - { id: FEAT-0005-VAULT-KEY, blob: b5890a056f6540106358ca92617df12475bec331 }
  - { id: FEAT-0006-DEVICE, blob: eaca3bbd5588f136071dfefa78c9ccef118cf136 }
---
# 機能仕様の詳細

## AI が決めたこと

- 受入基準の検査のしかた
  - 日数（30 日・31 日・32 日など）がかかる受入基準は、常駐の時計を差し替えて進めて検査する。S3 の期限切れ（ライフサイクル）は、設定とタグの値を検査し、実際に日数を待たない。
  - 「1 分以内」「5 秒以内」は、1 台の試験の場で同じ時計を使って計る（QLT-0001・QLT-0002）。2 台の PC は、1 台の上で別の PC として設定した 2 つの常駐で表す。
  - S3・SNS・SQS を相手にする受入基準は、差し替えた保管庫と知らせの部品で手元のテストとして検査し、加えて実際の AWS を相手にした結合テストでも検査する（視野外の AWS の振る舞いを確かめるため）。
  - デスクトップ通知は、通知の部品を差し替えて、頼まれた回数と中身を検査する（画面に出ることは視野外で、手で確かめる）。
  - systemd のユーザーサービスと Windows のログイン時のタスクは、登録の部品を差し替えて、作られる設定の中身を検査する。
- 端末のコマンド（作り込みの目安）
  - コマンド名は tomonari。主なサブコマンドは setup（最初の設定）・join・leave・item add / remove / set-location / unset-location / list・status・conflicts（ぶつかりの一覧と差分）・resolve（選ぶ）・restore（戻す）・daemon（常駐）。
  - 誤りは、何が誤りで、どう直せばよいかを 1〜2 行で示し、終了コードを 0 以外にする。
  - 差分は、行ごとの unified 形式で示し、置き場所ごとの版に PC の名前と時刻を添える。
- 期限切れのタグの日数：消してから保管庫へ送るまでの経過を e 日（小数）とすると、タグは expire-in-N、N = ceil(30 − e)（1 を下限）とする。S3 は置いてから N 日たった後の午前 0 時（UTC）以降に消すので、消してから 30 日以上残る（QLT-0003）。S3 の削除は遅れることがあるので、32 日以内に消すのは常駐の仕事とし（AC-0004-03）、S3 の期限切れは常駐が全部止まっているときの予備とする。
- 差分：UTF-8 として読めない版は、行ごとの差分の代わりに、大きさと SHA-256 を示す。
- バケットの知らせの設定：今の設定を読み、tomonari の分だけを足して書き戻す（ほかの設定は残す）。
- 要る AWS の権限（利用者に示す）：S3 の GetObject・PutObject・DeleteObject・ListBucket・GetBucketNotification・PutBucketNotification・PutBucketLifecycleConfiguration・PutObjectTagging、SNS の CreateTopic・Subscribe・Unsubscribe・SetTopicAttributes、SQS の CreateQueue・DeleteQueue・ReceiveMessage・DeleteMessage・SetQueueAttributes・GetQueueAttributes。
- 項目の記載のファイル名：Windows の大文字と小文字を区別しないファイルシステムでも名前がぶつからないよう、記載のファイル名は項目の名前を可逆に置き換えた名前にする（大文字を「^ と小文字」に置き換える。例：Claude-md → ^claude-md）。syncset の INV-0001〜0003 と REQ-0001-09 の「ファイル名」は、この置き換えを戻した名前で読む（戻した名前が INV-0001 に合うか、記載の中の名前と一致するかで確かめる）。戻せない名前（^ の後が英小文字でない、^ で終わる、置き換えていない大文字が入っている）は「名前の決まりに合わない」として扱う。Windows の予約名（con・nul・aux・prn・com1〜9・lpt1〜9）と、末尾が . の名前は、置き換えた名前の前に「_」を付けて避ける（_ は戻すときに外す）。名前は最大 100 文字なので、置き換えた名前は最大 201 文字で、Windows のファイル名の上限（255 文字）に収まる。記載は tomonari の短い置き場所（例：%LOCALAPPDATA%\tomonari\entries）に置き、パス全体の長さの上限に収まるようにする。


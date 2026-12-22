---
format: sdh/detail@1
derives_from:
  - { id: Tray, blob: d3072fb4a6ab7d7e18bd30ab5d09a08a79d8f805 }
  - { id: POL-0301-ICON-PRIORITY, blob: d3072fb4a6ab7d7e18bd30ab5d09a08a79d8f805 }
---
# デスクトップの操作（desktop）の戦術設計の詳細

## AI が決めたこと

- 集約はトレイ（Tray）1 つにした。画面の窓は、トレイから開く 1 つの窓で、窓を閉じてもトレイは動き続けるので、窓は集約にせず、トレイの操作として扱う。状態は starting（起動して確かめている）・running（動いている）・exited（終わった）の 3 つで、exited で終わる。
- desktop の domain には、トレイの様子を決める規則（POL-0301）と、上流から受け取る値（SyncHealth・Passphrase・ItemName・AppVersion）だけを置く。上流と同じ規約の値オブジェクトで、関係（REL-0003・REL-0005・REL-0007）が運ぶ値。上流の application 層の口から受け取り、desktop の値オブジェクトに写す（上流の domain・infrastructure の型を直接使わないことは、LAW-0022〜0025・0036・0037 で守る）。
- 画面からの操作は、desktop の application 層に「画面の操作の口」としてまとめる（保管庫の設定、同期の一覧の編集、join、置き場所の選び待ちを選ぶ、PC の一覧・やめる・やめさせる、消す前の版・上書きされた版を戻す、ログの置き場所）。この口は、上流の application 層の口を呼んで、結果と誤りの文をそのまま返す（INV-0301）。窓の HTML・JS は、この口を呼んで表示するだけにする（spec/detail/field.md）。
- 合言葉の入力欄は、HTML の password の入力にし、自動入力と入力の記憶を切る（autocomplete="off"）。WebView2 は HTML の指定を無視することがあるので、WebView2 の設定でも、合言葉の保存と一般の自動入力を切る（設定の名前は実装のときに資料で確かめる）。INV-0302・INV-0306 は画面の作りの決まりなので、確かめは presentation 層の手での確かめと、application 層のテスト（ログと状態のファイルに合言葉が無いこと）で行う。
- トレイの部品は、Windows のトレイのアイコンとメニューを扱う外の部品（Go の systray の部品）を infrastructure 層の _windows.go で包む。窓は WebView2 の外の部品を同じく infrastructure 層の _windows.go で包む。どちらも外の部品の包みなので infrastructure に置き、presentation 層には、窓に出す HTML・JS・CSS と、それを返す部品だけを置く。どちらも OS の振る舞いで視野外なので、手で確かめる（spec/field.yaml）。
- 停止の理由と版の表示（INV-0308）：アイコンは replication の同期の様子だけで決める。メニューの停止の文は、replication から受け取った理由の文のまま出し、update の様子を読む口に失敗や待ちの理由があれば 1 行足す（待てば済む停止と、失敗した停止を見分けるため。AC-0010-11）。状態の画面には、その口の中身をすべて出す。
- アイコンの印（TrayIcon）は、POL-0301 の順で 1 つを選ぶ。アイコンの絵と色は機能仕様で決める。
- 起動の順番：入口（cmd/tomonari）が常駐のロックを取り、desktop がアイコンを出し、設定・鍵・参加がそろっていれば同期と自動アップデートを始める。端末の窓を手放すか（自分だけの窓か）、引数が無いときにトレイとして始めるかの判断は、入口に書かず、desktop の application 層の関数にしてテストで確かめる（窓の持ち主の数え方だけを Windows の部品にする）。
- desktop が上流の presentation 層（端末のコマンド）を使わないことは、法則にしない。presentation 層は入口で、desktop が呼ぶ理由が無く、呼べば端末の文字の出力を画面に持ち込むだけなので、AI レビュアーが検証の工程で見る。
- 状態の画面に出す求める版（RequiredVersion）・進み具合・失敗の理由は、update の application 層の口から受け取る表示の文で、desktop の domain の型にしない。型として受け取るのは AppVersion だけで、desktop は版を比べない（INV-0308）。
- 端末の status の文も、desktop の Describe が作り、入口（cmd/tomonari）が端末に出す（画面と端末で言い方が分かれないため）。
- 自動アップデートのために止めているときの印の文は「同期を止めています」にする（待てば済むのか、直しが要るのかは、下の理由の行で示す）。
- 状態の画面は、設定や置き場所のファイルを読めなくても開き、読めなかった理由を並べて示す。
- 記載の誤りのうち画面から直せるものには「正しい記載に直す」を出し、直せないもの（ファイル名の誤りなど）には直し方だけを示す。
- 画面の差分は 2,000 行までを出す。
- 設定の画面の「別の PC を加えるには」に、ほかの PC で入れる値と手順を出す（合言葉は出さない）。

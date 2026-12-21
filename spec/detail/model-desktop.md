---
format: sdh/detail@1
derives_from:
  - { id: Tray, blob: db30d3bc2b11c5eeadfa0a92fc46b95866787d9d }
  - { id: POL-0301-ICON-PRIORITY, blob: db30d3bc2b11c5eeadfa0a92fc46b95866787d9d }
---
# デスクトップの操作（desktop）の戦術設計の詳細

## AI が決めたこと

- 集約はトレイ（Tray）1 つにした。画面の窓は、トレイから開く 1 つの窓で、窓を閉じてもトレイは動き続けるので、窓は集約にせず、トレイの操作として扱う。状態は starting（起動して確かめている）・running（動いている）・exited（終わった）の 3 つで、exited で終わる。
- desktop の domain には、トレイの様子を決める規則（POL-0301）と、上流から受け取る値（SyncHealth・Passphrase・ItemName）だけを置く。上流と同じ規約の値オブジェクトで、関係（REL-0003・REL-0005）が運ぶ値。上流の application 層の口から受け取り、desktop の値オブジェクトに写す（上流の domain・infrastructure の型を直接使わないことは、LAW-0022〜0025 で守る）。
- 画面からの操作は、desktop の application 層に「画面の操作の口」としてまとめる（同期の一覧の編集、join、置き場所の選び待ちを選ぶ、PC の一覧・やめる・やめさせる、消す前の版・上書きされた版を戻す、ログの置き場所）。この口は、上流の application 層の口を呼んで、結果と誤りの文をそのまま返す（INV-0301）。窓の HTML・JS は、この口を呼んで表示するだけにする（spec/detail/field.md）。
- 合言葉の入力欄は、HTML の password の入力にし、自動入力と入力の記憶を切る（autocomplete="off"）。WebView2 は HTML の指定を無視することがあるので、WebView2 の設定でも、合言葉の保存と一般の自動入力を切る（設定の名前は実装のときに資料で確かめる）。INV-0302・INV-0306 は画面の作りの決まりなので、確かめは presentation 層の手での確かめと、application 層のテスト（ログと状態のファイルに合言葉が無いこと）で行う。
- トレイの部品は、Windows のトレイのアイコンとメニューを扱う外の部品（Go の systray の部品）を presentation 層の _windows.go で包む。窓は WebView2 の外の部品を同じく presentation 層の _windows.go で包む。どちらも OS の振る舞いで視野外なので、手で確かめる（spec/field.yaml）。
- アイコンの印（TrayIcon）は、POL-0301 の順で 1 つを選ぶ。アイコンの絵と色は機能仕様で決める。
- 起動の順番は replication の「トレイとして始める」口が持ち（spec/detail/model-replication.md）、desktop は返った結果を画面とトレイの状態に写す（INV-0303）。
- desktop が上流の presentation 層（端末のコマンド）を使わないことは、法則にしない。presentation 層は入口で、desktop が呼ぶ理由が無く、呼べば端末の文字の出力を画面に持ち込むだけなので、AI レビュアーが検証の工程で見る。

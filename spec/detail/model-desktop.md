---
format: sdh/detail@1
derives_from:
  - { id: Tray, blob: 8404f3876fad47ec9a8953ed80999ac7b6590cda }
  - { id: POL-0301-ICON-PRIORITY, blob: 8404f3876fad47ec9a8953ed80999ac7b6590cda }
---
# デスクトップの操作（desktop）の戦術設計の詳細

## AI が決めたこと

- 集約はトレイ（Tray）1 つにした。画面の窓は、トレイから開く 1 つの窓で、窓を閉じてもトレイは動き続けるので、窓は集約にせず、トレイの操作として扱う。状態は starting（起動して確かめている）・running（動いている）・exited（終わった）の 3 つで、exited で終わる。
- desktop の domain には、トレイの様子を決める規則（POL-0301）と、上流から受け取る値（SyncHealth・Passphrase・ItemName と、ぶつかりの値 ConflictId・Conflict・FileVersion・Resolution）だけを置く。どれも上流と同じ規約の値オブジェクトで、関係（REL-0004・REL-0005）が運ぶ値。上流の application 層の口から受け取り、desktop の値オブジェクトに写す（上流の domain・infrastructure の型を直接使わないことは、LAW-0022〜0027 で守る）。
- 画面からの操作は、desktop の application 層に「画面の操作の口」としてまとめる（同期の一覧の編集、ぶつかり、join、PC の一覧・やめる・やめさせる、戻す、一時停止・再開、ログの置き場所、残った WSL の印を消す）。この口は、上流の application 層の口を呼んで、結果と誤りの文をそのまま返す（INV-0301）。窓の HTML・JS は、この口を呼んで表示するだけにする（spec/detail/field.md）。
- 合言葉の入力欄は、HTML の password の入力にし、自動入力と入力の記憶を切る（autocomplete="off"）。WebView2 は HTML の指定を無視することがあるので、WebView2 の設定でも、合言葉の保存と一般の自動入力を切る（設定の名前は実装のときに資料で確かめる）。合言葉は application 層の口に渡したら、Go の側でも保たない（INV-0302）。INV-0302・INV-0306 は画面の作りの決まりなので、確かめは presentation 層の手での確かめと、application 層のテスト（ログと状態のファイルに合言葉が無いこと）で行う。
- トレイの部品は、Windows のトレイのアイコンとメニューを扱う外の部品（Go の systray の部品）を presentation 層の _windows.go で包む。窓は WebView2 の外の部品を同じく presentation 層の _windows.go で包む。どちらも OS の振る舞いで視野外なので、手で確かめる（spec/field.yaml）。
- アイコンの印（TrayIcon）は、POL-0301 の順で 1 つ（ぶつかりと一時停止は重ねて 2 つ）を選ぶ。アイコンの絵と色は機能仕様で決める。
- 起動の順番は replication の「トレイとして始める」口が持ち（spec/detail/model-replication.md）、desktop は返った結果を画面とトレイの状態に写す（INV-0303）。ほかの常駐がトレイか daemon かで、知らせの文を分ける。
- アイコンの優先順（POL-0301）は、人から聞いた「直しにくい順」。wsl-joined はアイコンにせず、知らせて終わる（INV-0304）。
- desktop が replication のぶつかりの公開の口（REL-0002）を直接呼ばないことは、法則では書けないので、検証の工程で AI レビュアーが見る。

---
format: sdh/detail@1
derives_from:
  - { id: Tray, blob: e32dfa50094cfb6e73e61059fffcbdc456aed640 }
  - { id: POL-0301-ICON-PRIORITY, blob: e32dfa50094cfb6e73e61059fffcbdc456aed640 }
---
# デスクトップの操作（desktop）の戦術設計の詳細

## AI が決めたこと

- 集約はトレイ（Tray）1 つにした。画面の窓は、トレイから開く 1 つの窓で、窓を閉じてもトレイは動き続けるので、窓は集約にせず、トレイの操作として扱う。状態は starting（起動して確かめている）・running（動いている）・exited（終わった）の 3 つで、exited で終わる。
- desktop の domain には、トレイの様子を決める規則（POL-0301）と、同期の様子を受け取る値（SyncHealth）だけを置く。同期の様子は replication の application 層の口から受け取り、desktop の SyncHealth に写す。replication の domain の型を直接使わないため、関係（REL-0005）が運ぶ値に replication の型を足さなくてよい。
- 画面からの操作は、desktop の application 層に「画面の操作の口」としてまとめる（同期の一覧の編集、ぶつかり、join、PC の一覧・やめる・やめさせる、戻す、一時停止・再開、ログの置き場所、残った WSL の印を消す）。この口は、上流の application 層の口を呼んで、結果と誤りの文をそのまま返す（INV-0301）。窓の HTML・JS は、この口を呼んで表示するだけにする（spec/detail/field.md）。
- 合言葉の入力欄は、HTML の password の入力にし、自動入力と入力の記憶を切る（autocomplete="off"）。合言葉は application 層の口に渡したら、Go の側でも保たない（INV-0302）。
- トレイの部品は、Windows のトレイのアイコンとメニューを扱う外の部品（Go の systray の部品）を presentation 層の _windows.go で包む。窓は WebView2 の外の部品を同じく presentation 層の _windows.go で包む。どちらも OS の振る舞いで視野外なので、手で確かめる（spec/field.yaml）。
- アイコンの印（TrayIcon）は、POL-0301 の順で 1 つ（ぶつかりと一時停止は重ねて 2 つ）を選ぶ。アイコンの絵と色は機能仕様で決める。
- 起動の順番（INV-0303）と、ほかの常駐が動いているときの知らせは、spec/detail/strategy.md の「常駐を 1 つにする」のとおり。

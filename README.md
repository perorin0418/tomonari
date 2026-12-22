# tomonari

Claude Code などの設定ファイルを、同じ PC の中の置き場所どうし（WSL と Windows など）と、別の PC との間で同期するコマンドです。
PC の間は AWS の S3 を通して写します。中身と名前は、あなたの合言葉から作った鍵で暗号化してから置きます。

## 入れ方

1. [リリース](https://github.com/perorin0418/tomonari/releases)から、自分の PC 向けの実行ファイルを取ってきます。

   | OS | ファイル |
   |---|---|
   | Linux・WSL（x86-64） | `tomonari_linux_amd64` |
   | Linux（ARM64） | `tomonari_linux_arm64` |
   | Windows（x86-64） | `tomonari_windows_amd64.exe` |
   | Windows（ARM64） | `tomonari_windows_arm64.exe` |

2. `tomonari`（Windows は `tomonari.exe`）という名前で、**自分が書き込めるフォルダー**に置きます（例：`~/.local/bin`）。
   自動アップデートは同じフォルダーの中で実行ファイルを入れ替えるので、`/usr/local/bin` のような管理者だけが書ける場所では失敗します。
   Linux では `chmod +x` で実行できるようにします。
3. PC ごとに 1 回、設定して加えます。AWS の認証情報は、環境変数か AWS のプロファイルから読みます。

   ```sh
   tomonari setup --bucket <S3 のバケット> --region <リージョン>
   tomonari join
   ```

   `join` すると常駐（`tomonari daemon`）がすぐに動き、次からはログイン時に自動で動きます。
   常駐が版を確かめ終えるまでの数秒は、次の手順のコマンドが断られます。`tomonari status` に「同期している」と出てから進めてください。

4. 同期するファイルを足します。

   ```sh
   tomonari item add claude-md ~/.claude/CLAUDE.md /mnt/c/Users/me/.claude/CLAUDE.md
   ```

様子は `tomonari status`、コマンドの一覧は `tomonari help` で見られます。

## 自動アップデート

常駐は、動き出したときと 30 分ごとに、このリポジトリのリリースを見に行き、新しい版があれば自分で入れ替えて起動し直します。

- 取ってきた実行ファイルは、GitHub がリリースの実行ファイルごとに出す値（SHA-256）と合い、試しに動かして版を答えたときだけ入れ替えます。
- 古い版と新しい版が混ざって同期しないよう、1 台が新しい版になると、ほかの PC は 1 分以内に同期を止め、入れ替わってから再開します。止めている間に変えたファイルは、再開した後に届きます。
- 入れ替えに失敗した PC は、同期を止めてデスクトップ通知を出し、10 分ごとにやり直します。理由は `tomonari status` に出ます。
- 自分で作った版（タグの無い版）を常駐させると、リリースの版に入れ替わります。手元の版のまま試すときは `tomonari daemon --no-auto-update` で動かします。同期は続きますが、ほかの PC と版が混ざりうるので注意してください。

### 自動アップデートの無い版から上げるとき（各 PC で 1 回だけ）

自動アップデートを持たない版は自分で入れ替わらないので、手で入れ替えます。

1. 常駐を止めます。Linux・WSL は `systemctl --user stop tomonari`、Windows は `schtasks /End /TN tomonari` です。
2. リリースから取ってきた実行ファイルで、今の `tomonari` を置き換えます。
3. 常駐を動かします。Linux・WSL は `systemctl --user start tomonari`、Windows は `schtasks /Run /TN tomonari` です。
4. `tomonari status` で、今の版と「同期している」が出ることを確かめます。

全部の PC を入れ替えるまでは、古い版の PC も同期を続けるので、続けて入れ替えてください。

## 困ったとき

### 「新しい版への入れ替えを待っている」と断られる

`tomonari status` の「止めている理由」を見てください。

| 理由 | すること |
|---|---|
| 求める版の印（…）より古い | 入れ替わるのを待ちます |
| 取ってこられない・GitHub につながらない | ネットのつながりを確かめます |
| 置き換えられない | 実行ファイルのフォルダーに書き込めるかを確かめます |
| 起動し直せない | 自動起動の登録があるかを確かめます（`tomonari leave` と `tomonari join` は止まっている間は使えないので、Linux は `systemctl --user enable tomonari`） |
| 自分向けの実行ファイルが無い・GitHub の値と合わない・試しに動かせない・失敗した版が取り下げられた | 直した版がリリースに出るのを待ちます。出れば自分で入れ替わります |

### 新しい版にしたら、常駐が落ち続ける

前の実行ファイルを、同じフォルダーに `.old` を付けて残してあります。

1. 常駐を止めます（上の手順 1 と同じ）。
2. `tomonari` を消し、`tomonari.old` を `tomonari` に戻します（Windows は `tomonari.exe.old` を `tomonari.exe` に）。
3. 直した版が出るまで、自動アップデートを止めて動かします。付けないと、同じ版にまた入れ替わります。

   - Linux・WSL：`systemctl --user edit tomonari` で次を書き、`systemctl --user restart tomonari` を打ちます。

     ```ini
     [Service]
     ExecStart=
     ExecStart=/home/me/.local/bin/tomonari daemon --no-auto-update
     ```

   - Windows：`schtasks /Change /TN tomonari /TR "\"C:\…\tomonari.exe\" daemon --no-auto-update"` を打ち、`schtasks /Run /TN tomonari` で動かします。

4. 直した版が出たら、3 の設定を戻して、手で新しい版に入れ替えます。

## リリースの作り方

`v1.2.3` の形のタグを push すると、GitHub Actions がすべての OS と CPU 向けの実行ファイルを作り、下書きのリリースに置きます。
GitHub が出す値が、作った実行ファイルの SHA-256 とすべて合ったときだけ公開します。`v1.2.3-rc.1` のようなタグはプレリリースになり、自動アップデートの対象になりません。

出した版に問題があったときは、リリースを下書きに戻し、直した版を**より大きい番号**で出してください。

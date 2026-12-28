---
format: sdh/detail@1
derives_from:
  - { id: ItemEntry, blob: 305e781a4c2a7074b0e3edec795f35a2a0d69de8 }
  - { id: ExcludeEntry, blob: 305e781a4c2a7074b0e3edec795f35a2a0d69de8 }
  - { id: DeviceLocations, blob: 305e781a4c2a7074b0e3edec795f35a2a0d69de8 }
  - { id: POL-0008-TELL-UNSET-FIRST, blob: 305e781a4c2a7074b0e3edec795f35a2a0d69de8 }
  - { id: POL-0003-EXCLUDE-MATCH, blob: 305e781a4c2a7074b0e3edec795f35a2a0d69de8 }
  - { id: POL-0004-EXCLUDES-BEFORE-ITEM, blob: 305e781a4c2a7074b0e3edec795f35a2a0d69de8 }
  - { id: POL-0005-EXCLUDE-PER-PATTERN, blob: 305e781a4c2a7074b0e3edec795f35a2a0d69de8 }
  - { id: POL-0006-BAD-EXCLUDE-STOPS-ITEM, blob: 305e781a4c2a7074b0e3edec795f35a2a0d69de8 }
  - { id: POL-0007-EXCLUDE-PATTERN-FORM, blob: 305e781a4c2a7074b0e3edec795f35a2a0d69de8 }
  - { id: POL-0009-DELETE-COMMAND, blob: 305e781a4c2a7074b0e3edec795f35a2a0d69de8 }
---
# 同期の一覧（syncset）の戦術設計の詳細

## AI が決めたこと（STORY-0005-FOLDER-SYNC）

- 除外の記載は、コードの型（ExcludeEntry）ができたので集約にした（INV-0012）。書き方と扱いの決まりは方針（POL-0004〜POL-0007）に残すので、機能仕様から指す ID は変わらない。状態は項目の記載と同じ listed・removed・invalid で、移り方は次のとおり。

| 今の状態 | 起きたこと | 次の状態 |
|---|---|---|
| 無い | 指定を足した | listed |
| listed | 指定を外した・外した印の記載が届いた | removed |
| removed | 同じ指定を足した・外した印の無い記載が届いた | listed |
| listed・removed | 読めない記載になった | invalid |
| invalid | 同じ指定を足し直した・正しい記載が届いた | listed か removed（記載の外した印のとおり） |
| invalid | 同じ指定を外した | removed |
| invalid | どの指定のものか分からない記載を捨てた | removed（捨てたことを表す中身） |

- 項目の記載の書き方：ファイルの項目は、今までの版 1（`tomonari-entry 1`・`name`・`removed`）のまま。フォルダーの項目は版 2（`tomonari-entry 2`・`name`・`kind folder`・`removed`）。版 2 で `kind file` は書かず、読んだら誤りとする（同じ項目に 2 通りのバイト列を作らないため）。前の版の tomonari は、版 2 を「読めない書き方の版」として invalid にし、写さず、保管庫の中身も消さない（コードで確かめた：internal/syncset/domain/item.go の DecodeEntry、internal/replication/application/engine.go の handleConfig）。
- 除外の記載の書き方：`tomonari-exclude 1`・`item`・`pattern`・`removed` の 4 行。捨てたことを表す中身は `tomonari-exclude 1`・`item`・`discarded true` の 3 行で、ファイル名と指定が合うかの確かめをしない。指定は 1 行に収まる（改行と制御文字は受け付けない。POL-0007）。
- 除外の記載の置き場所：この PC の設定フォルダーの `excludes/<項目の記載のファイル名>/<指定から作った名前>`。指定から作った名前は、指定の UTF-8 のバイト列から計算した FNV-1a の 128 ビットの値を 16 進の小文字で書いたもの（標準ライブラリの hash/fnv。暗号の部品ではないので LAW-0005・LAW-0013 に触れない）。違う指定が同じ名前になることは実際には起きない。起きたときは、後から足す操作を断る。
- `excludes/` を項目の記載の `entries/` の外に置くのは、前の版の tomonari が、項目の記載のフォルダーの中の知らないものを誤りとして出さないようにするため。
- 置き場所の覚え方：置き場所ごとに種類を添える。種類の無い置き場所（前の版で保存したもの）はファイルとして読む。今の置き場所のファイル（項目の名前とパスの並びだけの JSON）に別の形の欄を足すと、前の版の tomonari に戻したときに全体を読めなくなるので、フォルダーの置き場所は別のファイルに書く。
- 含む・含まれるの比べ方：実体のパスにそろえた後、段ごとに比べる。まだ無いパスは、残っているいちばん近い親までを実体に直し、残りをそのままつなぐ。ファイルの項目の置き場所を指定するときも、すでにあるフォルダーの置き場所の中でないかを比べる。前の版からある、ファイルどうしの決まり（INV-0006）は変えない。
- 指定の後にリンクの先が変わって、置き場所が重なった場合は、指定のときの確かめでは防げない。同期の一覧が SyncItem を作るたびに INV-0010 で比べ直し、重なっている置き場所と、種類が合わない置き場所に、印を付けて渡す（比べる規則を写しに書かない。黙って抜くと、指定を外したことと区別できず、そろった版が捨てられるため）。
- 除外の判定（ExcludeMatch）は、syncset の domain の関数にし、写しの application 層が直接呼ぶ（REL-0001 の「同期の一覧の domain の口」）。1 つの項目で数千回呼ぶので、指定を先に読み解いた値を作り、それに尋ねる形にする。
- 除外を足す・外す操作の結果には、変わった指定と、引き継いだ指定（足し直したとき）を入れる。

## AI が決めたこと（STORY-0006-EXPLICIT-DELETE）

- tomonari item delete の引数（POL-0009）：名前の後の、オプションでない引数をすべてフォルダーの中のパスとして、書かれた順のまま写しの口へ渡す。--yes は名前の前に書いても後に書いてもよい。パスの形と、ファイルの項目にパスを書いたことは、同期の一覧では確かめず、写しの口が使い方の誤りとして断った文を出す（断る規則を写しの 1 か所に置くため）。

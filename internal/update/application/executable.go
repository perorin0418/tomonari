package application

// RunningExecutable は、起動したときの実行ファイルと、起動に使った場所に今あるものが同じかを答える口です。
// 常駐ではないプロセス（gui-serve）が、入れ替わった後に古い版のまま操作を受けないために使います。
type RunningExecutable interface{ Same() bool }

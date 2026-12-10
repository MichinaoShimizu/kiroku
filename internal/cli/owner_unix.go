//go:build unix

package cli

import (
	"os"
	"syscall"
)

// fileOwner は fi の持ち主の uid（わからなければ false）。
func fileOwner(fi os.FileInfo) (int, bool) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || st == nil {
		return 0, false
	}
	return int(st.Uid), true
}

// ownedByMe は、fi の持ち主がいま動いている kiroku の利用者か。持ち主がわからなければ false
// （root で動かしても、分け合うフォルダにほかの人が置いたキャッシュを読まないように）。
func ownedByMe(fi os.FileInfo) bool {
	uid, ok := fileOwner(fi)
	return ok && uid == os.Getuid()
}

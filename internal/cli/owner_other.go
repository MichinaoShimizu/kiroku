//go:build !unix

package cli

import "os"

// fileOwner は、unix でない OS（Windows など）では持ち主の uid がないので、わからない。
func fileOwner(os.FileInfo) (int, bool) { return 0, false }

// ownedByMe は、unix でない OS では確かめない（Windows では、キャッシュの場所は利用者ごとの %LocalAppData% の下）。
func ownedByMe(os.FileInfo) bool { return true }

package core

import (
	"errors"
	"io/fs"
	"os"
	"runtime"
)

// ErrNotRegular は、ふつうのファイルでない（名前つきパイプ・デバイス・フォルダなど）ので開かなかったこと。
var ErrNotRegular = errors.New("not a regular file")

// OpenRegular はふつうのファイル（シンボリックリンクの先も）だけを読むために開く。
// 名前つきパイプは開くだけで止まってしまう（書き手が来るまで open が返らない）ので、先に調べて開かない。
// 調べてから開くまでの間に置きかえられても止まらないよう、unix では O_NONBLOCK で開き、開いたものをもう一度調べる。
// ふつうのファイルでなければ、ファイル名のついた ErrNotRegular を返す（読めないファイルとして知らせる）。
func OpenRegular(path string) (*os.File, error) {
	st, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, &fs.PathError{Op: "open", Path: path, Err: ErrNotRegular}
	}
	f, err := openNoBlock(path)
	if err != nil {
		return nil, err
	}
	if st, err = f.Stat(); err != nil || !st.Mode().IsRegular() {
		f.Close()
		if err == nil {
			err = &fs.PathError{Op: "open", Path: path, Err: ErrNotRegular}
		}
		return nil, err
	}
	return f, nil
}

// ErrLink は、シンボリックリンクなので開かなかったこと（OpenRegularNoLink）。
var ErrLink = errors.New("is a symbolic link")

// OpenRegularNoLink は OpenRegular と同じだが、シンボリックリンクをたどらない（リンクそのものなら ErrLink）。
// 調べてから開くまでの間にリンクに置きかえられても、開いたものが調べたファイルと同じかを確かめるので、リンクの先は読まない。
func OpenRegularNoLink(path string) (*os.File, error) {
	lst, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if lst.Mode()&os.ModeSymlink != 0 {
		return nil, &fs.PathError{Op: "open", Path: path, Err: ErrLink}
	}
	if !lst.Mode().IsRegular() {
		return nil, &fs.PathError{Op: "open", Path: path, Err: ErrNotRegular}
	}
	f, err := openNoBlock(path)
	if err != nil {
		return nil, err
	}
	st, err := f.Stat()
	if err == nil && (!st.Mode().IsRegular() || !os.SameFile(lst, st)) {
		err = &fs.PathError{Op: "open", Path: path, Err: ErrLink}
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// OpenDirNoLink は、フォルダ dir を os.Root として開く。dir がシンボリックリンクなら ErrLink。
// 開いたものと、開いたあとの dir の Lstat が同じフォルダかを確かめるので、調べてから開くまでの間にリンクに置きかえられても
// リンクの先は開かない。返した Root の中で読み書き・権限の変更をすれば、そのあと dir が入れかえられても、確かめたフォルダにだけ働く。
// fi は開いたフォルダのもの（持ち主や権限を確かめるため）。
func OpenDirNoLink(dir string) (r *os.Root, fi os.FileInfo, err error) {
	r, err = os.OpenRoot(dir)
	if err != nil {
		return nil, nil, err
	}
	fi, err = r.Stat(".")
	if err == nil {
		var lst os.FileInfo
		lst, err = os.Lstat(dir)
		// Windows では入れかえを確かめない（シンボリックリンクを作るには権限が要る）
		if err == nil && (lst.Mode()&os.ModeSymlink != 0 || !fi.IsDir() || runtime.GOOS != "windows" && !os.SameFile(lst, fi)) {
			err = &fs.PathError{Op: "open", Path: dir, Err: ErrLink}
		}
	}
	if err != nil {
		r.Close()
		return nil, nil, err
	}
	return r, fi, nil
}

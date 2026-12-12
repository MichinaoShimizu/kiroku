package cli

import "net/http"

// テストでだけ使う小物（本体のコードからは呼ばない。deadcode が本体に残っていると報告していた）。

// read は、diskCache のファイル（d.path）を readFile で読む。
func (d *diskCache) read() (map[string]*sourceCache, map[string]map[string][]byte, error) {
	return d.readFile(d.path)
}

// wait は、裏で書いているものが終わるのを待つ。
func (d *diskCache) wait() {
	if d != nil {
		d.wg.Wait()
	}
}

// fetch は、進み具合を出さずに fetchShow で取ってくる。
func fetch(client *http.Client, url string) ([]byte, error) {
	return fetchShow(client, url, nil)
}

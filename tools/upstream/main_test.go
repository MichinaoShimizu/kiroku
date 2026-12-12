package main

import (
	"errors"
	"net/http"
	"strings"
	"testing"
)

func TestNpmVersion(t *testing.T) {
	if v, err := npmVersion([]byte(`{"name":"x","version":"2.1.299"}`)); err != nil || v != "2.1.299" {
		t.Fatalf("got %q, %v", v, err)
	}
	// ネットワークからの文字は、版の形でなければ書かない（表やリンクに紛れ込ませない）
	for _, bad := range []string{`{"version":"2.1.0 | [x](https://e.x)"}`, `{"version":"latest"}`, `{"version":""}`, `not json`} {
		if _, err := npmVersion([]byte(bad)); err == nil {
			t.Errorf("%s: want an error", bad)
		}
	}
}

func TestKiroLatest(t *testing.T) {
	page := []byte(`<a href="/changelog/ide/1-3/">x</a><a href="/changelog/cli/2-31/">a</a><a href="/changelog/cli/2-9/">b</a>` +
		`<a href="/changelog/cli/2-29#patch-2-29-1">c</a><a href="/changelog/web/other/">d</a>`)
	if v, err := kiroLatest(page, "cli"); err != nil || v != "2.31" {
		t.Errorf("cli = %q, %v", v, err)
	}
	if v, err := kiroLatest(page, "ide"); err != nil || v != "1.3" {
		t.Errorf("ide = %q, %v", v, err)
	}
	// パッチの版（2-31-1）も見る。2-31-1 は 2-31 より新しく、2-32 より古い
	if v, err := kiroLatest(append(page, `<a href="/changelog/cli/2-31-1/">e</a><a href="/changelog/ide/1-3-11/">f</a>`...), "cli"); err != nil || v != "2.31.1" {
		t.Errorf("cli patch = %q, %v", v, err)
	}
	if v, err := kiroLatest(append(page, `<a href="/changelog/ide/1-3-11/">f</a><a href="/changelog/ide/1-4/">g</a>`...), "ide"); err != nil || v != "1.4" {
		t.Errorf("ide after a patch = %q, %v", v, err)
	}
	if _, err := kiroLatest([]byte(`<html>changed</html>`), "cli"); err == nil {
		t.Error("want an error when the page has no entries")
	}
}

func TestGithubTag(t *testing.T) {
	if v, err := githubTag([]byte(`{"tag_name":"v0.14.0","name":"Kiro Crew 0.14.0","prerelease":false}`), semver); err != nil || v != "0.14.0" {
		t.Fatalf("got %q, %v", v, err)
	}
	if v, err := githubTag([]byte(`{"tag_name":"0.13.1"}`), semver); err != nil || v != "0.13.1" {
		t.Errorf("without v: got %q, %v", v, err)
	}
	// ネットワークからの文字は、版の形でなければ書かない（表やリンクに紛れ込ませない）
	for _, bad := range []string{`{"tag_name":"v0.14.0-rc.3"}`, `{"tag_name":"v1.0 | [x](https://e.x)"}`, `{"tag_name":""}`, `{}`, `not json`} {
		if _, err := githubTag([]byte(bad), semver); err == nil {
			t.Errorf("%s: want an error", bad)
		}
	}
}

// 1 つの取得が失敗しても、取れた行は新しくして書き、取れなかった行は前の控えの値を残す（失敗は failed で知らせる）。
// 前の控えにない・版の形でない値は残さず「?」にする。
func TestBuildKeepsPreviousOnFailure(t *testing.T) {
	ok := func(v string) func(*http.Client) (string, error) {
		return func(*http.Client) (string, error) { return v, nil }
	}
	fail := func(*http.Client) (string, error) { return "", errors.New("HTTP 403") }
	agents := []agent{
		{"Claude Code", "npm", ok("2.1.340")},
		{"Kiro Crew", "GitHub kirodotdev/kirocrew (latest release)", fail},
		{"Kiro IDE", "kiro.dev", fail},
	}
	ts := []tool{
		{"syft", "GitHub anchore/syft", semver, stepPin("anchore/sbom-action/download-syft@", "syft-version"), fail, []string{"ci.yml"}},
		{"Go", "go.dev/dl", semver, toolchainPin, ok("1.27.6"), []string{"missing.mod"}},
	}
	files := map[string]string{"ci.yml": ciFixture}
	read := func(p string) ([]byte, error) {
		if s, ok := files[p]; ok {
			return []byte(s), nil
		}
		return nil, errors.New("no such file")
	}
	prev := "| Agent | Latest | Source |\n|---|---|---|\n| Claude Code | 2.1.339 | npm |\n| Kiro Crew | 0.15.0 | GitHub kirodotdev/kirocrew (latest release) |\n| Kiro IDE | 1.7 \\| [x](https://e.x) | kiro.dev |\n" +
		"| Tool | Pinned | Latest | Source |\n|---|---|---|---|\n| syft | 1.54.1 | 1.57.2 | GitHub anchore/syft |\n| Go | 1.26.12 | 1.27.5 | go.dev/dl |\n"
	text, failed := build(nil, agents, ts, read, prev)
	for _, want := range []string{
		"| Claude Code | 2.1.340 | npm |",
		"| Kiro Crew | 0.15.0 | GitHub kirodotdev/kirocrew (latest release) |",
		"| Kiro IDE | ? | kiro.dev |",
		"| syft | 1.54.1 | 1.57.2 | GitHub anchore/syft |",
		"| Go | 1.26.12 | 1.27.6 | go.dev/dl |",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in\n%s", want, text)
		}
	}
	if len(failed) != 4 {
		t.Errorf("failed = %q, want Kiro Crew, Kiro IDE, syft and Go pinned", failed)
	}
	if _, failed := build(nil, agents[:1], ts[:0], read, ""); len(failed) != 0 {
		t.Errorf("failed = %q, want none", failed)
	}
}

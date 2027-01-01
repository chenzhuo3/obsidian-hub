package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestMCP01InitializeAndToolsList(t *testing.T) {
	e := newTestEnv(t, nil)
	res := e.rawMCP(e.token("admin"), "", "initialize", `{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}`, nil)
	if res.HTTPStatus != 200 {
		t.Fatalf("initialize status=%d body=%s", res.HTTPStatus, res.Body)
	}
	if res.Header.Get("Mcp-Session-Id") == "" {
		t.Fatalf("missing session header")
	}
	result := res.JSON["result"].(map[string]any)
	if result["protocolVersion"] != "2025-06-18" {
		t.Fatalf("bad protocolVersion: %v", result["protocolVersion"])
	}
	if result["capabilities"] == nil || result["serverInfo"] == nil {
		t.Fatalf("missing capabilities/serverInfo")
	}
	// notifications/initialized -> 202
	nres := e.rawMCP(e.token("admin"), res.Header.Get("Mcp-Session-Id"), "notifications/initialized", "", nil)
	if nres.HTTPStatus != 202 {
		t.Fatalf("notifications/initialized status=%d", nres.HTTPStatus)
	}
	sid := e.initSession("admin")
	list := e.rawMCP(e.token("admin"), sid, "tools/list", "", nil)
	if list.HTTPStatus != 200 {
		t.Fatalf("tools/list status=%d body=%s", list.HTTPStatus, list.Body)
	}
	tools := list.JSON["result"].(map[string]any)["tools"].([]any)
	if len(tools) != 15 {
		t.Fatalf("expected 15 tools, got %d", len(tools))
	}
	seen := map[string]bool{}
	for _, tv := range tools {
		tm := tv.(map[string]any)
		name, _ := tm["name"].(string)
		seen[name] = true
		if tm["description"] == "" {
			t.Fatalf("tool %s missing description", name)
		}
		schema, ok := tm["inputSchema"].(map[string]any)
		if !ok || schema["type"] != "object" || schema["properties"] == nil {
			t.Fatalf("tool %s missing inputSchema", name)
		}
	}
	for _, n := range []string{"obsidian_status", "obsidian_list_notes", "obsidian_read_note", "obsidian_search", "obsidian_recent", "obsidian_backlinks", "obsidian_tags", "obsidian_create_note", "obsidian_append_note", "obsidian_patch_note", "obsidian_replace_text", "obsidian_move_note", "obsidian_delete_note", "obsidian_list_conflicts", "obsidian_validate_note"} {
		if !seen[n] {
			t.Fatalf("missing tool %s", n)
		}
	}
	ping := e.rawMCP(e.token("admin"), sid, "ping", "", nil)
	if ping.HTTPStatus != 200 || ping.JSON["result"] == nil {
		t.Fatalf("ping failed: %d %s", ping.HTTPStatus, ping.Body)
	}
}

func TestMCP02NoTokenAndMCP03WrongTokenAudit(t *testing.T) {
	e := newTestEnv(t, nil)
	res := e.rawMCP("", "", "tools/list", "", nil)
	if res.HTTPStatus != 401 || res.Header.Get("WWW-Authenticate") == "" {
		t.Fatalf("expected 401 with WWW-Authenticate, got %d %q", res.HTTPStatus, res.Header.Get("WWW-Authenticate"))
	}
	if strings.Contains(string(res.Body), "obsidian_") || strings.Contains(string(res.Body), "vault") {
		t.Fatalf("401 leaked info: %s", res.Body)
	}
	hb, _ := http.Get(e.ts.URL + "/healthz")
	if hb.StatusCode != 401 {
		t.Fatalf("healthz without token status=%d", hb.StatusCode)
	}
	hb.Body.Close()
	wrong := "definitely-wrong-token-zzzzzz"
	wres := e.rawMCP(wrong, "", "tools/list", "", nil)
	if wres.HTTPStatus != 401 {
		t.Fatalf("wrong token status=%d", wres.HTTPStatus)
	}
	// expire/revoked also 401
	for _, name := range []string{"expired", "revoked"} {
		r := e.rawMCP(e.token(name), "", "initialize", `{"protocolVersion":"2025-06-18"}`, nil)
		if r.HTTPStatus != 401 {
			t.Fatalf("%s token status=%d", name, r.HTTPStatus)
		}
	}
	audit := readAuditRaw(e)
	if !strings.Contains(audit, "unauthorized") || !strings.Contains(audit, "token_prefix") {
		t.Fatalf("401 not audited: %s", audit)
	}
	if strings.Contains(audit, wrong) {
		t.Fatalf("audit leaked full wrong token")
	}
	assertNoTokenLeak(t, audit, e.token("admin"), e.token("muse"), wrong)
}

func TestMCP04ReadAndHash(t *testing.T) {
	e := newTestEnv(t, nil)
	content := "---\ntitle: Known\ntags: [t1, t2]\n---\n# 标题\n正文内容\n"
	e.writeVault("已知/笔记.md", content)
	r := e.mustCall("admin", "obsidian_read_note", map[string]any{"path": "已知/笔记.md"})
	sc := r.Structured
	if sc["content"] != content {
		t.Fatalf("content mismatch: %q", sc["content"])
	}
	if sc["sha256"] != sha256Hex([]byte(content)) {
		t.Fatalf("sha mismatch: %v", sc["sha256"])
	}
	fm := sc["frontmatter"].(map[string]any)
	if fm["title"] != "Known" {
		t.Fatalf("frontmatter title=%v", fm["title"])
	}
	hr := e.mustCall("admin", "obsidian_read_note", map[string]any{"path": "已知/笔记.md", "heading": "标题"})
	if !strings.Contains(hr.Structured["content"].(string), "正文内容") {
		t.Fatalf("heading extraction failed: %v", hr.Structured["content"])
	}
	// attachment metadata only
	e.writeVault("附件/图.png", "\x89PNGfakebinary")
	ar := e.mustCall("admin", "obsidian_read_note", map[string]any{"path": "附件/图.png"})
	if ar.Structured["attachment"] != true || ar.Structured["content"] != nil {
		t.Fatalf("attachment should return metadata only: %v", ar.Structured)
	}
}

func TestMCP05SearchAndPagination(t *testing.T) {
	e := newTestEnv(t, nil)
	e.mustCall("admin", "obsidian_create_note", map[string]any{"path": "A.md", "content": "---\ntitle: AlphaTitle\ntags: [project, 中文标签]\n---\n# Alpha\nHello RANDOM-UNIQUE-7788 中文搜索词\n"})
	e.mustCall("admin", "obsidian_create_note", map[string]any{"path": "B.md", "content": "---\ntitle: BetaTitle\ntags: [other]\n---\n全角 ＡＢＣ lowercase abc 共同词\n"})
	e.mustCall("admin", "obsidian_create_note", map[string]any{"path": "C.md", "content": "# C\n共同词 第三条 笔记\n"})
	// random string case-insensitive
	r := e.mustCall("admin", "obsidian_search", map[string]any{"query": "random-unique-7788"})
	hits := r.Structured["results"].([]any)
	if len(hits) != 1 || hits[0].(map[string]any)["path"] != "A.md" {
		t.Fatalf("random search failed: %v", r.Structured)
	}
	// Chinese substring
	r = e.mustCall("admin", "obsidian_search", map[string]any{"query": "中文搜索词"})
	if len(r.Structured["results"].([]any)) != 1 {
		t.Fatalf("chinese search failed")
	}
	// tag param
	r = e.mustCall("admin", "obsidian_search", map[string]any{"tag": "#project"})
	hits = r.Structured["results"].([]any)
	if len(hits) != 1 || hits[0].(map[string]any)["path"] != "A.md" {
		t.Fatalf("tag search failed: %v", r.Structured)
	}
	// frontmatter field query
	r = e.mustCall("admin", "obsidian_search", map[string]any{"query": "title:BetaTitle"})
	hits = r.Structured["results"].([]any)
	if len(hits) != 1 || hits[0].(map[string]any)["path"] != "B.md" {
		t.Fatalf("field query failed: %v", r.Structured)
	}
	// fullwidth and case normalization
	r = e.mustCall("admin", "obsidian_search", map[string]any{"query": "abc"})
	hits = r.Structured["results"].([]any)
	if len(hits) != 1 || hits[0].(map[string]any)["path"] != "B.md" {
		t.Fatalf("fullwidth/case search failed: %v", r.Structured)
	}
	// pagination no duplicate no miss
	seen := map[string]int{}
	cur := ""
	pages := 0
	for {
		args := map[string]any{"query": "共同词", "limit": 1}
		if cur != "" {
			args["cursor"] = cur
		}
		r = e.mustCall("admin", "obsidian_search", args)
		for _, h := range r.Structured["results"].([]any) {
			p := h.(map[string]any)["path"].(string)
			seen[p]++
		}
		pages++
		nc, _ := r.Structured["next_cursor"].(string)
		if nc == "" {
			break
		}
		cur = nc
		if pages > 5 {
			t.Fatalf("pagination loop")
		}
	}
	if len(seen) != 2 || seen["B.md"] != 1 || seen["C.md"] != 1 {
		t.Fatalf("pagination duplicate/miss: %v", seen)
	}
	// no snippet from secret file
	e.writeVault(".obsidian/secret.md", "SECRETSNIPPET-999")
	r = e.mustCall("admin", "obsidian_search", map[string]any{"query": "SECRETSNIPPET-999"})
	if len(r.Structured["results"].([]any)) != 0 {
		t.Fatalf("secret content indexed")
	}
}

func TestMCP06IdempotentCreateAnd07Conflict(t *testing.T) {
	e := newTestEnv(t, nil)
	a1 := e.mustCall("admin", "obsidian_create_note", map[string]any{"path": "Idem.md", "content": "only once", "idempotency_key": "k-1"})
	a2 := e.mustCall("admin", "obsidian_create_note", map[string]any{"path": "Idem.md", "content": "only once", "idempotency_key": "k-1"})
	if a1.Structured["sha256"] != a2.Structured["sha256"] || a1.Structured["path"] != a2.Structured["path"] {
		t.Fatalf("idempotent results differ: %v vs %v", a1.Structured, a2.Structured)
	}
	if got := e.readVault("Idem.md"); got != "only once" {
		t.Fatalf("file content=%q", got)
	}
	e.mustCallErr("admin", "obsidian_create_note", map[string]any{"path": "Idem.md", "content": "different", "idempotency_key": "k-1"}, ErrIdempotencyConflict)
	if got := e.readVault("Idem.md"); got != "only once" {
		t.Fatalf("original changed after idempotency conflict")
	}
}

func TestMCP08AppendAndHashCheck(t *testing.T) {
	e := newTestEnv(t, nil)
	c := e.mustCall("admin", "obsidian_create_note", map[string]any{"path": "App.md", "content": "base\n"})
	h1 := c.Structured["sha256"].(string)
	a := e.mustCall("admin", "obsidian_append_note", map[string]any{"path": "App.md", "content": "one\n", "expected_sha256": h1})
	h2 := a.Structured["sha256"].(string)
	if h2 == h1 || e.readVault("App.md") != "base\none\n" {
		t.Fatalf("append failed: %q %s", e.readVault("App.md"), h2)
	}
	e.mustCallErr("admin", "obsidian_append_note", map[string]any{"path": "App.md", "content": "bad\n", "expected_sha256": h1}, ErrConflict)
	if e.readVault("App.md") != "base\none\n" {
		t.Fatalf("conflict modified file")
	}
}

func TestMCP09HeadingPatch(t *testing.T) {
	e := newTestEnv(t, nil)
	note := "# Top\n\n## A\nalpha body\n\n## B\nbeta body\nline2\n\n## C\ngamma body\n"
	e.writeVault("Patch.md", note)
	h0 := sha256Hex([]byte(note))
	r := e.mustCall("admin", "obsidian_patch_note", map[string]any{
		"path": "Patch.md", "target": map[string]any{"type": "heading", "text": "B", "level": 2},
		"operation": "append", "content": "addedB\n", "expected_sha256": h0,
	})
	got := e.readVault("Patch.md")
	if !strings.Contains(got, "beta body\nline2\naddedB\n") {
		t.Fatalf("append heading wrong: %q", got)
	}
	if !strings.Contains(got, "## A\nalpha body\n") || !strings.Contains(got, "## C\ngamma body\n") {
		t.Fatalf("other sections changed: %q", got)
	}
	h1 := r.Structured["sha256"].(string)
	e.mustCall("admin", "obsidian_patch_note", map[string]any{
		"path": "Patch.md", "target": map[string]any{"type": "heading", "text": "A", "level": 2},
		"operation": "replace", "content": "new alpha\n", "expected_sha256": h1,
	})
	got = e.readVault("Patch.md")
	if !strings.Contains(got, "## A\nnew alpha\n") || !strings.Contains(got, "## B\nbeta body\nline2\naddedB\n") {
		t.Fatalf("replace heading wrong: %q", got)
	}
}

func TestMCP10FrontmatterAndTags(t *testing.T) {
	e := newTestEnv(t, nil)
	note := "---\ntitle: OldTitle\nauthor: x # keep comment\ntags: [alpha]\n---\nBody stays\n"
	e.writeVault("FM.md", note)
	h0 := sha256Hex([]byte(note))
	r := e.mustCall("admin", "obsidian_patch_note", map[string]any{
		"path": "FM.md", "target": map[string]any{"type": "frontmatter", "field": "title"},
		"operation": "replace", "content": "NewTitle", "expected_sha256": h0,
	})
	got := e.readVault("FM.md")
	if !strings.Contains(got, "author: x # keep comment") || !strings.Contains(got, "Body stays") || !strings.Contains(got, "title: NewTitle") {
		t.Fatalf("frontmatter replace wrong: %q", got)
	}
	h1 := r.Structured["sha256"].(string)
	e.mustCall("admin", "obsidian_patch_note", map[string]any{
		"path": "FM.md", "target": map[string]any{"type": "frontmatter", "field": "tags"},
		"operation": "append", "content": "beta", "expected_sha256": h1,
	})
	rd := e.mustCall("admin", "obsidian_read_note", map[string]any{"path": "FM.md"})
	fm := rd.Structured["frontmatter"].(map[string]any)
	if fm["title"] != "NewTitle" {
		t.Fatalf("title=%v", fm["title"])
	}
	tags, _ := fm["tags"].([]any)
	foundBeta := false
	for _, tg := range tags {
		if tg == "beta" {
			foundBeta = true
		}
	}
	if !foundBeta {
		t.Fatalf("tags missing beta: %v", fm["tags"])
	}
	if !strings.Contains(e.readVault("FM.md"), "author: x # keep comment") || !strings.Contains(e.readVault("FM.md"), "Body stays") {
		t.Fatalf("other content changed")
	}
	sr := e.mustCall("admin", "obsidian_search", map[string]any{"query": "title:NewTitle"})
	if len(sr.Structured["results"].([]any)) != 1 {
		t.Fatalf("search new frontmatter failed")
	}
	tr := e.mustCall("admin", "obsidian_tags", nil)
	if !strings.Contains(tr.Text, "beta") {
		t.Fatalf("tags tool missing beta: %s", tr.Text)
	}
}

func TestMCP11MoveLinksAnd12Backlinks(t *testing.T) {
	e := newTestEnv(t, nil)
	target := "Notes/Note.md"
	content := "# Note\nbody\n"
	e.writeVault(target, content)
	ref := strings.Join([]string{
		"# Ref",
		"wiki [[Note]]",
		"heading [[Note#Heading]]",
		"block [[Note#^blk]]",
		"alias [[Note|Alias]]",
		"embed ![[Note]]",
		"md [text](Notes/Note.md)",
		"```md",
		"[[Note]] code fence unchanged",
		"`[[Note]]` inline unchanged",
		"```",
		"",
	}, "\n")
	e.writeVault("Ref.md", ref)
	h := sha256Hex([]byte(content))
	mv := e.mustCall("admin", "obsidian_move_note", map[string]any{"from": target, "to": "Archive/Renamed.md", "expected_sha256": h})
	if mv.IsError {
		t.Fatalf("move error")
	}
	if _, err := os.Stat(e.vaultPath(target)); !os.IsNotExist(err) {
		t.Fatalf("old file still exists")
	}
	if e.readVault("Archive/Renamed.md") != content {
		t.Fatalf("moved content changed")
	}
	updated := e.readVault("Ref.md")
	for _, want := range []string{
		"[[Renamed]]", "[[Renamed#Heading]]", "[[Renamed#^blk]]", "[[Renamed|Alias]]", "![[Renamed]]",
		"[text](Archive/Renamed.md)", "[[Note]] code fence unchanged", "`[[Note]]` inline unchanged",
	} {
		if !strings.Contains(updated, want) {
			t.Fatalf("missing updated link %q in:\n%s", want, updated)
		}
	}
	cnt, _ := mv.Structured["updated_links"].(float64)
	if cnt < 6 {
		t.Fatalf("updated_links=%v expected >=6", mv.Structured["updated_links"])
	}
	// backlinks on moved file
	bl := e.mustCall("admin", "obsidian_backlinks", map[string]any{"path": "Archive/Renamed.md"})
	if int(bl.Structured["count"].(float64)) < 6 {
		t.Fatalf("backlinks count=%v", bl.Structured["count"])
	}
	blText := bl.Text
	if !strings.Contains(blText, "Ref.md") || !strings.Contains(blText, "wiki [[Renamed]]") {
		t.Fatalf("backlinks missing context: %s", blText)
	}
}

func TestMCP13DeleteProtectionAndTrash(t *testing.T) {
	e := newTestEnv(t, nil)
	content := "delete me\n"
	c := e.mustCall("admin", "obsidian_create_note", map[string]any{"path": "Del.md", "content": content})
	h := c.Structured["sha256"].(string)
	// no confirm
	e.mustCallErr("admin", "obsidian_delete_note", map[string]any{"path": "Del.md", "expected_sha256": h, "confirm": false}, ErrValidationFailed)
	// wrong hash
	e.mustCallErr("admin", "obsidian_delete_note", map[string]any{"path": "Del.md", "expected_sha256": strings.Repeat("0", 64), "confirm": true}, ErrConflict)
	// reader lacks delete
	e.mustCallErr("reader", "obsidian_delete_note", map[string]any{"path": "Del.md", "expected_sha256": h, "confirm": true}, ErrForbidden)
	if e.readVault("Del.md") != content {
		t.Fatalf("file deleted too early")
	}
	r := e.mustCall("deleter", "obsidian_delete_note", map[string]any{"path": "Del.md", "expected_sha256": h, "confirm": true})
	if _, err := os.Stat(e.vaultPath("Del.md")); !os.IsNotExist(err) {
		t.Fatalf("file still exists after delete")
	}
	trashRel, _ := r.Structured["trash_path"].(string)
	if !strings.HasPrefix(trashRel, ".trash/") {
		t.Fatalf("bad trash_path %v", r.Structured)
	}
	if e.readVault(trashRel) != content {
		t.Fatalf("trash content mismatch")
	}
}

func TestMCP14PathTraversal(t *testing.T) {
	e := newTestEnv(t, nil)
	for _, p := range []string{"../secrets.env", "/etc/passwd", "a/../../x", "C:/Windows/win.ini"} {
		r := e.call("admin", "obsidian_read_note", map[string]any{"path": p})
		if !r.IsError || (!strings.Contains(r.Text, ErrInvalidPath) && !strings.Contains(r.Text, ErrForbidden)) {
			t.Fatalf("path %q not rejected: %+v", p, r)
		}
	}
	r := e.call("admin", "obsidian_create_note", map[string]any{"path": "../evil.md", "content": "x"})
	if !r.IsError {
		t.Fatalf("traversal create allowed")
	}
	if _, err := os.Stat(filepath.Join(e.dir, "evil.md")); !os.IsNotExist(err) {
		t.Fatalf("file escaped vault")
	}
}

func TestMCP15SymlinkEscape(t *testing.T) {
	e := newTestEnv(t, nil)
	outside := filepath.Join(e.dir, "outside")
	if err := os.MkdirAll(outside, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "secret.md"), []byte("OUTSIDE-SECRET"), 0644); err != nil {
		t.Fatal(err)
	}
	if abs, err := filepath.Abs(outside); err != nil {
		t.Fatal(err)
	} else if err := os.Symlink(abs, e.vaultPath("link")); err != nil {
		t.Fatal(err)
	}
	r := e.call("admin", "obsidian_read_note", map[string]any{"path": "link/secret.md"})
	if !r.IsError || strings.Contains(r.Text, "OUTSIDE-SECRET") || !strings.Contains(r.Text, ErrForbidden) {
		t.Fatalf("symlink escape not rejected: %+v", r)
	}
	if !strings.Contains(readAuditRaw(e), "link/secret.md") {
		t.Fatalf("symlink attempt not audited")
	}
	w := e.call("admin", "obsidian_create_note", map[string]any{"path": "link/new.md", "content": "x"})
	if !w.IsError || !strings.Contains(w.Text, ErrForbidden) {
		t.Fatalf("symlink write not rejected: %+v", w)
	}
	if _, err := os.Stat(filepath.Join(outside, "new.md")); !os.IsNotExist(err) {
		t.Fatalf("write escaped through symlink")
	}
}

func TestMCP16SecretPathsDenied(t *testing.T) {
	e := newTestEnv(t, nil)
	e.writeVault(".obsidian/plugins/x/data.json", `{"secret":"PLUGIN_SECRET_1"}`)
	e.writeVault("密钥/password.md", "PASSWORD_SECRET_2")
	e.writeVault(".stversions/v.md", "VERSION_SECRET_3")
	e.writeVault("notes/key.key", "KEYFILE_SECRET_4")
	for _, p := range []string{".obsidian/plugins/x/data.json", "密钥/password.md", ".stversions/v.md", "notes/key.key"} {
		r := e.call("admin", "obsidian_read_note", map[string]any{"path": p})
		if !r.IsError || !strings.Contains(r.Text, ErrForbidden) {
			t.Fatalf("secret path %s not denied: %+v", p, r)
		}
	}
	lr := e.mustCall("admin", "obsidian_list_notes", map[string]any{"recursive": true})
	if strings.Contains(lr.Text, ".obsidian") || strings.Contains(lr.Text, "密钥") || strings.Contains(lr.Text, ".stversions") {
		t.Fatalf("denied path leaked in list: %s", lr.Text)
	}
	sr := e.mustCall("admin", "obsidian_search", map[string]any{"query": "PLUGIN_SECRET_1"})
	if len(sr.Structured["results"].([]any)) != 0 {
		t.Fatalf("secret file indexed/searchable")
	}
}

func TestMCP17ConcurrentSameHashWrite(t *testing.T) {
	e := newTestEnv(t, nil)
	c := e.mustCall("admin", "obsidian_create_note", map[string]any{"path": "Race.md", "content": "base\n"})
	h := c.Structured["sha256"].(string)
	sid := e.initSession("admin")
	tok := e.token("admin")
	start := make(chan struct{})
	var wg sync.WaitGroup
	results := make([]toolResult, 2)
	for i, add := range []string{"A", "B"} {
		wg.Add(1)
		go func(i int, add string) {
			defer wg.Done()
			<-start
			results[i] = e.callWithToken(tok, sid, "obsidian_append_note", map[string]any{
				"path": "Race.md", "content": add, "expected_sha256": h,
			})
		}(i, add)
	}
	close(start)
	wg.Wait()
	okCount, conflictCount := 0, 0
	for _, r := range results {
		if r.IsError {
			if strings.Contains(r.Text, ErrConflict) {
				conflictCount++
			} else {
				t.Fatalf("unexpected error: %s", r.Text)
			}
		} else {
			okCount++
		}
	}
	if okCount != 1 || conflictCount != 1 {
		t.Fatalf("expected 1 success 1 conflict, got %d/%d: %v", okCount, conflictCount, results)
	}
	final := e.readVault("Race.md")
	if final != "base\nA" && final != "base\nB" {
		t.Fatalf("final corrupted/concatenated: %q", final)
	}
}

func TestMCP18AtomicKillSimulation(t *testing.T) {
	e := newTestEnv(t, nil)
	old := "complete old version\n"
	e.writeVault("Atomic.md", old)
	if err := os.WriteFile(e.vaultPath(".obsidian-tmp-killed"), []byte("HALF-WRITTEN"), 0644); err != nil {
		t.Fatal(err)
	}
	e.restart()
	r := e.mustCall("admin", "obsidian_read_note", map[string]any{"path": "Atomic.md"})
	if r.Structured["content"] != old {
		t.Fatalf("old note damaged: %v", r.Structured["content"])
	}
	lr := e.mustCall("admin", "obsidian_list_notes", map[string]any{})
	if strings.Contains(lr.Text, "obsidian-tmp") || strings.Contains(lr.Text, "HALF") {
		t.Fatalf("temp file leaked in list")
	}
	sr := e.mustCall("admin", "obsidian_search", map[string]any{"query": "HALF-WRITTEN"})
	if len(sr.Structured["results"].([]any)) != 0 {
		t.Fatalf("temp content indexed")
	}
	// successful write leaves no temp
	c := e.mustCall("admin", "obsidian_create_note", map[string]any{"path": "NewAtomic.md", "content": "ok"})
	_ = c
	ents, _ := os.ReadDir(e.vaultPath("."))
	for _, ent := range ents {
		if strings.HasPrefix(ent.Name(), ".obsidian-tmp-") {
			t.Fatalf("temp leftover after write")
		}
	}
	// server continues working after restart
	if p := e.rawMCP(e.token("admin"), e.initSession("admin"), "ping", "", nil); p.HTTPStatus != 200 {
		t.Fatalf("server not responsive after restart")
	}
}

func TestMCP19PayloadLimits(t *testing.T) {
	e := newTestEnv(t, nil)
	sid := e.initSession("admin")
	// >4MB request body
	big := strings.Repeat("x", 4<<20)
	params := `{"name":"obsidian_create_note","arguments":{"path":"big.md","content":"` + big + `"}}`
	body := `{"jsonrpc":"2.0","id":9,"method":"tools/call","params":` + params + `}`
	req, _ := http.NewRequest(http.MethodPost, e.ts.URL+"/mcp", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+e.token("admin"))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Mcp-Session-Id", sid)
	req.Header.Set("MCP-Protocol-Version", mcpProtocolVersion)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	rb, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 413 || !strings.Contains(string(rb), ErrPayloadTooLarge) {
		t.Fatalf("oversize request status=%d body=%s", resp.StatusCode, rb)
	}
	// >8MB read
	huge := strings.Repeat("a", (8<<20)+16)
	if err := os.WriteFile(e.vaultPath("huge.txt"), []byte(huge), 0644); err != nil {
		t.Fatal(err)
	}
	r := e.mustCallErr("admin", "obsidian_read_note", map[string]any{"path": "huge.txt"}, ErrPayloadTooLarge)
	_ = r
	// still alive
	if p := e.rawMCP(e.token("admin"), sid, "ping", "", nil); p.HTTPStatus != 200 {
		t.Fatalf("server dead after limits")
	}
}

func TestMCP20StatusTruthAndHealthz(t *testing.T) {
	e := newTestEnv(t, nil)
	s := e.mustCall("admin", "obsidian_status", nil)
	if s.Structured["syncthing"] != "unknown" {
		t.Fatalf("unconfigured syncthing should be unknown, got %v", s.Structured["syncthing"])
	}
	if s.Structured["pending_items"] != nil || s.Structured["last_sync_at"] != nil {
		t.Fatalf("unknown values must be null: %v", s.Structured)
	}
	if s.Structured["timezone"] != "Asia/Shanghai" || s.Structured["server_time"] == "" {
		t.Fatalf("timezone/time missing: %v", s.Structured)
	}
	e.writeVault("A.sync-conflict-20261231-120000-ABCDEF.md", "conflict copy")
	e.writeVault("A.md", "main copy")
	st := e.mustCall("admin", "obsidian_status", nil)
	if int(st.Structured["conflicts"].(float64)) < 1 {
		t.Fatalf("conflict not counted: %v", st.Structured)
	}
	lc := e.mustCall("admin", "obsidian_list_conflicts", nil)
	if int(lc.Structured["count"].(float64)) < 1 {
		t.Fatalf("conflict list empty")
	}
	if !strings.Contains(lc.Text, "A.sync-conflict-20261231-120000-ABCDEF.md") || !strings.Contains(lc.Text, "\"original_path\":\"A.md\"") {
		t.Fatalf("conflict relation wrong: %s", lc.Text)
	}
	// Fake syncthing API
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/rest/system/status":
			_, _ = w.Write([]byte(`{}`))
		case "/rest/stats/folder":
			_, _ = w.Write([]byte(`{"vault":{"lastFile":{"at":"2026-12-31T10:00:00Z","filename":"A.md"}}}`))
		case "/rest/system/connections":
			_, _ = w.Write([]byte(`{"connections":{"A":{"connected":true},"B":{"connected":false}}}`))
		case "/rest/config/folders":
			_, _ = w.Write([]byte(`[{"id":"vault"}]`))
		case "/rest/db/status":
			_, _ = w.Write([]byte(`{"needItems":3,"needDeletes":1}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer fake.Close()
	e2 := newTestEnv(t, func(c *Config) {
		c.SyncthingURL = fake.URL
		c.BindAddr = "100.64.0.1:27125"
	})
	st2 := e2.mustCall("admin", "obsidian_status", nil)
	if int(st2.Structured["pending_items"].(float64)) != 4 || int(st2.Structured["devices_online"].(float64)) != 1 {
		t.Fatalf("syncthing status wrong: %v", st2.Structured)
	}
	if st2.Structured["last_sync_at"] != "2026-12-31T10:00:00Z" {
		t.Fatalf("last_sync_at wrong: %v", st2.Structured["last_sync_at"])
	}
	req, _ := http.NewRequest(http.MethodGet, e2.ts.URL+"/healthz", nil)
	req.Header.Set("Authorization", "Bearer "+e2.token("admin"))
	hr, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer hr.Body.Close()
	hb, _ := io.ReadAll(hr.Body)
	if hr.StatusCode != 200 {
		t.Fatalf("healthz expected 200 ok, got %d %s", hr.StatusCode, hb)
	}
	hm := mustJSONMap(t, hb)
	if hm["status"] != "ok" || hm["timezone"] != "Asia/Shanghai" || hm["tailscale_ip_ok"] != true || hm["syncthing"] == nil {
		t.Fatalf("healthz payload wrong: %v", hm)
	}
	for _, k := range []string{"status", "syncthing", "mcp", "bound_addr", "tailscale_ip_ok", "last_sync_at", "pending_items", "conflicts", "disk_pct", "server_time", "timezone"} {
		if _, ok := hm[k]; !ok {
			t.Fatalf("healthz missing key %s", k)
		}
	}
}

func TestMCP21ConflictFilesEquivalent(t *testing.T) {
	e := newTestEnv(t, nil)
	e.writeVault("Cross.md", "MCP central version")
	e.writeVault("Cross.sync-conflict-20261231-120500-DEVICE.md", "computer offline version")
	st := e.mustCall("admin", "obsidian_status", nil)
	if int(st.Structured["conflicts"].(float64)) != 1 {
		t.Fatalf("expected 1 conflict, got %v", st.Structured["conflicts"])
	}
	main := e.mustCall("admin", "obsidian_read_note", map[string]any{"path": "Cross.md"})
	conf := e.mustCall("admin", "obsidian_read_note", map[string]any{"path": "Cross.sync-conflict-20261231-120500-DEVICE.md"})
	if main.Structured["content"] != "MCP central version" || conf.Structured["content"] != "computer offline version" {
		t.Fatalf("both versions not recoverable")
	}
}

func TestMCP22WALThreeKillPoints(t *testing.T) {
	e := newTestEnv(t, nil)
	mkResult := func(path, content string) json.RawMessage {
		b, _ := json.Marshal(map[string]any{"path": path, "sha256": sha256Hex([]byte(content)), "size": int64(len(content))})
		return b
	}
	putIntent := func(key, tool, p, oldSHA, newSHA, reqHash, content string) {
		w, err := NewWAL(e.state, time.Now)
		if err != nil {
			t.Fatal(err)
		}
		rec := &WALRecord{
			AgentID: "admin", IdempotencyKey: key, RequestHash: reqHash, Tool: tool,
			Path: p, OldSHA: oldSHA, NewSHA: newSHA, Status: "intent",
			Result: mkResult(p, content), Time: formatAuditTime(time.Now()),
		}
		if err := w.Put("admin", key, rec); err != nil {
			t.Fatal(err)
		}
	}
	closeServers := func() {
		e.ts.Close()
		e.srv.Close()
	}
	// --- create kill point 1: before write (intent only, file missing)
	p1, c1 := "K1.md", "content-k1"
	closeServers()
	putIntent("ck1", "obsidian_create_note", p1, "", sha256Hex([]byte(c1)), requestHash("create", p1, c1, ""), c1)
	e.restart()
	if rec := e.srv.wal.Get("admin", "ck1"); rec == nil || rec.Status != "aborted" {
		t.Fatalf("kill1 create should be aborted, got %+v", rec)
	}
	r1 := e.mustCall("admin", "obsidian_create_note", map[string]any{"path": p1, "content": c1, "idempotency_key": "ck1"})
	if e.readVault(p1) != c1 || r1.Structured["sha256"] != sha256Hex([]byte(c1)) {
		t.Fatalf("kill1 retry failed")
	}
	// --- create kill point 2: after rename before done (intent, file already new)
	p2, c2 := "K2.md", "content-k2"
	e.writeVault(p2, c2)
	closeServers()
	putIntent("ck2", "obsidian_create_note", p2, "", sha256Hex([]byte(c2)), requestHash("create", p2, c2, ""), c2)
	e.restart()
	if rec := e.srv.wal.Get("admin", "ck2"); rec == nil || rec.Status != "done" {
		t.Fatalf("kill2 create should be done, got %+v", rec)
	}
	r2 := e.mustCall("admin", "obsidian_create_note", map[string]any{"path": p2, "content": c2, "idempotency_key": "ck2"})
	if r2.Structured["sha256"] != sha256Hex([]byte(c2)) || e.readVault(p2) != c2 {
		t.Fatalf("kill2 replay failed")
	}
	// --- create kill point 3: after done record
	p3, c3 := "K3.md", "content-k3"
	e.writeVault(p3, c3)
	closeServers()
	{
		w, _ := NewWAL(e.state, time.Now)
		rec := &WALRecord{AgentID: "admin", IdempotencyKey: "ck3", RequestHash: requestHash("create", p3, c3, ""), Tool: "obsidian_create_note", Path: p3, NewSHA: sha256Hex([]byte(c3)), Status: "done", Result: mkResult(p3, c3), Time: formatAuditTime(time.Now())}
		if err := w.Put("admin", "ck3", rec); err != nil {
			t.Fatal(err)
		}
	}
	e.restart()
	r3 := e.mustCall("admin", "obsidian_create_note", map[string]any{"path": p3, "content": c3, "idempotency_key": "ck3"})
	if r3.Structured["sha256"] != sha256Hex([]byte(c3)) || e.readVault(p3) != c3 {
		t.Fatalf("kill3 replay failed")
	}
	// --- append kill point before write (intent, file old) -> aborted, retry once
	ap := "AK1.md"
	oldC := "old\n"
	addC := "add-once\n"
	newC := oldC + addC
	oldSHA := sha256Hex([]byte(oldC))
	e.writeVault(ap, oldC)
	closeServers()
	putIntent("ak1", "obsidian_append_note", ap, oldSHA, sha256Hex([]byte(newC)), requestHash("append", ap, addC, oldSHA), newC)
	e.restart()
	if rec := e.srv.wal.Get("admin", "ak1"); rec == nil || rec.Status != "aborted" {
		t.Fatalf("append kill1 should be aborted, got %+v", rec)
	}
	e.mustCall("admin", "obsidian_append_note", map[string]any{"path": ap, "content": addC, "expected_sha256": oldSHA, "idempotency_key": "ak1"})
	if e.readVault(ap) != newC {
		t.Fatalf("append kill1 content=%q", e.readVault(ap))
	}
	e.mustCall("admin", "obsidian_append_note", map[string]any{"path": ap, "content": addC, "expected_sha256": oldSHA, "idempotency_key": "ak1"})
	if e.readVault(ap) != newC {
		t.Fatalf("append replay duplicated content: %q", e.readVault(ap))
	}
	// --- append kill point after rename before done (intent, file new) -> done, replay no double append
	ap2 := "AK2.md"
	e.writeVault(ap2, newC)
	closeServers()
	putIntent("ak2", "obsidian_append_note", ap2, oldSHA, sha256Hex([]byte(newC)), requestHash("append", ap2, addC, oldSHA), newC)
	e.restart()
	if rec := e.srv.wal.Get("admin", "ak2"); rec == nil || rec.Status != "done" {
		t.Fatalf("append kill2 should be done, got %+v", rec)
	}
	rep := e.mustCall("admin", "obsidian_append_note", map[string]any{"path": ap2, "content": addC, "expected_sha256": oldSHA, "idempotency_key": "ak2"})
	if rep.Structured["sha256"] != sha256Hex([]byte(newC)) || e.readVault(ap2) != newC {
		t.Fatalf("append kill2 replay wrong: %q", e.readVault(ap2))
	}
	// audit consistent: no content leaked
	audit := readAuditRaw(e)
	if strings.Contains(audit, "content-k1") || strings.Contains(audit, "add-once") {
		t.Fatalf("audit leaked content")
	}
}

func TestMCP23TokenScopesAndRotation(t *testing.T) {
	e := newTestEnv(t, nil)
	e.writeVault("T.md", "note")
	e.mustCall("reader", "obsidian_read_note", map[string]any{"path": "T.md"})
	e.mustCallErr("reader", "obsidian_create_note", map[string]any{"path": "R.md", "content": "x"}, ErrForbidden)
	e.mustCallErr("reader", "obsidian_delete_note", map[string]any{"path": "T.md", "expected_sha256": sha256Hex([]byte("note")), "confirm": true}, ErrForbidden)
	// path prefix scope: muse cannot write user note or other's memory
	e.mustCallErr("muse", "obsidian_create_note", map[string]any{"path": "UserNote.md", "content": "x"}, ErrForbidden)
	e.mustCallErr("muse", "obsidian_create_note", map[string]any{"path": "AI/记忆/agents/other/x.md", "content": "x"}, ErrForbidden)
	e.mustCall("muse", "obsidian_create_note", map[string]any{"path": "AI/记忆/agents/muse/m.md", "content": "own"})
	e.mustCall("muse", "obsidian_create_note", map[string]any{"path": "AI/记忆/shared/s.md", "content": "shared"})
	// Rotation: write new tokens file without admin old token, add new admin token
	newTok := "tok-admin-rotated-abcdef0123456789abcdef0123456789"
	agents := testTokenMaps()
	for name, ag := range agents {
		ag.TokenSHA256 = HashToken(e.token(name))
		agents[name] = ag
	}
	rot := agents["admin"]
	rot.TokenSHA256 = HashToken(newTok)
	b, _ := json.MarshalIndent(tokensFile{Agents: []TokenAgent{rot, agents["muse"], agents["other"], agents["reader"], agents["deleter"], agents["expired"], agents["revoked"]}}, "", "  ")
	time.Sleep(10 * time.Millisecond)
	if err := os.WriteFile(e.tokens, b, 0640); err != nil {
		t.Fatal(err)
	}
	oldRes := e.rawMCP(e.token("admin"), "", "initialize", `{"protocolVersion":"2025-06-18"}`, nil)
	if oldRes.HTTPStatus != 401 {
		t.Fatalf("rotated old token still works: %d", oldRes.HTTPStatus)
	}
	newRes := e.rawMCP(newTok, "", "initialize", `{"protocolVersion":"2025-06-18"}`, nil)
	if newRes.HTTPStatus != 200 {
		t.Fatalf("rotated new token rejected: %d %s", newRes.HTTPStatus, newRes.Body)
	}
	audit := readAuditRaw(e)
	assertNoTokenLeak(t, audit, e.token("admin"), e.token("muse"), e.token("reader"), newTok)
	if !strings.Contains(audit, `"agent_id":"muse"`) || !strings.Contains(audit, `"token_prefix"`) {
		t.Fatalf("audit fields missing: %s", audit)
	}
}

func TestMCP24IndexFreshnessCorruptionAndCursor(t *testing.T) {
	e := newTestEnv(t, nil)
	e.writeVault("Fresh.md", "initial content")
	e.mustCall("admin", "obsidian_search", map[string]any{"query": "initial content"})
	// external modification visible immediately (well within 15s)
	e.writeVault("Fresh.md", "external fresh token FRESH-TOKEN-88")
	r := e.mustCall("admin", "obsidian_search", map[string]any{"query": "FRESH-TOKEN-88"})
	if len(r.Structured["results"].([]any)) != 1 {
		t.Fatalf("external change not fresh: %v", r.Structured)
	}
	e.writeVault("NewExt.md", "newly added external 新增笔记")
	r = e.mustCall("admin", "obsidian_search", map[string]any{"query": "新增笔记"})
	if len(r.Structured["results"].([]any)) != 1 {
		t.Fatalf("new external file not indexed")
	}
	// corruption auto rebuild
	if err := os.WriteFile(filepath.Join(e.state, "index", "meta.json"), []byte("{corrupted"), 0640); err != nil {
		t.Fatal(err)
	}
	r = e.mustCall("admin", "obsidian_search", map[string]any{"query": "FRESH-TOKEN-88"})
	if len(r.Structured["results"].([]any)) != 1 {
		t.Fatalf("index rebuild failed: %v", r.Structured)
	}
	st := e.mustCall("admin", "obsidian_status", nil)
	idx := st.Structured["index"].(map[string]any)
	if idx["rebuilt"] != true {
		t.Fatalf("status does not report rebuild/indexing: %v", idx)
	}
	// pagination and cursor invalidation
	e.writeVault("P1.md", "commonword one")
	e.writeVault("P2.md", "commonword two")
	e.writeVault("P3.md", "commonword three")
	first := e.mustCall("admin", "obsidian_search", map[string]any{"query": "commonword", "limit": 1})
	cur, _ := first.Structured["next_cursor"].(string)
	if cur == "" {
		t.Fatalf("missing next_cursor")
	}
	// wrong query cursor rejected
	e.mustCallErr("admin", "obsidian_search", map[string]any{"query": "otherquery", "limit": 1, "cursor": cur}, ErrValidationFailed)
	// modify vault to bump index version -> old cursor expired
	e.writeVault("P4.md", "commonword four")
	e.mustCallErr("admin", "obsidian_search", map[string]any{"query": "commonword", "limit": 1, "cursor": cur}, ErrValidationFailed)
	// fresh pagination no dup/miss
	seen := map[string]int{}
	cur = ""
	for i := 0; i < 10; i++ {
		args := map[string]any{"query": "commonword", "limit": 1}
		if cur != "" {
			args["cursor"] = cur
		}
		pg := e.mustCall("admin", "obsidian_search", args)
		for _, h := range pg.Structured["results"].([]any) {
			seen[h.(map[string]any)["path"].(string)]++
		}
		cur, _ = pg.Structured["next_cursor"].(string)
		if cur == "" {
			break
		}
	}
	for _, p := range []string{"P1.md", "P2.md", "P3.md", "P4.md"} {
		if seen[p] != 1 {
			t.Fatalf("pagination miss/dup %s: %v", p, seen)
		}
	}
}

func TestMCP25ProtocolNegatives(t *testing.T) {
	e := newTestEnv(t, nil)
	tok := e.token("admin")
	// malformed JSON
	req, _ := http.NewRequest(http.MethodPost, e.ts.URL+"/mcp", strings.NewReader("{bad json"))
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	resp, _ := http.DefaultClient.Do(req)
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 400 || !strings.Contains(string(b), "-32700") {
		t.Fatalf("malformed json: %d %s", resp.StatusCode, b)
	}
	sid := e.initSession("admin")
	// wrong Accept
	wrongAccept := e.rawMCP(tok, sid, "tools/list", "", map[string]string{"Accept": "text/plain"})
	if wrongAccept.HTTPStatus != 406 || !strings.Contains(string(wrongAccept.Body), "-32600") {
		t.Fatalf("wrong accept: %d %s", wrongAccept.HTTPStatus, wrongAccept.Body)
	}
	// wrong protocol header
	wrongPV := e.rawMCP(tok, sid, "tools/list", "", map[string]string{"MCP-Protocol-Version": "1999-01-01"})
	if wrongPV.HTTPStatus != 400 || !strings.Contains(string(wrongPV.Body), "-32600") {
		t.Fatalf("wrong protocol: %d %s", wrongPV.HTTPStatus, wrongPV.Body)
	}
	// missing session
	noSess := e.rawMCP(tok, "", "tools/list", "", nil)
	if noSess.HTTPStatus != 400 || !strings.Contains(string(noSess.Body), "-32600") {
		t.Fatalf("missing session: %d %s", noSess.HTTPStatus, noSess.Body)
	}
	// GET / DELETE 405
	for _, method := range []string{http.MethodGet, http.MethodDelete} {
		req, _ := http.NewRequest(method, e.ts.URL+"/mcp", nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		resp, _ := http.DefaultClient.Do(req)
		resp.Body.Close()
		if resp.StatusCode != 405 {
			t.Fatalf("%s /mcp expected 405 got %d", method, resp.StatusCode)
		}
	}
	// invalid origin 403
	badOrigin := e.rawMCP(tok, sid, "tools/list", "", map[string]string{"Origin": "https://evil.example.com"})
	if badOrigin.HTTPStatus != 403 {
		t.Fatalf("bad origin status=%d", badOrigin.HTTPStatus)
	}
	// valid local origin allowed
	initReq, _ := http.NewRequest(http.MethodPost, e.ts.URL+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`))
	initReq.Header.Set("Authorization", "Bearer "+tok)
	initReq.Header.Set("Content-Type", "application/json")
	initReq.Header.Set("Accept", "application/json, text/event-stream")
	initReq.Header.Set("Origin", "http://localhost:3000")
	ir, _ := http.DefaultClient.Do(initReq)
	ir.Body.Close()
	if ir.StatusCode != 200 {
		t.Fatalf("valid origin rejected: %d", ir.StatusCode)
	}
	// unknown method
	unk := e.rawMCP(tok, sid, "no/such/method", "", nil)
	if unk.HTTPStatus != 200 || !strings.Contains(string(unk.Body), "-32601") {
		t.Fatalf("unknown method: %d %s", unk.HTTPStatus, unk.Body)
	}
	// unsupported initialize protocol version
	badInit := e.rawMCP(tok, "", "initialize", `{"protocolVersion":"1900-01-01"}`, nil)
	if badInit.HTTPStatus != 200 || !strings.Contains(string(badInit.Body), "-32602") {
		t.Fatalf("bad init version: %d %s", badInit.HTTPStatus, badInit.Body)
	}
	if p := e.rawMCP(tok, sid, "ping", "", nil); p.HTTPStatus != 200 {
		t.Fatalf("server crashed after negatives")
	}
	// no sensitive leaks
	assertNoTokenLeak(t, string(wrongAccept.Body)+string(wrongPV.Body)+string(noSess.Body)+string(unk.Body), tok)
}

func TestMCP26PathNegatives(t *testing.T) {
	e := newTestEnv(t, nil)
	for _, p := range []string{
		"a/%2e%2e/secret.md", "..%2fsecret.md", `a\b.md`, "bad\x00name.md", "CON.md",
		"sub/LPT1.txt", "trail.", "trail ", " lead.md", "a/../b.md", "/abs.md",
	} {
		r := e.call("admin", "obsidian_read_note", map[string]any{"path": p})
		if !r.IsError || (!strings.Contains(r.Text, ErrInvalidPath) && !strings.Contains(r.Text, ErrForbidden)) {
			t.Fatalf("path negative %q not rejected: %+v", p, r)
		}
	}
	cr := e.call("admin", "obsidian_create_note", map[string]any{"path": "a/../escape.md", "content": "x"})
	if !cr.IsError {
		t.Fatalf("encoded traversal create allowed")
	}
	// directory symlink write
	outside := filepath.Join(e.dir, "outside2")
	_ = os.MkdirAll(outside, 0755)
	if err := os.Symlink(outside, e.vaultPath("ldir")); err != nil {
		t.Fatal(err)
	}
	sr := e.call("admin", "obsidian_create_note", map[string]any{"path": "ldir/New.md", "content": "x"})
	if !sr.IsError || !strings.Contains(sr.Text, ErrForbidden) {
		t.Fatalf("directory symlink write not rejected: %+v", sr)
	}
	if _, err := os.Stat(filepath.Join(outside, "New.md")); !os.IsNotExist(err) {
		t.Fatalf("write followed directory symlink")
	}
	// hardlink write rejection
	e.writeVault("Hard.md", "hard original")
	extLink := filepath.Join(e.dir, "hard-ext-link.md")
	if err := os.Link(e.vaultPath("Hard.md"), extLink); err != nil {
		t.Fatal(err)
	}
	hr := e.call("admin", "obsidian_append_note", map[string]any{"path": "Hard.md", "content": "x", "expected_sha256": sha256Hex([]byte("hard original"))})
	if !hr.IsError || !strings.Contains(hr.Text, ErrForbidden) {
		t.Fatalf("hardlink write not rejected: %+v", hr)
	}
	if e.readVault("Hard.md") != "hard original" {
		t.Fatalf("hardlink target changed")
	}
	// case conflict
	e.mustCall("admin", "obsidian_create_note", map[string]any{"path": "Case.md", "content": "case"})
	e.mustCallErr("admin", "obsidian_create_note", map[string]any{"path": "case.md", "content": "case2"}, ErrConflict)
	e.mustCallErr("admin", "obsidian_move_note", map[string]any{"from": "Case.md", "to": "CASE.md", "expected_sha256": sha256Hex([]byte("case"))}, ErrConflict)
	// NFD path normalizes to NFC file
	e.writeVault("Café.md", "coffee")
	nfd := "Cafe\u0301.md"
	rd := e.mustCall("admin", "obsidian_read_note", map[string]any{"path": nfd})
	if rd.Structured["content"] != "coffee" {
		t.Fatalf("NFC normalization failed: %v", rd.Structured)
	}
}

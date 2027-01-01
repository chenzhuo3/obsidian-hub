package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestB1DeleteTrashSymlinkRejected(t *testing.T) {
	e := newTestEnv(t, nil)
	outside := filepath.Join(e.dir, "outside-trash")
	target := filepath.Join(outside, "trash-target")
	if err := os.MkdirAll(target, 0750); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, e.vaultPath(".trash")); err != nil {
		t.Fatal(err)
	}
	content := "victim content\n"
	e.writeVault("victim.md", content)
	h := sha256Hex([]byte(content))
	r := e.call("admin", "obsidian_delete_note", map[string]any{
		"path": "victim.md", "expected_sha256": h, "confirm": true,
	})
	if !r.IsError || !strings.Contains(r.Text, ErrForbidden) {
		t.Fatalf("delete through .trash symlink not rejected: %+v", r)
	}
	if _, err := os.Stat(e.vaultPath("victim.md")); err != nil {
		t.Fatalf("victim file removed despite rejection: %v", err)
	}
	if _, err := os.Stat(filepath.Join(target, "victim.md")); !os.IsNotExist(err) {
		t.Fatalf("file escaped outside vault through .trash symlink")
	}
}

func TestB1DeleteTrashSubdirSymlinkRejected(t *testing.T) {
	e := newTestEnv(t, nil)
	outside := filepath.Join(e.dir, "outside-trash-sub")
	if err := os.MkdirAll(outside, 0750); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(e.vaultPath(".trash"), 0750); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, e.vaultPath(".trash/sub")); err != nil {
		t.Fatal(err)
	}
	content := "sub victim\n"
	e.writeVault("sub/victim.md", content)
	h := sha256Hex([]byte(content))
	r := e.call("admin", "obsidian_delete_note", map[string]any{
		"path": "sub/victim.md", "expected_sha256": h, "confirm": true,
	})
	if !r.IsError || !strings.Contains(r.Text, ErrForbidden) {
		t.Fatalf("delete through .trash/sub symlink not rejected: %+v", r)
	}
	if _, err := os.Stat(e.vaultPath("sub/victim.md")); err != nil {
		t.Fatalf("victim removed despite rejection: %v", err)
	}
	if _, err := os.Stat(filepath.Join(outside, "victim.md")); !os.IsNotExist(err) {
		t.Fatalf("file escaped via .trash/sub symlink")
	}
}

func TestB2HardlinkReadSearchIndexRejected(t *testing.T) {
	e := newTestEnv(t, nil)
	outside := filepath.Join(e.dir, "outside-hard")
	if err := os.MkdirAll(outside, 0750); err != nil {
		t.Fatal(err)
	}
	secret := "OUTSIDE-HARDLINK-SECRET-9911"
	src := filepath.Join(outside, "secret.md")
	if err := os.WriteFile(src, []byte(secret), 0640); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(src, e.vaultPath("hard.md")); err != nil {
		t.Fatal(err)
	}
	rr := e.call("admin", "obsidian_read_note", map[string]any{"path": "hard.md"})
	if !rr.IsError || !strings.Contains(rr.Text, ErrForbidden) || strings.Contains(rr.Text, secret) {
		t.Fatalf("hardlink read not rejected: %+v", rr)
	}
	sr := e.mustCall("admin", "obsidian_search", map[string]any{"query": secret})
	if len(sr.Structured["results"].([]any)) != 0 {
		t.Fatalf("hardlink content searchable: %v", sr.Structured)
	}
	lr := e.mustCall("admin", "obsidian_list_notes", map[string]any{"recursive": true})
	if strings.Contains(lr.Text, "hard.md") {
		t.Fatalf("hardlink listed: %s", lr.Text)
	}
	rec := e.mustCall("admin", "obsidian_recent", map[string]any{})
	if strings.Contains(rec.Text, "hard.md") {
		t.Fatalf("hardlink in recent: %s", rec.Text)
	}
	_ = filepath.WalkDir(e.state, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		b, rerr := os.ReadFile(p)
		if rerr == nil && strings.Contains(string(b), secret) {
			t.Fatalf("hardlink content leaked into state file %s", p)
		}
		return nil
	})
	meta, _ := os.ReadFile(filepath.Join(e.state, "index", "meta.json"))
	if strings.Contains(string(meta), "hard.md") {
		t.Fatalf("hardlink recorded in index meta: %s", meta)
	}
}

func TestB3SecretNamesDeniedByDefault(t *testing.T) {
	e := newTestEnv(t, nil)
	names := []string{"密钥/密码.md", "我的密码本.md", "api-token-notes.md"}
	content := "PLAIN_CONTENT_FOR_NAME_TEST_77"
	for _, n := range names {
		e.writeVault(n, content)
		r := e.call("admin", "obsidian_read_note", map[string]any{"path": n})
		if !r.IsError || !strings.Contains(r.Text, ErrForbidden) {
			t.Fatalf("secret-named path %s not denied: %+v", n, r)
		}
	}
	lr := e.mustCall("admin", "obsidian_list_notes", map[string]any{"recursive": true})
	for _, n := range names {
		if strings.Contains(lr.Text, n) || strings.Contains(lr.Text, filepath.Base(n)) {
			t.Fatalf("secret-named path %s leaked in list: %s", n, lr.Text)
		}
	}
	sr := e.mustCall("admin", "obsidian_search", map[string]any{"query": content})
	if len(sr.Structured["results"].([]any)) != 0 {
		t.Fatalf("secret-named content searchable: %v", sr.Structured)
	}
	cr := e.call("admin", "obsidian_create_note", map[string]any{"path": "我的密码本2.md", "content": "x"})
	if !cr.IsError || !strings.Contains(cr.Text, ErrForbidden) {
		t.Fatalf("secret-named create not denied: %+v", cr)
	}
	_ = filepath.WalkDir(e.state, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		b, rerr := os.ReadFile(p)
		if rerr == nil && strings.Contains(string(b), content) {
			t.Fatalf("secret-named content leaked into state file %s", p)
		}
		return nil
	})
}

func TestB4MemoryCreateIdempotentAcrossTime(t *testing.T) {
	e := newTestEnv(t, nil)
	fixed := time.Date(2026, 12, 30, 16, 5, 0, 0, time.UTC)
	e.srv.now = func() time.Time { return fixed }
	args := map[string]any{
		"path": "AI/记忆/agents/muse/idem-mem.md", "content": "记忆内容\n",
		"idempotency_key": "mem-idem-1",
	}
	first := e.mustCall("muse", "obsidian_create_note", args)
	firstContent := e.readVault("AI/记忆/agents/muse/idem-mem.md")
	e.srv.now = func() time.Time { return fixed.Add(2200 * time.Millisecond) }
	second := e.mustCall("muse", "obsidian_create_note", args)
	if first.Structured["sha256"] != second.Structured["sha256"] || first.Structured["path"] != second.Structured["path"] {
		t.Fatalf("memory idempotent replay differed: %v vs %v", first.Structured, second.Structured)
	}
	if got := e.readVault("AI/记忆/agents/muse/idem-mem.md"); got != firstContent {
		t.Fatalf("memory replay rewrote file: %q vs %q", got, firstContent)
	}
	e.mustCallErr("muse", "obsidian_create_note", map[string]any{
		"path": "AI/记忆/agents/muse/idem-mem.md", "content": "不同内容\n",
		"idempotency_key": "mem-idem-1",
	}, ErrIdempotencyConflict)
}

func TestI1MoveSkippedReportRestrictedToken(t *testing.T) {
	e := newTestEnv(t, nil)
	e.writeVault("AI/记忆/shared/shared.md", "shared body\n")
	ref := "link [[shared]] and [[AI/记忆/shared/shared]]\n"
	e.writeVault("UserRef.md", ref)
	h := sha256Hex([]byte("shared body\n"))
	mv := e.mustCall("muse", "obsidian_move_note", map[string]any{
		"from": "AI/记忆/shared/shared.md", "to": "AI/记忆/shared/moved.md", "expected_sha256": h,
	})
	if _, err := os.Stat(e.vaultPath("AI/记忆/shared/moved.md")); err != nil {
		t.Fatalf("move did not happen: %v", err)
	}
	if got := e.readVault("UserRef.md"); got != ref {
		t.Fatalf("restricted token modified forbidden ref: %q", got)
	}
	if int(mv.Structured["updated_links"].(float64)) != 0 {
		t.Fatalf("updated_links should be 0: %v", mv.Structured)
	}
	skipped, ok := mv.Structured["skipped"].([]any)
	if !ok || len(skipped) == 0 || !strings.Contains(mv.Text, "UserRef.md") {
		t.Fatalf("skipped report missing UserRef.md: %v", mv.Structured)
	}
}

func TestI2PreserveFileMode(t *testing.T) {
	e := newTestEnv(t, nil)
	p := e.vaultPath("private.md")
	if err := os.WriteFile(p, []byte("mode test\n"), 0600); err != nil {
		t.Fatal(err)
	}
	h := sha256Hex([]byte("mode test\n"))
	ap := e.mustCall("admin", "obsidian_append_note", map[string]any{
		"path": "private.md", "content": "two\n", "expected_sha256": h,
	})
	if li, err := os.Stat(p); err != nil || li.Mode().Perm() != 0600 {
		t.Fatalf("append widened mode: %v %v", li, err)
	}
	h2 := ap.Structured["sha256"].(string)
	e.mustCall("admin", "obsidian_replace_text", map[string]any{
		"path": "private.md", "old_text": "two", "new_text": "three", "expected_sha256": h2,
	})
	if li, err := os.Stat(p); err != nil || li.Mode().Perm() != 0600 {
		t.Fatalf("replace widened mode: %v %v", li, err)
	}
	e.mustCall("admin", "obsidian_create_note", map[string]any{"path": "newdir/new.md", "content": "x"})
	if li, err := os.Stat(e.vaultPath("newdir/new.md")); err != nil || li.Mode().Perm() != 0640 {
		t.Fatalf("new file mode != 0640: %v %v", li, err)
	}
	if li, err := os.Stat(e.vaultPath("newdir")); err != nil || li.Mode().Perm() != 0750 {
		t.Fatalf("new dir mode != 0750: %v %v", li, err)
	}
}

func TestI3AuditOldSHARealHash(t *testing.T) {
	e := newTestEnv(t, nil)
	c1 := "one\n"
	cr := e.mustCall("admin", "obsidian_create_note", map[string]any{"path": "Audit.md", "content": c1})
	h1 := cr.Structured["sha256"].(string)
	if h1 != sha256Hex([]byte(c1)) {
		t.Fatalf("create hash mismatch")
	}
	ap := e.mustCall("admin", "obsidian_append_note", map[string]any{"path": "Audit.md", "content": "two\n", "expected_sha256": h1})
	h2 := ap.Structured["sha256"].(string)
	c2 := c1 + "two\n"
	if h2 != sha256Hex([]byte(c2)) {
		t.Fatalf("append hash mismatch")
	}
	rp := e.mustCall("admin", "obsidian_replace_text", map[string]any{"path": "Audit.md", "old_text": "two", "new_text": "three", "expected_sha256": h2})
	h3 := rp.Structured["sha256"].(string)
	c3 := c1 + "three\n"
	if h3 != sha256Hex([]byte(c3)) {
		t.Fatalf("replace hash mismatch")
	}
	mv := e.mustCall("admin", "obsidian_move_note", map[string]any{"from": "Audit.md", "to": "Audit2.md", "expected_sha256": h3})
	h4 := mv.Structured["sha256"].(string)
	e.mustCall("admin", "obsidian_delete_note", map[string]any{"path": "Audit2.md", "expected_sha256": h4, "confirm": true})
	entries := e.srv.audit.Entries()
	want := map[string][2]string{
		"obsidian_append_note":  {h1, h2},
		"obsidian_replace_text": {h2, h3},
		"obsidian_move_note":    {h3, h4},
	}
	found := map[string]bool{}
	var deleteOld string
	for _, en := range entries {
		if pair, ok := want[en.Tool]; ok && en.Result == "ok" {
			if en.OldSHA != pair[0] || en.NewSHA != pair[1] {
				t.Fatalf("%s audit sha wrong: old=%q new=%q want=%v", en.Tool, en.OldSHA, en.NewSHA, pair)
			}
			found[en.Tool] = true
		}
		if en.Tool == "obsidian_delete_note" && en.Result == "ok" {
			deleteOld = en.OldSHA
		}
	}
	for tool := range want {
		if !found[tool] {
			t.Fatalf("audit entry missing for %s", tool)
		}
	}
	if deleteOld != h4 {
		t.Fatalf("delete audit old_sha=%q want %q", deleteOld, h4)
	}
}

func TestI4ResponseLimitActualEncodedSize(t *testing.T) {
	e := newTestEnv(t, nil)
	big := strings.Repeat("a", (7<<20)+(512<<10))
	e.writeVault("BigPayload.txt", big)
	r := e.call("admin", "obsidian_read_note", map[string]any{"path": "BigPayload.txt"})
	if !r.IsError || !strings.Contains(r.Text, ErrPayloadTooLarge) {
		t.Fatalf("encoded response >8MB not rejected: isError=%v textlen=%d text=%s", r.IsError, len(r.Text), r.Text[:minInt(len(r.Text), 120)])
	}
	if p := e.rawMCP(e.token("admin"), e.initSession("admin"), "ping", "", nil); p.HTTPStatus != 200 {
		t.Fatalf("server dead after response limit")
	}
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func TestI5RequestTimeoutEnforced(t *testing.T) {
	e := newTestEnv(t, func(c *Config) { c.RequestTimeout = time.Nanosecond })
	r := e.call("admin", "obsidian_search", map[string]any{"query": "anything"})
	if !r.IsError || !strings.Contains(strings.ToLower(r.Text), "timeout") {
		t.Fatalf("request timeout not enforced: %+v", r)
	}
}

func TestI6CRLFFrontmatterAndWriteNormalization(t *testing.T) {
	e := newTestEnv(t, nil)
	crlf := "---\r\ntitle: CRLFTitle\r\ntags: [x]\r\n---\r\nBody\r\nline2\r\n"
	e.writeVault("CRLF.md", crlf)
	rd := e.mustCall("admin", "obsidian_read_note", map[string]any{"path": "CRLF.md"})
	fm := rd.Structured["frontmatter"].(map[string]any)
	if fm["title"] != "CRLFTitle" {
		t.Fatalf("CRLF frontmatter not parsed: %v", fm)
	}
	h := sha256Hex([]byte(crlf))
	e.mustCall("admin", "obsidian_append_note", map[string]any{
		"path": "CRLF.md", "content": "added\n", "expected_sha256": h,
	})
	got := e.readVault("CRLF.md")
	if strings.Contains(got, "\r") {
		t.Fatalf("append left mixed CRLF: %q", got)
	}
	if !strings.Contains(got, "title: CRLFTitle\n") || !strings.Contains(got, "Body\nline2\nadded\n") {
		t.Fatalf("frontmatter/body lost after append: %q", got)
	}
}

func TestI7CaseVariantMemoryAndParentConflict(t *testing.T) {
	e := newTestEnv(t, nil)
	r := e.call("admin", "obsidian_create_note", map[string]any{"path": "ai/记忆/agents/other/evil.md", "content": "x"})
	if !r.IsError || !strings.Contains(r.Text, ErrForbidden) {
		t.Fatalf("lowercase memory shadow allowed: %+v", r)
	}
	if _, err := os.Stat(e.vaultPath("ai")); !os.IsNotExist(err) {
		t.Fatalf("shadow memory directory created")
	}
	e.mustCall("admin", "obsidian_create_note", map[string]any{"path": "Docs/a.md", "content": "a"})
	e.mustCallErr("admin", "obsidian_create_note", map[string]any{"path": "docs/new.md", "content": "n"}, ErrConflict)
	if _, err := os.Stat(e.vaultPath("docs/new.md")); !os.IsNotExist(err) {
		t.Fatalf("case-conflicting parent accepted")
	}
}

func TestI8RestrictedListRoot(t *testing.T) {
	e := newTestEnv(t, nil)
	e.mustCall("muse", "obsidian_create_note", map[string]any{"path": "AI/记忆/agents/muse/own.md", "content": "own"})
	e.mustCall("muse", "obsidian_create_note", map[string]any{"path": "AI/记忆/shared/sh.md", "content": "shared"})
	e.writeVault("AI/记忆/agents/other/note.md", "other private")
	res := e.mustCall("muse", "obsidian_list_notes", map[string]any{"recursive": true})
	if int(res.Structured["total"].(float64)) < 2 {
		t.Fatalf("restricted root list empty: %v", res.Structured)
	}
	entries, ok := res.Structured["entries"].([]any)
	if !ok || entries == nil || len(entries) < 2 {
		t.Fatalf("restricted list entries null/invalid: %v", res.Structured)
	}
	if !strings.Contains(res.Text, "AI/记忆/agents/muse/own.md") || !strings.Contains(res.Text, "AI/记忆/shared/sh.md") {
		t.Fatalf("restricted list missing allowed files: %s", res.Text)
	}
	if strings.Contains(res.Text, "agents/other/note.md") {
		t.Fatalf("restricted list leaked other agent file: %s", res.Text)
	}
}

func TestI10FrontmatterFieldSearchCaseInsensitive(t *testing.T) {
	e := newTestEnv(t, nil)
	e.writeVault("FieldCase.md", "---\nTitle: HelloWorld\n---\nbody\n")
	r := e.mustCall("admin", "obsidian_search", map[string]any{"query": "title:helloworld"})
	if len(r.Structured["results"].([]any)) != 1 {
		t.Fatalf("case-insensitive field search failed: %v", r.Structured)
	}
	r2 := e.mustCall("admin", "obsidian_search", map[string]any{"query": "TITLE:HelloWorld"})
	if len(r2.Structured["results"].([]any)) != 1 {
		t.Fatalf("uppercase field search failed: %v", r2.Structured)
	}
}

func TestI11SecretFilenameBlockedAndNotAudited(t *testing.T) {
	e := newTestEnv(t, nil)
	name := "sk-abcdefghijklmnopqrstuvwxyz123456.md"
	r := e.call("admin", "obsidian_create_note", map[string]any{"path": name, "content": "clean"})
	if !r.IsError || !strings.Contains(r.Text, ErrForbidden) {
		t.Fatalf("secret filename create not blocked: %+v", r)
	}
	if _, err := os.Stat(e.vaultPath(name)); !os.IsNotExist(err) {
		t.Fatalf("secret filename file created")
	}
	audit := readAuditRaw(e)
	if strings.Contains(audit, name) || strings.Contains(audit, "sk-abcdefghijklmnopqrstuvwxyz123456") {
		t.Fatalf("secret filename leaked to audit: %s", audit)
	}
}

func TestI12ProtocolTightening(t *testing.T) {
	e := newTestEnv(t, nil)
	museSess := e.initSession("muse")
	bound := e.rawMCP(e.token("admin"), museSess, "tools/list", "", nil)
	if bound.HTTPStatus != 400 || !strings.Contains(string(bound.Body), "-32600") {
		t.Fatalf("session not bound to agent: %d %s", bound.HTTPStatus, bound.Body)
	}
	noSessNotify := e.rawMCP(e.token("admin"), "", "notifications/initialized", "", nil)
	if noSessNotify.HTTPStatus != 400 || !strings.Contains(string(noSessNotify.Body), "-32600") {
		t.Fatalf("notifications accepted without session: %d %s", noSessNotify.HTTPStatus, noSessNotify.Body)
	}
	sid := e.initSession("admin")
	evilOrigin := e.rawMCP(e.token("admin"), sid, "tools/list", "", map[string]string{"Origin": "http://evil"})
	if evilOrigin.HTTPStatus != 403 {
		t.Fatalf("single-label evil origin allowed: %d", evilOrigin.HTTPStatus)
	}
	q0 := e.rawMCP(e.token("admin"), sid, "tools/list", "", map[string]string{"Accept": "application/json;q=0"})
	if q0.HTTPStatus != 406 {
		t.Fatalf("Accept q=0 allowed: %d", q0.HTTPStatus)
	}
}

func TestI13StatusRequiresReadScope(t *testing.T) {
	e := newTestEnv(t, nil)
	r := e.call("noread", "obsidian_status", nil)
	if !r.IsError || !strings.Contains(r.Text, ErrForbidden) {
		t.Fatalf("status allowed without read scope: %+v", r)
	}
}

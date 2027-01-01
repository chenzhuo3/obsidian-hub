package main

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestMEM01MemoryFrontmatterAndSearch(t *testing.T) {
	e := newTestEnv(t, nil)
	museSess := e.initSession("muse")
	r1 := e.callWithToken(e.token("muse"), museSess, "obsidian_create_note", map[string]any{
		"path": "AI/记忆/agents/muse/m1.md", "content": "# 私有记忆\n内容甲\n",
	})
	if r1.IsError {
		t.Fatalf("private memory create failed: %s", r1.Text)
	}
	rd := e.mustCall("muse", "obsidian_read_note", map[string]any{"path": "AI/记忆/agents/muse/m1.md"})
	fm := rd.Structured["frontmatter"].(map[string]any)
	if fm["agent_id"] != "muse" || fm["tags"] == nil || fm["source"] == nil {
		t.Fatalf("memory frontmatter fields wrong: %v", fm)
	}
	created, _ := fm["created"].(string)
	updated, _ := fm["updated"].(string)
	if !strings.Contains(created, "+08:00") || !strings.HasSuffix(created, "+08:00") || updated == "" {
		t.Fatalf("memory timestamps wrong: created=%q updated=%q", created, updated)
	}
	// update updated on append
	oldSHA := rd.Structured["sha256"].(string)
	baseNow := time.Now()
	e.srv.now = func() time.Time { return baseNow.Add(3 * time.Second) }
	e.mustCall("muse", "obsidian_append_note", map[string]any{"path": "AI/记忆/agents/muse/m1.md", "content": "追加行\n", "expected_sha256": oldSHA})
	rd2 := e.mustCall("muse", "obsidian_read_note", map[string]any{"path": "AI/记忆/agents/muse/m1.md"})
	fm2 := rd2.Structured["frontmatter"].(map[string]any)
	if fm2["updated"] == updated {
		t.Fatalf("updated timestamp not refreshed: %v", fm2["updated"])
	}
	// shared memory
	r2 := e.callWithToken(e.token("muse"), museSess, "obsidian_create_note", map[string]any{
		"path": "AI/记忆/shared/s1.md", "content": "共享记忆内容乙",
	})
	if r2.IsError {
		t.Fatalf("shared memory create failed: %s", r2.Text)
	}
	// searchable and readable
	sr := e.mustCall("muse", "obsidian_search", map[string]any{"query": "共享记忆内容乙"})
	if len(sr.Structured["results"].([]any)) != 1 {
		t.Fatalf("shared memory not searchable: %v", sr.Structured)
	}
	rr := e.mustCall("muse", "obsidian_read_note", map[string]any{"path": "AI/记忆/shared/s1.md"})
	if !strings.Contains(rr.Structured["content"].(string), "共享记忆内容乙") {
		t.Fatalf("shared memory not readable")
	}
	// other agent's private memory rejected
	e.mustCallErr("muse", "obsidian_create_note", map[string]any{"path": "AI/记忆/agents/other/x.md", "content": "x"}, ErrForbidden)
}

func TestMEM02ConcurrentAppendMemory(t *testing.T) {
	e := newTestEnv(t, nil)
	r := e.mustCall("muse", "obsidian_create_note", map[string]any{"path": "AI/记忆/shared/concurrent.md", "content": "base\n"})
	h := r.Structured["sha256"].(string)
	museSess := e.initSession("muse")
	otherSess := e.initSession("other")
	start := make(chan struct{})
	var wg sync.WaitGroup
	results := make([]toolResult, 2)
	tokens := []string{e.token("muse"), e.token("other")}
	sessions := []string{museSess, otherSess}
	contents := []string{"MUSE-APPEND\n", "OTHER-APPEND\n"}
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			results[i] = e.callWithToken(tokens[i], sessions[i], "obsidian_append_note", map[string]any{
				"path": "AI/记忆/shared/concurrent.md", "content": contents[i], "expected_sha256": h,
			})
		}(i)
	}
	close(start)
	wg.Wait()
	okIdx, conflictIdx := -1, -1
	for i, res := range results {
		if res.IsError {
			if strings.Contains(res.Text, ErrConflict) {
				conflictIdx = i
			} else {
				t.Fatalf("unexpected error: %s", res.Text)
			}
		} else {
			okIdx = i
		}
	}
	if okIdx < 0 || conflictIdx < 0 {
		t.Fatalf("expected one success one conflict, got %v and %v", results[0], results[1])
	}
	final := e.readVault("AI/记忆/shared/concurrent.md")
	win := contents[okIdx]
	lose := contents[conflictIdx]
	if !strings.Contains(final, win) || strings.Contains(final, lose) {
		t.Fatalf("final memory corrupted/concatenated: %q", final)
	}
	// retry loser with new hash succeeds
	newHash := sha256Hex([]byte(final))
	winToken := tokens[okIdx]
	_ = winToken
	retry := e.callWithToken(tokens[conflictIdx], sessions[conflictIdx], "obsidian_append_note", map[string]any{
		"path": "AI/记忆/shared/concurrent.md", "content": lose, "expected_sha256": newHash,
	})
	if retry.IsError {
		t.Fatalf("retry after conflict failed: %s", retry.Text)
	}
	final2 := e.readVault("AI/记忆/shared/concurrent.md")
	if !strings.Contains(final2, win) || !strings.Contains(final2, lose) {
		t.Fatalf("retry did not append: %q", final2)
	}
}

func TestMEM03SecretContentBlockedAllWrites(t *testing.T) {
	e := newTestEnv(t, nil)
	secrets := []string{
		"token sk-abcdefghijklmnopqrstuvwxyz123456",
		"-----BEGIN PRIVATE KEY-----\nMIIEvQ...\n-----END PRIVATE KEY-----",
		"AKIAABCDEFGHIJKLMNOP",
		"ghp_abcdefghijklmnopqrstuvwxyz0123456789",
	}
	for i, sec := range secrets {
		p := "AI/记忆/agents/muse/memo" + string(rune('0'+i)) + ".md"
		r := e.call("muse", "obsidian_create_note", map[string]any{"path": p, "content": sec})
		if !r.IsError || !strings.Contains(r.Text, ErrForbidden) {
			t.Fatalf("secret memory not blocked: %s %+v", sec, r)
		}
		if _, err := os.Stat(e.vaultPath(p)); !os.IsNotExist(err) {
			t.Fatalf("secret memory file created")
		}
		if strings.Contains(r.Text, "abcdefghijklmnop") {
			t.Fatalf("error leaked secret content: %s", r.Text)
		}
	}
	// normal note also blocked (same policy), existing unchanged
	ok := e.mustCall("admin", "obsidian_create_note", map[string]any{"path": "Normal.md", "content": "clean note"})
	h := ok.Structured["sha256"].(string)
	blocked := e.call("admin", "obsidian_append_note", map[string]any{"path": "Normal.md", "content": "\nsk-abcdefghijklmnopqrstuvwxyz123456", "expected_sha256": h})
	if !blocked.IsError || !strings.Contains(blocked.Text, ErrForbidden) {
		t.Fatalf("normal note secret not blocked: %+v", blocked)
	}
	if e.readVault("Normal.md") != "clean note" {
		t.Fatalf("blocked write changed file")
	}
	// blocked write into memory via append/patch also rejected
	m := e.mustCall("muse", "obsidian_create_note", map[string]any{"path": "AI/记忆/shared/clean.md", "content": "clean"})
	mh := m.Structured["sha256"].(string)
	br := e.call("muse", "obsidian_append_note", map[string]any{"path": "AI/记忆/shared/clean.md", "content": "\nAKIAABCDEFGHIJKLMNOP", "expected_sha256": mh})
	if !br.IsError {
		t.Fatalf("memory append secret allowed")
	}
	audit := readAuditRaw(e)
	if !strings.Contains(audit, "blocked_secret") {
		t.Fatalf("secret block not audited: %s", audit)
	}
	if strings.Contains(audit, "sk-abcdefghijklmnop") || strings.Contains(audit, "AKIAABCDEFGHIJKLMNOP") || strings.Contains(audit, "BEGIN PRIVATE KEY") {
		t.Fatalf("audit leaked secret content: %s", audit)
	}
	if !strings.Contains(audit, "memo0.md") && !strings.Contains(audit, "memo1.md") {
		t.Fatalf("audit should contain filename only: %s", audit)
	}
}

func TestMEM04MemoryPermissionBoundaries(t *testing.T) {
	e := newTestEnv(t, nil)
	e.writeVault("Notes/user.md", "user note exists")
	// muse prefix cannot touch user note (existing or nonexistent same generic error)
	r1 := e.call("muse", "obsidian_create_note", map[string]any{"path": "Notes/user.md", "content": "x"})
	r2 := e.call("muse", "obsidian_create_note", map[string]any{"path": "Notes/missing.md", "content": "x"})
	if !r1.IsError || !r2.IsError || r1.Text != r2.Text || !strings.Contains(r1.Text, ErrForbidden) {
		t.Fatalf("prefix/permission leakage: %q vs %q", r1.Text, r2.Text)
	}
	// read-only token cannot write/delete
	e.mustCallErr("reader", "obsidian_create_note", map[string]any{"path": "AI/记忆/shared/r.md", "content": "x"}, ErrForbidden)
	e.mustCallErr("reader", "obsidian_delete_note", map[string]any{"path": "Notes/user.md", "expected_sha256": sha256Hex([]byte("user note exists")), "confirm": true}, ErrForbidden)
	// muse cannot delete user note either
	e.mustCallErr("muse", "obsidian_delete_note", map[string]any{"path": "Notes/user.md", "expected_sha256": sha256Hex([]byte("user note exists")), "confirm": true}, ErrForbidden)
	// muse cannot append/patch/move into forbidden path; move from+to both checked
	e.writeVault("AI/记忆/agents/muse/a.md", "muse file")
	hs := sha256Hex([]byte("muse file"))
	e.mustCallErr("muse", "obsidian_move_note", map[string]any{"from": "AI/记忆/agents/muse/a.md", "to": "Notes/a.md", "expected_sha256": hs}, ErrForbidden)
	e.mustCallErr("muse", "obsidian_move_note", map[string]any{"from": "Notes/user.md", "to": "AI/记忆/agents/muse/u.md", "expected_sha256": sha256Hex([]byte("user note exists"))}, ErrForbidden)
	audit := readAuditRaw(e)
	if !strings.Contains(audit, `"agent_id":"muse"`) || !strings.Contains(audit, ErrForbidden) {
		t.Fatalf("forbidden attempts not audited: %s", audit)
	}
}

func TestDOC01RichMarkdownRoundTrip(t *testing.T) {
	e := newTestEnv(t, nil)
	content := strings.Join([]string{
		"---",
		"title: 富文档",
		"tags: [doc, 测试]",
		"---",
		"# 中文标题",
		"",
		"表格：",
		"| 列1 | 列2 |",
		"| --- | --- |",
		"| 值1 | 值2 |",
		"",
		"脚注引用[^1]。",
		"",
		"[^1]: 脚注内容",
		"",
		"> [!note] 提示",
		"> 这是一个 callout",
		"",
		"公式 $E = mc^2$",
		"",
		"- [ ] 待办任务 📅 2026-12-31",
		"- [x] 已完成 ✅ 2026-12-30",
		"",
	}, "\n")
	e.writeVault("Doc.md", strings.ReplaceAll(content, "\n", "\r\n"))
	// create with normalized content
	c := e.mustCall("admin", "obsidian_create_note", map[string]any{"path": "DocCreated.md", "content": content})
	if c.IsError {
		t.Fatalf("rich doc create failed")
	}
	rd := e.mustCall("admin", "obsidian_read_note", map[string]any{"path": "DocCreated.md"})
	if rd.Structured["content"] != content {
		t.Fatalf("roundtrip content mismatch")
	}
	if rd.Structured["sha256"] != sha256Hex([]byte(content)) {
		t.Fatalf("sha mismatch")
	}
	v := e.mustCall("admin", "obsidian_validate_note", map[string]any{"path": "DocCreated.md"})
	if v.Structured["valid"] != true {
		t.Fatalf("rich doc validate failed: %s", v.Text)
	}
	vr := e.mustCall("admin", "obsidian_validate_note", map[string]any{"content": content})
	if vr.Structured["valid"] != true {
		t.Fatalf("rich doc content validate failed: %s", vr.Text)
	}
}

func TestDOC02MermaidValidation(t *testing.T) {
	e := newTestEnv(t, nil)
	valid := "# Diagrams\n```mermaid\nflowchart TD\nA[中文(节点)] --> B[\"引号\"]\n```\n```mermaid\nsequenceDiagram\nA->>B: hi\n```\n```mermaid\npie\n\"a\": 1\n```\n"
	e.writeVault("Mermaid.md", valid)
	v := e.mustCall("admin", "obsidian_validate_note", map[string]any{"path": "Mermaid.md"})
	if v.Structured["valid"] != true {
		t.Fatalf("valid mermaid failed: %s", v.Text)
	}
	bad := "```mermaid\nquadrantChart\nx\n```\n"
	br := e.call("admin", "obsidian_create_note", map[string]any{"path": "BadMermaid.md", "content": bad})
	if !br.IsError || !strings.Contains(br.Text, ErrValidationFailed) {
		t.Fatalf("unsupported mermaid write not rejected: %+v", br)
	}
	bv := e.call("admin", "obsidian_validate_note", map[string]any{"content": bad})
	if !bv.IsError && bv.Structured["valid"] != false {
		t.Fatalf("unsupported mermaid validation not flagged: %s", bv.Text)
	}
	// unclosed fence
	unclosed := "```mermaid\nflowchart TD\nA-->B\n"
	ur := e.call("admin", "obsidian_validate_note", map[string]any{"content": unclosed})
	if ur.IsError || ur.Structured["valid"] != false || !strings.Contains(ur.Text, "fence") {
		t.Fatalf("unclosed fence not flagged: %s", ur.Text)
	}
}

func TestDOC03TasksDatesValidation(t *testing.T) {
	e := newTestEnv(t, nil)
	valid := "- [ ] 截止 📅 2026-12-31 计划 ⏳ 2027-01-01 开始 🛫 2026-12-30 完成 ✅ 2026-12-29\n"
	c := e.call("admin", "obsidian_create_note", map[string]any{"path": "Tasks.md", "content": valid})
	if c.IsError {
		t.Fatalf("valid tasks create failed: %s", c.Text)
	}
	v := e.mustCall("admin", "obsidian_validate_note", map[string]any{"path": "Tasks.md"})
	if v.Structured["valid"] != true {
		t.Fatalf("valid tasks validation failed: %s", v.Text)
	}
	bad := "- [ ] 截止 📅 2026-13-40\n"
	br := e.call("admin", "obsidian_create_note", map[string]any{"path": "BadTasks.md", "content": bad})
	if !br.IsError || !strings.Contains(br.Text, ErrValidationFailed) {
		t.Fatalf("invalid task date write not rejected: %+v", br)
	}
	bv := e.call("admin", "obsidian_validate_note", map[string]any{"content": bad})
	if bv.IsError || bv.Structured["valid"] != false {
		t.Fatalf("invalid task date not flagged: %s", bv.Text)
	}
	issues := bv.Structured["issues"].([]any)
	found := false
	for _, iss := range issues {
		m := iss.(map[string]any)
		if m["code"] == "task_date" && int(m["line"].(float64)) == 1 {
			found = true
		}
	}
	if !found {
		t.Fatalf("task_date issue missing: %s", bv.Text)
	}
}

func TestDOC04ShanghaiTimezone(t *testing.T) {
	e := newTestEnv(t, nil)
	// 2026-12-31 00:05 Asia/Shanghai == 2026-12-30 16:05 UTC
	fixed := time.Date(2026, 12, 30, 16, 5, 0, 0, time.UTC)
	e.srv.now = func() time.Time { return fixed }
	r := e.mustCall("muse", "obsidian_create_note", map[string]any{
		"path": "AI/记忆/agents/muse/today.md", "content": "今天待办 📅 2026-12-31\n",
	})
	_ = r
	rd := e.mustCall("muse", "obsidian_read_note", map[string]any{"path": "AI/记忆/agents/muse/today.md"})
	fm := rd.Structured["frontmatter"].(map[string]any)
	created, _ := fm["created"].(string)
	if !strings.HasPrefix(created, "2026-12-31 00:05:00 +08:00") || strings.Contains(created, "2026-12-30") {
		t.Fatalf("timezone wrong (should be Shanghai day, not UTC previous): %v", created)
	}
	st := e.mustCall("admin", "obsidian_status", nil)
	if st.Structured["timezone"] != "Asia/Shanghai" {
		t.Fatalf("status timezone=%v", st.Structured["timezone"])
	}
	srvTime, _ := st.Structured["server_time"].(string)
	if !strings.HasPrefix(srvTime, "2026-12-31T00:05:00") || !strings.Contains(srvTime, "+08:00") {
		t.Fatalf("server_time not Shanghai: %s", srvTime)
	}
}

func TestDOC05PatchDuplicatesFencesYAMLComments(t *testing.T) {
	e := newTestEnv(t, nil)
	note := strings.Join([]string{
		"---",
		"title: Old # keep yaml comment",
		"tags: [a]",
		"---",
		"# Root",
		"## 同名",
		"one",
		"## 同名",
		"two",
		"## Other",
		"```md",
		"# not a heading",
		"```",
		"tail",
		"",
	}, "\n")
	e.writeVault("Tricky.md", note)
	h0 := sha256Hex([]byte(note))
	e.mustCallErr("admin", "obsidian_patch_note", map[string]any{
		"path": "Tricky.md", "target": map[string]any{"type": "heading", "text": "同名", "level": 2},
		"operation": "append", "content": "x", "expected_sha256": h0,
	}, ErrAmbiguousTarget)
	e.mustCallErr("admin", "obsidian_patch_note", map[string]any{
		"path": "Tricky.md", "target": map[string]any{"type": "heading", "text": "not a heading"},
		"operation": "append", "content": "x", "expected_sha256": h0,
	}, ErrNotFound)
	// patch Other: fence content and duplicate sections untouched
	r := e.mustCall("admin", "obsidian_patch_note", map[string]any{
		"path": "Tricky.md", "target": map[string]any{"type": "heading", "text": "Other", "level": 2},
		"operation": "append", "content": "added", "expected_sha256": h0,
	})
	got := e.readVault("Tricky.md")
	if !strings.Contains(got, "## 同名\none\n## 同名\ntwo\n") || !strings.Contains(got, "```md\n# not a heading\n```\n") {
		t.Fatalf("other sections/fence changed: %q", got)
	}
	if !strings.Contains(got, "tail\nadded") {
		t.Fatalf("append not at section end: %q", got)
	}
	// patch frontmatter title and preserve comment/order
	h1 := r.Structured["sha256"].(string)
	r2 := e.mustCall("admin", "obsidian_patch_note", map[string]any{
		"path": "Tricky.md", "target": map[string]any{"type": "frontmatter", "field": "title"},
		"operation": "replace", "content": "New", "expected_sha256": h1,
	})
	got2 := e.readVault("Tricky.md")
	if !strings.Contains(got2, "title: New # keep yaml comment") || !strings.Contains(got2, "tags: [a]") {
		t.Fatalf("yaml comment/order lost: %q", got2)
	}
	v := e.mustCall("admin", "obsidian_validate_note", map[string]any{"path": "Tricky.md"})
	if v.Structured["valid"] != true {
		t.Fatalf("patched YAML invalid: %s", v.Text)
	}
	_ = r2
}

func TestDOC06CanvasRejected(t *testing.T) {
	e := newTestEnv(t, nil)
	existing := `{"nodes":[{"id":"1"}],"edges":[]}`
	e.writeVault("Board.canvas", existing)
	h := sha256Hex([]byte(existing))
	cr := e.call("admin", "obsidian_create_note", map[string]any{"path": "New.canvas", "content": "{}"})
	if !cr.IsError || !strings.Contains(cr.Text, ErrUnsupportedFileType) {
		t.Fatalf("canvas create not rejected with UNSUPPORTED_FILE_TYPE: %+v", cr)
	}
	if _, err := os.Stat(e.vaultPath("New.canvas")); !os.IsNotExist(err) {
		t.Fatalf("canvas file was created")
	}
	ar := e.call("admin", "obsidian_append_note", map[string]any{"path": "Board.canvas", "content": "x", "expected_sha256": h})
	if !ar.IsError || !strings.Contains(ar.Text, ErrUnsupportedFileType) {
		t.Fatalf("canvas append not rejected: %+v", ar)
	}
	if e.readVault("Board.canvas") != existing {
		t.Fatalf("canvas changed")
	}
	// read returns metadata only
	rd := e.mustCall("admin", "obsidian_read_note", map[string]any{"path": "Board.canvas"})
	if rd.Structured["attachment"] != true || rd.Structured["content"] != nil {
		t.Fatalf("canvas read should be metadata only: %v", rd.Structured)
	}
}

func TestDOC07ExcalidrawRejected(t *testing.T) {
	e := newTestEnv(t, nil)
	existing := "# Excalidraw\n```json\n{\"type\":\"excalidraw\"}\n```\n"
	e.writeVault("Draw.excalidraw.md", existing)
	h := sha256Hex([]byte(existing))
	cr := e.call("admin", "obsidian_create_note", map[string]any{"path": "New.excalidraw.md", "content": "x"})
	if !cr.IsError || !strings.Contains(cr.Text, ErrUnsupportedFileType) {
		t.Fatalf("excalidraw create not rejected: %+v", cr)
	}
	ap := e.call("admin", "obsidian_append_note", map[string]any{"path": "Draw.excalidraw.md", "content": "x", "expected_sha256": h})
	if !ap.IsError || !strings.Contains(ap.Text, ErrUnsupportedFileType) {
		t.Fatalf("excalidraw append not rejected: %+v", ap)
	}
	pt := e.call("admin", "obsidian_patch_note", map[string]any{"path": "Draw.excalidraw.md", "target": map[string]any{"type": "heading", "text": "Excalidraw"}, "operation": "append", "content": "x", "expected_sha256": h})
	if !pt.IsError || !strings.Contains(pt.Text, ErrUnsupportedFileType) {
		t.Fatalf("excalidraw patch not rejected: %+v", pt)
	}
	rp := e.call("admin", "obsidian_replace_text", map[string]any{"path": "Draw.excalidraw.md", "old_text": "Excalidraw", "new_text": "Y", "expected_sha256": h})
	if !rp.IsError || !strings.Contains(rp.Text, ErrUnsupportedFileType) {
		t.Fatalf("excalidraw replace not rejected: %+v", rp)
	}
	if e.readVault("Draw.excalidraw.md") != existing || sha256Hex([]byte(e.readVault("Draw.excalidraw.md"))) != h {
		t.Fatalf("excalidraw changed")
	}
}

func TestDOC08MoveAmbiguousLinksAndRollback(t *testing.T) {
	e := newTestEnv(t, nil)
	e.writeVault("A/Target.md", "A target")
	e.writeVault("B/Target.md", "B target")
	ref := strings.Join([]string{
		"[[Target]]", // ambiguous basename, must not rewrite
		"[[A/Target]]",
		"[[A/Target#Head|Al]]",
		"[md](A/Target.md)",
		"```",
		"[[A/Target]]",
		"```",
		"",
	}, "\n")
	e.writeVault("Ref.md", ref)
	h := sha256Hex([]byte("A target"))
	mv := e.mustCall("admin", "obsidian_move_note", map[string]any{"from": "A/Target.md", "to": "New/Target2.md", "expected_sha256": h})
	if _, err := os.Stat(e.vaultPath("New/Target2.md")); err != nil {
		t.Fatalf("moved file missing")
	}
	updated := e.readVault("Ref.md")
	if !strings.Contains(updated, "[[Target]]") {
		t.Fatalf("ambiguous basename link should stay unchanged: %q", updated)
	}
	if !strings.Contains(updated, "[[New/Target2]]") || !strings.Contains(updated, "[[New/Target2#Head|Al]]") || !strings.Contains(updated, "[md](New/Target2.md)") {
		t.Fatalf("explicit links not updated: %q", updated)
	}
	if !strings.Contains(updated, "```\n[[A/Target]]\n```") {
		t.Fatalf("code fence link changed: %q", updated)
	}
	amb, _ := mv.Structured["ambiguous"].([]any)
	if len(amb) == 0 {
		t.Fatalf("ambiguous list missing: %v", mv.Structured)
	}
	// Pre-flight failure leaves source and links unchanged: destination parent is a file
	e.writeVault("BlockParent", "file blocks dir")
	beforeRef := e.readVault("Ref.md")
	bad := e.call("admin", "obsidian_move_note", map[string]any{"from": "New/Target2.md", "to": "BlockParent/X.md", "expected_sha256": sha256Hex([]byte("A target"))})
	if !bad.IsError {
		t.Fatalf("move into file parent should fail")
	}
	if e.readVault("New/Target2.md") != "A target" || e.readVault("Ref.md") != beforeRef {
		t.Fatalf("failed move changed state")
	}
}

func TestValidateNoteUnresolvedWikilinksAndBOM(t *testing.T) {
	e := newTestEnv(t, nil)
	e.writeVault("Existing.md", "ok")
	v := e.mustCall("admin", "obsidian_validate_note", map[string]any{"content": "[[Existing]] [[MissingLink]]\n"})
	if v.Structured["valid"] != false {
		t.Fatalf("unresolved link not flagged: %s", v.Text)
	}
	if !strings.Contains(v.Text, "unresolved") {
		t.Fatalf("missing unresolved issue text: %s", v.Text)
	}
	v2 := e.mustCall("admin", "obsidian_validate_note", map[string]any{"content": "\ufeff# bom\r\n"})
	if v2.Structured["valid"] != false {
		t.Fatalf("BOM/CRLF not flagged: %s", v2.Text)
	}
	// metadata attachment excluded from index dir present
	if _, err := os.Stat(e.vaultPath("Existing.md")); err != nil {
		t.Fatal(err)
	}
	_ = filepath.Separator
}

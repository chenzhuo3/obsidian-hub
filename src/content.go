package main

import (
	"bytes"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

func normalizeContentBytes(s string) (string, *AppError) {
	if !utf8.ValidString(s) {
		return "", errf(ErrValidationFailed, "content is not valid UTF-8")
	}
	s = strings.TrimPrefix(s, "\ufeff")
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	return s, nil
}

type Frontmatter struct {
	Has       bool
	Fields    map[string]any
	Lines     []string
	StartLine int
	EndLine   int
	BodyStart int
}

func splitLinesKeep(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

func stripYAMLComment(v string) string {
	inSingle := false
	inDouble := false
	for i := 0; i < len(v); i++ {
		c := v[i]
		if c == '\'' && !inDouble {
			inSingle = !inSingle
		} else if c == '"' && !inSingle {
			inDouble = !inDouble
		} else if c == '#' && !inSingle && !inDouble {
			if i == 0 || v[i-1] == ' ' || v[i-1] == '\t' {
				return strings.TrimRight(v[:i], " \t")
			}
		}
	}
	return strings.TrimRight(v, " \t")
}

func parseScalar(v string) any {
	v = strings.TrimSpace(v)
	if v == "" {
		return ""
	}
	if len(v) >= 2 && v[0] == '"' && v[len(v)-1] == '"' {
		if u, err := strconv.Unquote(v); err == nil {
			return u
		}
		return v[1 : len(v)-1]
	}
	if len(v) >= 2 && v[0] == '\'' && v[len(v)-1] == '\'' {
		return strings.ReplaceAll(v[1:len(v)-1], "''", "'")
	}
	if strings.HasPrefix(v, "[") && strings.HasSuffix(v, "]") {
		inner := strings.TrimSpace(v[1 : len(v)-1])
		if inner == "" {
			return []any{}
		}
		parts := splitTopLevel(inner, ',')
		out := make([]any, 0, len(parts))
		for _, p := range parts {
			out = append(out, parseScalar(strings.TrimSpace(p)))
		}
		return out
	}
	lower := strings.ToLower(v)
	switch lower {
	case "true":
		return true
	case "false":
		return false
	case "null", "~":
		return nil
	}
	return v
}

func splitTopLevel(s string, sep byte) []string {
	var parts []string
	var b strings.Builder
	inSingle, inDouble := false, false
	depth := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '\'' && !inDouble {
			inSingle = !inSingle
		} else if c == '"' && !inSingle {
			inDouble = !inDouble
		} else if !inSingle && !inDouble {
			if c == '[' || c == '{' {
				depth++
			} else if c == ']' || c == '}' {
				if depth > 0 {
					depth--
				}
			} else if c == sep && depth == 0 {
				parts = append(parts, b.String())
				b.Reset()
				continue
			}
		}
		b.WriteByte(c)
	}
	parts = append(parts, b.String())
	return parts
}

var fmKeyRe = regexp.MustCompile(`^([^\s:#][^:]*?)\s*:\s*(.*)$`)

func normalizeParseNewlines(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	return s
}

func ParseFrontmatter(content string) (*Frontmatter, error) {
	content = normalizeParseNewlines(content)
	fm := &Frontmatter{Fields: make(map[string]any)}
	if !strings.HasPrefix(content, "---\n") && content != "---" {
		fm.BodyStart = 0
		return fm, nil
	}
	lines := strings.Split(content, "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "---" {
		fm.BodyStart = 0
		return fm, nil
	}
	end := -1
	for i := 1; i < len(lines); i++ {
		t := strings.TrimSpace(lines[i])
		if t == "---" || t == "..." {
			end = i
			break
		}
	}
	if end < 0 {
		return fm, fmt.Errorf("frontmatter is not closed")
	}
	fm.Has = true
	fm.StartLine = 1
	fm.EndLine = end + 1
	fm.Lines = lines[1:end]
	fm.BodyStart = end + 1
	for i, raw := range fm.Lines {
		lineNo := i + 2
		if strings.TrimSpace(raw) == "" || strings.HasPrefix(strings.TrimSpace(raw), "#") {
			continue
		}
		if strings.HasPrefix(raw, " ") || strings.HasPrefix(raw, "\t") {
			if len(fm.Fields) == 0 {
				return fm, fmt.Errorf("line %d: indented line without parent key", lineNo)
			}
			continue
		}
		m := fmKeyRe.FindStringSubmatch(raw)
		if m == nil {
			return fm, fmt.Errorf("line %d: invalid frontmatter line", lineNo)
		}
		key := strings.TrimSpace(m[1])
		valRaw := stripYAMLComment(m[2])
		valTrim := strings.TrimSpace(valRaw)
		if valTrim == "|" || valTrim == ">" || valTrim == "|-" || valTrim == ">-" {
			var block []string
			j := i + 1
			for ; j < len(fm.Lines); j++ {
				l := fm.Lines[j]
				if strings.TrimSpace(l) == "" {
					block = append(block, "")
					continue
				}
				if !strings.HasPrefix(l, " ") && !strings.HasPrefix(l, "\t") {
					break
				}
				block = append(block, strings.TrimSpace(l))
			}
			if valTrim[0] == '>' {
				fm.Fields[key] = strings.Join(block, " ")
			} else {
				fm.Fields[key] = strings.Join(block, "\n")
			}
			for ; i+1 < j; i++ {
			}
			continue
		}
		if valTrim == "" {
			var list []any
			for j := i + 1; j < len(fm.Lines); j++ {
				l := fm.Lines[j]
				if strings.TrimSpace(l) == "" || strings.HasPrefix(strings.TrimSpace(l), "#") {
					continue
				}
				if !strings.HasPrefix(l, " ") && !strings.HasPrefix(l, "\t") {
					break
				}
				lt := strings.TrimSpace(l)
				if strings.HasPrefix(lt, "- ") || lt == "-" {
					item := strings.TrimSpace(strings.TrimPrefix(lt, "-"))
					list = append(list, parseScalar(stripYAMLComment(item)))
					continue
				}
				// nested map, keep as raw key/value in map
				if m2 := fmKeyRe.FindStringSubmatch(lt); m2 != nil {
					if list == nil {
						if mp, ok := fm.Fields[key].(map[string]any); ok {
							mp[strings.TrimSpace(m2[1])] = parseScalar(stripYAMLComment(m2[2]))
						} else {
							mp = map[string]any{}
							mp[strings.TrimSpace(m2[1])] = parseScalar(stripYAMLComment(m2[2]))
							fm.Fields[key] = mp
						}
					}
				}
				i = j
			}
			if _, isMap := fm.Fields[key].(map[string]any); !isMap {
				if list == nil {
					fm.Fields[key] = nil
				} else {
					fm.Fields[key] = list
				}
			}
			continue
		}
		fm.Fields[key] = parseScalar(valTrim)
	}
	return fm, nil
}

func fieldLines(fm *Frontmatter, key string) (start, end int, ok bool) {
	if fm == nil || !fm.Has {
		return 0, 0, false
	}
	base := fm.StartLine + 1
	prefix := key + ":"
	for i, line := range fm.Lines {
		if strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") {
			continue
		}
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, prefix) && (len(trim) == len(prefix) || trim[len(prefix)] == ' ' || trim[len(prefix)] == '\t') {
			start = base + i
			end = start
			for j := i + 1; j < len(fm.Lines); j++ {
				l := fm.Lines[j]
				if strings.TrimSpace(l) == "" {
					break
				}
				if strings.HasPrefix(l, " ") || strings.HasPrefix(l, "\t") {
					end = base + j
					continue
				}
				break
			}
			return start, end, true
		}
	}
	return 0, 0, false
}

func fieldsToText(fields map[string]any) string {
	if len(fields) == 0 {
		return ""
	}
	keys := make([]string, 0, len(fields))
	for k := range fields {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		b.WriteString(k)
		b.WriteString(": ")
		b.WriteString(fmt.Sprint(fields[k]))
		b.WriteString("\n")
	}
	return b.String()
}

func tagsFromFields(fields map[string]any) []string {
	var out []string
	add := func(v any) {
		switch t := v.(type) {
		case string:
			for _, p := range splitTopLevel(t, ',') {
				p = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(p), "#"))
				if p != "" {
					out = append(out, p)
				}
			}
		case []any:
			for _, it := range t {
				s := strings.TrimSpace(strings.TrimPrefix(fmt.Sprint(it), "#"))
				if s != "" {
					out = append(out, s)
				}
			}
		case []string:
			for _, s := range t {
				s = strings.TrimSpace(strings.TrimPrefix(s, "#"))
				if s != "" {
					out = append(out, s)
				}
			}
		}
	}
	if v, ok := fields["tags"]; ok {
		add(v)
	}
	if v, ok := fields["tag"]; ok {
		add(v)
	}
	return uniqueStrings(out)
}

func uniqueStrings(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range in {
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

var inlineTagRe = regexp.MustCompile(`(?:^|\s)#([\p{L}\p{N}_/-]+)`)

func extractTags(content string, fm *Frontmatter) []string {
	var tags []string
	if fm != nil {
		tags = append(tags, tagsFromFields(fm.Fields)...)
	}
	bodyStart := 0
	if fm != nil && fm.Has {
		lines := strings.Split(content, "\n")
		if fm.EndLine < len(lines) {
			bodyStart = fm.EndLine
		} else {
			bodyStart = len(lines)
		}
	}
	lines := strings.Split(content, "\n")
	inFence := false
	fenceChar := byte(0)
	fenceLen := 0
	for i := bodyStart; i < len(lines); i++ {
		line := lines[i]
		if ok, ch, ln := fenceDelimiter(line); ok {
			if !inFence {
				inFence, fenceChar, fenceLen = true, ch, ln
			} else if ch == fenceChar && ln >= fenceLen {
				inFence = false
			}
			continue
		}
		if inFence {
			continue
		}
		segments := stripInlineCode(line)
		for _, seg := range segments {
			for _, m := range inlineTagRe.FindAllStringSubmatch(seg, -1) {
				t := strings.TrimSpace(m[1])
				if t != "" {
					tags = append(tags, t)
				}
			}
		}
	}
	return uniqueStrings(tags)
}

func stripInlineCode(line string) []string {
	var out []string
	var cur strings.Builder
	inCode := false
	ticks := 0
	i := 0
	for i < len(line) {
		if line[i] == '`' {
			j := i
			for j < len(line) && line[j] == '`' {
				j++
			}
			n := j - i
			if !inCode {
				out = append(out, cur.String())
				cur.Reset()
				inCode = true
				ticks = n
			} else if n == ticks {
				inCode = false
				ticks = 0
			}
			i = j
			continue
		}
		if !inCode {
			cur.WriteByte(line[i])
		}
		i++
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	if len(out) == 0 && cur.Len() == 0 && inCode == false {
		return []string{""}
	}
	return out
}

func fenceDelimiter(line string) (bool, byte, int) {
	trimmed := strings.TrimLeft(line, " ")
	if len(line)-len(trimmed) > 3 {
		return false, 0, 0
	}
	if len(trimmed) < 3 {
		return false, 0, 0
	}
	ch := trimmed[0]
	if ch != '`' && ch != '~' {
		return false, 0, 0
	}
	n := 0
	for n < len(trimmed) && trimmed[n] == ch {
		n++
	}
	if n < 3 {
		return false, 0, 0
	}
	if ch == '`' && strings.ContainsRune(trimmed[n:], '`') {
		return false, 0, 0
	}
	return true, ch, n
}

func fenceInfo(line string) (open bool, ch byte, n int, lang string) {
	ok, c, l := fenceDelimiter(line)
	if !ok {
		return false, 0, 0, ""
	}
	trimmed := strings.TrimLeft(line, " ")
	rest := strings.TrimSpace(trimmed[l:])
	return true, c, l, strings.ToLower(strings.TrimSpace(strings.Fields(rest + " ")[0]))
}

func ensureMemoryFrontmatter(content, agentID string, now time.Time) (string, error) {
	ts := shanghaiTimeString(now)
	lines := []string{}
	if content != "" {
		lines = strings.Split(content, "\n")
	}
	if len(lines) > 0 && strings.TrimSpace(lines[0]) == "---" {
		end := -1
		for i := 1; i < len(lines); i++ {
			if strings.TrimSpace(lines[i]) == "---" {
				end = i
				break
			}
		}
		if end > 0 {
			inner := lines[1:end]
			has := map[string]bool{}
			replaceField := func(key, val string) {
				prefix := key + ":"
				for i, l := range inner {
					if strings.HasPrefix(l, " ") || strings.HasPrefix(l, "\t") {
						continue
					}
					t := strings.TrimSpace(l)
					if strings.HasPrefix(t, prefix) && (len(t) == len(prefix) || t[len(prefix)] == ' ' || t[len(prefix)] == '\t') {
						has[key] = true
						rest := strings.TrimSpace(t[len(prefix):])
						comment := ""
						if idx := strings.Index(rest, " #"); idx >= 0 {
							comment = rest[idx:]
						}
						if key == "updated" || key == "agent_id" {
							inner[i] = key + ": " + val + comment
						}
						return
					}
				}
			}
			replaceField("agent_id", agentID)
			replaceField("created", ts)
			replaceField("updated", ts)
			var add []string
			if !has["agent_id"] {
				add = append(add, "agent_id: "+agentID)
			}
			if !has["created"] {
				add = append(add, "created: "+ts)
			}
			if !has["updated"] {
				add = append(add, "updated: "+ts)
			}
			if !has["tags"] {
				_, _, ok := fieldLinesIn(inner, "tags")
				if !ok {
					add = append(add, "tags: []")
				}
			}
			if !has["source"] {
				_, _, ok := fieldLinesIn(inner, "source")
				if !ok {
					add = append(add, "source: mcp")
				}
			}
			inner = append(inner, add...)
			out := []string{"---"}
			out = append(out, inner...)
			out = append(out, "---")
			out = append(out, lines[end+1:]...)
			return strings.Join(out, "\n"), nil
		}
	}
	fm := []string{
		"---",
		"agent_id: " + agentID,
		"created: " + ts,
		"updated: " + ts,
		"tags: []",
		"source: mcp",
		"---",
	}
	if content != "" {
		fm = append(fm, content)
	}
	return strings.Join(fm, "\n"), nil
}

func fieldLinesIn(inner []string, key string) (int, int, bool) {
	prefix := key + ":"
	for i, l := range inner {
		if strings.HasPrefix(l, " ") || strings.HasPrefix(l, "\t") {
			continue
		}
		t := strings.TrimSpace(l)
		if strings.HasPrefix(t, prefix) && (len(t) == len(prefix) || t[len(prefix)] == ' ' || t[len(prefix)] == '\t') {
			return i, i, true
		}
	}
	return 0, 0, false
}

func isMemoryPath(rel string) bool {
	low := strings.ToLower(rel)
	return strings.HasPrefix(low, "ai/记忆/agents/") || strings.HasPrefix(low, "ai/记忆/shared/")
}

func memoryPathAllowed(rel, agentID string) bool {
	low := strings.ToLower(rel)
	prefix := "ai/记忆/agents/"
	if strings.HasPrefix(low, prefix) {
		rest := rel[len("AI/记忆/agents/"):]
		if rest == "" {
			return false
		}
		first := rest
		if idx := strings.Index(rest, "/"); idx >= 0 {
			first = rest[:idx]
		}
		return first == agentID
	}
	return true
}

var secretPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----`),
	regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{16,}\b`),
	regexp.MustCompile(`\b(?:gh[pousr]_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,})\b`),
	regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`),
	regexp.MustCompile(`\bxox[baprs]-[A-Za-z0-9-]{10,}\b`),
	regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{30,}\b`),
	regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}`),
	regexp.MustCompile(`(?i)\b(?:api[_-]?key|auth[_-]?token|access[_-]?token|secret[_-]?key|password)\s*[:=]\s*["']?[A-Za-z0-9_\-+/=]{12,}`),
}

func looksLikeSecretContent(content string) bool {
	for _, re := range secretPatterns {
		if re.MatchString(content) {
			return true
		}
	}
	for _, tok := range strings.Fields(content) {
		t := strings.Trim(tok, "\"'`.,;:()[]{}<>")
		if len(t) >= 32 && isHighEntropyToken(t) {
			return true
		}
	}
	return false
}

func isHighEntropyToken(t string) bool {
	hasLower, hasUpper, hasDigit := false, false, false
	for _, r := range t {
		switch {
		case r >= 'a' && r <= 'z':
			hasLower = true
		case r >= 'A' && r <= 'Z':
			hasUpper = true
		case r >= '0' && r <= '9':
			hasDigit = true
		case r == '+' || r == '/' || r == '=' || r == '_' || r == '-' || r == '.':
		default:
			return false
		}
	}
	if len(t) == 64 || len(t) == 40 {
		if hasDigit && (hasLower || hasUpper) && countClasses(t) >= 2 {
			if len(t) == 64 && hasLower && hasUpper && hasDigit {
				return true
			}
			if len(t) == 40 && hasLower && hasDigit && !hasUpper {
				return entropy(t) > 3.0
			}
		}
	}
	return hasLower && hasUpper && hasDigit && len(t) >= 32 && entropy(t) > 3.5
}

func countClasses(s string) int {
	c := 0
	if strings.ContainsAny(s, "abcdefghijklmnopqrstuvwxyz") {
		c++
	}
	if strings.ContainsAny(s, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") {
		c++
	}
	if strings.ContainsAny(s, "0123456789") {
		c++
	}
	return c
}

func entropy(s string) float64 {
	if len(s) == 0 {
		return 0
	}
	counts := map[rune]int{}
	runes := []rune(s)
	for _, r := range runes {
		counts[r]++
	}
	var e float64
	n := float64(len(runes))
	for _, c := range counts {
		p := float64(c) / n
		e -= p * log2(p)
	}
	return e
}

func log2(x float64) float64 {
	// small local implementation to avoid extra imports at call sites
	if x <= 0 {
		return 0
	}
	const ln2 = 0.6931471805599453
	y := 0.0
	for x >= 2 {
		x /= 2
		y++
	}
	for x < 1 {
		x *= 2
		y--
	}
	z := (x - 1) / (x + 1)
	z2 := z * z
	sum := 0.0
	term := z
	for k := 1; k <= 21; k += 2 {
		sum += term / float64(k)
		term *= z2
	}
	return y + 2*sum/ln2
}

type ValidateIssue struct {
	Line    int    `json:"line"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

var allowedMermaidTypes = map[string]bool{
	"flowchart": true, "graph": true, "sequencediagram": true, "classdiagram": true,
	"statediagram": true, "statediagram-v2": true, "erdiagram": true, "gantt": true,
	"pie": true, "journey": true, "gitgraph": true, "mindmap": true, "timeline": true,
}

var taskLineRe = regexp.MustCompile(`^\s*(?:[-*+]|\d+\.)\s+\[[ xX/\-]\]\s+`)

func ValidateNoteContent(content string, fileList []string) []ValidateIssue {
	var issues []ValidateIssue
	add := func(line int, code, msg string) {
		issues = append(issues, ValidateIssue{Line: line, Code: code, Message: msg})
	}
	if len(content) > 8<<20 {
		add(1, "size", "note exceeds 8MB limit")
	}
	if bytes.HasPrefix([]byte(content), []byte("\xef\xbb\xbf")) {
		add(1, "bom", "UTF-8 BOM is not allowed")
	}
	if !utf8.ValidString(content) {
		add(1, "encoding", "content is not valid UTF-8")
		return issues
	}
	if strings.Contains(content, "\r\n") {
		add(1, "newline", "CRLF line ending found; LF required")
	}
	lines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
	for i, l := range lines {
		if strings.Contains(l, "\r") {
			add(i+1, "newline", "CR line ending found; LF required")
			break
		}
	}
	fm, fmErr := ParseFrontmatter(content)
	if fmErr != nil {
		add(2, "frontmatter", "frontmatter parse error: "+fmErr.Error())
	}
	bodyStart := 0
	if fm != nil && fm.Has {
		bodyStart = fm.EndLine
	}
	fenceOpen := false
	var fenceLine int
	fenceChar := byte(0)
	fenceLen := 0
	fenceLang := ""
	fenceContentLines := []string{}
	for i := bodyStart; i < len(lines); i++ {
		line := lines[i]
		trimmed := strings.TrimLeft(line, " ")
		if len(line)-len(trimmed) <= 3 && len(trimmed) >= 3 && (trimmed[0] == '`' || trimmed[0] == '~') {
			ch := trimmed[0]
			n := 0
			for n < len(trimmed) && trimmed[n] == ch {
				n++
			}
			rest := strings.TrimSpace(trimmed[n:])
			closed := n >= 3 && (ch != '`' || !strings.ContainsRune(rest, '`')) && rest == ""
			if n >= 3 && (ch != '`' || !strings.ContainsRune(trimmed[n:], '`')) {
				if !fenceOpen {
					if ch == '`' && strings.ContainsRune(rest, '`') {
						// not a fence
					} else {
						fenceOpen = true
						fenceLine = i + 1
						fenceChar = ch
						fenceLen = n
						fenceLang = strings.ToLower(strings.TrimSpace(strings.Fields(rest + " ")[0]))
						fenceContentLines = nil
						continue
					}
				} else if closed && ch == fenceChar && n >= fenceLen {
					if fenceLang == "mermaid" {
						first := ""
						for _, fl := range fenceContentLines {
							if strings.TrimSpace(fl) != "" {
								first = strings.TrimSpace(fl)
								break
							}
						}
						if first == "" {
							add(fenceLine, "mermaid", "empty mermaid diagram")
						} else {
							dtype := strings.ToLower(strings.Fields(first + " ")[0])
							dtype = strings.TrimSuffix(dtype, ";")
							if !allowedMermaidTypes[dtype] {
								add(fenceLine, "mermaid", "unsupported mermaid diagram type: "+dtype)
							}
						}
					}
					fenceOpen = false
					fenceLang = ""
					fenceContentLines = nil
					continue
				}
			}
		}
		if fenceOpen {
			fenceContentLines = append(fenceContentLines, line)
			continue
		}
		if taskLineRe.MatchString(line) {
			for _, sym := range []string{"📅", "⏳", "🛫", "✅"} {
				idx := 0
				for {
					pos := strings.Index(line[idx:], sym)
					if pos < 0 {
						break
					}
					absPos := idx + pos
					after := line[absPos+len(sym):]
					after = strings.TrimLeft(after, " \t")
					field := after
					if sp := strings.IndexAny(field, " \t"); sp >= 0 {
						field = field[:sp]
					}
					field = strings.TrimRight(field, ".,;，。；")
					if field == "" {
						add(i+1, "task_date", "missing date after "+sym)
					} else if _, err := time.Parse("2006-01-02", field); err != nil || len(field) != 10 {
						add(i+1, "task_date", "invalid date after "+sym+": "+field)
					}
					idx = absPos + len(sym)
				}
			}
		}
		for _, seg := range stripInlineCode(line) {
			re := regexp.MustCompile(`!?\[\[([^\[\]]+)\]\]`)
			for _, m := range re.FindAllStringSubmatch(seg, -1) {
				inner := m[1]
				if idx := strings.IndexByte(inner, '|'); idx >= 0 {
					inner = inner[:idx]
				}
				if idx := strings.IndexByte(inner, '#'); idx >= 0 {
					inner = inner[:idx]
				}
				target := strings.TrimSpace(inner)
				if target == "" || strings.Contains(target, "<%") {
					continue
				}
				if !wikilinkTargetExists(target, fileList) {
					add(i+1, "wikilink", "unresolved wikilink: "+target)
				}
			}
		}
	}
	if fenceOpen {
		add(fenceLine, "fence", "unclosed code fence")
	}
	return issues
}

func wikilinkTargetExists(target string, files []string) bool {
	tNorm := normalizeFullwidthLower(normalizeNFC(strings.TrimSpace(target)))
	tNorm = strings.TrimPrefix(tNorm, "./")
	for _, f := range files {
		fn := normalizeFullwidthLower(normalizeNFC(f))
		base := fn
		if i := strings.LastIndexByte(fn, '/'); i >= 0 {
			base = fn[i+1:]
		}
		if strings.Contains(tNorm, "/") {
			if fn == tNorm || fn == tNorm+".md" {
				return true
			}
		} else {
			if base == tNorm || base == tNorm+".md" {
				return true
			}
			if strings.HasSuffix(base, "."+tNorm) {
				return true
			}
			if strings.TrimSuffix(base, ".md") == tNorm {
				return true
			}
		}
	}
	return false
}

func gateWriteValidation(content string) *AppError {
	issues := ValidateNoteContent(content, nil)
	for _, is := range issues {
		switch is.Code {
		case "bom", "encoding", "newline", "size", "frontmatter", "fence", "mermaid", "task_date":
			return errf(ErrValidationFailed, "%s at line %d: %s", is.Code, is.Line, is.Message)
		}
	}
	return nil
}

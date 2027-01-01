package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const mcpProtocolVersion = "2025-06-18"

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      any             `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcResponse struct {
	JSONRPC string    `json:"jsonrpc"`
	ID      any       `json:"id"`
	Result  any       `json:"result,omitempty"`
	Error   *rpcError `json:"error,omitempty"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(b)
}

func writeRPCError(w http.ResponseWriter, httpStatus int, id any, code int, msg string) {
	writeJSON(w, httpStatus, rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: code, Message: msg}})
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/mcp":
		s.handleMCP(w, r)
	case "/healthz":
		s.handleHealthz(w, r)
	default:
		http.NotFound(w, r)
	}
}

func extractBearer(r *http.Request) string {
	h := strings.TrimSpace(r.Header.Get("Authorization"))
	if h == "" {
		return ""
	}
	parts := strings.Fields(h)
	if len(parts) == 2 && strings.EqualFold(parts[0], "Bearer") {
		return parts[1]
	}
	return ""
}

func (s *Server) authenticateRequest(r *http.Request, tool string) (*TokenAgent, bool) {
	tok := extractBearer(r)
	agent, fail := s.tokens.Authenticate(tok)
	if agent == nil {
		prefix := ""
		aid := "unauthenticated"
		if fail != nil {
			prefix = fail.TokenPrefix
			if fail.AgentID != "" {
				aid = fail.AgentID
			}
		}
		s.audit.Log(AuditEntry{AgentID: aid, TokenPrefix: prefix, Tool: tool, Result: "unauthorized"})
		return nil, false
	}
	return agent, true
}

func (s *Server) handleHealthz(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET")
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	if _, ok := s.authenticateRequest(r, "healthz"); !ok {
		w.Header().Set("WWW-Authenticate", `Bearer realm="obsidian-hub"`)
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "unauthorized"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	code, payload := s.healthPayload(ctx, s.cfg.BindAddr)
	writeJSON(w, code, payload)
}

func (s *Server) handleMCP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
		if !validOrigin(origin) {
			s.audit.Log(AuditEntry{AgentID: "unknown", Tool: "mcp", Result: "forbidden_origin"})
			writeJSON(w, http.StatusForbidden, map[string]any{"error": "forbidden origin"})
			return
		}
	}
	agent, ok := s.authenticateRequest(r, "mcp")
	if !ok {
		w.Header().Set("WWW-Authenticate", `Bearer realm="obsidian-hub"`)
		writeRPCError(w, http.StatusUnauthorized, nil, -32001, "Unauthorized")
		return
	}
	release, ok := s.acqAgentSlot(agent.AgentID)
	if !ok {
		s.audit.Log(AuditEntry{AgentID: agent.AgentID, Tool: "mcp", Result: "rate_limited"})
		w.Header().Set("Retry-After", "1")
		writeRPCError(w, http.StatusTooManyRequests, nil, -32000, "TOO_MANY_REQUESTS: per-agent concurrency limit exceeded")
		return
	}
	defer release()
	accept := r.Header.Get("Accept")
	if !acceptsJSONHeader(accept) {
		s.audit.Log(AuditEntry{AgentID: agent.AgentID, Tool: "mcp", Result: "bad_accept"})
		writeRPCError(w, http.StatusNotAcceptable, nil, -32600, "Accept must include application/json")
		return
	}
	limited := http.MaxBytesReader(w, r.Body, s.cfg.MaxRequestBytes)
	body, err := io.ReadAll(limited)
	if err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			s.audit.Log(AuditEntry{AgentID: agent.AgentID, Tool: "mcp", Result: ErrPayloadTooLarge})
			writeRPCError(w, http.StatusRequestEntityTooLarge, nil, -32600, "PAYLOAD_TOO_LARGE: request body exceeds 4MB")
			return
		}
		writeRPCError(w, http.StatusBadRequest, nil, -32700, "Parse error")
		return
	}
	var req rpcRequest
	if err := json.Unmarshal(body, &req); err != nil {
		writeRPCError(w, http.StatusBadRequest, nil, -32700, "Parse error: malformed JSON")
		return
	}
	if req.Method == "" {
		writeRPCError(w, http.StatusBadRequest, req.ID, -32600, "Invalid Request")
		return
	}
	if req.Method == "initialize" {
		s.handleInitialize(w, r, agent, &req)
		return
	}
	sessionID := strings.TrimSpace(r.Header.Get("Mcp-Session-Id"))
	if !s.validSession(sessionID, agent.AgentID) {
		s.audit.Log(AuditEntry{AgentID: agent.AgentID, Tool: req.Method, Result: "invalid_session"})
		writeRPCError(w, http.StatusBadRequest, req.ID, -32600, "Invalid or missing Mcp-Session-Id")
		return
	}
	if pv := strings.TrimSpace(r.Header.Get("MCP-Protocol-Version")); pv != "" && pv != mcpProtocolVersion {
		s.audit.Log(AuditEntry{AgentID: agent.AgentID, Tool: req.Method, Result: "protocol_mismatch"})
		writeRPCError(w, http.StatusBadRequest, req.ID, -32600, "Unsupported MCP-Protocol-Version: "+pv)
		return
	}
	if strings.HasPrefix(req.Method, "notifications/") {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	switch req.Method {
	case "ping":
		writeJSON(w, http.StatusOK, rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{}})
	case "tools/list":
		writeJSON(w, http.StatusOK, rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{"tools": toolList()}})
	case "tools/call":
		s.handleToolsCall(w, r, agent, &req)
	default:
		writeRPCError(w, http.StatusOK, req.ID, -32601, "Method not found")
	}
}

func (s *Server) handleInitialize(w http.ResponseWriter, r *http.Request, agent *TokenAgent, req *rpcRequest) {
	var params struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	if len(req.Params) > 0 {
		_ = json.Unmarshal(req.Params, &params)
	}
	if params.ProtocolVersion != "" && params.ProtocolVersion != mcpProtocolVersion {
		writeRPCError(w, http.StatusOK, req.ID, -32602, "Unsupported protocol version")
		return
	}
	sid := s.newSession(agent.AgentID)
	w.Header().Set("Mcp-Session-Id", sid)
	w.Header().Set("MCP-Protocol-Version", mcpProtocolVersion)
	result := map[string]any{
		"protocolVersion": mcpProtocolVersion,
		"capabilities": map[string]any{
			"tools": map[string]any{"listChanged": false},
		},
		"serverInfo": map[string]any{
			"name":    "obsidian-hub-mcp",
			"version": "1.0.0",
		},
	}
	s.audit.Log(AuditEntry{AgentID: agent.AgentID, Tool: "initialize", Result: "ok"})
	writeJSON(w, http.StatusOK, rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: result})
}

func (s *Server) handleToolsCall(w http.ResponseWriter, r *http.Request, agent *TokenAgent, req *rpcRequest) {
	var params struct {
		Name      string         `json:"name"`
		Arguments map[string]any `json:"arguments"`
	}
	if err := json.Unmarshal(req.Params, &params); err != nil {
		writeRPCError(w, http.StatusOK, req.ID, -32602, "Invalid params")
		return
	}
	if params.Arguments == nil {
		params.Arguments = map[string]any{}
	}
	if _, ok := toolSchemas[params.Name]; !ok {
		writeRPCError(w, http.StatusOK, req.ID, -32602, "Unknown tool: "+params.Name)
		return
	}
	ctx, cancel := s.withTimeout(r.Context())
	defer cancel()
	result, appErr, oldSHA, newSHA, auditPath := s.callTool(ctx, agent, params.Name, params.Arguments)
	auditRes := "ok"
	if appErr != nil {
		auditRes = appErr.Code
		if strings.Contains(appErr.Message, "suspected secret") {
			auditRes = "blocked_secret"
		}
	}
	if auditPath == "" {
		auditPath = extractAuditPath(params.Arguments)
	}
	auditPath = sanitizeAuditPath(auditPath)
	s.audit.Log(AuditEntry{
		AgentID: agent.AgentID, Tool: params.Name, Path: auditPath,
		Result: auditRes, OldSHA: oldSHA, NewSHA: newSHA,
	})
	var toolResult map[string]any
	if appErr != nil {
		structured := map[string]any{"error": appErr.Code, "code": appErr.Code, "message": appErr.Message}
		toolResult = map[string]any{
			"content":           []map[string]any{{"type": "text", "text": appErr.Error()}},
			"structuredContent": structured,
			"isError":           true,
		}
	} else {
		rb, err := json.Marshal(result)
		if err != nil {
			structured := map[string]any{"error": ErrValidationFailed, "code": ErrValidationFailed, "message": "failed to encode result"}
			toolResult = map[string]any{
				"content":           []map[string]any{{"type": "text", "text": ErrValidationFailed + ": failed to encode result"}},
				"structuredContent": structured,
				"isError":           true,
			}
		} else {
			candidate := rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{
				"content":           []map[string]any{{"type": "text", "text": string(rb)}},
				"structuredContent": result,
				"isError":           false,
			}}
			full, merr := json.Marshal(candidate)
			if merr != nil || int64(len(full)) > s.cfg.MaxResponseBytes {
				code := ErrPayloadTooLarge
				msg := code + ": response exceeds 8MB limit"
				toolResult = map[string]any{
					"content":           []map[string]any{{"type": "text", "text": msg}},
					"structuredContent": map[string]any{"error": code, "code": code, "message": "response exceeds 8MB limit"},
					"isError":           true,
				}
			} else {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write(full)
				return
			}
		}
	}
	writeJSON(w, http.StatusOK, rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: toolResult})
}

func extractAuditPath(args map[string]any) string {
	for _, k := range []string{"path", "from", "to"} {
		if v, ok := args[k]; ok {
			if s, ok := v.(string); ok && s != "" {
				return s
			}
		}
	}
	return ""
}

func (s *Server) callTool(ctx context.Context, agent *TokenAgent, name string, args map[string]any) (map[string]any, *AppError, string, string, string) {
	if err := ctx.Err(); err != nil {
		return nil, errf(ErrValidationFailed, "request timeout"), "", "", extractAuditPath(args)
	}
	needScope := func(scope string) *AppError {
		if !agent.HasScope(scope) {
			return errf(ErrForbidden, "%s scope required", scope)
		}
		return nil
	}
	switch name {
	case "obsidian_status":
		if e := needScope("read"); e != nil {
			return nil, e, "", "", ""
		}
		res, aerr, p, nsha := s.statusTool(ctx, agent, args)
		return res, aerr, "", nsha, p
	case "obsidian_list_notes":
		if e := needScope("read"); e != nil {
			return nil, e, "", "", getString(args, "path")
		}
		res, aerr, p, nsha := s.listNotes(agent, args)
		return res, aerr, "", nsha, p
	case "obsidian_read_note":
		if e := needScope("read"); e != nil {
			return nil, e, "", "", getString(args, "path")
		}
		res, aerr, p, nsha := s.readNote(agent, args)
		return res, aerr, "", nsha, p
	case "obsidian_search":
		if e := needScope("read"); e != nil {
			return nil, e, "", "", getString(args, "path_prefix")
		}
		res, aerr, p := s.searchTool(ctx, agent, args)
		return res, aerr, "", "", p
	case "obsidian_recent":
		if e := needScope("read"); e != nil {
			return nil, e, "", "", ""
		}
		res, aerr, p, nsha := s.recentNotes(agent, args)
		return res, aerr, "", nsha, p
	case "obsidian_backlinks":
		if e := needScope("read"); e != nil {
			return nil, e, "", "", getString(args, "path")
		}
		res, aerr, p, nsha := s.backlinks(agent, args)
		return res, aerr, "", nsha, p
	case "obsidian_tags":
		if e := needScope("read"); e != nil {
			return nil, e, "", "", ""
		}
		res, aerr, p, nsha := s.tagsSummary(agent, args)
		return res, aerr, "", nsha, p
	case "obsidian_create_note":
		if e := needScope("write"); e != nil {
			return nil, e, "", "", getString(args, "path")
		}
		res, aerr, p, nsha := s.createNote(agent, args)
		return res, aerr, "", nsha, p
	case "obsidian_append_note":
		if e := needScope("write"); e != nil {
			return nil, e, "", "", getString(args, "path")
		}
		res, aerr, p, nsha := s.appendNote(agent, args)
		return res, aerr, p, nsha, getString(args, "path")
	case "obsidian_patch_note":
		if e := needScope("write"); e != nil {
			return nil, e, "", "", getString(args, "path")
		}
		res, aerr, p, nsha := s.patchNote(agent, args)
		return res, aerr, p, nsha, getString(args, "path")
	case "obsidian_replace_text":
		if e := needScope("write"); e != nil {
			return nil, e, "", "", getString(args, "path")
		}
		res, aerr, p, nsha := s.replaceText(agent, args)
		return res, aerr, p, nsha, getString(args, "path")
	case "obsidian_move_note":
		if e := needScope("write"); e != nil {
			return nil, e, "", "", getString(args, "from")
		}
		res, aerr, p, nsha := s.moveNote(agent, args)
		return res, aerr, p, nsha, getString(args, "from")
	case "obsidian_delete_note":
		if e := needScope("delete"); e != nil {
			return nil, e, "", "", getString(args, "path")
		}
		res, aerr, p, nsha := s.deleteNote(agent, args)
		return res, aerr, p, nsha, getString(args, "path")
	case "obsidian_list_conflicts":
		if e := needScope("read"); e != nil {
			return nil, e, "", "", ""
		}
		res, aerr, p, nsha := s.listConflicts(agent, args)
		return res, aerr, "", nsha, p
	case "obsidian_validate_note":
		if e := needScope("read"); e != nil {
			return nil, e, "", "", getString(args, "path")
		}
		res, aerr, p, nsha := s.validateNote(agent, args)
		return res, aerr, "", nsha, p
	default:
		return nil, errf(ErrValidationFailed, "unknown tool"), "", "", ""
	}
}

func (s *Server) searchTool(ctx context.Context, agent *TokenAgent, args map[string]any) (map[string]any, *AppError, string) {
	query := getString(args, "query")
	tag := getString(args, "tag")
	prefix := strings.TrimSpace(getString(args, "path_prefix"))
	if prefix != "" {
		prefix = strings.TrimSuffix(prefix, "/")
		p, aerr := ValidateRelPath(prefix, false)
		if aerr != nil {
			return nil, aerr, prefix
		}
		prefix = p
		if !agent.AllowsPath(prefix) || !memoryPathAllowed(prefix, agent.AgentID) {
			return nil, errf(ErrForbidden, "access denied"), prefix
		}
	}
	limit := getInt(args, "limit", 20)
	if limit <= 0 || limit > 200 {
		limit = 20
	}
	filterKey := agent.AgentID + ":" + strings.Join(agent.PathPrefixes, ",") + ":" + fmt.Sprint(limit)
	sp := SearchParams{
		Query: query, Tag: tag, PathPrefix: prefix,
		Filter: func(p string) bool {
			return !IsDeniedPath(p, s.cfg.ExcludePrefixes) && agent.AllowsPath(p) && memoryPathAllowed(p, agent.AgentID)
		},
		FilterKey: filterKey,
	}
	offset := 0
	qhash := searchHash(sp, strings.ToLower(strings.TrimPrefix(strings.TrimSpace(tag), "#")), prefix)
	if cur := strings.TrimSpace(getString(args, "cursor")); cur != "" {
		c, err := decodeCursor(cur)
		if err != nil {
			return nil, errf(ErrValidationFailed, "invalid cursor"), prefix
		}
		if c.Q != qhash {
			return nil, errf(ErrValidationFailed, "cursor does not match query"), prefix
		}
		offset = c.O
	}
	page, aerr := s.index.SearchContext(ctx, s.vault, s.cfg.ExcludePrefixes, sp, offset, limit)
	if aerr != nil {
		if ctx.Err() != nil {
			return nil, errf(ErrValidationFailed, "request timeout"), prefix
		}
		return nil, aerr, prefix
	}
	if cur := strings.TrimSpace(getString(args, "cursor")); cur != "" {
		c, _ := decodeCursor(cur)
		if c == nil || c.V != page.Version {
			return nil, errf(ErrValidationFailed, "cursor expired: index version changed"), prefix
		}
		if page.NextCursor != "" {
			c2 := Cursor{V: page.Version, O: offset + len(page.Hits), Q: qhash}
			_ = c2
		}
	}
	if page.NextCursor != "" {
		page.NextCursor = encodeCursor(page.Version, offset+len(page.Hits), qhash)
	}
	return map[string]any{
		"results": page.Hits, "hits": page.Hits, "total": page.Total,
		"count": len(page.Hits), "next_cursor": page.NextCursor,
		"index_version": page.Version,
	}, nil, prefix
}

func acceptsJSONHeader(accept string) bool {
	for _, part := range strings.Split(accept, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		segs := strings.Split(part, ";")
		media := strings.ToLower(strings.TrimSpace(segs[0]))
		if media != "application/json" {
			continue
		}
		q := 1.0
		for _, param := range segs[1:] {
			kv := strings.SplitN(strings.TrimSpace(param), "=", 2)
			if len(kv) == 2 && strings.EqualFold(strings.TrimSpace(kv[0]), "q") {
				if v, err := strconv.ParseFloat(strings.TrimSpace(kv[1]), 64); err == nil {
					q = v
				}
			}
		}
		if q > 0 {
			return true
		}
	}
	return false
}

func validOrigin(origin string) bool {
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return false
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host == "" {
		return false
	}
	if host == "localhost" || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") ||
		strings.HasSuffix(host, ".ts.net") || strings.HasSuffix(host, ".tailscale.net") || host == "obsidian-hub" {
		return true
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	if ip.IsLoopback() {
		return true
	}
	if ip4 := ip.To4(); ip4 != nil {
		return ip4[0] == 100 && ip4[1] >= 64 && ip4[1] <= 127
	}
	return strings.HasPrefix(strings.ToLower(ip.String()), "fd7a:115c:a1e0:")
}

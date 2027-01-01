package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type SyncthingInfo struct {
	Configured    bool
	Reachable     bool
	DevicesOnline *int
	PendingItems  *int
	LastSyncAt    *string
	State         string
	Error         string
	TopLevel      any
}

func (s *Server) querySyncthing(ctx context.Context) SyncthingInfo {
	info := SyncthingInfo{}
	base := strings.TrimRight(strings.TrimSpace(s.cfg.SyncthingURL), "/")
	if base == "" {
		info.State = "unknown"
		info.TopLevel = "unknown"
		return info
	}
	info.Configured = true
	client := &http.Client{Timeout: 3 * time.Second}
	get := func(p string, out any) error {
		reqCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, base+p, nil)
		if err != nil {
			return err
		}
		if s.cfg.SyncthingAPIKey != "" {
			req.Header.Set("X-API-Key", s.cfg.SyncthingAPIKey)
		}
		resp, err := client.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode >= 400 {
			return fmt.Errorf("status %d", resp.StatusCode)
		}
		b, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
		if err != nil {
			return err
		}
		if out != nil {
			if err := json.Unmarshal(b, out); err != nil {
				return err
			}
		}
		return nil
	}
	var sys map[string]any
	if err := get("/rest/system/status", &sys); err != nil {
		info.Reachable = false
		info.State = "unreachable"
		info.Error = err.Error()
		info.TopLevel = map[string]any{
			"status": "unreachable", "configured": true, "reachable": false,
		}
		return info
	}
	info.Reachable = true
	info.State = "reachable"
	var conns struct {
		Connections map[string]struct {
			Connected bool `json:"connected"`
		} `json:"connections"`
	}
	if err := get("/rest/system/connections", &conns); err == nil && conns.Connections != nil {
		online := 0
		for _, c := range conns.Connections {
			if c.Connected {
				online++
			}
		}
		info.DevicesOnline = &online
	}
	var folders []struct {
		ID string `json:"id"`
	}
	pendingTotal := 0
	gotPending := false
	deviceIDs := make([]string, 0, len(conns.Connections))
	for id := range conns.Connections {
		deviceIDs = append(deviceIDs, id)
	}
	if err := get("/rest/config/folders", &folders); err == nil {
		for _, f := range folders {
			var st map[string]any
			if err := get("/rest/db/status?folder="+url.QueryEscape(f.ID), &st); err == nil {
				if v, ok := st["needTotalItems"]; ok {
					pendingTotal += intFromAny(v)
				} else {
					pendingTotal += intFromAny(st["needItems"]) + intFromAny(st["needDeletes"]) +
						intFromAny(st["needFiles"]) + intFromAny(st["needDirectories"]) + intFromAny(st["needSymlinks"])
				}
				gotPending = true
			}
			for _, dev := range deviceIDs {
				var comp map[string]any
				q := "/rest/db/completion?folder=" + url.QueryEscape(f.ID) + "&device=" + url.QueryEscape(dev)
				if err := get(q, &comp); err == nil {
					n := intFromAny(comp["needItems"]) + intFromAny(comp["needDeletes"])
					if n > 0 {
						pendingTotal += n
						gotPending = true
					}
				}
			}
		}
	}
	if gotPending {
		info.PendingItems = &pendingTotal
	}
	var stats struct {
		LastFile struct {
			At string `json:"at"`
		} `json:"lastFile"`
	}
	var folderStats map[string]struct {
		LastFile struct {
			At string `json:"at"`
		} `json:"lastFile"`
	}
	if err := get("/rest/stats/folder", &folderStats); err == nil {
		best := ""
		var bestTime time.Time
		for _, fs := range folderStats {
			_ = stats
			if fs.LastFile.At == "" {
				continue
			}
			t, perr := time.Parse(time.RFC3339Nano, fs.LastFile.At)
			if best == "" || (perr == nil && (bestTime.IsZero() || t.After(bestTime))) {
				best = fs.LastFile.At
				bestTime = t
			}
		}
		if best != "" {
			info.LastSyncAt = &best
		}
	}
	if info.LastSyncAt == nil && sys["lastSync"] != nil {
		if v := fmt.Sprint(sys["lastSync"]); v != "" && v != "<nil>" {
			info.LastSyncAt = &v
		}
	}
	top := map[string]any{
		"status": "reachable", "configured": true, "reachable": true,
	}
	if info.DevicesOnline != nil {
		top["devices_online"] = *info.DevicesOnline
	}
	if info.PendingItems != nil {
		top["pending_items"] = *info.PendingItems
	}
	if info.LastSyncAt != nil {
		top["last_sync_at"] = *info.LastSyncAt
	}
	info.TopLevel = top
	return info
}

func intFromAny(v any) int {
	switch t := v.(type) {
	case float64:
		return int(t)
	case int:
		return t
	case json.Number:
		n, _ := t.Int64()
		return int(n)
	case string:
		var n int
		_, _ = fmt.Sscan(t, &n)
		return n
	}
	return 0
}

func (s *Server) buildStatus(ctx context.Context, agent *TokenAgent) map[string]any {
	srvTime, tz := s.timeNowStr()
	st := s.querySyncthing(ctx)
	conflicts := s.scanConflicts(agent)
	if conflicts == nil {
		conflicts = []map[string]any{}
	}
	version, docs, indexing, rebuilt := s.index.Status()
	disk := s.diskPct()
	var diskVal any
	if disk != nil {
		diskVal = *disk
	}
	var pending any
	var lastSync any
	var devicesOnline any
	if st.PendingItems != nil {
		pending = *st.PendingItems
	}
	if st.LastSyncAt != nil {
		lastSync = *st.LastSyncAt
	}
	if st.DevicesOnline != nil {
		devicesOnline = *st.DevicesOnline
	}
	return map[string]any{
		"server_time":    srvTime,
		"timezone":       tz,
		"bound_addr":     s.cfg.BindAddr,
		"vault_dir":      s.vault.Root(),
		"syncthing":      st.TopLevel,
		"pending_items":  pending,
		"conflicts":      len(conflicts),
		"conflict_files": conflicts,
		"last_sync_at":   lastSync,
		"devices_online": devicesOnline,
		"disk_pct":       diskVal,
		"index": map[string]any{
			"status":  map[bool]string{true: "indexing", false: "ready"}[indexing],
			"version": version,
			"docs":    docs,
			"rebuilt": rebuilt,
		},
	}
}

func (s *Server) statusTool(ctx context.Context, agent *TokenAgent, args map[string]any) (map[string]any, *AppError, string, string) {
	return s.buildStatus(ctx, agent), nil, "", ""
}

func (s *Server) healthPayload(ctx context.Context, boundAddr string) (int, map[string]any) {
	srvTime, tz := s.timeNowStr()
	st := s.querySyncthing(ctx)
	conflicts := s.scanConflicts(nil)
	_, docs, indexing, rebuilt := s.index.Status()
	disk := s.diskPct()
	var diskVal any
	if disk != nil {
		diskVal = *disk
	}
	var syncVal any
	if st.Configured && st.Reachable {
		syncVal = st.TopLevel
	}
	var pending any
	if st.PendingItems != nil {
		pending = *st.PendingItems
	}
	var lastSync any
	if st.LastSyncAt != nil {
		lastSync = *st.LastSyncAt
	}
	ok := st.Configured && st.Reachable && len(conflicts) == 0 && !indexing
	tailIPOK := boundIsTailscale(boundAddr)
	status := "ok"
	code := 200
	if !ok || !tailIPOK {
		status = "degraded"
		code = 503
	}
	res := map[string]any{
		"status":          status,
		"syncthing":       syncVal,
		"mcp":             map[string]any{"status": "ok", "bound": boundAddr, "index_docs": docs, "index_indexing": indexing, "index_rebuilt": rebuilt},
		"bound_addr":      boundAddr,
		"tailscale_ip_ok": tailIPOK,
		"last_sync_at":    lastSync,
		"pending_items":   pending,
		"conflicts":       len(conflicts),
		"disk_pct":        diskVal,
		"server_time":     srvTime,
		"timezone":        tz,
	}
	return code, res
}

func boundIsTailscale(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	h := strings.TrimPrefix(strings.TrimSuffix(host, "]"), "[")
	ip := net.ParseIP(h)
	if ip == nil {
		return false
	}
	if ip4 := ip.To4(); ip4 != nil {
		return ip4[0] == 100 && ip4[1] >= 64 && ip4[1] <= 127
	}
	return strings.HasPrefix(strings.ToLower(ip.String()), "fd7a:115c:a1e0:")
}

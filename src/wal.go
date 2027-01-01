package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type WALRecord struct {
	Type           string          `json:"type"`
	AgentID        string          `json:"agent_id"`
	IdempotencyKey string          `json:"idempotency_key"`
	RequestHash    string          `json:"request_hash"`
	Tool           string          `json:"tool"`
	Path           string          `json:"path"`
	OldSHA         string          `json:"old_sha"`
	NewSHA         string          `json:"new_sha"`
	Status         string          `json:"status"`
	Result         json.RawMessage `json:"result,omitempty"`
	Time           string          `json:"time"`
}

type WAL struct {
	mu      sync.Mutex
	path    string
	records map[string]*WALRecord
	now     func() time.Time
}

func NewWAL(stateDir string, now func() time.Time) (*WAL, error) {
	if now == nil {
		now = time.Now
	}
	if err := os.MkdirAll(stateDir, 0750); err != nil {
		return nil, err
	}
	w := &WAL{
		path:    filepath.Join(stateDir, "wal.jsonl"),
		records: make(map[string]*WALRecord),
		now:     now,
	}
	if err := w.load(); err != nil {
		return nil, err
	}
	return w, nil
}

func walKey(agentID, key string) string {
	return agentID + "\x00" + key
}

func (w *WAL) load() error {
	f, err := os.Open(w.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 16*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var r WALRecord
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			continue
		}
		if r.IdempotencyKey == "" {
			continue
		}
		prev := w.records[walKey(r.AgentID, r.IdempotencyKey)]
		if prev == nil || r.RequestHash != prev.RequestHash {
			cp := r
			w.records[walKey(r.AgentID, r.IdempotencyKey)] = &cp
		} else {
			cp := prev
			cp.Status = r.Status
			cp.OldSHA = r.OldSHA
			cp.NewSHA = r.NewSHA
			cp.Path = r.Path
			cp.Tool = r.Tool
			if len(r.Result) > 0 {
				cp.Result = append(json.RawMessage(nil), r.Result...)
			}
			w.records[walKey(r.AgentID, r.IdempotencyKey)] = cp
		}
	}
	return nil
}

func (w *WAL) appendLocked(r WALRecord) error {
	if r.Type == "" {
		r.Type = "wal"
	}
	if r.Time == "" {
		r.Time = formatAuditTime(w.now())
	}
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	f, err := os.OpenFile(w.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0640)
	if err != nil {
		return err
	}
	if _, err := f.Write(b); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

func (w *WAL) Get(agentID, key string) *WALRecord {
	w.mu.Lock()
	defer w.mu.Unlock()
	r, ok := w.records[walKey(agentID, key)]
	if !ok {
		return nil
	}
	cp := *r
	if r.Result != nil {
		cp.Result = append(json.RawMessage(nil), r.Result...)
	}
	return &cp
}

func (w *WAL) Put(agentID, key string, r *WALRecord) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	r.AgentID = agentID
	r.IdempotencyKey = key
	if err := w.appendLocked(*r); err != nil {
		return err
	}
	cp := *r
	if r.Result != nil {
		cp.Result = append(json.RawMessage(nil), r.Result...)
	}
	w.records[walKey(agentID, key)] = &cp
	return nil
}

func (w *WAL) All() []WALRecord {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := make([]WALRecord, 0, len(w.records))
	for _, r := range w.records {
		cp := *r
		if r.Result != nil {
			cp.Result = append(json.RawMessage(nil), r.Result...)
		}
		out = append(out, cp)
	}
	return out
}

func (w *WAL) Reconcile(vault *Vault) error {
	recs := w.All()
	for _, r := range recs {
		if r.Status != "intent" {
			continue
		}
		p, aerr := ValidateRelPath(r.Path, false)
		if aerr != nil {
			r.Status = "aborted"
			_ = w.Put(r.AgentID, r.IdempotencyKey, &r)
			continue
		}
		abs := vault.absJoin(p)
		b, err := os.ReadFile(abs)
		if err != nil {
			r.Status = "aborted"
			_ = w.Put(r.AgentID, r.IdempotencyKey, &r)
			continue
		}
		cur := sha256Hex(b)
		if cur == r.NewSHA {
			r.Status = "done"
		} else {
			r.Status = "aborted"
		}
		_ = w.Put(r.AgentID, r.IdempotencyKey, &r)
	}
	return nil
}

package pluginhost

import (
	"context"
	"encoding/json/v2"
	"sync"

	"github.com/vaayne/dex/internal/api"
)

// Bound the total log memory even when plugins are replaced or removed.
type pluginLogs struct {
	mu      sync.Mutex
	entries [256]struct {
		plugin string
		entry  api.PluginLogEntry
	}
	next int
}

type pluginLogRequest struct {
	Level   api.PluginLogEntryLevel
	Message string
	Fields  map[string]any
}

func (s *Service) writeLog(ctx context.Context, a pluginLogRequest) (bool, error) {
	info, ok := ctx.Value(callContextKey{}).(callInfo)
	if !ok || info.plugin == "" || !a.Level.Valid() || len(a.Message) > 512 {
		return false, nil
	}
	message := info.redact(a.Message)
	if len(a.Fields) > 0 {
		fields, err := json.Marshal(a.Fields)
		if err != nil || len(fields) > 2048 {
			return false, nil
		}
		message += " " + info.redact(string(fields))
	}
	if len(message) > 4096 {
		return false, nil
	}
	logs := &s.logs
	logs.mu.Lock()
	defer logs.mu.Unlock()
	slot := &logs.entries[logs.next]
	slot.plugin = info.plugin
	slot.entry = api.PluginLogEntry{Level: a.Level, Message: message, Timestamp: s.now().UnixMilli()}
	logs.next = (logs.next + 1) % len(logs.entries)
	return true, nil
}

func (s *Service) ListPluginLogs(_ context.Context, req api.ListPluginLogsRequestObject) (api.ListPluginLogsResponseObject, error) {
	out := api.ListPluginLogs200JSONResponse{}
	logs := &s.logs
	logs.mu.Lock()
	defer logs.mu.Unlock()
	for i := range logs.entries {
		slot := &logs.entries[(logs.next+i)%len(logs.entries)]
		if slot.plugin != "" && slot.plugin == req.Name {
			out = append(out, slot.entry)
		}
	}
	return out, nil
}

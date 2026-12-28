package pluginhost

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1" // #nosec G505 -- Required for providers that sign webhook payloads with HMAC-SHA1.
	"crypto/sha256"
	"crypto/sha512"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"hash"
	"sync"
	"uuid"

	"github.com/vaayne/dex/internal/api"
)

// PiG freezes each global namespace and accepts at most one dot in a name.
// Build the nested SDK in the execution VM only. The host checks all arguments.
const pluginSDK = `
const pluginLog = (message) => dexHost.log({level:"info", message:message.message});
for (const level of ["info","warn","error"]) {
 pluginLog[level] = (message, fields) => dexHost.log({level, message, fields});
}
globalThis.dex = {
 ...dexHost,
 log: pluginLog,
 fs: {
  readText: path => dexHost.data({op:"readText", path}),
  readBytes: path => dexHost.data({op:"readBytes", path}),
  writeText: (path, text) => dexHost.data({op:"writeText", path, text}),
  writeBytes: (path, bytes) => dexHost.data({op:"writeBytes", path, bytes}),
  list: (path = ".") => dexHost.data({op:"list", path}),
  stat: path => dexHost.data({op:"stat", path}),
  mkdir: path => dexHost.data({op:"mkdir", path}),
  remove: (path, {recursive = false} = {}) => dexHost.data({op:"remove", path, recursive})
 },
 kv: {
  get: key => dexHost.data({op:"get", key}),
  set: (key, value, {ttlSeconds = 0} = {}) => dexHost.data({op:"set", key, value, ttlSeconds}),
  list: (prefix = "") => dexHost.data({op:"keys", key:prefix}),
  delete: key => dexHost.data({op:"delete", key})
 },
 crypto: {
  hash: (algo, data) => dexHost.hash({algo, data}),
  hmac: (algo, key, data) => dexHost.hmac(typeof key === "string"
    ? {algo, key, data} : {algo, credential: key?.credential, data}),
  randomUUID: () => dexHost.randomUUID({}),
  randomBytes: n => dexHost.randomBytes({n})
 }
};
`

// Data returns the store shared by the VM and management tools.
func (s *Service) Data() *DataStore { return s.data }

type dataRequest struct {
	Op, Path, Key string
	Text          *string
	Bytes         []byte
	Recursive     bool
	Value         jsontext.Value
	TTLSeconds    int64
}

func (s *Service) pluginData(ctx context.Context, a dataRequest) (any, error) {
	info, ok := ctx.Value(callContextKey{}).(callInfo)
	if !ok || info.plugin == "" || s.db == nil {
		return nil, ErrUnavailable
	}
	if info.preview {
		switch a.Op {
		case "readText", "readBytes", "list", "stat", "get", "keys":
		default:
			return nil, invalid("plugin data is read-only during poll preview")
		}
	}
	plugin := info.plugin
	d := s.data
	switch a.Op {
	case "readText":
		return d.ReadText(ctx, plugin, a.Path)
	case "readBytes":
		return d.ReadBytes(ctx, plugin, a.Path)
	case "writeText":
		if a.Text == nil {
			return nil, invalid("supply text")
		}
		return nil, d.WriteText(ctx, plugin, a.Path, *a.Text)
	case "writeBytes":
		if a.Bytes == nil {
			return nil, invalid("supply base64 data")
		}
		return nil, d.WriteBytes(ctx, plugin, a.Path, a.Bytes)
	case "list":
		return d.ListFiles(ctx, plugin, a.Path)
	case "stat":
		return d.Stat(ctx, plugin, a.Path)
	case "mkdir":
		return nil, d.Mkdir(ctx, plugin, a.Path)
	case "remove":
		return nil, d.Remove(ctx, plugin, a.Path, a.Recursive)
	case "get":
		value, err := d.GetKV(ctx, plugin, a.Key)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return value, err
	case "set":
		return nil, d.SetKV(ctx, plugin, a.Key, a.Value, a.TTLSeconds)
	case "keys":
		return d.ListKV(ctx, plugin, a.Key)
	case "delete":
		return nil, d.DeleteKV(ctx, plugin, a.Key)
	default:
		return nil, invalid("unknown plugin data operation")
	}
}

// Bound the total log memory even when plugins are replaced or removed.
type pluginLogs struct {
	mu      sync.Mutex
	entries [256]struct {
		plugin, user string
		entry        api.PluginLogEntry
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
	slot.user = eventUser(ctx)
	slot.entry = api.PluginLogEntry{Level: a.Level, Message: message, Timestamp: s.now().UnixMilli()}
	logs.next = (logs.next + 1) % len(logs.entries)
	return true, nil
}

func (s *Service) ListPluginLogs(ctx context.Context, req api.ListPluginLogsRequestObject) (api.ListPluginLogsResponseObject, error) {
	out := api.ListPluginLogs200JSONResponse{}
	logs := &s.logs
	logs.mu.Lock()
	defer logs.mu.Unlock()
	for i := range logs.entries {
		slot := &logs.entries[(logs.next+i)%len(logs.entries)]
		if slot.plugin != "" && slot.plugin == req.Name && slot.user == eventUser(ctx) {
			out = append(out, slot.entry)
		}
	}
	return out, nil
}

func pluginHash(algo string) (func() hash.Hash, error) {
	switch algo {
	case "sha1":
		return sha1.New, nil
	case "sha256":
		return sha256.New, nil
	case "sha512":
		return sha512.New, nil
	default:
		return nil, errors.New("expected sha1, sha256 or sha512")
	}
}

func hashText(_ context.Context, a struct{ Algo, Data string }) (string, error) {
	newHash, err := pluginHash(a.Algo)
	if err != nil {
		return "", err
	}
	h := newHash()
	h.Write([]byte(a.Data))
	return hex.EncodeToString(h.Sum(nil)), nil
}

type hmacRequest struct {
	Algo, Data string
	Key        *string
	Credential *string
}

func signText(ctx context.Context, a hmacRequest) (string, error) {
	newHash, err := pluginHash(a.Algo)
	if err != nil {
		return "", err
	}
	var key string
	switch {
	case a.Key != nil && a.Credential == nil:
		key = *a.Key
	case a.Key == nil && a.Credential != nil:
		info, _ := ctx.Value(callContextKey{}).(callInfo)
		key = info.credentials[*a.Credential]
		if key == "" {
			return "", errors.New("credential unavailable")
		}
	default:
		return "", errors.New("supply one key or credential handle")
	}
	mac := hmac.New(newHash, []byte(key))
	mac.Write([]byte(a.Data))
	return hex.EncodeToString(mac.Sum(nil)), nil
}

func randomID(context.Context, struct{}) (string, error) { return uuid.NewV4().String(), nil }

func randomBytes(_ context.Context, a struct{ N int }) (string, error) {
	if a.N < 1 || a.N > 65536 {
		return "", errors.New("request 1 to 65536 random bytes")
	}
	b := make([]byte, a.N)
	rand.Read(b)
	return base64.StdEncoding.EncodeToString(b), nil
}

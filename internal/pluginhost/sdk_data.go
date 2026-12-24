package pluginhost

import (
	"context"
	"database/sql"
	"encoding/json/jsontext"
	"errors"
)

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

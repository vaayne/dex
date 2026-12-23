package app

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json/jsontext"
	"errors"
	"slices"
	"strings"

	"github.com/Pi-in-Go/PiG/durable"
	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/pluginhost"
)

type pluginToolScope func(context.Context, engine.TaskContext) error

func pluginManagementTool[A, R any](rt engine.ExtensionRuntime, scope pluginToolScope, name, description string, readOnly bool,
	required []string, fields map[string]any, invoke func(context.Context, A) (R, error)) *durable.ToolRegistration {
	tool := engine.NewContextJSONTool(name, description, engine.ObjectSchema(required, fields), true,
		func(ctx context.Context, call engine.TaskContext, args A) (R, error) {
			if err := scope(ctx, call); err != nil {
				var zero R
				return zero, err
			}
			return invoke(ctx, args)
		}).CLINative(rt.BotID, rt.CLITools, readOnly)
	if !readOnly {
		tool.Replay = durable.ReplayUnsafe
	}
	return tool
}

func pluginManagementExtension(rt engine.ExtensionRuntime, host *pluginhost.Service, scope pluginToolScope) *engine.Extension {
	str := map[string]any{"type": "string"}
	path := map[string]any{"type": "string", "minLength": 1}
	type sourceArgs struct {
		Path    string `json:"path"`
		Content string `json:"content"`
		OldText string `json:"oldText"`
		NewText string `json:"newText"`
	}
	return &engine.Extension{Name: pluginManagement, Tools: append([]*durable.ToolRegistration{
		pluginManagementTool(rt, scope, "plugin_list", "List built-in and installed Plugins, approved permissions, and draft reload status. Set logsFor to include recent logs for one Plugin.", true,
			nil, map[string]any{"logsFor": str}, func(ctx context.Context, args struct {
				LogsFor string `json:"logsFor"`
			}) (any, error) {
				plugins, err := listPluginsForTool(ctx, host)
				if err != nil || args.LogsFor == "" {
					return plugins, err
				}
				logs, err := host.ListPluginLogs(ctx, api.ListPluginLogsRequestObject{Name: args.LogsFor})
				if err != nil {
					return nil, err
				}
				return struct {
					api.ListPlugins200JSONResponse `json:",inline"`
					Logs                           api.ListPluginLogsResponseObject `json:"logs"`
				}{ListPlugins200JSONResponse: plugins, Logs: logs}, nil
			}),
		pluginManagementTool(rt, scope, "plugin_read", "Read a managed Plugin source file or a built-in example at builtin/<name>/index.ts or SDK types at builtin/sdk/index.d.ts.", true,
			[]string{"path"}, map[string]any{"path": path}, func(ctx context.Context, a sourceArgs) (api.PluginSourceFile, error) {
				return host.ReadSourceFile(ctx, a.Path)
			}),
		pluginManagementTool(rt, scope, "plugin_write", "Write a managed Plugin source file and return the reload status and any required permission review.", false,
			[]string{"path", "content"}, map[string]any{"path": path, "content": str}, func(ctx context.Context, a sourceArgs) (api.PluginReloadStatus, error) {
				return host.WriteSourceFile(ctx, a.Path, a.Content)
			}),
		pluginManagementTool(rt, scope, "plugin_edit", "Replace one exact match in a managed Plugin source file and return the reload status.", false,
			[]string{"path", "oldText", "newText"}, map[string]any{"path": path, "oldText": path, "newText": str}, func(ctx context.Context, a sourceArgs) (api.PluginReloadStatus, error) {
				return host.EditSourceFile(ctx, a.Path, a.OldText, a.NewText)
			}),
		pluginManagementTool(rt, scope, "plugin_delete", "Delete an authorized managed source file by path or a whole managed Plugin by its name.", false,
			[]string{"path"}, map[string]any{"path": path}, func(ctx context.Context, a sourceArgs) (any, error) {
				if strings.ContainsAny(a.Path, "/.\\") {
					return host.DeleteSourceFile(ctx, a.Path)
				}
				plugins, err := listPluginsForTool(ctx, host)
				if err != nil {
					return nil, err
				}
				if slices.ContainsFunc(plugins.Builtins, func(p api.PluginPackageView) bool { return p.Manifest.Name == a.Path }) {
					return nil, errors.New("built-in Plugins are read-only")
				}
				_, err = host.DeletePlugin(ctx, api.DeletePluginRequestObject{Name: a.Path})
				return pluginToolStatus("deleted", err)
			}),
	}, pluginDataTools(rt, host, scope)...)}
}

func listPluginsForTool(ctx context.Context, host *pluginhost.Service) (api.ListPlugins200JSONResponse, error) {
	list, err := host.ListPlugins(ctx, api.ListPluginsRequestObject{})
	if err != nil {
		return api.ListPlugins200JSONResponse{}, err
	}
	plugins, ok := list.(api.ListPlugins200JSONResponse)
	if !ok {
		return api.ListPlugins200JSONResponse{}, errors.New("could not list Plugins")
	}
	return plugins, nil
}

type pluginDataArgs struct {
	Plugin        string         `json:"plugin"`
	Kind          string         `json:"kind"`
	Path          string         `json:"path"`
	Key           string         `json:"key"`
	Prefix        string         `json:"prefix"`
	Offset        int64          `json:"offset"`
	Limit         int64          `json:"limit"`
	Content       *string        `json:"content"`
	ContentBase64 *string        `json:"contentBase64"`
	Value         jsontext.Value `json:"value"`
	TTLSeconds    int64          `json:"ttlSeconds"`
	Recursive     bool           `json:"recursive"`
}

func pluginDataTools(rt engine.ExtensionRuntime, host *pluginhost.Service, scope pluginToolScope) []*durable.ToolRegistration {
	str := map[string]any{"type": "string"}
	nonnegative := map[string]any{"type": "integer", "minimum": 0}
	add := func(action, description string, readOnly bool, extra map[string]any,
		files, kv func(context.Context, *pluginhost.DataStore, pluginDataArgs) (any, error)) *durable.ToolRegistration {
		extra["plugin"] = map[string]any{"type": "string", "minLength": 1}
		extra["kind"] = map[string]any{"type": "string", "enum": []string{"fs", "kv"}}
		return pluginManagementTool(rt, scope, "plugin_data_"+action, description, readOnly,
			[]string{"plugin", "kind"}, extra, func(ctx context.Context, a pluginDataArgs) (any, error) {
				store := host.Data()
				if store == nil {
					return nil, pluginhost.ErrUnavailable
				}
				switch a.Kind {
				case "fs":
					return files(ctx, store, a)
				case "kv":
					return kv(ctx, store, a)
				default:
					return nil, errors.New("kind must be fs or kv")
				}
			})
	}
	return []*durable.ToolRegistration{
		add("list", "List Plugin file entries at path (defaults to the root) or KV entries that match prefix.", true,
			map[string]any{"path": str, "prefix": str},
			func(ctx context.Context, s *pluginhost.DataStore, a pluginDataArgs) (any, error) {
				return s.ListFiles(ctx, a.Plugin, cmp.Or(a.Path, "."))
			}, func(ctx context.Context, s *pluginhost.DataStore, a pluginDataArgs) (any, error) {
				return s.ListKV(ctx, a.Plugin, a.Prefix)
			}),
		add("read", "Read a Plugin file by byte offset and limit (data is base64) or read a JSON value by key.", true,
			map[string]any{"path": str, "key": str, "offset": nonnegative, "limit": nonnegative},
			func(ctx context.Context, s *pluginhost.DataStore, a pluginDataArgs) (any, error) {
				return s.ReadFile(ctx, a.Plugin, a.Path, a.Offset, a.Limit)
			}, func(ctx context.Context, s *pluginhost.DataStore, a pluginDataArgs) (any, error) {
				return s.GetKV(ctx, a.Plugin, a.Key)
			}),
		add("write", "Write a Plugin file with content or contentBase64, or set a JSON value by key with an optional ttlSeconds.", false,
			map[string]any{"path": str, "key": str, "content": str, "contentBase64": str, "value": map[string]any{}, "ttlSeconds": nonnegative},
			func(ctx context.Context, s *pluginhost.DataStore, a pluginDataArgs) (any, error) {
				switch {
				case a.Content != nil && a.ContentBase64 == nil:
					return pluginToolStatus("written", s.WriteText(ctx, a.Plugin, a.Path, *a.Content))
				case a.Content == nil && a.ContentBase64 != nil:
					body, err := base64.StdEncoding.DecodeString(*a.ContentBase64)
					if err != nil {
						return nil, errors.New("invalid contentBase64")
					}
					return pluginToolStatus("written", s.WriteBytes(ctx, a.Plugin, a.Path, body))
				default:
					return nil, errors.New("file write needs exactly one of content or contentBase64")
				}
			}, func(ctx context.Context, s *pluginhost.DataStore, a pluginDataArgs) (any, error) {
				return pluginToolStatus("written", s.SetKV(ctx, a.Plugin, a.Key, a.Value, a.TTLSeconds))
			}),
		add("delete", "Delete an authorized Plugin data file or KV key. Set recursive to delete a directory and its contents.", false,
			map[string]any{"path": str, "key": str, "recursive": map[string]any{"type": "boolean"}},
			func(ctx context.Context, s *pluginhost.DataStore, a pluginDataArgs) (any, error) {
				return pluginToolStatus("deleted", s.Remove(ctx, a.Plugin, a.Path, a.Recursive))
			}, func(ctx context.Context, s *pluginhost.DataStore, a pluginDataArgs) (any, error) {
				return pluginToolStatus("deleted", s.DeleteKV(ctx, a.Plugin, a.Key))
			}),
	}
}

func pluginToolStatus(status string, err error) (any, error) {
	if err != nil {
		return nil, err
	}
	return map[string]string{"status": status}, nil
}

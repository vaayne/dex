package codemode

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"time"

	jsonv2 "encoding/json/v2"

	"github.com/MoeForge/moejs"
)

//go:embed prelude.js
var prelude string

const isolate = `(function(random) {
	delete globalThis.WeakRef;
	delete globalThis.FinalizationRegistry;
	delete globalThis.SharedArrayBuffer;
	delete globalThis.Atomics;
	if (random !== undefined) Object.defineProperty(Math, "random", { value: random });
})`

const maxSourceBytes = 1 << 20

type Tool struct {
	Name        string
	Description string
	InputSchema jsontext.Value
	Spread      bool
	Execute     func(context.Context, json.RawMessage) (json.RawMessage, error)
}

type SandboxOptions struct {
	Remote           *Remote
	Tools            []Tool
	Globals          []Tool
	MemoryLimitBytes int64
	TimeoutMs        float64
	AcquireWorker    func() (func(), error)
	Unavailable      error
}

type ExecuteOptions struct {
	TimeoutMs float64
	Store     map[string]json.RawMessage
}

type Sandbox struct {
	options SandboxOptions
	tools   []Tool
	globals []Tool
	ctx     context.Context
	stop    context.CancelFunc
}

func NewSandbox(options SandboxOptions) (*Sandbox, error) {
	if options.Remote != nil && (options.Remote.Fingerprint == "" || options.Remote.Dial == nil) {
		return nil, errors.New("remote sandbox requires a fingerprint and dialer")
	}
	ctx, stop := context.WithCancel(context.Background())
	return &Sandbox{options: options, tools: options.Tools, globals: options.Globals, ctx: ctx, stop: stop}, nil
}

func (s *Sandbox) Close() error {
	s.stop()
	return nil
}

type Declaration struct {
	Name        string `json:"name"`
	JSName      string `json:"jsName"`
	Description string `json:"description"`
	Structured  bool   `json:"structured,omitempty"`
}

type Global struct {
	Name   string `json:"name"`
	Spread bool   `json:"spread"`
}

type RunOptions struct {
	PendingNamespaces []string
	StartedAt         int64
	Seed              uint32
	Tools             []Declaration
	Globals           []Global
	Store             map[string]json.RawMessage
	DeadlineMs        *int64
	Deterministic     bool
}

type Call struct {
	ID     int
	Name   string
	Args   json.RawMessage
	Global bool
}

type Outcome struct {
	Value      json.RawMessage `json:"value,omitzero"`
	Message    *string         `json:"message,omitempty"`
	Properties json.RawMessage `json:"properties,omitzero"`
}

type ErrorKind string

const (
	ErrorSandbox ErrorKind = "sandbox"
	ErrorScript  ErrorKind = "script"
	ErrorAborted ErrorKind = "aborted"
	ErrorTimeout ErrorKind = "timeout"
)

type ScriptError struct {
	Kind    ErrorKind `json:"kind"`
	Name    string    `json:"name,omitempty"`
	Message string    `json:"message"`
	Stack   string    `json:"stack,omitempty"`
}

type OutputItemType string

const (
	OutputItemText  OutputItemType = "text"
	OutputItemImage OutputItemType = "image"
)

type OutputItem struct {
	Type     OutputItemType `json:"type"`
	Text     string         `json:"text,omitempty"`
	Console  bool           `json:"console,omitempty"`
	Data     string         `json:"data,omitempty"`
	MimeType string         `json:"mimeType,omitempty"`
}

type Result struct {
	OK     bool                       `json:"ok"`
	Output []OutputItem               `json:"output,omitempty"`
	Value  json.RawMessage            `json:"value,omitzero"`
	Error  *ScriptError               `json:"error,omitempty"`
	Writes map[string]json.RawMessage `json:"writes,omitempty"`
}

type Run struct {
	peer                 *exchange
	ctx                  context.Context
	stop                 func()
	close                sync.Once
	vm                   *moejs.Runtime
	api, settle, stalled moejs.Value
	now                  int64
	calls                []Call
	pending              map[int]bool
	result               Result
	done                 bool
	preludeErr           error
}

func (s *Sandbox) Fingerprint() string {
	if s.options.Remote != nil {
		return "remote " + s.options.Remote.Fingerprint
	}
	return fmt.Sprintf("moejs v0.1.1; dex deterministic 1; prelude %x; heap %d",
		sha256.Sum256([]byte(prelude+isolate)), s.memoryLimit())
}

func (s *Sandbox) memoryLimit() int64 {
	if s.options.MemoryLimitBytes > 0 {
		return s.options.MemoryLimitBytes
	}
	return 32 << 20
}

func (s *Sandbox) Start(ctx context.Context, code string, options RunOptions) (*Run, error) {
	if s.options.Unavailable != nil {
		return nil, s.options.Unavailable
	}
	if len(code) > maxSourceBytes {
		return nil, errors.New("JavaScript source exceeds 1 MiB")
	}
	if err := s.ctx.Err(); err != nil {
		return nil, err
	}
	release := func() {}
	if s.options.AcquireWorker != nil {
		var err error
		release, err = s.options.AcquireWorker()
		if err != nil {
			return nil, err
		}
	}
	if options.DeadlineMs == nil {
		options.DeadlineMs = new(time.Now().UnixMilli() + int64(cmpTimeout(s.options.TimeoutMs)))
	}
	ctx, cancel := context.WithDeadline(ctx, time.UnixMilli(*options.DeadlineMs))
	go func() {
		select {
		case <-s.ctx.Done():
			cancel()
		case <-ctx.Done():
		}
	}()
	if s.options.Remote != nil {
		return s.startRemote(ctx, code, options, func() { cancel(); release() })
	}
	r := &Run{
		ctx:  ctx,
		stop: func() { cancel(); release() },
		vm: moejs.NewRuntime(moejs.Options{
			MemoryLimit: s.memoryLimit(), MutableIntrinsics: true, TimeZone: time.UTC,
		}),
		now:     options.StartedAt,
		pending: make(map[int]bool),
	}
	if options.Deterministic {
		r.vm.Realm().SetNow(func() time.Time { return time.UnixMilli(r.now) })
	}
	r.fail(r.vm.RunContext(ctx, func(_ *moejs.Runtime) error {
		return r.initialize(code, options)
	}))
	return r, nil
}

func (r *Run) initialize(code string, options RunOptions) error {
	runScript := func(name, source string) (moejs.Value, error) {
		program, err := moejs.CompileScriptWith(name, source, moejs.CompileOptions{Context: r.ctx})
		if err != nil {
			return moejs.Undefined(), err
		}
		return r.vm.RunScript(program)
	}
	setup, err := runScript("codemode-isolate.js", isolate)
	if err != nil {
		return err
	}
	random := moejs.Undefined()
	if options.Deterministic {
		generator := rand.New(rand.NewPCG(uint64(options.Seed), 0)) //nolint:gosec // deterministic seeded PRNG for reproducible sandbox replay
		random = r.vm.Function("random", 0, func(*moejs.Realm, moejs.Value, []moejs.Value) (moejs.Value, error) {
			return moejs.Number(generator.Float64()), nil
		})
	}
	if _, err := r.vm.CallFunction(setup, moejs.Undefined(), random); err != nil {
		return err
	}
	init, err := runScript("codemode-prelude.js", prelude)
	if err != nil {
		return err
	}
	store := make(map[string]string, len(options.Store))
	for key, value := range options.Store {
		store[key] = string(value)
	}
	args := []moejs.Value{r.vm.Function("bridge", 4, r.bridge)}
	for _, value := range []any{options.Tools, options.Globals, store, append([]string{}, options.PendingNamespaces...)} {
		raw, err := jsonv2.Marshal(value)
		if err != nil {
			return err
		}
		args = append(args, moejs.String(string(raw)))
	}
	r.api, err = r.vm.CallFunction(init, moejs.Undefined(), args...)
	if err != nil {
		return err
	}
	r.settle, err = r.vm.Get(r.api, "settle")
	if err != nil {
		return err
	}
	r.stalled, err = r.vm.Get(r.api, "stalled")
	if err != nil {
		return err
	}
	start, err := r.vm.Get(r.api, "run")
	if err != nil {
		return err
	}
	program, err := runScript("codemode.js", "(async () => {"+code+"\n})")
	if err != nil {
		if syntax, ok := errors.AsType[*moejs.SyntaxError](err); ok {
			r.done = true
			r.result.Error = &ScriptError{Kind: ErrorScript, Message: syntax.Error()}
			return nil
		}
		return err
	}
	if _, err := r.vm.CallFunction(start, r.api, program); err != nil {
		return err
	}
	_, err = r.vm.CallFunction(r.stalled, r.api)
	return err
}

func asText(value moejs.Value) string {
	if value.IsUndefined() {
		return ""
	}
	return value.AsString().GoString()
}

func rawValue(value moejs.Value) json.RawMessage {
	if value.IsUndefined() {
		return nil
	}
	return json.RawMessage(asText(value))
}

func (r *Run) bridge(_ *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
	if r.done {
		return moejs.Undefined(), nil
	}
	kind, a, b, c := asText(args[0]), args[1], args[2], args[3]
	switch kind {
	case "call", "global":
		id := len(r.calls) + 1
		r.calls = append(r.calls, Call{ID: id, Name: asText(b), Args: rawValue(c), Global: kind == "global"})
		r.pending[id] = true
	case "output":
		item := OutputItem{Type: OutputItemText}
		if asText(a) == "image" {
			item.Type, item.Data, item.MimeType = OutputItemImage, asText(b), asText(c)
		} else {
			item.Text, item.Console = asText(b), asText(a) == "console"
		}
		r.result.Output = append(r.result.Output, item)
	case "done":
		r.done = true
		r.result.OK = a == moejs.Bool(true)
		if r.result.OK {
			r.result.Value = rawValue(b)
			var writes [][]string
			r.preludeErr = jsonv2.Unmarshal(rawValue(c), &writes)
			r.result.Writes = make(map[string]json.RawMessage, len(writes))
			for _, entry := range writes {
				if len(entry) == 1 {
					r.result.Writes[entry[0]] = nil
				} else {
					r.result.Writes[entry[0]] = json.RawMessage(entry[1])
				}
			}
		} else {
			r.result.Error = &ScriptError{Kind: ErrorScript}
			r.preludeErr = jsonv2.Unmarshal(rawValue(b), r.result.Error)
		}
	}
	return moejs.Undefined(), r.preludeErr
}

func (r *Run) Context() context.Context { return r.ctx }
func (r *Run) Close()                   { r.close.Do(r.stop) }
func (r *Run) Calls() []Call            { return r.calls }
func (r *Run) Result() (Result, bool)   { return r.result, r.done }

func (r *Run) Deliver(id int, at int64, outcome Outcome) error {
	if r.done || !r.pending[id] {
		return fmt.Errorf("unexpected JavaScript result for call %d", id)
	}
	delete(r.pending, id)
	if r.peer != nil {
		r.remoteStep(delivery{ID: id, At: at, Outcome: outcome})
		return nil
	}
	r.now = max(r.now, at)
	r.fail(r.vm.RunContext(r.ctx, func(vm *moejs.Runtime) error {
		payload := optionalJSON(outcome.Value)
		if outcome.Message != nil {
			payload = moejs.String(*outcome.Message)
		}
		if _, err := vm.CallFunction(r.settle, r.api, moejs.Int(int64(id)), moejs.Bool(outcome.Message == nil), payload, optionalJSON(outcome.Properties)); err != nil {
			return err
		}
		_, err := vm.CallFunction(r.stalled, r.api)
		return err
	}))
	return nil
}

func optionalJSON(value json.RawMessage) moejs.Value {
	if value == nil {
		return moejs.Undefined()
	}
	return moejs.String(string(value))
}

func (r *Run) fail(err error) {
	if err == nil {
		err = r.preludeErr
	}
	if err == nil {
		return
	}
	kind := ErrorSandbox
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		kind = ErrorTimeout
	case errors.Is(err, context.Canceled):
		kind = ErrorAborted
	}
	r.done = true
	r.result.OK = false
	r.result.Error = &ScriptError{Kind: kind, Message: err.Error()}
}

func (s *Sandbox) Execute(ctx context.Context, code string, options ExecuteOptions) (Result, error) {
	timeout := cmpTimeout(options.TimeoutMs, s.options.TimeoutMs)
	deadline := time.Now().Add(time.Duration(timeout * float64(time.Millisecond))).UnixMilli()
	spec := RunOptions{Store: options.Store, DeadlineMs: &deadline}
	tools, globals := make(map[string]Tool), make(map[string]Tool)
	for _, tool := range s.tools {
		spec.Tools = append(spec.Tools, Declaration{Name: tool.Name, JSName: ToCodemodeIdentifier(tool.Name), Description: tool.Description})
		tools[tool.Name] = tool
	}
	for _, global := range s.globals {
		spec.Globals = append(spec.Globals, Global{Name: global.Name, Spread: global.Spread})
		globals[global.Name] = global
	}
	run, err := s.Start(ctx, code, spec)
	if err != nil {
		run = &Run{}
		run.fail(err)
		return run.result, nil
	}
	defer run.Close()
	type completion struct {
		id      int
		outcome Outcome
	}
	finished := make(chan completion)
	launched := 0
	for {
		if result, done := run.Result(); done {
			return result, nil
		}
		for _, call := range run.Calls()[launched:] {
			tool := tools[call.Name]
			if call.Global {
				tool = globals[call.Name]
			}
			go func() {
				outcome := Outcome{}
				if tool.Execute == nil {
					outcome.Message = new("unknown JavaScript host call " + call.Name)
				} else {
					value, err := tool.Execute(run.ctx, call.Args)
					if err != nil {
						outcome.Message = new(err.Error())
					} else {
						outcome.Value = value
					}
				}
				select {
				case finished <- completion{call.ID, outcome}:
				case <-run.ctx.Done():
				}
			}()
			launched++
		}
		select {
		case <-run.ctx.Done():
			run.fail(run.ctx.Err())
		case completed := <-finished:
			if err := run.Deliver(completed.id, time.Now().UnixMilli(), completed.outcome); err != nil {
				run.fail(err)
			}
		}
	}
}

func cmpTimeout(values ...float64) float64 {
	for _, value := range values {
		if value >= 1 && value <= 2147483647 {
			return value
		}
	}
	return 60_000
}

func RenderToolSignature(tool Tool) string {
	id := ToCodemodeIdentifier(tool.Name)
	if len(tool.InputSchema) == 0 {
		return fmt.Sprintf("%s(args?: Record<string, unknown>): Promise<unknown>", id)
	}
	var root map[string]any
	if err := json.Unmarshal(tool.InputSchema, &root); err != nil || root == nil {
		return fmt.Sprintf("%s(args: unknown): Promise<unknown>", id)
	}
	argsType := renderSchemaType(root, 0)
	return fmt.Sprintf("%s(args: %s): Promise<unknown>", id, argsType)
}

func renderSchemaType(s map[string]any, depth int) string {
	if depth > 4 {
		return "unknown"
	}
	if c, ok := s["const"]; ok {
		b, err := json.Marshal(c)
		if err == nil {
			return string(b)
		}
	}
	if enums, ok := s["enum"].([]any); ok && len(enums) > 0 {
		parts := make([]string, 0, len(enums))
		for _, v := range enums {
			b, err := json.Marshal(v)
			if err == nil {
				parts = append(parts, string(b))
			}
		}
		if len(parts) > 0 {
			return strings.Join(parts, " | ")
		}
	}
	if props, ok := s["properties"].(map[string]any); ok {
		required := map[string]bool{}
		if reqs, ok := s["required"].([]any); ok {
			for _, r := range reqs {
				if name, ok := r.(string); ok {
					required[name] = true
				}
			}
		}
		if len(props) == 0 {
			return "{}"
		}
		names := make([]string, 0, len(props))
		for name := range props {
			names = append(names, name)
		}
		slices.Sort(names)
		var out strings.Builder
		out.WriteString("{\n")
		indent := strings.Repeat("  ", depth+1)
		for _, name := range names {
			propMap, _ := props[name].(map[string]any)
			if desc, ok := propMap["description"].(string); ok && strings.TrimSpace(desc) != "" {
				fmt.Fprintf(&out, "%s// %s\n", indent, strings.ReplaceAll(strings.TrimSpace(desc), "\n", " "))
			}
			for _, constraint := range []string{"minimum", "maximum", "exclusiveMinimum", "exclusiveMaximum", "minLength", "maxLength", "default"} {
				if val, ok := propMap[constraint]; ok {
					fmt.Fprintf(&out, "%s// @%s %v\n", indent, constraint, val)
				}
			}
			opt := "?"
			if required[name] {
				opt = ""
			}
			typ := "unknown"
			if propMap != nil {
				typ = renderSchemaType(propMap, depth+1)
			}
			fmt.Fprintf(&out, "%s%s%s: %s;\n", indent, name, opt, typ)
		}
		out.WriteString(strings.Repeat("  ", depth) + "}")
		return out.String()
	}
	if t, ok := s["type"].(string); ok {
		switch t {
		case "string", "boolean", "null":
			return t
		case "integer", "number":
			return "number"
		case "array":
			if items, ok := s["items"].(map[string]any); ok {
				return renderSchemaType(items, depth+1) + "[]"
			}
			return "unknown[]"
		case "object":
			return "Record<string, unknown>"
		}
	}
	return "unknown"
}

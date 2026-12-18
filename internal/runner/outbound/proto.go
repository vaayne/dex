package outbound

import (
	"context"
	json "encoding/json/v2"
	"errors"
	"slices"

	"github.com/coder/websocket"
)

const (
	// Version is the WebSocket subprotocol that both sides negotiate before the stream.
	Version = "dex-agent.v2"
	// MaxMessageBytes bounds one JSON-RPC message. A 16 MiB file grows about a third in base64.
	MaxMessageBytes = 24 << 20
	// Limit both the number of active calls and their aggregate memory and I/O.
	maxInFlight = 16

	// MethodReady is the first message from the machine.
	MethodReady = "ready"
	// MethodStarted confirms a requested operation reached the Runner worker.
	MethodStarted = "started"
	// MethodOutput carries one chunk of command output while exec runs.
	MethodOutput = "output"
	// MethodCancel stops the call with the same tag.
	MethodCancel = "cancel"

	CapCLIMCPFile = "cli-mcp-file"

	MethodCLIGroupExists = "cli-group-exists"

	MethodSpawn   = "spawn-once"
	MethodSpawned = "spawned"
	MethodStdout  = "stdout"

	// CapPortStream marks a Runner that can forward a loopback VNC port as a byte
	// stream over this session (remote desktop). Older agents do not report it.
	CapPortStream = "port-stream"

	MethodDesktopStatus = "desktop-status"
	// MethodStreamOpen opens one stream to a loopback VNC port and returns at once;
	// bytes then flow as stream-data notifications in both directions until
	// stream-close. The stream ID is StreamOpenParams.Stream, independent of the
	// open call's own tag, so data notifications can reuse the tag field.
	MethodStreamOpen  = "stream-open"
	MethodStreamData  = "stream-data"
	MethodStreamClose = "stream-close"

	MethodExec      = "exec"
	MethodRead      = "read"
	MethodWrite     = "write"
	MethodAppend    = "append"
	MethodStat      = "stat"
	MethodList      = "list"
	MethodCanonical = "canonical"
	MethodText      = "text"
	MethodMakeDir   = "mkdir"
	MethodRemove    = "remove"
	MethodRename    = "rename"
	MethodTruncate  = "truncate"
	MethodFlush     = "flush"
	MethodTempDir   = "temp-dir"
	MethodTempFile  = "temp-file"
)

// Ready describes the machine and its capabilities at connection time.
type Ready struct {
	OS               string   `json:"os"`
	Arch             string   `json:"arch"`
	Home             string   `json:"home,omitempty"`
	Workspace        string   `json:"workspace,omitempty"`
	Version          string   `json:"version,omitempty"`
	CanSelfUpdate    bool     `json:"canSelfUpdate,omitzero"`
	SelfUpdateReason string   `json:"selfUpdateReason,omitempty"`
	Capabilities     []string `json:"capabilities,omitempty"`
	Desktop          *Desktop `json:"desktop,omitempty"`
	CLIHostKey       string   `json:"cliHostKey,omitempty"`
	CLIMCPCommand    string   `json:"cliMcpCommand,omitempty"`
	CLIMCPURL        string   `json:"cliMcpUrl,omitempty"`
}

func (r Ready) HasCapability(name string) bool { return slices.Contains(r.Capabilities, name) }

// Desktop describes the remote desktop (VNC) server of the machine. Supported is
// a platform property; Running is live and may differ from the Ready snapshot.
type Desktop struct {
	Supported bool   `json:"supported"`
	Running   bool   `json:"running"`
	Port      int    `json:"port,omitzero"`
	Hint      string `json:"hint,omitempty"`
	// TailRemoteURL is the address an externally installed tailremote reported,
	// when one is running. Dex never bundles or runs tailremote code itself.
	TailRemoteURL string `json:"tailRemoteUrl,omitempty"`
}

// StreamOpenParams asks the machine to dial a loopback VNC port. Only ports in
// the VNC display range are accepted; there is no arbitrary forwarding.
type StreamOpenParams struct {
	Identity
	Stream uint64 `json:"stream"`
	Port   int    `json:"port"`
}

// StreamDataParams carries one chunk of stream bytes.
type StreamDataParams struct {
	Identity
	Data []byte `json:"data"`
}

// StreamCloseParams ends one stream. Reason is diagnostic only; it is never
// derived from stream content.
type StreamCloseParams struct {
	Identity
	Reason string `json:"reason,omitempty"`
}

// Identity names one call, so a cancel notification can stop it and so output can follow
// its call. Every params message embeds it.
type Identity struct {
	Tag uint64 `json:"tag,omitzero"`
}

// ExecParams carries one command. Exactly one of Shell and Argv is set.
type ExecParams struct {
	Identity
	Shell      string            `json:"shell,omitempty"`
	Argv       []string          `json:"argv,omitempty"`
	Cwd        string            `json:"cwd,omitempty"`
	Env        map[string]string `json:"env,omitempty"`
	InheritEnv *bool             `json:"inheritEnv,omitzero"`
	// Timeout is in seconds; absent means no timeout.
	Timeout *float64 `json:"timeout,omitzero"`
}

// ExecResult carries the exit code of a finished command.
type ExecResult struct {
	ExitCode int `json:"exitCode,omitzero"`
}

const maxSpawnChunk = 32 << 10

const CodeProcessRunning = "process-running"

type SpawnParams struct {
	Identity
	Command    string   `json:"command"`
	Cwd        string   `json:"cwd"`
	BlockGroup int      `json:"blockGroup,omitzero"`
	Args       []string `json:"args"`
}

type CLIGroupParams struct {
	Identity
	Group int `json:"group"`
}

type CLIGroupResult struct {
	Exists bool `json:"exists"`
}

type SpawnedParams struct {
	Identity
	Pgid int `json:"pgid"`
}

type StdoutParams struct {
	Identity
	Data []byte `json:"data"`
}

type SpawnResult struct {
	Stderr    string `json:"stderr,omitempty"`
	GroupGone bool   `json:"groupGone"`
	ExitCode  int    `json:"exitCode"`
}

// OutputParams carries command output. Stream is stdout or stderr.
type OutputParams struct {
	Identity
	Stream string `json:"stream"`
	Text   string `json:"text"`
}

// CancelParams stops the call with the same tag.
type CancelParams struct {
	Identity
}

// PathParams addresses one path. NoFollow refuses a symbolic link as the final component.
type PathParams struct {
	Identity
	Path     string `json:"path"`
	NoFollow bool   `json:"noFollow,omitzero"`
}

// DataResult carries file bytes.
type DataResult struct {
	Data []byte `json:"data"`
}

// WriteParams carries file bytes to write or to append.
type WriteParams struct {
	Identity
	Path    string `json:"path"`
	Data    []byte `json:"data"`
	Private bool   `json:"private,omitzero"`
}

// TextResult carries decoded file text.
type TextResult struct {
	Text string `json:"text"`
}

// PathResult carries the path that the machine answered.
type PathResult struct {
	Path string `json:"path"`
}

// MakeDirParams creates one directory. Recursive is nil when the caller wants the default.
type MakeDirParams struct {
	Identity
	Path      string `json:"path"`
	Recursive *bool  `json:"recursive,omitzero"`
}

// RemoveParams removes one path.
type RemoveParams struct {
	Identity
	Path      string `json:"path"`
	Recursive bool   `json:"recursive,omitzero"`
	Force     bool   `json:"force,omitzero"`
}

// RenameParams moves one path.
type RenameParams struct {
	Identity
	Path string `json:"path"`
	Dest string `json:"dest"`
}

// TruncateParams sets the size of one file.
type TruncateParams struct {
	Identity
	Path string `json:"path"`
	Size int64  `json:"size"`
}

// TempDirParams creates a temporary directory.
type TempDirParams struct {
	Identity
	Prefix *string `json:"prefix,omitzero"`
}

// TempFileParams creates a temporary file.
type TempFileParams struct {
	Identity
	Prefix *string `json:"prefix,omitzero"`
	Suffix *string `json:"suffix,omitzero"`
}

// Stream adapts a WebSocket to jsonrpc2.ObjectStream: one JSON object per text message.
type Stream struct {
	ctx    context.Context
	socket *websocket.Conn
}

// NewStream takes ownership of a socket that already negotiated Version.
func NewStream(ctx context.Context, socket *websocket.Conn) *Stream {
	socket.SetReadLimit(MaxMessageBytes)
	return &Stream{ctx: ctx, socket: socket}
}

func (s *Stream) ReadObject(value any) error {
	_, data, err := s.socket.Read(s.ctx)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, value)
}

func (s *Stream) WriteObject(value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if len(data) > MaxMessageBytes {
		return ErrMessageTooLarge
	}
	// jsonrpc2 serializes writes and ignores the contexts passed to send.
	// Bound each actual write so a stalled peer cannot hold that lock forever.
	ctx, cancel := context.WithTimeout(s.ctx, messageTimeout)
	defer cancel()
	if err := s.socket.Write(ctx, websocket.MessageText, data); err != nil {
		return errors.Join(errStreamWrite, err)
	}
	return nil
}

func (s *Stream) Close() error {
	return s.socket.CloseNow()
}

// Tagger gives each call a tag, so a cancel notification can name it.
type Tagger interface {
	SetTag(id uint64)
}

// IdentityOf names one call with its tag.
func IdentityOf(tag uint64) Identity { return Identity{Tag: tag} }

// SetTag names the call. Callers do not set it.
func (i *Identity) SetTag(id uint64) { i.Tag = id }

// CodeExecutionError marks a machine error that carries a Failure payload.
const CodeExecutionError = -32000

// Failure is the data of a machine error: an execution environment code and the path.
type Failure struct {
	Code string `json:"code"`
	Path string `json:"path,omitempty"`
}

// ErrMessageTooLarge refuses a message that exceeds MaxMessageBytes.
var ErrMessageTooLarge = errors.New("runner message exceeds the session limit")

var errStreamWrite = errors.New("runner transport write failed")

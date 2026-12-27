// Package env defines the filesystem and shell contracts of pi-durable.
package env

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
)

type Result[V, E any] struct {
	Ok    bool
	Value V
	Error E
}

func Ok[V, E any](value V) Result[V, E] { return Result[V, E]{Ok: true, Value: value} }
func Err[V, E any](err E) Result[V, E]  { return Result[V, E]{Error: err} }
func GetOrThrow[V any, E error](r Result[V, E]) (V, error) {
	if r.Ok {
		return r.Value, nil
	}
	var zero V
	return zero, r.Error
}
func GetOrUndefined[V, E any](r Result[*V, E]) *V {
	if r.Ok {
		return r.Value
	}
	return nil
}
func ToError(value any) error {
	switch v := value.(type) {
	case error:
		return v
	case string:
		return errors.New(v)
	}
	if b, err := json.Marshal(value); err == nil {
		return errors.New(string(b))
	}
	return errors.New(fmt.Sprint(value))
}

type FileKind string

const (
	FileKindFile      FileKind = "file"
	FileKindDirectory FileKind = "directory"
	FileKindSymlink   FileKind = "symlink"
)

type FileErrorCode string

const (
	FileErrorAborted          FileErrorCode = "aborted"
	FileErrorNotFound         FileErrorCode = "not_found"
	FileErrorPermissionDenied FileErrorCode = "permission_denied"
	FileErrorNotDirectory     FileErrorCode = "not_directory"
	FileErrorIsDirectory      FileErrorCode = "is_directory"
	FileErrorInvalid          FileErrorCode = "invalid"
	FileErrorNotSupported     FileErrorCode = "not_supported"
	FileErrorUnknown          FileErrorCode = "unknown"
)

type FileError struct {
	Code          FileErrorCode
	Message, Path string
	Cause         error
}

func NewFileError(code FileErrorCode, message, path string, cause error) *FileError {
	return &FileError{Code: code, Message: message, Path: path, Cause: cause}
}
func (*FileError) Name() string    { return "FileError" }
func (e *FileError) Error() string { return e.Message }
func (e *FileError) Unwrap() error { return e.Cause }

type ExecutionErrorCode string

const (
	ExecutionErrorAborted          ExecutionErrorCode = "aborted"
	ExecutionErrorTimeout          ExecutionErrorCode = "timeout"
	ExecutionErrorShellUnavailable ExecutionErrorCode = "shell_unavailable"
	ExecutionErrorSpawnError       ExecutionErrorCode = "spawn_error"
	ExecutionErrorCallbackError    ExecutionErrorCode = "callback_error"
	ExecutionErrorUnknown          ExecutionErrorCode = "unknown"
)

type ProcessExit struct {
	ExitCode int
	AfterMs  float64
}
type ExecutionError struct {
	Code               ExecutionErrorCode
	Message, SpillPath string
	Exited             *ProcessExit
	Cause              error
}

func NewExecutionError(code ExecutionErrorCode, message string, cause error) *ExecutionError {
	return &ExecutionError{Code: code, Message: message, Cause: cause}
}
func (*ExecutionError) Name() string    { return "ExecutionError" }
func (e *ExecutionError) Error() string { return e.Message }
func (e *ExecutionError) Unwrap() error { return e.Cause }

type FileInfo struct {
	Name    string   `json:"name"`
	Path    string   `json:"path"`
	Kind    FileKind `json:"kind"`
	Size    int64    `json:"size"`
	MtimeMs float64  `json:"mtimeMs"`
}
type TextLine struct {
	Text       string `json:"text"`
	Terminated bool   `json:"terminated"`
}
type TextLineReader interface {
	ReadLine(context.Context) (*TextLine, error)
	Close(context.Context) error
}
type BinaryReader interface {
	Info(context.Context) (FileInfo, error)
	Read(ctx context.Context, offset, length int64) ([]byte, error)
	ScanLines(context.Context, ScanLinesOptions) (LineScan, error)
	Close(context.Context) error
}
type ScanLinesOptions struct {
	StartLine int64
	EndLine   *int64
}
type LineScan struct {
	Newlines, Start, End, FirstLineEnd, LastLineStart, SelectedBytes, FirstLineBytes int64
}
type DirPage struct {
	Entries []FileInfo
	Done    bool
}
type DirReader interface {
	Next(context.Context, int) (DirPage, error)
	Close(context.Context) error
}
type OpenBinaryReaderOptions struct{ NoFollow bool }
type WatchExclude struct {
	Hidden bool
	Names  []string
}
type WatchTarget struct {
	Path      string
	Recursive bool
	Exclude   *WatchExclude
}
type FileChange interface{ fileChange() }
type FileChangePaths struct{ Paths []string }
type FileChangeOverflow struct{}
type FileChangeFailed struct{ Error *FileError }

func (FileChangePaths) fileChange()    {}
func (FileChangeOverflow) fileChange() {}
func (FileChangeFailed) fileChange()   {}

type WatchMode string

const (
	WatchNative  WatchMode = "native"
	WatchPolling WatchMode = "polling"
)

type FileWatcher interface {
	Mode() WatchMode
	Stop(context.Context) error
}
type ReadTextLinesOptions struct{ MaxLines *int }
type CreateDirOptions struct{ Recursive *bool }
type RemoveOptions struct{ Recursive, Force bool }
type CreateTempFileOptions struct{ Prefix, Suffix string }

type FileSystem interface {
	ID() string
	Cwd() string
	SetCwd(string)
	AbsolutePath(context.Context, string) (string, error)
	JoinPath(context.Context, []string) (string, error)
	ReadTextFile(context.Context, string) (string, error)
	OpenTextLineReader(context.Context, string) (TextLineReader, error)
	ReadTextLines(context.Context, string, *ReadTextLinesOptions) ([]string, error)
	ReadBinaryFile(context.Context, string) ([]byte, error)
	OpenBinaryReader(context.Context, string, *OpenBinaryReaderOptions) (BinaryReader, error)
	WriteFile(context.Context, string, any) error
	AppendFile(context.Context, string, any) error
	TruncateFile(context.Context, string, int64) error
	FlushFile(context.Context, string) error
	FlushDir(context.Context, string) error
	RenameFile(context.Context, string, string) error
	FileInfo(context.Context, string) (FileInfo, error)
	ListDir(context.Context, string) ([]FileInfo, error)
	ListFiles(context.Context, string, *ListFilesOptions) (FileListing, error)
	OpenFileSearch(context.Context, string, *FileSearchOptions) (FileSearch, error)
	OpenDirReader(context.Context, string) (DirReader, error)
	Watch(context.Context, []WatchTarget, func(FileChange)) (FileWatcher, error)
	CanonicalPath(context.Context, string) (string, error)
	Exists(context.Context, string) (bool, error)
	CreateDir(context.Context, string, *CreateDirOptions) error
	Remove(context.Context, string, *RemoveOptions) error
	CreateTempDir(context.Context, *string) (string, error)
	CreateTempFile(context.Context, *CreateTempFileOptions) (string, error)
	Cleanup(context.Context) error
}
type ListFilesOptions struct {
	Hidden, Gitignore               *bool
	Exclude                         []string
	MaxEntries, MaxBytes, TimeoutMs *float64
}
type FileListEntry struct {
	Path string
	Kind FileKind
}
type FileListing struct {
	Entries   []FileListEntry
	Truncated bool
}
type FileSearchOptions struct {
	Gitignore      *bool
	Exclude, Defer []string
	MaxEntries     *float64
}
type FileSearchMatch struct {
	Path  string `json:"path"`
	Dir   bool   `json:"dir"`
	Marks []int  `json:"marks,omitempty"`
}
type FileSearchResult struct {
	Matches             []FileSearchMatch
	Scanned             int
	Complete, Truncated bool
}
type FileSearchQueryOptions struct{ Limit *int }
type FileSearch interface {
	Query(context.Context, string, *FileSearchQueryOptions) (FileSearchResult, error)
	Close(context.Context) error
}

type ShellSpillOptions struct{ AfterBytes, AfterLines int64 }
type ShellExecResult struct {
	ExitCode  int
	SpillPath string
}
type ShellStream string

const (
	ShellStdout ShellStream = "stdout"
	ShellStderr ShellStream = "stderr"
)

type ShellOutputWindow struct {
	MaxBytes, MaxLines            int
	MinIntervalMs, BytesPerSecond float64
}
type ShellOutputSkip struct {
	Bytes, Newlines int
	EndsWithNewline bool
}
type ShellOutputInfo struct {
	Stream  ShellStream
	Skipped *ShellOutputSkip
}
type ShellExecOptions struct {
	Cwd        string
	Env        map[string]string
	InheritEnv *bool
	Timeout    *float64
	OnOutput   func(context.Context, string, ShellOutputInfo) `json:"-"`
	Spill      *ShellSpillOptions
	Window     *ShellOutputWindow
}
type Shell interface {
	Exec(context.Context, any, *ShellExecOptions) (ShellExecResult, error)
	Cleanup(context.Context) error
}
type ExecutionEnv interface {
	FileSystem
	Shell
}

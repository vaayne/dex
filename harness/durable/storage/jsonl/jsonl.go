// Package jsonl stores commit markers and sidecars in a host-provided directory.
// One writer owns a directory. Readers see the snapshot loaded at open.
package jsonl

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"regexp"
	"sync"

	"github.com/vaayne/dex/harness/durable"
	"github.com/vaayne/dex/harness/durable/storage/sqlite"
)

type Options struct {
	ReadOnly bool
	Sync     bool
}
type index interface{ durable.Storage }
type Storage struct {
	index
	root    *os.Root
	options Options
	mu      sync.Mutex
	closed  bool
	failure error
}

func Open(ctx context.Context, dir string, opts Options) (*Storage, error) {
	if !opts.ReadOnly {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return nil, err
		}
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	s := &Storage{root: root, options: opts}
	replaying := true
	index, err := sqlite.Open(ctx, ":memory:", sqlite.Options{Publish: func(seq durable.Seq, writes []durable.StorageWrite) error {
		if replaying {
			return nil
		}
		return s.appendBatch(seq, writes)
	}})
	if err != nil {
		_ = root.Close()
		return nil, err
	}
	s.index = index
	if err = s.recoverLog(ctx); err != nil {
		_ = s.Close(ctx)
		return nil, err
	}
	replaying = false
	return s, nil
}

func (s *Storage) Close(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	return errors.Join(s.index.Close(ctx), s.root.Close())
}

func (s *Storage) MintID() (int64, error) {
	if s.options.ReadOnly {
		return 0, &durable.ReadOnlySessionError{}
	}
	return s.index.MintID()
}

func (s *Storage) Commit(ctx context.Context, batches [][]durable.StorageWrite, receipt func(int, durable.Seq)) (durable.CommitResult, error) {
	if s.options.ReadOnly {
		return durable.CommitResult{}, &durable.ReadOnlySessionError{}
	}
	s.mu.Lock()
	result, first, err := s.commit(ctx, batches)
	s.mu.Unlock()
	if receipt != nil {
		for i := range result.Stored {
			receipt(i, first+durable.Seq(i))
		}
	}
	return result, err
}

func (s *Storage) commit(ctx context.Context, batches [][]durable.StorageWrite) (durable.CommitResult, durable.Seq, error) {
	if s.closed {
		return durable.CommitResult{}, 0, os.ErrClosed
	}
	if s.failure != nil {
		return durable.CommitResult{}, 0, s.failure
	}
	var first durable.Seq
	result := durable.CommitResult{Kind: durable.CommitStored}
	for i, batch := range batches {
		if err := ctx.Err(); err != nil {
			return result, first, err
		}
		writes, err := s.resolveCopies(ctx, batch)
		if err != nil {
			return result, first, err
		}
		var seq durable.Seq
		r, err := s.index.Commit(ctx, [][]durable.StorageWrite{writes}, func(_ int, n durable.Seq) { seq = n })
		if err != nil {
			s.failure = fmt.Errorf("reopen JSONL after publication failure: %w", err)
			_ = s.index.Close(context.WithoutCancel(ctx))
			return result, first, s.failure
		}
		if r.Kind == durable.CommitRefused {
			result.Kind, result.Refused = r.Kind, r.Refused
			break
		}
		if i == 0 {
			first = seq
		}
		result.Stored++
		s.reclaim(ctx, writes)
	}
	return result, first, nil
}

func (s *Storage) resolveCopies(ctx context.Context, batch []durable.StorageWrite) ([]durable.StorageWrite, error) {
	writes := make([]durable.StorageWrite, len(batch))
	for i, w := range batch {
		writes[i] = w
		if cp, ok := w.(durable.DocumentCopyWrite); ok {
			doc, err := s.Document(ctx, cp.Source.ID, cp.Source.At)
			if err != nil {
				return nil, err
			}
			if doc == nil {
				return nil, fmt.Errorf("copy source %d unavailable", cp.Source.ID)
			}
			writes[i] = durable.DocumentCreateWrite{Record: cp.Record, Content: durable.DocumentContent{Kind: durable.ContentBase, Value: doc.Value, Version: doc.Version}}
		}
	}
	return writes, nil
}

type marker struct {
	Format int         `json:"format"`
	Type   string      `json:"type"`
	Seq    durable.Seq `json:"seq"`
	Writes []operation `json:"writes"`
}
type operation struct {
	Type    string                   `json:"type"`
	ID      int64                    `json:"id,omitzero"`
	Ordinal *int                     `json:"ordinal,omitempty"`
	Value   jsontext.Value           `json:"value,omitempty"`
	Record  *durable.DocumentRecord  `json:"record,omitempty"`
	Content *durable.DocumentContent `json:"content,omitempty"`
}
type Position struct {
	Seq     durable.Seq `json:"seq"`
	Ordinal int         `json:"ordinal"`
}
type record struct {
	Format int    `json:"format"`
	Type   string `json:"type"`
	Position
	Payload operation `json:"payload"`
}

func (s *Storage) appendLine(name string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	f, err := s.root.OpenFile(name, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(append(data, '\n'))
	if err == nil && s.options.Sync {
		err = f.Sync()
	}
	return errors.Join(err, f.Close())
}

func (s *Storage) appendBatch(seq durable.Seq, writes []durable.StorageWrite) error {
	m := marker{Format: 1, Type: "commit", Seq: seq, Writes: make([]operation, 0, len(writes))}
	ordinal := 0
	for _, w := range writes {
		var op, payload operation
		var value any
		var file string
		switch v := w.(type) {
		case durable.ConversationWrite:
			op.Type, value = "conversation", v.Value
		case durable.EntryWrite:
			op.Type, value = "entry", v.Value
		case durable.SubmissionWrite:
			op.Type, value = "submission", v.Value
		case durable.TaskWrite:
			op.Type, value = "task", v.Value
			if v.Value.State.Status != durable.TaskTerminal {
				file = fmt.Sprintf("task-%d.jsonl", v.Value.ID)
				op.ID = int64(v.Value.ID)
			}
		case durable.DocumentRetireWrite:
			m.Writes = append(m.Writes, operation{Type: "document.retire", ID: int64(v.ID)})
			continue
		case durable.DocumentCreateWrite:
			op.Type, op.Record = "document.create", &v.Record
			payload = operation{Type: "document", ID: int64(v.Record.ID), Content: &v.Content}
		case durable.DocumentChangeWrite:
			op.Type, op.ID = "document.change", int64(v.ID)
			payload = operation{Type: "document", ID: int64(v.ID), Content: &v.Content}
		default:
			return fmt.Errorf("unsupported JSONL write %T", w)
		}
		if value != nil {
			raw, err := json.Marshal(value)
			if err != nil {
				return err
			}
			if file == "" {
				op.Value = raw
			} else {
				op.Type = "task.sidecar"
				payload = operation{Type: "task", Value: raw}
			}
		} else {
			file = fmt.Sprintf("doc-%d.jsonl", payload.ID)
		}
		if file != "" {
			op.Ordinal = new(ordinal)
			if err := s.appendLine(file, record{1, "record", Position{seq, ordinal}, payload}); err != nil {
				return err
			}
			ordinal++
		}
		m.Writes = append(m.Writes, op)
	}
	return s.appendLine("main.jsonl", m)
}

var sidecarName = regexp.MustCompile(`^(task|doc)-[1-9][0-9]*\.jsonl$`)

func (s *Storage) lines(name string, visit func([]byte) (bool, error)) error {
	data, err := s.root.ReadFile(name)
	if err != nil {
		return err
	}
	size := 0
	for len(data) > 0 {
		n := bytes.IndexByte(data, '\n')
		if n < 0 {
			break
		}
		keep, err := visit(data[:n])
		if err != nil {
			return fmt.Errorf("%s offset %d: %w", name, size, err)
		}
		if !keep {
			break
		}
		size += n + 1
		data = data[n+1:]
	}
	if len(data) == 0 || s.options.ReadOnly {
		return nil
	}
	f, err := s.root.OpenFile(name, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	return errors.Join(f.Truncate(int64(size)), f.Close())
}

func (s *Storage) recoverLog(ctx context.Context) error {
	var commits []marker
	err := s.lines("main.jsonl", func(line []byte) (bool, error) {
		var m marker
		if err := json.Unmarshal(line, &m); err != nil {
			return false, err
		}
		if m.Format != 1 || m.Type != "commit" || m.Seq != durable.Seq(len(commits)+1) || m.Writes == nil {
			return false, fmt.Errorf("invalid commit %d", m.Seq)
		}
		commits = append(commits, m)
		return true, nil
	})
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	files, err := fs.ReadDir(s.root.FS(), ".")
	if err != nil {
		return err
	}
	records := map[Position]operation{}
	for _, file := range files {
		name := file.Name()
		if !sidecarName.MatchString(name) {
			continue
		}
		if !file.Type().IsRegular() {
			return fmt.Errorf("invalid sidecar %s", name)
		}
		err = s.lines(name, func(line []byte) (bool, error) {
			var r record
			if err := json.Unmarshal(line, &r); err != nil {
				return false, err
			}
			if r.Seq > durable.Seq(len(commits)) {
				return false, nil
			}
			if r.Format != 1 || r.Type != "record" || r.Seq < 1 || r.Ordinal < 0 {
				return false, fmt.Errorf("invalid sidecar position")
			}
			if _, found := records[r.Position]; found {
				return false, fmt.Errorf("duplicate record %+v", r.Position)
			}
			switch r.Payload.Type {
			case "document":
				if r.Payload.Content == nil || fmt.Sprintf("doc-%d.jsonl", r.Payload.ID) != name {
					return false, fmt.Errorf("wrong document")
				}
			case "task":
				var t durable.RawTask
				if err := json.Unmarshal(r.Payload.Value, &t); err != nil {
					return false, err
				}
				if fmt.Sprintf("task-%d.jsonl", t.ID) != name {
					return false, fmt.Errorf("wrong task")
				}
				r.Payload.ID = int64(t.ID)
			default:
				return false, fmt.Errorf("unknown record %q", r.Payload.Type)
			}
			records[r.Position] = r.Payload
			return true, nil
		})
		if err != nil {
			return err
		}
	}
	// A terminal task supersedes its live sidecar. A fresh base can replace earlier
	// revisions only for a document without rewindable history.
	lastTask := map[int64]Position{}
	bases := map[int64]Position{}
	for _, m := range commits {
		for _, op := range m.Writes {
			if op.Type == "task" {
				var t durable.RawTask
				if err := json.Unmarshal(op.Value, &t); err != nil {
					return err
				}
				if t.State.Status != durable.TaskTerminal {
					return fmt.Errorf("non-terminal task in main log")
				}
				lastTask[int64(t.ID)] = Position{m.Seq, -1}
			}
			if op.Ordinal != nil {
				p := records[Position{m.Seq, *op.Ordinal}]
				if op.Type == "task.sidecar" {
					lastTask[op.ID] = Position{m.Seq, *op.Ordinal}
				}
				if p.Type == "document" && p.Content.Kind == durable.ContentBase {
					bases[p.ID] = Position{m.Seq, *op.Ordinal}
				}
			}
		}
	}
	latest := map[int64]bool{}
	for _, m := range commits {
		var batch []durable.StorageWrite
		for _, op := range m.Writes {
			var payload operation
			if op.Ordinal != nil {
				k := Position{m.Seq, *op.Ordinal}
				payload = records[k]
				delete(records, k)
			}
			switch op.Type {
			case "conversation":
				var v durable.ConversationRecord
				if err = json.Unmarshal(op.Value, &v); err != nil {
					return err
				}
				batch = append(batch, durable.ConversationWrite{Value: v})
			case "entry":
				var v durable.EntryRecord
				if err = json.Unmarshal(op.Value, &v); err != nil {
					return err
				}
				batch = append(batch, durable.EntryWrite{Value: v})
			case "submission":
				var v durable.SubmissionRecord
				if err = json.Unmarshal(op.Value, &v); err != nil {
					return err
				}
				batch = append(batch, durable.SubmissionWrite{Value: v})
			case "task", "task.sidecar":
				if op.Type == "task.sidecar" {
					if op.Ordinal == nil {
						return fmt.Errorf("missing ordinal at %d", m.Seq)
					}
					if lastTask[op.ID] != (Position{m.Seq, *op.Ordinal}) {
						continue
					}
					if payload.Type != "task" || payload.ID != op.ID {
						return fmt.Errorf("missing task %d at %d", op.ID, m.Seq)
					}
					op.Value = payload.Value
				}
				var v durable.RawTask
				if err = json.Unmarshal(op.Value, &v); err != nil {
					return err
				}
				batch = append(batch, durable.TaskWrite{Value: v})
			case "document.retire":
				batch = append(batch, durable.DocumentRetireWrite{ID: durable.DocumentID(op.ID)})
			case "document.create", "document.change":
				if op.Type == "document.create" {
					if op.Record == nil {
						return fmt.Errorf("missing document record")
					}
					op.ID = int64(op.Record.ID)
					latest[op.ID] = op.Record.History != durable.HistoryRewindable
				}
				if latest[op.ID] && m.Seq < bases[op.ID].Seq {
					if op.Type == "document.change" {
						continue
					}
					// The earlier value has been reclaimed. Load only the final base.
					payload = records[bases[op.ID]]
				}
				if payload.Type != "document" || payload.ID != op.ID {
					return fmt.Errorf("missing document %d at %d", op.ID, m.Seq)
				}
				if op.Type == "document.create" {
					batch = append(batch, durable.DocumentCreateWrite{Record: *op.Record, Content: *payload.Content})
				} else {
					batch = append(batch, durable.DocumentChangeWrite{ID: durable.DocumentID(op.ID), Content: *payload.Content})
				}
			default:
				return fmt.Errorf("unknown JSONL operation %q", op.Type)
			}
		}
		r, err := s.index.Commit(ctx, [][]durable.StorageWrite{batch}, nil)
		if err != nil {
			return err
		}
		if r.Stored != 1 {
			return fmt.Errorf("JSONL commit %d: %w", m.Seq, r.Refused)
		}
	}
	if len(records) > 0 {
		return fmt.Errorf("unreferenced sidecar records")
	}
	return nil
}

// Reclamation runs after publication. A failed rewrite leaves the prior log usable.
func (s *Storage) reclaim(ctx context.Context, writes []durable.StorageWrite) {
	for _, w := range writes {
		switch v := w.(type) {
		case durable.TaskWrite:
			if v.Value.State.Status == durable.TaskTerminal {
				_ = s.root.Remove(fmt.Sprintf("task-%d.jsonl", v.Value.ID))
			}
		case durable.DocumentChangeWrite:
			if v.Content.Kind != durable.ContentBase {
				continue
			}
			doc, err := s.Document(ctx, v.ID, durable.CurrentDocumentPoint)
			if err != nil || doc == nil || doc.Record.History == durable.HistoryRewindable {
				continue
			}
			file := fmt.Sprintf("doc-%d.jsonl", v.ID)
			data, err := s.root.ReadFile(file)
			if err != nil || len(data) == 0 {
				continue
			}
			offset := bytes.LastIndexByte(data[:len(data)-1], '\n') + 1
			if offset == 0 {
				continue
			}
			tmp := file + ".reclaim"
			f, err := s.root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
			if err != nil {
				continue
			}
			_, err = f.Write(data[offset:])
			if err == nil && s.options.Sync {
				err = f.Sync()
			}
			if errors.Join(err, f.Close()) == nil {
				_ = s.root.Rename(tmp, file)
			}
		}
	}
}

package env

import (
	"bytes"
	"context"
	"os"
)

type DirPage struct {
	Entries []FileInfo
	Done    bool
}

type DirReader interface {
	Next(context.Context, int) (DirPage, error)
	Close(context.Context) error
}

type TextLine struct {
	Text       string `json:"text"`
	Terminated bool   `json:"terminated"`
}
type TextLineReader interface {
	ReadLine(context.Context) (*TextLine, error)
	Close(context.Context) error
}

type ReadTextLinesOptions struct{ MaxLines *int }

// OpenTextLineReader uses positional reads so cancellation does not consume a partial line.
func OpenTextLineReader(ctx context.Context, fs FileSystem, path string) (TextLineReader, error) {
	r, err := fs.OpenBinaryReader(ctx, path, nil)
	if err != nil {
		return nil, err
	}
	return &lines{reader: r, path: path, decoder: NewStreamDecoder()}, nil
}

type lines struct {
	reader  BinaryReader
	path    string
	offset  int64
	pending []byte
	scanned int
	decoder *StreamDecoder
}

func (l *lines) Close(ctx context.Context) error {
	if l.reader == nil {
		return nil
	}
	err := l.reader.Close(ctx)
	l.reader = nil
	l.pending = nil
	return err
}
func (l *lines) ReadLine(ctx context.Context) (*TextLine, error) {
	if l.reader == nil {
		return nil, NewFileError(FileErrorInvalid, "reader closed", l.path, os.ErrClosed)
	}
	for {
		if err := ctx.Err(); err != nil {
			return nil, NewFileError(FileErrorAborted, err.Error(), l.path, err)
		}
		if index := bytes.IndexByte(l.pending[l.scanned:], '\n'); index >= 0 {
			end := l.scanned + index + 1
			text := l.decoder.Decode(l.pending[:end])
			l.pending = l.pending[end:]
			l.scanned = 0
			return &TextLine{Text: text[:len(text)-1], Terminated: true}, nil
		}
		l.scanned = len(l.pending)
		data, err := l.reader.Read(ctx, l.offset, 64<<10)
		if err != nil {
			return nil, err
		}
		if len(data) == 0 {
			if len(l.pending) == 0 {
				return nil, nil
			}
			text := l.decoder.Decode(l.pending) + l.decoder.End()
			l.pending = nil
			l.scanned = 0
			if text == "" {
				return nil, nil
			}
			return &TextLine{Text: text}, nil
		}
		l.offset += int64(len(data))
		l.pending = append(l.pending, data...)
	}
}

func ReadTextLines(ctx context.Context, fs FileSystem, path string, opts *ReadTextLinesOptions) ([]string, error) {
	var limit *int
	if opts != nil {
		limit = opts.MaxLines
	}
	result := []string{}
	if limit != nil && *limit <= 0 {
		return result, nil
	}
	r, err := OpenTextLineReader(ctx, fs, path)
	if err != nil {
		return nil, err
	}
	defer r.Close(ctx)
	for limit == nil || len(result) < *limit {
		line, err := r.ReadLine(ctx)
		if err != nil {
			return nil, err
		}
		if line == nil {
			break
		}
		result = append(result, line.Text)
	}
	return result, nil
}

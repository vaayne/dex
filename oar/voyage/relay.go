package voyage

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/vaayne/dex/oar/contract"
	"github.com/vaayne/dex/oar/internal/jsonx"
)

// decodeProviderLine validates one provider JSONL object and keeps it verbatim as a frame.
func decodeProviderLine(runtime string, line []byte) (Record, error) {
	var object map[string]json.RawMessage
	if err := json.Unmarshal(line, &object); err != nil || object == nil {
		return Record{}, fmt.Errorf("oar: %s provider line must be a JSON object", runtime)
	}
	typeName := asStringRaw(object["method"])
	if typeName == "" {
		typeName = asStringRaw(object["type"])
	}
	if typeName == "" {
		typeName = runtime + ".event"
	}
	body := contract.FrameBody{Type: typeName, Native: jsonx.Copy(json.RawMessage(line)), Events: []contract.RuntimeEventBody{}}
	return Record{Kind: "frame", Type: typeName, Native: jsonx.Copy(json.RawMessage(line)), Body: jsonx.Marshal(body)}, nil
}

func asStringRaw(v json.RawMessage) string {
	if len(v) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(v, &s) != nil {
		return ""
	}
	return s
}

// Relay converts provider JSONL into voyage records and writes a durable voyage.
func Relay(ctx context.Context, runtime, cwd, sessionID string, in io.Reader, out io.Writer) error {
	h := Header{Runtime: runtime, CWD: cwd, SessionID: sessionID, StartedAt: time.Now().UnixMilli(), Recorder: "dex-go-oar"}
	b, err := HeaderLine(h)
	if err != nil {
		return err
	}
	if err = WriteLine(out, b); err != nil {
		return err
	}
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 4096), 16<<20)
	var seq int64
	for sc.Scan() {
		if err := ctx.Err(); err != nil {
			return err
		}
		r, err := decodeProviderLine(runtime, sc.Bytes())
		if err != nil {
			return err
		}
		seq++
		r.Seq = seq
		r.SessionID = sessionID
		r.ReceivedAt = time.Now().UnixMilli()
		b, err := RecordLine(r)
		if err != nil {
			return err
		}
		if err = WriteLine(out, b); err != nil {
			return err
		}
	}
	if err := sc.Err(); err != nil {
		return err
	}
	b, err = EndLine(time.Now().UnixMilli(), "completed")
	if err != nil {
		return err
	}
	return WriteLine(out, b)
}

func ExitStatus(err error) string {
	if err == nil {
		return "success"
	}
	if ee, ok := errors.AsType[*exec.ExitError](err); ok {
		return "exit_" + strconv.Itoa(ee.ExitCode())
	}
	return fmt.Sprintf("error_%s", strings.ReplaceAll(err.Error(), " ", "_"))
}

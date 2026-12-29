package harness

import (
	"encoding/json/v2"
	"reflect"
	"strings"
	"testing"

	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/harness/durable/delta"
)

// Same piece sizes and commit rhythms as Pi Durable's PartialChanges tests.
func TestUserStreamedArgumentsMatchFinalParse(t *testing.T) {
	t.Parallel()
	raw := `{"n":12,"s":"中文😀\\\"\u00e9\ud83d\ude00\n","a":[null,true,false,1e-3,["a",{"x":"b"}]],"deep":` + strings.Repeat("[", 35) + "1" + strings.Repeat("]", 35) + "}"
	var want ai.JSONObject
	if err := json.Unmarshal([]byte(raw), &want); err != nil {
		t.Fatal(err)
	}
	for _, size := range []int{1, 2, 3, 5, 7, 16} {
		for _, every := range []int{1, 3, 10} {
			var changes partialChanges
			msg := &ai.AssistantMessage{Content: []ai.AssistantContentBlock{ai.ToolCall{ID: "a"}}}
			changes.observe(ai.StreamEvent{Type: ai.EventToolCallStart})
			state := ai.JSONObject{}
			for i := 0; i < len(raw); i += size {
				changes.observe(ai.StreamEvent{Type: ai.EventToolCallDelta, Delta: raw[i:min(len(raw), i+size)]})
				if (i/size+1)%every != 0 && i+size < len(raw) {
					continue
				}
				live := delta.NewObject(state)
				if err := changes.write(live, 1, msg); err != nil {
					t.Fatalf("size=%d every=%d offset=%d: %v", size, every, i, err)
				}
				changes.adopted()
				next, ops := live.Detach()
				for _, op := range ops {
					if op[0] != "s" && op[0] != "d" && op[0] != "p" {
						t.Fatalf("incompatible write %v", op)
					}
				}
				got, err := delta.Apply(state, ops)
				if err != nil || !reflect.DeepEqual(got, next) {
					t.Fatalf("replayed %v, want %v, error %v", got, next, err)
				}
				state = next
			}
			got := delta.NewObject(state).Object("generation").Object("message").Array("content").Object(0).Get("arguments")
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("size=%d every=%d: got %#v want %#v", size, every, got, want)
			}
		}
	}
}

func TestUserStreamSurvivesRejectedCommitAndReset(t *testing.T) {
	t.Parallel()
	var changes partialChanges
	state := ai.JSONObject{}
	msg := &ai.AssistantMessage{Content: []ai.AssistantContentBlock{ai.TextContent{}, ai.ThinkingContent{}, ai.ToolCall{ID: "a"}}}
	send := func(kind ai.AssistantEventType, i int, piece string) {
		changes.observe(ai.StreamEvent{Type: kind, ContentIndex: i, Delta: piece})
	}
	commit := func(fail bool) *delta.Array {
		t.Helper()
		live := delta.NewObject(state)
		if err := changes.write(live, 1, msg); err != nil {
			t.Fatal(err)
		}
		if !fail {
			state = live.Snapshot()
			changes.adopted()
		}
		return live.Object("generation").Object("message").Array("content")
	}
	send(ai.EventToolCallStart, 2, "")
	send(ai.EventToolCallDelta, 2, `{"x":"a`)
	commit(true)
	send(ai.EventToolCallDelta, 2, `b`)
	commit(false)
	send(ai.EventToolCallDelta, 2, `c","b":[1`)
	commit(true)
	send(ai.EventToolCallDelta, 2, `,2]`)
	blocks := commit(false)
	if got := blocks.Object(2).Get("arguments"); !reflect.DeepEqual(got, ai.JSONObject{"x": "abc", "b": []any{float64(1), float64(2)}}) {
		t.Fatalf("retry: %v", got)
	}
	delete(state, "generation")
	send(ai.EventToolCallDelta, 2, `,"c":true}`)
	blocks = commit(false)
	if got := blocks.Object(2).Get("arguments").(ai.JSONObject); got["x"] != "abc" || got["c"] != true {
		t.Fatalf("reset: %v", got)
	}
	msg.Content[0] = ai.TextContent{Text: "missing delta"}
	msg.Content[1] = ai.ThinkingContent{Thinking: "idea"}
	send(ai.EventThinkingDelta, 1, "idea")
	blocks = commit(false)
	if blocks.Object(0).Get("text") != "missing delta" || blocks.Object(1).Get("thinking") != "idea" {
		t.Fatal("missing partial")
	}
	send(ai.EventTextDelta, 0, " more")
	send(ai.EventTextEnd, 0, "")
	send(ai.EventToolCallEnd, 2, "")
	msg.Content[0] = ai.TextContent{Text: "replacement text!!"}
	msg.Content[2] = ai.ToolCall{ID: "a", Arguments: ai.JSONObject{"final": true}}
	blocks = commit(false)
	if blocks.Object(0).Get("text") != "replacement text!!" || !reflect.DeepEqual(blocks.Object(2).Get("arguments"), ai.JSONObject{"final": true}) {
		t.Fatal("lost end replacement")
	}
}

func TestUserStreamAvoidsInexactIntegerPreview(t *testing.T) {
	t.Parallel()
	var changes partialChanges
	msg := &ai.AssistantMessage{Content: []ai.AssistantContentBlock{ai.ToolCall{ID: "a"}}}
	changes.observe(ai.StreamEvent{Type: ai.EventToolCallStart})
	changes.observe(ai.StreamEvent{Type: ai.EventToolCallDelta, Delta: `{"id":9007199254740993}`})
	live := delta.NewObject(ai.JSONObject{})
	if err := changes.write(live, 1, msg); err != nil {
		t.Fatal(err)
	}
	block := live.Object("generation").Object("message").Array("content").Object(0)
	if _, ok := block.Get("arguments").(ai.JSONObject)["id"]; ok {
		t.Fatal("published rounded id")
	}
}

func TestUserSlidingOutputReplaysAfterSplice(t *testing.T) {
	t.Parallel()
	old := ai.JSONObject{"tools": []any{ai.JSONObject{"output": "old\n中文😀\n"}}}
	doc := delta.NewObject(old)
	tools := doc.Array("tools")
	if err := tools.Object(0).Assign("output", "中文😀\nnew", delta.Plan{}); err != nil {
		t.Fatal(err)
	}
	if _, err := tools.Splice(0, 0, ai.JSONObject{"output": "another"}); err != nil {
		t.Fatal(err)
	}
	_, ops := doc.Detach()
	got, err := delta.Apply(old, ops)
	if err != nil {
		t.Fatal(err)
	}
	if got.(ai.JSONObject)["tools"].([]any)[1].(ai.JSONObject)["output"] != "中文😀\nnew" {
		t.Fatalf("replayed %v", got)
	}
}

func TestUserPartialCommitAppendsOnlyNewText(t *testing.T) {
	t.Parallel()
	var changes partialChanges
	msg := &ai.AssistantMessage{Content: []ai.AssistantContentBlock{ai.TextContent{Text: "draft"}, ai.ThinkingContent{Thinking: "idea"}, ai.ToolCall{ID: "c"}}}
	live := delta.NewObject(ai.JSONObject{})
	changes.observe(ai.StreamEvent{Type: ai.EventToolCallStart, ContentIndex: 2})
	changes.observe(ai.StreamEvent{Type: ai.EventToolCallDelta, ContentIndex: 2, Delta: `{"path":"file`})
	if err := changes.write(live, 1, msg); err != nil {
		t.Fatal(err)
	}
	changes.adopted()
	next := delta.NewObject(live.Snapshot())
	msg.Content[0] = ai.TextContent{Text: "draft文"}
	msg.Content[1] = ai.ThinkingContent{Thinking: "idea😀"}
	changes.observe(ai.StreamEvent{Type: ai.EventTextDelta, Delta: "文"})
	changes.observe(ai.StreamEvent{Type: ai.EventThinkingDelta, ContentIndex: 1, Delta: "😀"})
	changes.observe(ai.StreamEvent{Type: ai.EventToolCallDelta, ContentIndex: 2, Delta: ".go"})
	if err := changes.write(next, 1, msg); err != nil {
		t.Fatal(err)
	}
	got := map[string]any{}
	for _, op := range next.Ops() {
		if op[0] != "a" {
			t.Fatalf("expected only appends, got %v", op)
		}
		path := op[1].([]any)
		got[path[len(path)-1].(string)] = op[2]
	}
	if !reflect.DeepEqual(got, ai.JSONObject{"text": "文", "thinking": "😀", "path": ".go"}) {
		t.Fatalf("appends %v", got)
	}
}

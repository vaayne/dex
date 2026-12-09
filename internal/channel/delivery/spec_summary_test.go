package delivery

import (
	"strings"
	"testing"
)

func TestSummarizeSpecBlocks(t *testing.T) {
	t.Parallel()

	t.Run("replaces JSONL spec fence with readable summary and keeps prose", func(t *testing.T) {
		t.Parallel()
		body := strings.Join([]string{
			"Here is the deployment summary:",
			"",
			"```spec",
			`{"op":"add","path":"/root","value":"card"}`,
			`{"op":"add","path":"/elements/card","value":{"type":"Card","props":{"title":"Production Status","description":"All services healthy"},"children":["m1"]}}`,
			`{"op":"add","path":"/elements/m1","value":{"type":"Metric","props":{"label":"Error rate","value":"0.02%","detail":"Last 24h"}}}`,
			"```",
			"",
			"Let me know if you want to roll back.",
		}, "\n")

		got := summarizeSpecBlocks(body)
		if strings.Contains(got, `"op":"add"`) || strings.Contains(got, "```spec") {
			t.Fatalf("spec JSONL leaked into channel body:\n%s", got)
		}
		for _, want := range []string{
			"Here is the deployment summary:",
			"Production Status",
			"All services healthy",
			"Error rate: 0.02% (Last 24h)",
			specOpenNotice,
			"Let me know if you want to roll back.",
		} {
			if !strings.Contains(got, want) {
				t.Errorf("summary missing %q:\n%s", want, got)
			}
		}
	})

	t.Run("handles full JSON spec and unclosed spec fences", func(t *testing.T) {
		t.Parallel()
		body := "```spec\n{\"root\":\"a\",\"elements\":{\"a\":{\"type\":\"Alert\",\"props\":{\"title\":\"Check\",\"description\":\"Needs approval\"}}}}"

		got := summarizeSpecBlocks(body)
		if !strings.Contains(got, "Check: Needs approval") || !strings.Contains(got, specOpenNotice) {
			t.Fatalf("unexpected summary for unclosed JSON spec:\n%s", got)
		}
	})

	t.Run("falls back cleanly when spec has no extractable text", func(t *testing.T) {
		t.Parallel()
		body := "```spec\n{\"op\":\"add\",\"path\":\"/root\",\"value\":\"sep\"}\n```"

		if got := summarizeSpecBlocks(body); got != specOpenNotice {
			t.Fatalf("got %q, want %q", got, specOpenNotice)
		}
	})

	t.Run("summarizes table caption and rows cleanly", func(t *testing.T) {
		t.Parallel()
		body := strings.Join([]string{
			"```spec",
			`{"op":"add","path":"/root","value":"tbl"}`,
			`{"op":"add","path":"/elements/tbl","value":{"type":"Table","props":{"caption":"Service Comparison","columns":[{"key":"name","label":"Service"},{"key":"latency","label":"P95"}],"rows":[{"name":"API","latency":"42ms"},{"name":"Worker","latency":"110ms"}]}}}`,
			"```",
		}, "\n")

		got := summarizeSpecBlocks(body)
		for _, want := range []string{
			"Service Comparison",
			"Service: API | P95: 42ms",
			"Service: Worker | P95: 110ms",
			specOpenNotice,
		} {
			if !strings.Contains(got, want) {
				t.Errorf("table summary missing %q:\n%s", want, got)
			}
		}
	})

	t.Run("leaves ordinary markdown and non-spec code blocks untouched", func(t *testing.T) {
		t.Parallel()
		body := "Normal reply:\n\n```json\n{\"ok\":true}\n```"

		if got := summarizeSpecBlocks(body); got != body {
			t.Fatalf("non-spec body was modified:\ngot:  %q\nwant: %q", got, body)
		}
	})
}

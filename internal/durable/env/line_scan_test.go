package env_test

import (
	"testing"

	"github.com/vaayne/dex/internal/durable/env"
)

func TestUserLineScanPreservesOffsetsAcrossChunks(t *testing.T) {
	t.Parallel()
	input := []byte("\ufeffa\n\xe2\x82\ufeff\nlast")
	for _, scenario := range []struct {
		name  string
		start int64
		end   *int64
		want  env.LineScan
	}{
		{
			name: "leading BOM",
			end:  new(int64(1)),
			want: env.LineScan{Newlines: 2, End: 4, FirstLineEnd: 4, SelectedBytes: 1, FirstLineBytes: 1},
		},
		{
			name:  "interior BOM after invalid UTF-8",
			start: 1, end: new(int64(2)),
			want: env.LineScan{Newlines: 2, Start: 5, End: 10, FirstLineEnd: 10, LastLineStart: 5, SelectedBytes: 6, FirstLineBytes: 6},
		},
		{
			name:  "past the end",
			start: 4,
			want:  env.LineScan{Newlines: 2, Start: 15, End: 15, FirstLineEnd: 15, LastLineStart: 15},
		},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			t.Parallel()
			for size := 1; size <= len(input); size++ {
				scanner, err := env.NewLineScanner(scenario.start, scenario.end)
				if err != nil {
					t.Fatal(err)
				}
				for start := 0; start < len(input); start += size {
					scanner.Push(input[start:min(start+size, len(input))])
				}
				if got := scanner.Finish(); got != scenario.want {
					t.Fatalf("scan with chunk size %d = %+v, want %+v", size, got, scenario.want)
				}
			}
		})
	}
}

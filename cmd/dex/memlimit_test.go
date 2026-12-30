package main

import "testing"

func TestAutoMemoryLimit(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		total int64
		want  int64
	}{
		{"zero", 0, 0},
		{"negative", -1, 0},
		{"above 2 GiB", 2<<30 + 1, 0},
		{"tiny host clamps to 128 MiB", 256 << 20, 128 << 20},
		{"939 MiB Lightsail", 939 << 20, (939 << 20) * 30 / 100},
		{"2 GiB host clamps to 512 MiB", 2 << 30, 512 << 20},
	}
	for _, tc := range cases {
		if got := autoMemoryLimit(tc.total); got != tc.want {
			t.Errorf("%s: autoMemoryLimit(%d) = %d, want %d", tc.name, tc.total, got, tc.want)
		}
	}
}

func TestParseMeminfoTotal(t *testing.T) {
	t.Parallel()
	sample := []byte("MemTotal:         961536 kB\nMemFree:          123456 kB\n")
	if got, want := parseMeminfoTotal(sample), int64(961536*1024); got != want {
		t.Fatalf("parseMeminfoTotal = %d, want %d", got, want)
	}
	if got := parseMeminfoTotal([]byte("MemFree: 123 kB\n")); got != 0 {
		t.Fatalf("missing MemTotal = %d, want 0", got)
	}
	if got := parseMeminfoTotal([]byte("MemTotal: bad kB\n")); got != 0 {
		t.Fatalf("bad MemTotal = %d, want 0", got)
	}
}

func TestParseCgroupMemoryMax(t *testing.T) {
	t.Parallel()
	if got := parseCgroupMemoryMax([]byte("max\n")); got != 0 {
		t.Fatalf("max = %d, want 0", got)
	}
	if got := parseCgroupMemoryMax([]byte("")); got != 0 {
		t.Fatalf("empty = %d, want 0", got)
	}
	if got := parseCgroupMemoryMax([]byte("invalid\n")); got != 0 {
		t.Fatalf("invalid = %d, want 0", got)
	}
	if got, want := parseCgroupMemoryMax([]byte("536870912\n")), int64(536870912); got != want {
		t.Fatalf("numeric = %d, want %d", got, want)
	}
}

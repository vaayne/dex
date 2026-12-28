package update

import (
	"encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestUserChecksForTheLatestStableCalVerRelease(t *testing.T) {
	t.Setenv("GH_TOKEN", "fixture-token")

	for _, tt := range []struct {
		name          string
		current       string
		releases      []release
		wantTag       string
		wantAvailable bool
	}{
		{
			name:          "next_year",
			current:       "v26.1228.1",
			releases:      []release{{Tag: "v26.1228.1"}, {Tag: "v27.101.1"}},
			wantTag:       "v27.101.1",
			wantAvailable: true,
		},
		{
			name:          "october",
			current:       "v27.930.1",
			releases:      []release{{Tag: "v27.930.1"}, {Tag: "v27.1001.1"}},
			wantTag:       "v27.1001.1",
			wantAvailable: true,
		},
		{
			name:          "tenth_release",
			current:       "v27.101.9",
			releases:      []release{{Tag: "v27.101.9"}, {Tag: "v27.101.10"}},
			wantTag:       "v27.101.10",
			wantAvailable: true,
		},
		{
			name:     "already_latest",
			current:  "v27.101.10",
			releases: []release{{Tag: "v27.101.9"}, {Tag: "v27.101.10"}},
			wantTag:  "v27.101.10",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			// Given a release list with the older stable tag first.
			fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/repos/vaayne/dex/releases" {
					http.NotFound(w, r)
					return
				}
				if err := json.MarshalWrite(w, tt.releases); err != nil {
					t.Errorf("write release list: %v", err)
				}
			}))
			t.Cleanup(fixture.Close)

			// When the user checks the stable channel without a specific tag.
			checker := NewForCheck(tt.current, fixture.URL)
			info, available, err := checker.CheckRelease(t.Context(), Options{Channel: "stable"})

			// Then the result identifies the latest tag and whether it is newer.
			if err != nil || info.Tag != tt.wantTag || available != tt.wantAvailable {
				t.Fatalf("CheckRelease(%q) = (tag %q, available %t, error %v), want (tag %q, available %t, no error)",
					tt.current, info.Tag, available, err, tt.wantTag, tt.wantAvailable)
			}
		})
	}
}

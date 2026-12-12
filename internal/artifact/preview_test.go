package artifact

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

func TestUserGetsSameOfflineArtifactPolicyAcrossHosts(t *testing.T) {
	t.Parallel()
	// Given the two clients that must also apply the Artifact resource policy.
	for _, tc := range []struct {
		client, path, declaration, want string
	}{
		{"Web", "../../apps/web/src/lib/artifact-preview.ts", `(?m)const previewResourceCSP\s*=\s*("[^"\n]+")`, PreviewResourceCSP},
		{"Android", "../../apps/native/android/ArtifactPreviewView.java", `(?m)String CSP\s*=\s*("[^"\n]+"(?:\s*\+\s*"[^"\n]+")*)`, PreviewCSP},
	} {
		t.Run(tc.client, func(t *testing.T) {
			t.Parallel()
			source, err := os.ReadFile(tc.path)
			if err != nil {
				t.Fatal(err)
			}
			// When the client applies its policy, then it matches the API's resource restrictions.
			match := regexp.MustCompile(tc.declaration).FindStringSubmatch(string(source))
			if len(match) != 2 {
				t.Fatalf("no preview policy literal in %s", tc.path)
			}
			var policy strings.Builder
			for _, quoted := range regexp.MustCompile(`"([^"\n]+)"`).FindAllStringSubmatch(match[1], -1) {
				policy.WriteString(quoted[1])
			}
			if got := policy.String(); got != tc.want {
				t.Errorf("preview policy = %q, want %q", got, tc.want)
			}
		})
	}
}

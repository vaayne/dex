package app

import "testing"

func TestUserChannelAttachmentContentWorksWithoutRunningBot(t *testing.T) {
	t.Parallel()
	// Given only an authorized peer key and published artifact metadata.
	const text = "Report ready"
	const url = "/api/artifacts/01a25993-39fb-78bc-90e8-d4aa3ab44bdc/versions/1"
	const reference = "Open Dex and select Artifacts to download the file.\nDex reference: " + url + "\n\n" + text

	// When the app selects the notice content with no channel runtime.
	for _, want := range []struct {
		peer   string
		size   int
		body   string
		native bool
	}{
		{"telegram:42", 1, text, true},
		{"telegram:42", 0, reference, false},
		{"feishu:ou_42", 1, reference, false},
		{"wechat:42", 1, reference, false},
	} {
		// Then the destination uses its normal file policy while offline.
		if body, native := shapeChannelAttachment(want.peer, text, url, want.size); body != want.body || native != want.native {
			t.Errorf("%s (%d bytes): got (%q, %t), want (%q, %t)", want.peer, want.size, body, native, want.body, want.native)
		}
	}
}

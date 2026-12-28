package task

import (
	"errors"
	"testing"
)

func TestUserCannotIncludeExternalMobileEvidence(t *testing.T) {
	t.Parallel()
	// Given a snapshot with an external phone image.
	for _, field := range []string{"mobileBeforeUrl", "mobileAfterUrl"} {
		m, err := ReadReview(`{"review":{"items":[{"` + field + `":"https://example.org/shot"}]}}`)
		if err != nil {
			t.Fatal(err)
		}
		// When Dex checks the evidence, it must reject the snapshot.
		if err := m.Review.checkEvidence(nil); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: got %v, want invalid evidence", field, err)
		}
	}
}

package runner

import (
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"
)

// NormalizeName validates the display name for a Runner registration.
func NormalizeName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if n := utf8.RuneCountInString(name); n < 1 || n > 60 {
		return "", errors.New("name must be 1 to 60 characters")
	}
	if strings.EqualFold(name, LocalID) {
		return "", fmt.Errorf("%q is reserved for the built-in Local Runner", name)
	}
	return name, nil
}

// Package tunnel supplies the optional transport for the Runner experiment.
package tunnel

import (
	"context"
	"errors"
	"net/http"
)

const Enabled = false

var errDisabled = errors.New("this build does not include Tailcat")

func Listen(context.Context, string, http.Handler, chan<- error) (func(), error) {
	return nil, errDisabled
}
func Client(context.Context, string) (*http.Client, func(), error) { return nil, nil, errDisabled }

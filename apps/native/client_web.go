//go:build js && wasm

package main

import (
	"errors"
	"net/http"
)

func localRequestOrigin() string { return "" }

func sendLocalWorkspace(_ *http.Request, _ http.Handler, _ bool) (*http.Response, error) {
	return nil, errors.New("in-process local workspace is not available on web")
}

func sendLocalDirect(_ *http.Request, _ http.Handler) (*http.Response, error) {
	return nil, errors.New("in-process local workspace is not available on web")
}

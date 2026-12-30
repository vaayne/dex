package main

import "testing"

func TestMediaLoop(t *testing.T) {
	if err := run(); err != nil {
		t.Fatal(err)
	}
}

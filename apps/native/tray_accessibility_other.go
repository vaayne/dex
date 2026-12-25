//go:build !darwin || ios || tvos || watchos

package main

import "github.com/nsgo-dev/nsgo/core"

func nameMacTray(*core.Scope, string) {}

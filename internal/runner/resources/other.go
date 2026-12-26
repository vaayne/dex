//go:build !linux && !darwin

package resources

func collect(*Snapshot)      {}
func disk(*Snapshot, string) {}

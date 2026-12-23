package artifact

import (
	"fmt"
	"testing"
)

func TestUserPublishesArtifactsWithinThePluginQuota(t *testing.T) {
	t.Parallel()
	s := New(t.TempDir(), nil)
	if err := s.Start(); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	publish := func(name, owner string, args PluginPublishArgs) (PluginPublication, error) {
		return s.PublishPlugin(ctx, name, owner, "bot", args)
	}

	// Given a plugin that publishes five 10 MiB files, filling its 50 MiB quota.
	args := PluginPublishArgs{Title: "Report", Content: make([]byte, MaxPluginFileSize)}
	var last PluginPublication
	for i := range 5 {
		args.Filename = fmt.Sprintf("report-%d", i)
		var err error
		last, err = publish("archive", "owner", args)
		if err != nil {
			t.Fatal(err)
		}
	}

	// An identical retry is free. A new publication exceeds the quota.
	if retry, err := publish("archive", "owner", args); err != nil || retry.ID != last.ID || retry.Version != last.Version {
		t.Fatalf("full quota prevented an identical retry: %+v, %v", retry, err)
	}
	newFile := PluginPublishArgs{Title: "Extra", Filename: "extra.txt", Content: []byte("extra")}
	if _, err := publish("archive", "owner", newFile); err == nil {
		t.Fatal("accepted publication over quota")
	}
	if _, err := publish("archive", "reinstalled", newFile); err == nil {
		t.Fatal("reinstallation bypassed the name's quota")
	}

	// Another plugin has its own quota. Its file size limit still applies.
	if _, err := publish("another", "another-owner", newFile); err != nil {
		t.Fatalf("another plugin shares the archive quota: %v", err)
	}
	newFile.Content = make([]byte, MaxPluginFileSize+1)
	if _, err := publish("another", "another-owner", newFile); err == nil {
		t.Fatal("accepted an oversized file")
	}
}

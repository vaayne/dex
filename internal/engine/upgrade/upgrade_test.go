package upgrade

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestUserKeepsUpgradeRecoveryFiles(t *testing.T) {
	t.Parallel()
	for _, stage := range []string{"conflict", "rename", "uncertain"} {
		t.Run(stage, func(t *testing.T) {
			t.Parallel()
			check := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			// Given a prepared upgrade in an isolated data directory.
			root := t.TempDir()
			backup, err := os.MkdirTemp(root, "execution-backup-")
			check(err)
			marker := filepath.Join(root, ".execution-upgrade")
			control := filepath.Join(root, controlFile)
			if stage != "uncertain" {
				check(os.WriteFile(filepath.Join(backup, "candidate"), []byte("new"), 0600))
			}
			if stage == "rename" {
				// A directory cannot be replaced by a file.
				check(os.Mkdir(control, 0700))
			} else {
				check(os.WriteFile(control, []byte("original"), 0600))
			}
			if stage == "conflict" {
				check(os.Symlink("execution-backup-other", marker))
			}
			// When marker creation or replacement fails.
			err = installCandidate(root, backup)
			if err == nil {
				t.Fatal("unexpected replacement")
			}
			// Then a conflicting marker survives, and an ambiguous rename keeps recovery state.
			target, linkErr := os.Readlink(marker)
			_, backupErr := os.Stat(backup)
			switch stage {
			case "conflict":
				if !errors.Is(err, os.ErrExist) || linkErr != nil || target != "execution-backup-other" || !os.IsNotExist(backupErr) {
					t.Fatal(err, target, linkErr, backupErr)
				}
			case "rename":
				if !os.IsNotExist(linkErr) || !os.IsNotExist(backupErr) {
					t.Fatal(err, linkErr, backupErr)
				}
				info, e := os.Stat(control)
				check(e)
				if !info.IsDir() {
					t.Fatal("changed original directory")
				}
				return
			case "uncertain":
				if !errors.Is(err, os.ErrNotExist) || linkErr != nil || target != filepath.Base(backup) || backupErr != nil {
					t.Fatal(err, target, linkErr, backupErr)
				}
			}
			data, err := os.ReadFile(control)
			check(err)
			if string(data) != "original" {
				t.Fatal("changed original control")
			}
		})
	}
}

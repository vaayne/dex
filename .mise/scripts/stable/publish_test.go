package main

import (
	"strings"
	"testing"
)

const day = "2026-12-02"
const tomorrow = "2026-12-03"
const done = "prep pr merge freeze dispatch"
const text = "### Upgrade notes\n\n- Back up the data directory."

func standard(t *testing.T) *scenario { return fixture(t, old, next, text, true) }
func TestUserPublishes(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ previous, tag, date string }{
		{old, next, day}, {"v26.1231.9", "v27.101.1", "2027-01-01"}, {"v27.101.9", "v27.101.10", "2027-01-01"}, {"v27.109.9", "v27.110.1", "2027-01-10"}, {"v27.930.9", "v27.1001.1", "2027-10-01"}, {"v28.228.9", "v28.229.1", "2028-02-29"},
	} {
		t.Run(tc.tag, func(t *testing.T) {
			t.Parallel()
			s := fixture(t, tc.previous, tc.tag, text, true)
			if tc.tag == next {
				s.mac = "false"
			}
			s.start(tc.date, "", done)
			log := s.read("CHANGELOG.md")
			if s.refs[mainRef] != s.refs["refs/heads/release/"+tc.tag] || s.read("VERSION") != tc.tag[1:]+"\n" || !strings.Contains(log, "## ["+tc.tag+"] - "+tc.date+"\n\n"+text) || !strings.Contains(log, "[Unreleased]: https://github.com/vaayne/dex/compare/"+tc.tag+"...HEAD") || !strings.Contains(s.log[len(s.log)-1], "Verified "+tc.tag) {
				t.Fatal(log, s.log)
			}
		})
	}
}
func TestUserStopsBeforeWrites(t *testing.T) {
	t.Parallel()
	fixture(t, old, next, "### Changed\n\n<!-- Add entries -->\n\n-", true).start(day, "Add release notes", "")
	fixture(t, old, next, text, false).start(day, "No changes since", "")
	fixture(t, "v27.0101.1", next, text, true).start(day, "Invalid CalVer", "")
	for _, tag := range []string{"v27.0101.1", "v27.229.1", "v27.431.1", "v27.1301.1", "v27.100.1"} {
		s := standard(t)
		s.refs[prep+tag] = s.source
		before := s.read("CHANGELOG.md")
		s.start(day, "Invalid CalVer", "")
		if s.read("CHANGELOG.md") != before || s.read("VERSION") != old[1:]+"\n" {
			t.Fatal(tag)
		}
	}
	s := fixture(t, "v27.1001.1", next, text, true)
	s.refs[prep+"v27.930.1"] = s.source
	s.start("2027-10-02", "must sort after", "")
	s = standard(t)
	s.refs["refs/heads/release/"+next] = s.source
	s.start(day, "occupied", "")
	s = standard(t)
	s.releases = append(s.releases, publication{Tag: next, Draft: true})
	s.start(day, "occupied", "")
	s = standard(t)
	s.active = true
	s.start(day, "Release is active", "")
	for _, bad := range []string{"", "maybe"} {
		s = standard(t)
		s.mac = bad
		s.start(day, "Invalid SELF_HOSTED_MAC", "")
	}
}
func TestUserRetriesChecks(t *testing.T) {
	t.Parallel()
	s := standard(t)
	s.failCheck = true
	s.start(day, "Check did not pass", "prep pr")
	s.failCheck = false
	s.start(tomorrow, "", done)
	s = fixture(t, "v26.1231.9", "v27.101.1", text, true)
	s.failCheck = true
	s.start("2027-01-01", "Check did not pass", "prep pr")
	s.failCheck = false
	s.start("2027-01-02", "", done)
	if !strings.Contains(s.read("CHANGELOG.md"), "## [v27.101.1] - 2027-01-01") {
		t.Fatal("reservation changed")
	}
	s = standard(t)
	s.otherPR = true
	s.start(day, "waiting for checks", "prep pr")
	s.otherPR = false
	s.noPolicy = true
	s.start(day, "PR policy did not pass", "prep pr")
	s = standard(t)
	s.move = true
	s.start(day, "main moved", "prep pr")
}
func TestUserRebuildsRetiredPR(t *testing.T) {
	t.Parallel()
	s := standard(t)
	s.failCheck = true
	s.start(day, "Check did not pass", "prep pr")
	s.pr.Number = 9
	s.pr.State = "closed"
	s.closed = []pull{s.pr}
	s.pr = pull{}
	delete(s.refs, prep+next)
	s.git("checkout", "--detach", "-q", s.source)
	s.git("commit", "--allow-empty", "-qm", "advance")
	s.refs[mainRef] = s.git("rev-parse", "HEAD")
	s.failCheck = false
	s.start(day, "", "prep pr "+done)
}
func TestUserStopsOnUnexpectedSquash(t *testing.T) {
	t.Parallel()
	for _, race := range []bool{true, false} {
		s := standard(t)
		s.race = race
		s.changeTree = !race
		s.start(day, "unexpected parent or tree", "prep pr merge")
		s.start(day, "Do not publish that commit", "prep pr merge")
	}
}
func TestUserResumesWithoutDispatch(t *testing.T) {
	t.Parallel()
	s := standard(t)
	s.lost = true
	s.start(day, "dispatch response lost", done)
	s.start(day, "without a matching dispatch", done)
	s = standard(t)
	s.failBuild = true
	s.start(day, "runs/16 and re-run its failed jobs", done)
	s.failBuild = false
	s.start(tomorrow, "", done)
	s.pending = true
	s.start(tomorrow, "Mac recovery procedure. Keep "+next, done)
}
func TestUserDetectsIncompleteRelease(t *testing.T) {
	t.Parallel()
	s := standard(t)
	s.missing = "dex_" + next + "_darwin_amd64.tar.gz"
	s.start(day, "Missing assets: "+s.missing, done)
	s.missing = ""
	s.checksum = "dex-agent_" + next + "_darwin_amd64.tar.gz"
	s.start(day, "missing archive checksum entries", done)
}

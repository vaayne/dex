package main

import (
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
)

type publication struct {
	ID        int64  `json:"id"`
	Tag       string `json:"tag_name"`
	Draft     bool   `json:"draft"`
	Pre       bool   `json:"prerelease"`
	Published string `json:"published_at"`
	URL       string `json:"html_url"`
}

func (p publication) official() bool { return !p.Draft && !p.Pre && p.Published != "" }

type catalog []publication

func (c catalog) get(tag string) publication {
	for _, p := range c {
		if p.Tag == tag {
			return p
		}
	}
	return publication{}
}
func (r release) releases(app bool) catalog {
	return r.pages[publication]("releases?per_page=100", app)
}
func (r release) free(tag string, c catalog) bool {
	return r.tag(tag) == "" && r.ref("refs/heads/release/"+tag) == "" && c.get(tag).Tag == ""
}

type asset struct {
	Name  string `json:"name"`
	State string `json:"state"`
	Size  int64  `json:"size"`
}

func archives(tag string) []string {
	var names []string
	for _, target := range []string{"linux_amd64", "linux_arm64", "darwin_arm64", "darwin_amd64"} {
		for _, binary := range []string{"dex", "dex-agent"} {
			names = append(names, binary+"_"+tag+"_"+target+".tar.gz")
		}
	}
	return names
}
func (r release) complete(tag, sha string, p publication) {
	require(p.official() && r.tag(tag) == sha, "Expected a public stable release and matching tag for %s.", tag)
	assets := map[string]bool{}
	for _, a := range r.pages[asset](fmt.Sprintf("releases/%d/assets?per_page=100", p.ID), false) {
		if a.State == "uploaded" && a.Size > 0 {
			assets[a.Name] = true
		}
	}
	expected := append(archives(tag), "checksums.txt")
	for _, suffix := range []string{"-macos-arm64.dmg", "-android-arm64.apk"} {
		name := "dex-" + tag[1:] + suffix
		expected = append(expected, name, name+".sha256")
	}
	expected = append(expected, "appcast-android_arm64.xml", "appcast-macos_arm64.xml")
	missing := slices.DeleteFunc(expected, func(name string) bool { return assets[name] })
	require(len(missing) == 0, "%s is incomplete. Missing assets: %s.", tag, strings.Join(missing, ", "))
	checksums := r.run("", "gh", "release", "download", tag, "--repo", repo, "--pattern", "checksums.txt", "--output", "-")
	entries := map[string]bool{}
	valid := regexp.MustCompile(`^[a-f0-9]{64} [ *]`)
	for line := range strings.SplitSeq(checksums, "\n") {
		if valid.MatchString(line) {
			entries[line[66:]] = true
		}
	}
	for _, name := range archives(tag) {
		require(entries[name], "%s is missing archive checksum entries.", tag)
	}
	require(strings.TrimSpace(r.run("RELEASE_TAG="+tag, "bash", ".mise/scripts/release-mac-assets", "pending")) == "false", "%s is incomplete. The Mac app feed or update manifest is pending.", tag)
	var latest publication
	r.api("releases/latest", false, &latest)
	require(latest.Tag == tag, "%s is not the latest release.", tag)
	r.report(fmt.Sprintf("Verified %s at %s with Linux, Android and macOS assets.", p.URL, sha))
}
func (r release) start(now time.Time) {
	require(r.mac == "true" || r.mac == "false", "Invalid SELF_HOSTED_MAC value %q. Use true or false.", r.mac)
	require(r.git("rev-parse", "HEAD") == r.source, "Checkout does not match the workflow event SHA.")
	r.assertSource()
	current := "v" + r.git("show", r.source+":VERSION")
	_, n := calver(current)
	require(n != nil || match(`^v0\.(0|[1-9]\d*)\.(0|[1-9]\d*)$`, current), "Invalid CalVer tag %s in main VERSION. Use vYY.MDD.R with a valid UTC date, or a legacy v0.x.y stable version.", current)
	releases := r.releases(true)
	var workflow run
	r.api("actions/workflows/release.yml", false, &workflow)
	require(workflow.ID > 0, "Missing Release workflow ID.")
	tag := current
	var merge string
	if p := releases.get(current); p.official() {
		previous := r.tag(current)
		require(previous != "", "Missing tag for %s.", current)
		if err := attempt(func() { r.complete(current, previous, p) }); err != nil {
			recovery := "the original Release run in Actions"
			for _, item := range r.runs("release.yml", "head_sha="+previous) {
				if item.Branch == "release/"+current {
					recovery = item.URL
					break
				}
			}
			require(false, "%s Inspect %s. For missing Mac files, see the Mac recovery procedure. Keep %s.", err, recovery, current)
		}
		tag, merge = r.prepare(now, current, previous, releases)
	} else {
		var pr pull
		if n != nil {
			pr = r.checked("release-prep/"+current, "")
		}
		require(pr.Merged != "", "main VERSION %s is unpublished. Finish or recover the manual Release first.", current)
		r.git("fetch", "--no-tags", "origin", fmt.Sprintf("refs/pull/%d/head", pr.Number))
		merge = r.verifyMerge(tag, pr, r.parents(pr.Head.SHA), pr.Head.SHA)
		r.report(fmt.Sprintf("Resuming %s at %s.", pr.URL, merge))
	}
	r.publish(tag, merge, current, workflow.ID, releases)
}
func (r release) publish(tag, merge, current string, workflow int64, releases catalog) {
	branch := "release/" + tag
	full := "refs/heads/" + branch
	runs := r.runs("release.yml", "branch="+url.QueryEscape(branch)+"&event=workflow_dispatch&head_sha="+merge)
	require(len(runs) <= 1, "Multiple Release runs for %s. Inspect the run history before continuing.", branch)
	sha := r.ref(full)
	require(sha == merge || sha == "" && len(runs) == 0, "%s is missing or points to a different commit. Inspect the branch.", branch)
	var id int64
	if len(runs) == 1 {
		id = runs[0].ID
	} else {
		require(sha == "" && r.tag(tag) == "" && releases.get(tag).Tag == "", "%s already has a branch, tag or release without a matching dispatch. Inspect Release history; recover manually before retrying.", tag)
		r.idle()
		main := r.ref(mainRef)
		require(main == merge || main == r.source && current == tag, "main moved after merge. Start again from main.")
		// Only the creator of this ref can dispatch. A lost response needs manual recovery.
		r.post("git/refs", true, nil, "ref="+full, "sha="+merge)
		require(r.ref(full) == merge, "The release branch changed before dispatch.")
		r.report(fmt.Sprintf("Pinned %s to %s. If dispatch is uncertain, inspect Release runs before dispatching manually.", branch, merge))
		var result struct {
			ID int64 `json:"workflow_run_id"`
		}
		r.post("actions/workflows/release.yml/dispatches", false, &result, "ref="+branch, "inputs[expected_sha]="+merge, "inputs[self_hosted_mac]="+r.mac)
		id = result.ID
		require(id > 0 && id <= 1<<53-1, "Dispatch did not return a run ID. Inspect Release history before retrying.")
		r.report(fmt.Sprintf("Dispatched https://github.com/%s/actions/runs/%d.", repo, id))
		var initial run
		r.api(fmt.Sprintf("actions/runs/%d", id), false, &initial)
		require(initial.ID == id, "Unexpected Release run ID.")
	}
	link := fmt.Sprintf("https://github.com/%s/actions/runs/%d", repo, id)
	r.report(fmt.Sprintf("Watching %s for %s at %s.", link, tag, merge))
	var finished run
	r.wait(link, 265, func() bool {
		var item run
		r.api(fmt.Sprintf("actions/runs/%d", id), false, &item)
		require(item.Workflow == workflow && item.Event == "workflow_dispatch" && item.Branch == branch && item.SHA == merge && item.Repo.Name == repo, "Unexpected Release run identity: %s.", link)
		finished = item
		return item.Status == "completed"
	})
	if err := attempt(func() {
		require(r.ref(full) == merge, "%s moved during Release.", branch)
		r.complete(tag, merge, r.releases(false).get(tag))
		require(finished.Conclusion == "success", "Release concluded %s.", finished.Conclusion)
	}); err != nil {
		require(false, "%s Inspect %s and re-run its failed jobs. If only Mac files are pending, see the Mac recovery procedure. Keep %s.", err, link, tag)
	}
}

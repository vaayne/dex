package main

import (
	"fmt"
	"math/big"
	"regexp"
	"strconv"
	"strings"
	"time"
)

func match(pattern, text string) bool { return regexp.MustCompile(pattern).MatchString(text) }
func calver(tag string) (time.Time, *big.Int) {
	parts := regexp.MustCompile(`^v([1-9]\d)\.([1-9]\d{2,3})\.([1-9]\d*)$`).FindStringSubmatch(tag)
	if parts == nil {
		return time.Time{}, nil
	}
	year, _ := strconv.Atoi(parts[1])
	code, _ := strconv.Atoi(parts[2])
	month, day := time.Month(code/100), code%100
	date := time.Date(2000+year, month, day, 0, 0, 0, 0, time.UTC)
	if date.Year() != 2000+year || date.Month() != month || date.Day() != day {
		return time.Time{}, nil
	}
	seq, _ := new(big.Int).SetString(parts[3], 10)
	return date, seq
}
func reserve(now time.Time, refs map[string]string, releases catalog, current string) string {
	prefix := fmt.Sprintf("v%d.%d.", now.Year()-2000, int(now.Month())*100+now.Day())
	maxSeq := new(big.Int)
	for _, item := range releases {
		if item.official() && strings.HasPrefix(item.Tag, prefix) {
			if _, n := calver(item.Tag); n != nil && n.Cmp(maxSeq) > 0 {
				maxSeq = n
			}
		}
	}
	pending := ""
	for name := range refs {
		tag := strings.TrimPrefix(name, prep)
		if !releases.get(tag).official() {
			require(pending == "", "Multiple pending preparation branches. Inspect them before continuing.")
			pending = tag
		}
	}
	tag := pending
	if tag == "" {
		tag = prefix + maxSeq.Add(maxSeq, big.NewInt(1)).String()
	}
	date, n := calver(tag)
	require(n != nil, "Invalid CalVer tag %s. Use vYY.MDD.R with a valid UTC date and no leading zeros in the date segment.", tag)
	previous, old := calver(current)
	require(old == nil || date.After(previous) || date.Equal(previous) && n.Cmp(old) > 0, "%s must sort after the current CalVer %s.", tag, current)
	return tag
}
func notes(log, tag string) {
	sections := regexp.MustCompile(`(?m)^## \[`).Split(log, -1)
	count := 0
	meaningful, duplicate := false, false
	for _, s := range sections[1:] {
		duplicate = duplicate || strings.HasPrefix(s, tag+"]")
		if !match(`^Unreleased\][^\S\n]*\n`, s) {
			continue
		}
		count++
		body := regexp.MustCompile(`(?m)^\[[^\]]+\]: `).Split(strings.TrimPrefix(s, "Unreleased]"), 2)[0]
		body = regexp.MustCompile("(?s)<!--.*?-->").ReplaceAllString(body, "")
		for line := range strings.SplitSeq(body, "\n") {
			if !match("^\\s*(#|<!--|\x60{3}|~{3}|\\[.*\\]:)", line) && match(`[\p{L}\p{N}]`, line) {
				meaningful = true
				break
			}
		}
	}
	require(count == 1 && meaningful, "Add release notes under ## [Unreleased] in CHANGELOG.md before running Release Stable.")
	require(match(`(?m)^\[Unreleased\]: `, log) && !duplicate, "Check the Unreleased compare link and remove any duplicate release heading.")
}
func (r release) parents(sha string) string { return r.git("show", "-s", "--format=%P", sha) }
func (r release) tree(sha string) string    { return r.git("rev-parse", sha+"^{tree}") }
func (r release) verifyMerge(tag string, p pull, base, head string) string {
	merge := p.Merge
	require(p.Merged != "" && merge != "", "Resolve the merge of %s before continuing.", p.URL)
	r.git("fetch", "--no-tags", "origin", mainRef)
	r.git("merge-base", "--is-ancestor", merge, r.ref(mainRef))
	require(r.parents(merge) == base && r.tree(merge) == r.tree(head), "Version %s was merged to main as %s with an unexpected parent or tree. Re-running Release Stable will stop again. Do not publish that commit. Verify original preparation head %s (%s) and recover the same version by following docs/dev/releasing.md#recover-a-stable-release.", tag, merge, head, p.URL)
	return merge
}

const body = `## What

Prepare the stable VERSION and the dated changelog section.

## Why

Sync release metadata to main before publication.

## How

Roll the maintained Unreleased section into this version.

## Test

Release Stable requires Check and PR policy before merge.`

func (r release) prepare(now time.Time, current, previous string, releases catalog) (string, string) {
	r.idle()
	refs := r.refs(prep + "*")
	tag := reserve(now, refs, releases, current)
	require(r.free(tag, releases), "%s is occupied by a branch, tag or release. Inspect it before making another reservation.", tag)
	require(r.git("diff", "--name-only", previous, r.source, "--", ".", ":!VERSION", ":!CHANGELOG.md") != "", "No changes since the latest release apart from VERSION and CHANGELOG.md.")
	notes(r.git("show", r.source+":CHANGELOG.md"), tag)
	branch := "release-prep/" + tag
	title := "ci: Prepare Dex " + tag
	date, _ := calver(tag)
	r.run("RELEASE_DATE="+date.Format(time.DateOnly), "bash", ".mise/tasks/release/bump", "--prepare-only", tag)
	r.git("add", "--", "VERSION", "CHANGELOG.md")
	tree := r.git("write-tree")
	head := refs[prep+tag]
	if head != "" {
		r.git("fetch", "--no-tags", "origin", prep+tag)
		require(r.parents(head) == r.source && r.tree(head) == tree, "%s was prepared from a different source or has unexpected changes. Inspect it before continuing.", prep+tag)
	} else {
		r.git("-c", "user.name=github-actions[bot]", "-c", "user.email=41898282+github-actions[bot]@users.noreply.github.com", "commit", "-m", title)
		head = r.git("rev-parse", "HEAD")
		r.assertSource()
		r.run("GH_TOKEN="+r.token, "git", "-c", "credential.helper=", "-c", "credential.helper=!gh auth git-credential", "push", "--force-with-lease="+prep+tag+":", "origin", head+":"+prep+tag)
	}
	pr := r.checked(branch, head)
	if pr.Number == 0 {
		r.assertSource()
		r.post("pulls", true, &pr, "title="+title, "head="+branch, "base=main", "body="+body)
	}
	require(pr.State == "open", "Inspect closed release PR %s.", pr.URL)
	r.report(fmt.Sprintf("Prepared %s from %s: %s (head %s).", tag, r.source, pr.URL, head))
	r.checks(branch, head, pr)
	r.assertSource()
	r.idle()
	require(r.free(tag, r.releases(true)), "%s became occupied before merge. Inspect the concurrent release.", tag)
	r.assertSource()
	var result struct {
		Merged bool   `json:"merged"`
		SHA    string `json:"sha"`
	}
	r.post(fmt.Sprintf("pulls/%d/merge", pr.Number), true, &result, "sha="+head, "merge_method=squash")
	require(result.Merged, "GitHub rejected the protected squash merge: %s.", pr.URL)
	merge := r.verifyMerge(tag, r.checked(branch, head), r.source, head)
	require(merge == result.SHA, "The merge response and merged PR disagree.")
	return tag, merge
}

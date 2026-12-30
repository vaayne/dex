package main

import (
	"encoding/json/v2"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const old = "v26.1202.9"
const next = "v26.1202.10"

type scenario struct {
	t                                                                                      *testing.T
	dir, previous, source, tag, mac, missing, checksum                                     string
	refs                                                                                   map[string]string
	releases                                                                               catalog
	pr                                                                                     pull
	closed                                                                                 []pull
	child                                                                                  run
	writes, log                                                                            []string
	failCheck, otherPR, noPolicy, move, race, changeTree, lost, failBuild, pending, active bool
}

func (s *scenario) local(env, name string, args ...string) string {
	s.t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = s.dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + s.dir, "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0", "GIT_ALLOW_PROTOCOL=file"}
	if env != "" {
		cmd.Env = append(cmd.Env, env)
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		s.t.Fatalf("%s %v: %v %s", name, args, err, out)
	}
	return strings.TrimSpace(string(out))
}
func (s *scenario) git(args ...string) string { return s.local("", "git", args...) }
func (s *scenario) write(path, data string) {
	if err := os.WriteFile(filepath.Join(s.dir, path), []byte(data), 0644); err != nil {
		s.t.Fatal(err)
	}
}
func (s *scenario) read(path string) string {
	data, err := os.ReadFile(filepath.Join(s.dir, path))
	if err != nil {
		s.t.Fatal(err)
	}
	return string(data)
}
func fixture(t *testing.T, previous, tag, notes string, changed bool) *scenario {
	t.Helper()
	s := &scenario{t: t, dir: t.TempDir(), tag: tag, mac: "true"}
	s.git("init", "-q")
	s.git("config", "user.name", "Offline")
	s.git("config", "user.email", "test@example.invalid")
	s.write("app", "previous")
	s.write("VERSION", previous[1:]+"\n")
	log := "# Changelog\n\n## [Unreleased]\n\n## [" + previous + "] - 2026-12-02\n\n- Previous.\n\n[Unreleased]: https://github.com/vaayne/dex/compare/" + previous + "...HEAD\n"
	s.write("CHANGELOG.md", log)
	s.git("add", ".")
	s.git("commit", "-qm", "previous")
	s.previous = s.git("rev-parse", "HEAD")
	if changed {
		s.write("app", "updated")
	}
	s.write("CHANGELOG.md", strings.Replace(log, "[Unreleased]\n", "[Unreleased]\n\n"+notes+"\n", 1))
	s.git("commit", "-qam", "update")
	s.source = s.git("rev-parse", "HEAD")
	s.refs = map[string]string{mainRef: s.source, "refs/tags/" + previous: s.previous}
	s.releases = catalog{{ID: 1, Tag: previous, Published: "now", URL: previous}, {Tag: "v26.1202.90", Draft: true}, {Tag: "v26.1202.99-rc.1", Pre: true, Published: "now"}}
	return s
}
func (s *scenario) start(date, want, writes string) {
	s.t.Helper()
	s.git("checkout", "--detach", "-q", s.refs[mainRef])
	now, err := time.Parse(time.DateOnly, date)
	if err != nil {
		s.t.Fatal(err)
	}
	r := release{source: s.refs[mainRef], token: "write", app: "test", mac: s.mac, run: s.command, report: func(line string) { s.log = append(s.log, line) }, pause: func() { must(errors.New("waiting for checks")) }}
	err = attempt(func() { r.start(now) })
	if want == "" && err != nil || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
		s.t.Fatalf("want %q, got %v", want, err)
	}
	if strings.Join(s.writes, " ") != writes {
		s.t.Fatalf("writes %v, want %s", s.writes, writes)
	}
}
func (s *scenario) command(env, name string, args ...string) string {
	t := s.t
	last := args[len(args)-1]
	switch name {
	case "git":
		if args[0] == "ls-remote" {
			var lines []string
			for key, sha := range s.refs {
				for _, pattern := range args[2:] {
					if key == pattern || strings.HasSuffix(pattern, "*") && strings.HasPrefix(key, strings.TrimSuffix(pattern, "*")) {
						lines = append(lines, sha+"\t"+key)
					}
				}
			}
			return strings.Join(lines, "\n")
		}
		if args[0] == "fetch" {
			return ""
		}
		if slices.Contains(args, "push") {
			sha, key, _ := strings.Cut(last, ":")
			if env != "GH_TOKEN=write" || key != prep+s.tag || s.refs[key] != "" || !slices.Contains(args, "--force-with-lease="+key+":") {
				t.Fatal("invalid push")
			}
			s.refs[key] = sha
			s.writes = append(s.writes, "prep")
			return ""
		}
		return s.git(args...)
	case "bash":
		if args[0] == ".mise/scripts/release-mac-assets" {
			if s.pending {
				return "true"
			}
			return "false"
		}
		if args[0] != ".mise/tasks/release/bump" || args[1] != "--prepare-only" {
			t.Fatal(args)
		}
		script, err := filepath.Abs("../../tasks/release/bump")
		if err != nil {
			t.Fatal(err)
		}
		return s.local(env, "bash", script, args[1], args[2])
	case "gh":
	default:
		t.Fatal(name)
	}
	if args[0] == "release" {
		var lines []string
		for _, file := range archives(args[2]) {
			if file != s.checksum {
				lines = append(lines, strings.Repeat("a", 64)+"  "+file)
			}
		}
		return strings.Join(lines, "\n")
	}
	path := strings.TrimPrefix(last, "repos/vaayne/dex/")
	fields := map[string]string{}
	for i, a := range args {
		if a == "-f" {
			key, value, _ := strings.Cut(args[i+1], "=")
			fields[key] = value
		}
	}
	encode := func(v any) string {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	page := func(v any) string { return encode([]any{v}) }
	branch := "release/" + s.tag
	if path == "pulls" || path == "pulls/12/merge" || path == "git/refs" {
		if env != "GH_TOKEN=write" {
			t.Fatal("missing app token")
		}
	} else if !strings.HasPrefix(path, "releases?") && env != "" {
		t.Fatal("unexpected app token")
	}
	switch {
	case path == "actions/workflows/release.yml":
		return `{"id":11}`
	case path == "releases/latest":
		for _, p := range slices.Backward(s.releases) {
			if p.official() {
				return encode(p)
			}
		}
	case strings.HasPrefix(path, "releases?"):
		items := []publication{}
		for _, p := range s.releases {
			if !p.Draft || env == "GH_TOKEN=write" {
				items = append(items, p)
			}
		}
		return page(items)
	case strings.Contains(path, "/assets?"):
		tag := s.releases[0].Tag
		if strings.HasPrefix(path, "releases/2/") {
			tag = s.tag
		}
		apk, dmg := "dex-"+tag[1:]+"-android-arm64.apk", "dex-"+tag[1:]+"-macos-arm64.dmg"
		var assets []asset
		for _, file := range append(archives(tag), "checksums.txt", apk, apk+".sha256", dmg, dmg+".sha256", "appcast-android_arm64.xml", "appcast-macos_arm64.xml") {
			if file != s.missing {
				assets = append(assets, asset{file, "uploaded", 1})
			}
		}
		return page(assets)
	case strings.HasPrefix(path, "pulls?"):
		list := append([]pull{}, s.closed...)
		if s.pr.Number != 0 {
			list = append(list, s.pr)
		}
		return page(list)
	case path == "pulls":
		s.pr = pull{Number: 12, State: "open", URL: "PR", Head: ref{s.refs[prep+s.tag], fields["head"], repository{repo}}, Base: ref{"", "main", repository{repo}}}
		s.pr.User.Login = "test[bot]"
		s.pr.User.Type = "Bot"
		s.writes = append(s.writes, "pr")
		return encode(s.pr)
	case strings.Contains(path, "check-fast.yml/runs?") || strings.Contains(path, "pr-policy.yml/runs?"):
		if s.move {
			s.refs[mainRef] = s.previous
		}
		n := 12
		if s.otherPR {
			n = 23
		}
		id, c := 14, "success"
		if strings.Contains(path, "pr-policy") {
			id, c = 15, "skipped"
		} else if s.failCheck {
			c = "failure"
		}
		return page(map[string]any{"workflow_runs": []any{map[string]any{"id": id, "head_sha": s.pr.Head.SHA, "run_attempt": 1, "status": "completed", "conclusion": c, "pull_requests": []any{map[string]int{"number": n}}}}})
	case path == "actions/runs/15/attempts/1/jobs":
		if s.noPolicy {
			return `{"jobs":[]}`
		}
		return `{"jobs":[{"name":"PR policy","conclusion":"skipped"}]}`
	case path == "pulls/12/merge":
		if fields["sha"] != s.pr.Head.SHA || fields["merge_method"] != "squash" || !slices.Contains(args, "PUT") {
			t.Fatal(fields)
		}
		parent := s.git("rev-parse", s.pr.Head.SHA+"^")
		if s.race {
			parent = s.previous
		}
		tree := s.pr.Head.SHA + "^{tree}"
		if s.changeTree {
			s.write("app", "changed")
			s.git("add", "app")
			tree = s.git("write-tree")
		}
		sha := s.git("commit-tree", tree, "-p", parent, "-m", "squash")
		s.pr.Merged = "now"
		s.pr.State = "closed"
		s.pr.Merge = sha
		s.refs[mainRef] = sha
		s.writes = append(s.writes, "merge")
		return encode(map[string]any{"merged": true, "sha": sha})
	case path == "git/refs":
		if fields["ref"] != "refs/heads/"+branch || fields["sha"] != s.pr.Merge {
			t.Fatal(fields)
		}
		s.refs[fields["ref"]] = s.pr.Merge
		s.writes = append(s.writes, "freeze")
		return "{}"
	case path == "actions/workflows/release.yml/dispatches":
		if fields["ref"] != branch || fields["inputs[expected_sha]"] != s.pr.Merge || fields["inputs[self_hosted_mac]"] != s.mac {
			t.Fatal(fields)
		}
		s.writes = append(s.writes, "dispatch")
		if s.lost {
			must(errors.New("dispatch response lost"))
		}
		s.child = run{ID: 16, Workflow: 11, Event: "workflow_dispatch", Branch: branch, SHA: s.pr.Merge, Repo: repository{repo}, Status: "completed", Conclusion: "success"}
		return `{"workflow_run_id":16}`
	case strings.Contains(path, "release.yml/runs?"):
		items := []run{}
		if strings.Contains(path, "status=") {
			if s.active {
				items = append(items, run{URL: "active"})
			}
		} else if s.child.ID != 0 {
			items = append(items, s.child)
		}
		return page(map[string]any{"workflow_runs": items})
	case path == "actions/runs/16":
		if s.failBuild {
			s.child.Conclusion = "failure"
		} else {
			s.child.Conclusion = "success"
			if s.refs["refs/tags/"+s.tag] == "" {
				s.releases = append(s.releases, publication{ID: 2, Tag: s.tag, Published: "now", URL: s.tag})
				s.refs["refs/tags/"+s.tag] = s.pr.Merge
			}
		}
		return encode(s.child)
	}
	t.Fatal(path)
	return ""
}

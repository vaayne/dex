package main

import (
	"cmp"
	"encoding/json/v2"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"time"
)

const repo = "vaayne/dex"
const mainRef = "refs/heads/main"
const prep = "refs/heads/release-prep/"

// Stop this command at the first failed precondition or external command.
// Only release failures are caught, so programming errors still surface.
type failure struct{ error }

func require(ok bool, format string, args ...any) {
	if !ok {
		panic(failure{fmt.Errorf(format, args...)})
	}
}
func must(err error) {
	if err != nil {
		panic(failure{err})
	}
}
func attempt(fn func()) (err error) {
	defer func() {
		if v := recover(); v != nil {
			if f, ok := v.(failure); ok {
				err = f.error
			} else {
				panic(v)
			}
		}
	}()
	fn()
	return nil
}

type release struct {
	source, app, token, mac string
	run                     func(env, name string, args ...string) string
	report                  func(string)
	pause                   func()
}

func command(env, name string, args ...string) string {
	cmd := exec.Command(name, args...)
	cmd.Stderr = os.Stderr
	cmd.Env = os.Environ()
	if env != "" {
		cmd.Env = append(cmd.Env, env)
	}
	data, err := cmd.Output()
	if err != nil {
		must(fmt.Errorf("%s %s: %w", name, strings.Join(args, " "), err))
	}
	return string(data)
}
func main() {
	token := os.Getenv("RELEASE_APP_TOKEN")
	must(os.Unsetenv("RELEASE_APP_TOKEN"))
	r := release{source: os.Getenv("GITHUB_SHA"), app: os.Getenv("RELEASE_APP_SLUG"), token: token, mac: cmp.Or(os.Getenv("SELF_HOSTED_MAC"), "true"), run: command, pause: func() { time.Sleep(15 * time.Second) }, report: func(s string) {
		fmt.Println(s)
		if path := os.Getenv("GITHUB_STEP_SUMMARY"); path != "" {
			f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0666)
			must(err)
			_, err = fmt.Fprint(f, s+"\n\n")
			closeErr := f.Close()
			must(err)
			must(closeErr)
		}
	}}
	err := attempt(func() {
		require(os.Getenv("GITHUB_REPOSITORY") == repo && os.Getenv("GITHUB_REF") == mainRef && os.Getenv("GITHUB_EVENT_NAME") == "workflow_dispatch" && match("^[a-f0-9]{40}$", r.source), "Run Release Stable from vaayne/dex main.")
		require(os.Getenv("GH_TOKEN") != "" && token != "" && r.app != "", "Set up the stable-release Environment and its GitHub App.")
		r.start(time.Now().UTC())
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
func (r release) git(args ...string) string { return strings.TrimSpace(r.run("", "git", args...)) }
func (r release) refs(names ...string) map[string]string {
	out := map[string]string{}
	for line := range strings.SplitSeq(r.git(append([]string{"ls-remote", "origin"}, names...)...), "\n") {
		if line == "" {
			continue
		}
		sha, name, ok := strings.Cut(line, "\t")
		require(ok && sha != "", "Invalid remote ref.")
		out[name] = sha
	}
	return out
}
func (r release) ref(name string) string { return r.refs(name)[name] }
func (r release) tag(tag string) string {
	name := "refs/tags/" + tag
	refs := r.refs(name, name+"^{}")
	return cmp.Or(refs[name+"^{}"], refs[name])
}
func (r release) assertSource() {
	require(r.ref(mainRef) == r.source, "main moved. Start a new run from main and inspect any existing preparation PR.")
}
func (r release) api(path string, app bool, out any, args ...string) {
	env := ""
	if app {
		env = "GH_TOKEN=" + r.token
	}
	params := append([]string{"api", "-H", "X-GitHub-Api-Version: 2026-03-10"}, args...)
	raw := r.run(env, "gh", append(params, "repos/"+repo+"/"+path)...)
	if out != nil {
		must(json.Unmarshal([]byte(raw), out))
	}
}
func (r release) pages[T any](path string, app bool) []T {
	var pages [][]T
	r.api(path, app, &pages, "--paginate", "--slurp")
	require(len(pages) > 0, "Missing API page for %s.", path)
	var items []T
	for _, page := range pages {
		require(page != nil, "Invalid API page for %s.", path)
		items = append(items, page...)
	}
	return items
}
func (r release) post(path string, app bool, out any, fields ...string) {
	method := "POST"
	if strings.HasSuffix(path, "/merge") {
		method = "PUT"
	}
	args := []string{"-X", method}
	for _, field := range fields {
		args = append(args, "-f", field)
	}
	r.api(path, app, out, args...)
}

type repository struct {
	Name string `json:"full_name"`
}
type ref struct {
	SHA  string     `json:"sha"`
	Ref  string     `json:"ref"`
	Repo repository `json:"repo"`
}
type pull struct {
	Number int    `json:"number"`
	State  string `json:"state"`
	URL    string `json:"html_url"`
	User   struct {
		Login string `json:"login"`
		Type  string `json:"type"`
	} `json:"user"`
	Head   ref    `json:"head"`
	Base   ref    `json:"base"`
	Draft  bool   `json:"draft"`
	Auto   any    `json:"auto_merge"`
	Merged string `json:"merged_at"`
	Merge  string `json:"merge_commit_sha"`
}

func (r release) checked(branch, head string) pull {
	var found pull
	for _, p := range r.pages[pull]("pulls?state=all&head="+url.QueryEscape("vaayne:"+branch)+"&base=main&per_page=100", false) {
		if p.State == "closed" && p.Merged == "" {
			continue
		}
		require(found.Number == 0, "Multiple PRs for %s. Inspect them before continuing.", branch)
		require(p.Number > 0 && p.User.Login == r.app+"[bot]" && p.User.Type == "Bot" && p.Head.Repo.Name == repo && p.Base.Repo.Name == repo && p.Base.Ref == "main" && p.Head.Ref == branch && p.Head.SHA != "" && (head == "" || p.Head.SHA == head) && !p.Draft && p.Auto == nil, "Unexpected PR identity or head: %s.", p.URL)
		found = p
	}
	return found
}

type run struct {
	ID         int64      `json:"id"`
	Workflow   int64      `json:"workflow_id"`
	Attempt    int        `json:"run_attempt"`
	URL        string     `json:"html_url"`
	Status     string     `json:"status"`
	Conclusion string     `json:"conclusion"`
	SHA        string     `json:"head_sha"`
	Branch     string     `json:"head_branch"`
	Event      string     `json:"event"`
	Repo       repository `json:"repository"`
	PRs        []struct {
		Number int `json:"number"`
	} `json:"pull_requests"`
}

func (r release) runs(workflow, query string) []run {
	var pages []struct {
		Runs []run `json:"workflow_runs"`
	}
	r.api("actions/workflows/"+workflow+"/runs?"+query+"&per_page=100", false, &pages, "--paginate", "--slurp")
	require(len(pages) > 0, "Missing workflow runs.")
	var items []run
	for _, p := range pages {
		require(p.Runs != nil, "Missing workflow runs.")
		items = append(items, p.Runs...)
	}
	return items
}
func (r release) idle() {
	for _, state := range []string{"queued", "in_progress", "requested", "waiting", "pending"} {
		if active := r.runs("release.yml", "status="+state); len(active) > 0 {
			require(false, "Release is active: %s. Inspect it before starting another release.", active[0].URL)
		}
	}
}
func (r release) wait(label string, n int, ready func() bool) {
	for range n {
		if ready() {
			return
		}
		r.pause()
	}
	require(false, "Timed out waiting for %s. Inspect GitHub before retrying.", label)
}
func (r release) checks(branch, head string, pr pull) {
	lookup := func(workflow string) run {
		for _, item := range r.runs(workflow, "event=pull_request&head_sha="+head+"&branch="+url.QueryEscape(branch)) {
			for _, p := range item.PRs {
				if item.SHA == head && p.Number == pr.Number {
					return item
				}
			}
		}
		return run{}
	}
	r.wait("Check and PR policy", 100, func() bool {
		r.assertSource()
		live := r.checked(branch, head)
		require(live.State == "open" && live.Number == pr.Number, "Release PR changed: %s.", pr.URL)
		check, policy := lookup("check-fast.yml"), lookup("pr-policy.yml")
		if check.Status != "completed" || policy.Status != "completed" {
			return false
		}
		require(check.Conclusion == "success", "Check did not pass: %s.", check.URL)
		var page struct {
			Jobs []struct {
				Name       string `json:"name"`
				Conclusion string `json:"conclusion"`
			} `json:"jobs"`
		}
		r.api(fmt.Sprintf("actions/runs/%d/attempts/%d/jobs", policy.ID, policy.Attempt), false, &page)
		ok := func(c string) bool { return c == "success" || c == "skipped" }
		passed := false
		for _, j := range page.Jobs {
			if j.Name == "PR policy" && ok(j.Conclusion) {
				passed = true
			}
		}
		require(ok(policy.Conclusion) && passed, "PR policy did not pass: %s.", policy.URL)
		r.report(fmt.Sprintf("Check passed: %s. PR policy: %s.", check.URL, policy.URL))
		return true
	})
}

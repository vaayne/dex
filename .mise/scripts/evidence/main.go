package main

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"log"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

type status struct {
	Name       string `json:"name"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
}

func (s status) passed() bool { return s.Status == "completed" && s.Conclusion == "success" }

type repo struct {
	FullName string `json:"full_name"`
}
type run struct {
	status
	ID             int64  `json:"id"`
	Workflow       int64  `json:"workflow_id"`
	Path           string `json:"path"`
	Attempt        int64  `json:"run_attempt"`
	Repository     repo   `json:"repository"`
	HeadRepository repo   `json:"head_repository"`
	Event          string `json:"event"`
	Branch         string `json:"head_branch"`
	SHA            string `json:"head_sha"`
}
type job struct {
	status
	ID      int64    `json:"run_id"`
	Attempt int64    `json:"run_attempt"`
	SHA     string   `json:"head_sha"`
	Steps   []status `json:"steps"`
}
type page struct {
	Count int   `json:"total_count"`
	Jobs  []job `json:"jobs"`
}

func required() map[string][]string {
	setup := []string{"actions/checkout", "jdx/mise-action"}
	build := append(setup, "actions/cache/restore", "mise run install")
	race := append(setup, "actions/cache/restore", "go mod download", "mise run install dexoar")
	jobs := map[string][]string{
		"Lint and drift":     append(setup, "mise run install", "prek validate-config prek.toml", "dprint check", ".mise/scripts/check-testpolicy", "mise run check scripts", "mise run generate --check", "git diff --check"),
		"Web":                append(setup, "mise run install web", "mise run check web"),
		"Go lint":            append(build, "mise run check go lint"),
		"Go build and tests": append(build, "go clean -testcache", "mise run check go build-without-integration"),
		"Native builds":      append(build, "mise run check native"),
	}
	for _, s := range []struct {
		name, path string
		count      int
		steps      []string
	}{{"App tests", "app", 3, build}, {"Engine race tests", "engine", 1, race}, {"Session race tests", "session", 2, race}} {
		for i := range s.count {
			name := s.name
			if s.count > 1 {
				name += fmt.Sprintf(" (%d)", i+1)
			}
			jobs[name] = append(s.steps[:len(s.steps):len(s.steps)], fmt.Sprintf(".mise/scripts/check-go-shard ./internal/%s %d %d", s.path, i, s.count), "actions/upload-artifact")
		}
	}
	return jobs
}

var version = regexp.MustCompile(`^(Run [^ ]+)@v[0-9.]+$`)

func find(repository, sha string, api func(string, any) error) int64 {
	var workflow run
	var runs struct {
		Runs []run `json:"workflow_runs"`
	}
	var p page
	get := func(path string, out any) bool {
		if err := api(path, out); err != nil {
			fmt.Fprintln(os.Stderr, "Full Check evidence unavailable. Run all release checks.")
			return false
		}
		return true
	}
	if !get("workflows/check.yml", &workflow) || workflow.Path != ".github/workflows/check.yml" || workflow.ID <= 0 || workflow.ID > 1<<53-1 {
		return 0
	}
	if !get(fmt.Sprintf("workflows/%d/runs?branch=main&event=push&head_sha=%s&per_page=1", workflow.ID, sha), &runs) || len(runs.Runs) == 0 {
		return 0
	}
	r := runs.Runs[0]
	if r.Workflow != workflow.ID || r.Path != workflow.Path || r.Repository.FullName != repository || r.HeadRepository.FullName != repository || r.Event != "push" || r.Branch != "main" || r.SHA != sha || r.ID <= 0 || r.ID > 1<<53-1 || r.Attempt <= 0 || r.Attempt > 1<<53-1 || !r.passed() {
		return 0
	}
	jobs := required()
	if !get(fmt.Sprintf("runs/%d/attempts/%d/jobs", r.ID, r.Attempt), &p) || p.Count != len(jobs) || len(p.Jobs) != p.Count {
		return 0
	}
	for _, j := range p.Jobs {
		if j.ID != r.ID || j.Attempt != r.Attempt || j.SHA != sha || !j.passed() || jobs[j.Name] == nil {
			return 0
		}
		pending := map[string]bool{}
		for _, cmd := range jobs[j.Name] {
			pending["Run "+cmd] = true
		}
		for _, step := range j.Steps {
			if step.Conclusion == "skipped" && (step.Name == "Trim build cache" || step.Name == "Save build cache") {
				continue
			}
			if !step.passed() {
				return 0
			}
			delete(pending, version.ReplaceAllString(step.Name, "$1"))
		}
		if len(pending) > 0 {
			return 0
		}
		delete(jobs, j.Name)
	}
	return r.ID
}
func appendLine(key, s string) {
	f, err := os.OpenFile(os.Getenv(key), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0666)
	if err != nil {
		log.Fatal(err)
	}
	_, err = fmt.Fprintln(f, s)
	closeErr := f.Close()
	if err != nil {
		log.Fatal(err)
	}
	if closeErr != nil {
		log.Fatal(closeErr)
	}
}
func main() {
	raw, err := exec.Command("git", "rev-parse", "HEAD").Output()
	if err != nil {
		log.Fatal(err)
	}
	head := strings.TrimSpace(string(raw))
	repository := os.Getenv("GITHUB_REPOSITORY")
	var id int64
	if head == os.Getenv("GITHUB_SHA") {
		id = find(repository, head, func(path string, out any) error {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			data, err := exec.CommandContext(ctx, "gh", "api", "repos/"+repository+"/actions/"+path).Output()
			if err != nil {
				return err
			}
			return json.Unmarshal(data, out)
		})
	}
	summary := "No complete main push evidence for " + head + ". Run Full Check here."
	if id != 0 {
		summary = fmt.Sprintf("Reuse Full Check https://github.com/%s/actions/runs/%d for %s", repository, id, head)
	}
	fmt.Println(summary)
	appendLine("GITHUB_STEP_SUMMARY", summary)
	appendLine("GITHUB_OUTPUT", fmt.Sprintf("reuse=%t", id != 0))
}

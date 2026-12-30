package main

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"go.yaml.in/yaml/v3"
	"os"
	"strings"
	"testing"
)

func TestUserReusesCompletePush(t *testing.T) {
	t.Parallel()
	var workflow struct {
		On   struct{ Push struct{ Branches []string } }
		Jobs map[string]struct {
			Name     string
			Strategy struct{ Matrix struct{ Shard []string } }
			Steps    []struct{ Name, Run, Uses string }
		}
	}
	data, err := os.ReadFile("../../../.github/workflows/check.yml")
	if err != nil {
		t.Fatal(err)
	}
	if err = yaml.Unmarshal(data, &workflow); err != nil {
		t.Fatal(err)
	}
	if strings.Join(workflow.On.Push.Branches, ",") != "main" {
		t.Fatal("main push required")
	}
	const sha = "abc"
	const repository = "vaayne/dex"
	success := status{Status: "completed", Conclusion: "success"}
	wf := run{ID: 42, Path: ".github/workflows/check.yml"}
	base := run{status: success, ID: 71, Workflow: wf.ID, Path: wf.Path, Attempt: 1, Repository: repo{repository}, HeadRepository: repo{repository}, Event: "push", Branch: "main", SHA: sha}
	fixture := func() page {
		var p page
		for _, j := range workflow.Jobs {
			shards := j.Strategy.Matrix.Shard
			if len(shards) == 0 {
				shards = []string{""}
			}
			for i, shard := range shards {
				item := job{status: success, ID: 71, Attempt: 1, SHA: sha}
				item.Name = strings.ReplaceAll(j.Name, "$"+"{{ matrix.shard }}", shard)
				for _, step := range j.Steps {
					s := success
					s.Name = step.Name
					if s.Name == "" {
						s.Name = "Run " + step.Run + step.Uses
						s.Name = strings.NewReplacer("$"+"{{ strategy.job-index }}", fmt.Sprint(i), "$"+"{{ strategy.job-total }}", fmt.Sprint(len(shards))).Replace(s.Name)
					}
					item.Steps = append(item.Steps, s)
				}
				p.Jobs = append(p.Jobs, item)
			}
		}
		p.Count = len(p.Jobs)
		return p
	}
	lookup := func(r run, p page) int64 {
		responses := map[string]any{"workflows/check.yml": wf, "workflows/42/runs?branch=main&event=push&head_sha=abc&per_page=1": map[string]any{"workflow_runs": []run{r}}, "runs/71/attempts/1/jobs": p}
		return find(repository, sha, func(path string, out any) error {
			raw, err := json.Marshal(responses[path])
			if err != nil {
				return err
			}
			return json.Unmarshal(raw, out)
		})
	}
	p := fixture()
	if lookup(base, p) != 71 {
		t.Fatalf("workflow drift: %+v", p)
	}
	for i, j := range p.Jobs {
		for k, s := range j.Steps {
			if s.Name == "Trim build cache" || s.Name == "Save build cache" {
				p.Jobs[i].Steps[k].Conclusion = "skipped"
				continue
			}
			original := j.Steps[k].Name
			p.Jobs[i].Steps[k].Name = "missing"
			if lookup(base, p) != 0 {
				t.Errorf("accepted %s without %s", j.Name, original)
			}
			p.Jobs[i].Steps[k].Name = original
		}
	}
	if lookup(base, p) != 71 {
		t.Fatal("optional cache steps")
	}
	for _, patch := range []string{`{"event":"pull_request"}`, `{"event":"workflow_dispatch"}`, `{"head_branch":"topic"}`, `{"head_sha":"other"}`, `{"workflow_id":99}`, `{"path":"other"}`, `{"repository":{"full_name":"fork"}}`, `{"head_repository":{"full_name":"fork"}}`, `{"status":"in_progress"}`, `{"conclusion":"failure"}`, `{"conclusion":"cancelled"}`, `{"conclusion":"skipped"}`, `{"run_attempt":2}`} {
		r := base
		if err := json.Unmarshal([]byte(patch), &r); err != nil || lookup(r, p) != 0 {
			t.Fatal(patch, err)
		}
	}
	for i, change := range []func(*page){
		func(p *page) { p.Jobs = p.Jobs[1:] }, func(p *page) { p.Jobs = p.Jobs[1:]; p.Count-- },
		func(p *page) { p.Jobs[0] = p.Jobs[1] }, func(p *page) { p.Jobs[0].Steps = nil },
		func(p *page) { p.Jobs[0].Conclusion = "failure" }, func(p *page) { p.Jobs[0].Conclusion = "skipped" },
		func(p *page) { p.Jobs[0].Steps[0].Conclusion = "failure" }, func(p *page) { p.Jobs[0].Steps[0].Conclusion = "skipped" },
		func(p *page) { p.Jobs[0].Attempt++ }, func(p *page) { p.Jobs[0].SHA = "other" }, func(p *page) { p.Jobs[0].ID++ },
	} {
		p := fixture()
		change(&p)
		if lookup(base, p) != 0 {
			t.Errorf("accepted invalid job %d", i)
		}
	}
	for _, err := range []error{nil, errors.New("offline")} {
		if find(repository, sha, func(string, any) error { return err }) != 0 {
			t.Fatal("missing evidence")
		}
	}
}

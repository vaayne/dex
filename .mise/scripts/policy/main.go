package main

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"unicode/utf8"
)

func matches(pattern, text string) bool { return regexp.MustCompile(pattern).MatchString(text) }
func subject(s, label string) []string {
	var issues []string
	if !matches("^[a-z][a-z0-9-]*: [^\r\n\u2028\u2029]+$", s) {
		issues = append(issues, label+" must use <scope>: <description>.")
	}
	if matches("^(feat|fix|chore|refactor|style|perf|build|test|revert):", s) {
		issues = append(issues, label+" must use the affected area, not a Conventional Commit type.")
	}
	if utf8.RuneCountInString(s) > 72 {
		issues = append(issues, label+" must have at most 72 characters.")
	}
	return issues
}
func commit(message string) ([]string, error) {
	title, _, _ := strings.Cut(message, "\n")
	title = strings.TrimSuffix(title, "\r")
	if matches("^(Merge |Revert |fixup! |squash! )", title) {
		return nil, nil
	}
	issues := subject(title, "Subject")
	cmd := exec.Command("git", "interpret-trailers", "--parse")
	cmd.Stdin = strings.NewReader(message)
	trailers, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	if matches("(?im)^Signed-off-by:", string(trailers)) {
		issues = append(issues, "Remove Signed-off-by: trailers.")
	}
	return issues, nil
}
func explains(test string) bool {
	for _, para := range regexp.MustCompile("\n[ \t]*\n").Split(test, -1) {
		if !matches(`\bdev:screenshots\b`, para) || !matches(`(?i)\b(skip(ped)?|not (run|taken|needed|required)|no screenshots|omit(ted)?)\b`, para) {
			continue
		}
		clean := regexp.MustCompile("\x60[^\x60\n]*\\bdev:screenshots\\b[^\x60\n]*\x60|\\b(mise run )?dev:screenshots\\b").ReplaceAllString(para, "")
		if matches(`(?i)(\b(because|since|due to)|:)\s+\p{L}`, clean) {
			return true
		}
	}
	return false
}

var invalid = errors.New("PR metadata must include title, body, draft (or isDraft), and changed file paths.")

type pull struct {
	Title, Body, Draft, IsDraft any
	Files                       []any
}

func validate(p pull) ([]string, error) {
	title, tok := p.Title.(string)
	body, bok := p.Body.(string)
	if p.Draft == nil {
		p.Draft = p.IsDraft
	}
	draft, dok := p.Draft.(bool)
	if !tok || !bok && p.Body != nil || !dok || p.Files == nil {
		return nil, invalid
	}
	ui := false
	for _, file := range p.Files {
		if obj, ok := file.(map[string]any); ok {
			file = obj["path"]
		}
		path, ok := file.(string)
		if !ok || path == "" {
			return nil, invalid
		}
		if matches(`^apps/web/src/(components|routes)/`, path) && !matches(`\.test\.[^/]+$`, path) {
			ui = true
		}
	}
	issues := subject(title, "Title")
	body = regexp.MustCompile("(?s)<!--.*?-->").ReplaceAllString(strings.ReplaceAll(body, "\r\n", "\n"), "")
	sections := map[string]string{}
	headers := regexp.MustCompile("(?m)^ {0,3}##[ \t]+([^\n]+)$").FindAllStringSubmatchIndex(body, -1)
	for i, h := range headers {
		name := strings.TrimSpace(body[h[2]:h[3]])
		end := len(body)
		if i+1 < len(headers) {
			end = headers[i+1][0]
		}
		if _, ok := sections[name]; !ok {
			sections[name] = strings.TrimSpace(body[h[1]:end])
		}
	}
	for _, name := range []string{"What", "Why", "How", "Test", "Checklist"} {
		if sections[name] == "" {
			issues = append(issues, "Fill in ## "+name+".")
		}
	}
	if ui && !matches(`!\[[^\]\n]*\]\(<?https://github\.com/(user-attachments/assets|[^\s<>()]+/assets)/[^\s<>()]+>?([ \t]+"[^"\n]*")?[ \t]*\)`, body) && !explains(sections["Test"]) {
		issues = append(issues, "Attach GitHub screenshots or explain in ## Test why you skipped dev:screenshots.")
	}
	if list := sections["Checklist"]; !draft && list != "" {
		items := regexp.MustCompile(`(?m)^[ \t]*(?:[-*+]|\d+[.)])[ \t]+\[([ xX])\](?:[ \t]|$)`).FindAllStringSubmatch(list, -1)
		missing := len(items) == 0
		for _, item := range items {
			missing = missing || item[1] == " "
		}
		if missing {
			issues = append(issues, "Add at least one checklist item and check all checklist items in ## Checklist.")
		}
	}
	return issues, nil
}
func gh(args ...string) ([]byte, error) {
	cmd := exec.Command("gh", args...)
	cmd.Stderr = os.Stderr
	return cmd.Output()
}
func check(mode, input string) ([]string, error) {
	var raw []byte
	var err error
	remote := mode == "pr" && matches(`^[1-9]\d*$`, input)
	switch {
	case remote:
		raw, err = gh("pr", "view", input, "--json", "title,body,isDraft,files")
	case input == "-":
		raw, err = io.ReadAll(os.Stdin)
	default:
		raw, err = os.ReadFile(input)
	}
	if err != nil {
		return nil, err
	}
	if mode == "commit-msg" {
		return commit(string(raw))
	}
	var p pull
	var fields map[string]any
	if err = json.Unmarshal(raw, &fields); err != nil {
		return nil, err
	}
	if _, ok := fields["body"]; !ok {
		return nil, invalid
	}
	p.Title = fields["title"]
	p.Body = fields["body"]
	p.Draft = fields["draft"]
	p.IsDraft = fields["isDraft"]
	p.Files, _ = fields["files"].([]any)
	if remote && len(p.Files) >= 100 {
		pages, err := gh("api", "--paginate", "repos/{owner}/{repo}/pulls/"+input+"/files?per_page=100", "--jq", "[.[].filename] | @json")
		if err != nil {
			return nil, err
		}
		p.Files = nil
		for page := range strings.SplitSeq(strings.TrimSpace(string(pages)), "\n") {
			var files []any
			if err = json.Unmarshal([]byte(page), &files); err != nil {
				return nil, err
			}
			p.Files = append(p.Files, files...)
		}
		if len(p.Files) >= 3000 {
			return nil, errors.New("GitHub lists at most 3,000 changed files. Split this pull request to check all files.")
		}
	}
	return validate(p)
}
func main() {
	args := os.Args[1:]
	mode, input := "", "-"
	if len(args) > 0 {
		mode = args[0]
	}
	if len(args) > 1 {
		input = args[1]
	}
	var issues []string
	var err error
	if len(args) > 2 || mode != "pr" && (mode != "commit-msg" || input == "-") {
		err = errors.New("Usage: policy pr [<pr-number>|<json-file>|-] or policy commit-msg <message-file>")
	} else {
		issues, err = check(mode, input)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
	}
	for _, s := range issues {
		fmt.Fprintln(os.Stderr, "- "+s)
	}
	if err != nil || len(issues) > 0 {
		template := ""
		if mode == "pr" {
			template = ".github/pull_request_template.md and "
		}
		fmt.Fprintln(os.Stderr, "See "+template+".agents/rules/workflow.md.")
		os.Exit(1)
	}
	if mode == "pr" {
		fmt.Println("PR policy passed.")
	}
}

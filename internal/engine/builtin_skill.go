package engine

import (
	"bytes"
	"embed"
	"fmt"
	"io/fs"
	"path"
	"strings"
	"unicode/utf8"

	"github.com/vaayne/dex/internal/durable"
	"github.com/vaayne/dex/internal/durable/tools"
)

//go:embed builtin
var builtinFiles embed.FS

const builtinSkillScope = "builtin"

// builtinSkillStore reads the static contents of the binary, never a Runner
// or a managed store. The directory, not the front matter name, owns the path.
type builtinSkillStore struct{ files fs.FS }

var builtinSkills = builtinSkillStore{files: builtinFiles}

func (b builtinSkillStore) list() []SkillInfo {
	indexes, _ := fs.Glob(b.files, builtinSkillScope+"/*/SKILL.md")
	var skills []SkillInfo
	for _, index := range indexes {
		body, err := fs.ReadFile(b.files, index)
		if err != nil {
			continue
		}
		name, desc, warning := parseSkill(string(body), path.Base(path.Dir(index)))
		skills = append(skills, SkillInfo{Name: name, Description: desc, Scope: builtinSkillScope, Path: index, Error: warning})
	}
	return skills
}

func (b builtinSkillStore) readFile(file string) ([]byte, error) {
	rel, builtin := strings.CutPrefix(file, builtinSkillScope+"/")
	name, leaf, _ := strings.Cut(rel, "/")
	if !builtin || leaf == "" || !validSkillRel(rel) {
		return nil, fmt.Errorf("unknown built-in skill file %q", file)
	}
	index, err := fs.Stat(b.files, builtinSkillScope+"/"+name+"/SKILL.md")
	if err != nil || !index.Mode().IsRegular() {
		return nil, fmt.Errorf("unknown built-in skill %q", name)
	}
	body, err := fs.ReadFile(b.files, file)
	if err != nil {
		return nil, err
	}
	if !utf8.Valid(body) || bytes.IndexByte(body, 0) >= 0 {
		return nil, fmt.Errorf("built-in skill files must be UTF-8 text: %q", file)
	}
	return body, nil
}

func (b builtinSkillStore) read(raw any) (durable.ToolExecutionResult, error) {
	input, err := durable.FromJSONValue[tools.ReadToolInput](raw)
	if err != nil {
		return durable.ToolExecutionResult{}, err
	}
	body, err := b.readFile(input.Path)
	if err != nil {
		return durable.ToolExecutionResult{}, err
	}
	lines := strings.SplitAfter(string(body), "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	start, end := 0, len(lines)
	if input.Offset != nil {
		if *input.Offset > float64(end) {
			return durable.ToolExecutionResult{}, fmt.Errorf("offset exceeds the file's %d lines", end)
		}
		start = int(max(0, *input.Offset-1))
	}
	if input.Limit != nil {
		end = start + int(min(float64(end-start), max(0, *input.Limit)))
	}
	return skillText(strings.Join(lines[start:end], "")), nil
}

package main

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

const mod = "github.com/vaayne/dex/"

type pkg struct {
	ImportPath, Dir                                            string
	Deps, TestImports, XTestImports, TestGoFiles, XTestGoFiles []string
}

func selectPackages(pkgs []pkg, files []string, root string) []string {
	owners := map[string]string{}
	deps := map[string][]string{}
	for _, p := range pkgs {
		deps[p.ImportPath] = p.Deps
		if rel, err := filepath.Rel(root, p.Dir); err == nil && rel != "." && filepath.IsLocal(rel) {
			owners[filepath.ToSlash(rel)] = p.ImportPath
		}
	}
	direct := map[string]bool{}
	all := len(files) == 0
	for _, f := range files {
		f = strings.TrimPrefix(strings.ReplaceAll(f, "\\", "/"), "./")
		switch {
		case f == "go.mod" || f == "go.sum":
			all = true
		case f == "api/openapi.yaml":
			direct[mod+"internal/api"] = true
		case strings.HasPrefix(f, "packages/dexoar/"):
			direct[mod+"internal/dexoar"] = true
		default:
			for dir := f; dir != "." && dir != "/"; dir = filepath.Dir(dir) {
				if owner := owners[dir]; owner != "" {
					direct[owner] = true
					break
				}
			}
		}
	}
	changed := func(path string) bool { return direct[path] }
	testChanged := func(path string) bool { return changed(path) || slices.ContainsFunc(deps[path], changed) }
	var selected []string
	for _, p := range pkgs {
		if len(p.TestGoFiles)+len(p.XTestGoFiles) == 0 {
			continue
		}
		switch p.ImportPath {
		case mod + "internal/app":
			continue
		case mod + "internal/engine", mod + "internal/session":
			if len(files) > 0 && !changed(p.ImportPath) {
				continue
			}
		default:
			if !all && !testChanged(p.ImportPath) && !slices.ContainsFunc(p.TestImports, testChanged) && !slices.ContainsFunc(p.XTestImports, testChanged) {
				continue
			}
		}
		selected = append(selected, p.ImportPath)
	}
	slices.Sort(selected)
	return selected
}
func packages(raw []byte) ([]pkg, error) {
	dec := jsontext.NewDecoder(bytes.NewReader(raw))
	var pkgs []pkg
	for {
		var p pkg
		err := json.UnmarshalDecode(dec, &p)
		if errors.Is(err, io.EOF) {
			return pkgs, nil
		}
		if err != nil {
			return nil, err
		}
		pkgs = append(pkgs, p)
	}
}
func main() {
	root, err := os.Getwd()
	if err != nil {
		log.Fatal(err)
	}
	paths, err := io.ReadAll(os.Stdin)
	if err != nil {
		log.Fatal(err)
	}
	cmd := exec.Command("go", "list", "-json", "./...")
	cmd.Stderr = os.Stderr
	raw, err := cmd.Output()
	if err != nil {
		log.Fatal(err)
	}
	pkgs, err := packages(raw)
	if err != nil {
		log.Fatal(err)
	}
	var files []string
	if len(paths) > 0 {
		files = strings.Split(strings.TrimSuffix(string(paths), "\x00"), "\x00")
	}
	for _, path := range selectPackages(pkgs, files, root) {
		fmt.Println(path)
	}
}

// Command archcheck verifies declaration-preserving refactors against a Git baseline.
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/scanner"
	"go/token"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

func main() {
	base := flag.String("base", "d682ec038cee3e2fa1f43400fbe0077f3e5f44f0", "Git baseline for declaration comparison")
	flag.Parse()
	if err := run(*base); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(base string) error {
	for _, pkg := range []string{"internal/appt", "internal/ui"} {
		before, err := gitSources(base, pkg)
		if err != nil {
			return err
		}
		after, err := diskSources(pkg)
		if err != nil {
			return err
		}
		if err := compare(before, after); err != nil {
			return fmt.Errorf("%s: %w", pkg, err)
		}
		fmt.Println(pkg + ": declarations match " + base)
	}
	return checkImports()
}

func gitSources(base, dir string) (map[string][]byte, error) {
	out, err := exec.Command("git", "ls-tree", "-r", "--name-only", base, "--", dir).Output()
	if err != nil {
		return nil, fmt.Errorf("read baseline tree: %w", err)
	}
	result := map[string][]byte{}
	for _, name := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if !sourceFile(name) || filepath.Dir(name) != dir {
			continue
		}
		data, err := exec.Command("git", "show", base+":"+name).Output()
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", name, err)
		}
		result[name] = data
	}
	return result, nil
}

func diskSources(dir string) (map[string][]byte, error) {
	names, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		return nil, err
	}
	result := map[string][]byte{}
	for _, name := range names {
		if !sourceFile(name) {
			continue
		}
		data, err := os.ReadFile(name)
		if err != nil {
			return nil, err
		}
		result[name] = data
	}
	return result, nil
}

func sourceFile(name string) bool {
	return strings.HasSuffix(name, ".go") && !strings.HasSuffix(name, "_test.go")
}

type declaration struct{ code, constraint string }

func declarations(sources map[string][]byte) (map[string]declaration, error) {
	result := map[string]declaration{}
	names := make([]string, 0, len(sources))
	for name := range sources {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		fs := token.NewFileSet()
		f, err := parser.ParseFile(fs, name, sources[name], parser.ParseComments)
		if err != nil {
			return nil, err
		}
		var constraints []string
		for _, line := range strings.Split(string(sources[name]), "\n") {
			if strings.HasPrefix(line, "//go:build ") || strings.HasPrefix(line, "// +build ") {
				constraints = append(constraints, line)
			}
		}
		// File suffixes are build constraints too, even in files without go:build.
		suffix := platformSuffix(name)
		constraint := strings.Join(constraints, "\n") + suffix
		for _, imp := range f.Imports {
			alias := ""
			if imp.Name != nil {
				alias = imp.Name.Name
			}
			key := "import-binding:" + alias + ":" + imp.Path.Value + "@" + constraint
			result[key] = declaration{code: imp.Path.Value, constraint: constraint}
			if imp.Name != nil && (imp.Name.Name == "_" || imp.Name.Name == ".") {
				key := "import:" + name + ":" + imp.Name.Name + imp.Path.Value
				result[key] = declaration{code: imp.Path.Value, constraint: constraint}
			}
		}
		for _, decl := range f.Decls {
			var key string
			switch d := decl.(type) {
			case *ast.FuncDecl:
				key = "func:" + d.Name.Name
				if d.Recv != nil {
					key += ":" + canonical(fs, d.Recv.List[0].Type)
				}
			case *ast.GenDecl:
				if d.Tok == token.IMPORT {
					continue
				}
				var ids []string
				for _, spec := range d.Specs {
					switch s := spec.(type) {
					case *ast.TypeSpec:
						ids = append(ids, s.Name.Name)
					case *ast.ValueSpec:
						for _, id := range s.Names {
							ids = append(ids, id.Name)
						}
					}
				}
				key = d.Tok.String() + ":" + strings.Join(ids, ",")
			default:
				return nil, fmt.Errorf("%s: unknown declaration", name)
			}
			key += "@" + constraint
			if _, exists := result[key]; exists {
				return nil, fmt.Errorf("duplicate declaration %s in %s", key, name)
			}
			result[key] = declaration{code: canonical(fs, decl), constraint: constraint}
		}
	}
	return result, nil
}

func platformSuffix(name string) string {
	stem := strings.TrimSuffix(filepath.Base(name), ".go")
	parts := strings.Split(stem, "_")
	osNames := " aix android darwin dragonfly freebsd hurd illumos ios js linux nacl netbsd openbsd plan9 solaris wasip1 windows zos "
	archNames := " 386 amd64 amd64p32 arm armbe arm64 arm64be loong64 mips mipsle mips64 mips64le mips64p32 mips64p32le ppc ppc64 ppc64le riscv riscv64 s390 s390x sparc sparc64 wasm "
	if len(parts) < 2 {
		return ""
	}
	last := parts[len(parts)-1]
	if strings.Contains(osNames, " "+last+" ") {
		return last
	}
	if strings.Contains(archNames, " "+last+" ") {
		if len(parts) > 2 && strings.Contains(osNames, " "+parts[len(parts)-2]+" ") {
			return parts[len(parts)-2] + "/" + last
		}
		return last
	}
	return ""
}

func canonical(fs *token.FileSet, node ast.Node) string {
	var b bytes.Buffer
	if err := printer.Fprint(&b, fs, node); err != nil {
		panic(err)
	}
	var s scanner.Scanner
	scanSet := token.NewFileSet()
	s.Init(scanSet.AddFile("", -1, b.Len()), b.Bytes(), nil, 0)
	var out strings.Builder
	for {
		_, tok, lit := s.Scan()
		if tok == token.EOF {
			break
		}
		if tok == token.COMMENT {
			continue
		}
		out.WriteString(tok.String())
		out.WriteByte(':')
		out.WriteString(strconv.Quote(lit))
		out.WriteByte('\n')
	}
	return out.String()
}

func compare(before, after map[string][]byte) error {
	a, err := declarations(before)
	if err != nil {
		return err
	}
	b, err := declarations(after)
	if err != nil {
		return err
	}
	var changes []string
	for key, value := range a {
		if other, ok := b[key]; !ok {
			changes = append(changes, "missing "+key)
		} else if value != other {
			changes = append(changes, "changed "+key)
		}
	}
	for key := range b {
		if _, ok := a[key]; !ok {
			changes = append(changes, "added "+key)
		}
	}
	if err := compareFileAliases(before, after, &changes); err != nil {
		return err
	}
	sort.Strings(changes)
	if len(changes) > 0 {
		return fmt.Errorf("declaration mismatch:\n%s", strings.Join(changes, "\n"))
	}
	return nil
}

// compareFileAliases pins named import aliases in files that exist on both
// sides. The package-wide import set cannot see two files swapping aliases,
// but a file that keeps its name must still resolve each alias to the same
// package. Files created or removed by a move rebuild their imports freely.
func compareFileAliases(before, after map[string][]byte, changes *[]string) error {
	oldAliases, err := fileAliases(before)
	if err != nil {
		return err
	}
	newAliases, err := fileAliases(after)
	if err != nil {
		return err
	}
	for name, old := range oldAliases {
		current, ok := newAliases[name]
		if !ok {
			continue
		}
		for alias, path := range old {
			if other, has := current[alias]; !has || other != path {
				*changes = append(*changes, "alias "+alias+" in "+name+" no longer binds "+path)
			}
		}
	}
	return nil
}

func fileAliases(sources map[string][]byte) (map[string]map[string]string, error) {
	result := map[string]map[string]string{}
	for name, src := range sources {
		f, err := parser.ParseFile(token.NewFileSet(), name, src, 0)
		if err != nil {
			return nil, err
		}
		aliases := map[string]string{}
		for _, imp := range f.Imports {
			if imp.Name == nil || imp.Name.Name == "_" || imp.Name.Name == "." {
				continue
			}
			aliases[imp.Name.Name] = imp.Path.Value
		}
		result[name] = aliases
	}
	return result, nil
}

func checkImports() error {
	cmd := exec.Command("go", "list", "-json", "./internal/...")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("go list: %w: %s", err, stderr.String())
	}
	const prefix = "github.com/lianxin255/jumpboard/internal/"
	lower := map[string]bool{"ai": true, "engine": true, "store": true, "services": true, "nginx": true, "model": true, "paths": true, "serial": true}
	dec := json.NewDecoder(bytes.NewReader(out))
	for {
		var p struct {
			ImportPath string
			Imports    []string
		}
		if err := dec.Decode(&p); err == io.EOF {
			break
		} else if err != nil {
			return err
		}
		name := strings.TrimPrefix(p.ImportPath, prefix)
		if !lower[name] {
			continue
		}
		for _, imp := range p.Imports {
			for _, forbidden := range []string{"appt", "ui", "native"} {
				if imp == prefix+forbidden || strings.HasPrefix(imp, prefix+forbidden+"/") {
					return fmt.Errorf("forbidden dependency: %s -> %s", p.ImportPath, imp)
				}
			}
		}
	}
	fmt.Println("internal import direction: OK")
	return nil
}

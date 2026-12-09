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
	// The refactor merges three packages into one; the merged package must
	// declare exactly what the three declared before, so the union of their
	// baseline sources is the shape to compare against.
	for _, m := range []struct {
		after  string
		before []string
	}{
		{"internal/app", []string{"internal/appt", "internal/ui", "internal/native"}},
	} {
		before := map[string][]byte{}
		for _, b := range m.before {
			src, err := gitSources(base, b)
			if err != nil {
				return err
			}
			for name, data := range src {
				key := b + "/" + name
				if _, dup := before[key]; dup {
					return fmt.Errorf("%s: %s declared in two baseline packages", m.after, name)
				}
				before[key] = data
			}
		}
		after, err := diskSources(m.after)
		if err != nil {
			return err
		}
		if err := compare(before, after); err != nil {
			return fmt.Errorf("%s: %w", m.after, err)
		}
		fmt.Println(m.after + ": declarations match " + base)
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
		strip := stripFor(name)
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
			// The icons subpackage moved with its parent package.
			path := strings.Replace(imp.Path.Value, "/internal/ui/icons", "/internal/app/icons", 1)
			key := "import-binding:" + alias + ":" + path + "@" + constraint
			result[key] = declaration{code: path, constraint: constraint}
			if imp.Name != nil && (imp.Name.Name == "_" || imp.Name.Name == ".") {
				key := "import:" + name + ":" + imp.Name.Name + path
				result[key] = declaration{code: path, constraint: constraint}
			}
		}
		for _, decl := range f.Decls {
			var key string
			switch d := decl.(type) {
			case *ast.FuncDecl:
				key = "func:" + d.Name.Name
				if d.Recv != nil {
					key += ":" + canonical(fs, d.Recv.List[0].Type, strip)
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
			result[key] = declaration{code: canonical(fs, decl, strip), constraint: constraint}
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

// stripFor names the package qualifiers a baseline package used to reach
// code that now lives in the same package. Only the file's own former
// qualifier is stripped, so mygo's ui package keeps its ui. prefix.
func stripFor(name string) map[string]bool {
	switch {
	case strings.HasPrefix(name, "internal/appt/"):
		return map[string]bool{"appt": true}
	case strings.HasPrefix(name, "internal/ui/"):
		return map[string]bool{"appt": true}
	case strings.HasPrefix(name, "internal/native/"):
		return map[string]bool{"app": true, "appt": true, "njui": true}
	}
	return nil
}

func canonical(fs *token.FileSet, node ast.Node, strip map[string]bool) string {
	var b bytes.Buffer
	if err := printer.Fprint(&b, fs, node); err != nil {
		panic(err)
	}
	var s scanner.Scanner
	scanSet := token.NewFileSet()
	s.Init(scanSet.AddFile("", -1, b.Len()), b.Bytes(), nil, 0)
	var out strings.Builder
	pending := ""
	prev := token.ILLEGAL
	write := func(tok token.Token, lit string) {
		out.WriteString(tok.String())
		out.WriteByte(':')
		out.WriteString(strconv.Quote(lit))
		out.WriteByte('\n')
		prev = tok
	}
	flush := func() {
		if pending != "" {
			write(token.IDENT, pending)
			pending = ""
		}
	}
	for {
		_, tok, lit := s.Scan()
		if tok == token.EOF {
			flush()
			break
		}
		if tok == token.COMMENT {
			continue
		}
		if pending != "" {
			if tok == token.PERIOD {
				pending = ""
				continue
			}
			flush()
		}
		// A qualifier follows a value or a type, never a dot: d.app is a
		// field read and stays, app.X is the merged package and goes.
		if tok == token.IDENT && strip[lit] && prev != token.PERIOD {
			pending = lit
			continue
		}
		write(tok, lit)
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
	mergedImport := func(key string) bool {
		if !strings.HasPrefix(key, "import-binding:") {
			return false
		}
		for _, path := range []string{"internal/appt", "internal/ui", "internal/native"} {
			if strings.Contains(key, "/"+path+"\"") {
				return true
			}
		}
		return false
	}
	for key, value := range a {
		if other, ok := b[key]; !ok {
			if mergedImport(key) {
				continue
			}
			changes = append(changes, "missing "+key)
		} else if value != other {
			changes = append(changes, "changed "+key)
		}
	}
	// Run, its Options and the two helpers main used to declare are the
	// merged entry point's own code; everything else must be a move.
	allowedAdditions := map[string]bool{
		`func:Run@`:                  true,
		`func:fail@`:                 true,
		`func:mustBuiltinTemplates@`: true,
		`type:Options@`:              true,
		`import-binding::"io/fs"@`:   true,
		`import-binding:_:"github.com/egoist/mygo/locales/zh-Hans"@`:           true,
		`import:internal/app/run.go:_"github.com/egoist/mygo/locales/zh-Hans"`: true,
	}
	for key := range b {
		if _, ok := a[key]; !ok {
			if !allowedAdditions[key] {
				changes = append(changes, "added "+key)
			}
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
			for _, forbidden := range []string{"app"} {
				if imp == prefix+forbidden || strings.HasPrefix(imp, prefix+forbidden+"/") {
					return fmt.Errorf("forbidden dependency: %s -> %s", p.ImportPath, imp)
				}
			}
		}
	}
	fmt.Println("internal import direction: OK")
	return nil
}

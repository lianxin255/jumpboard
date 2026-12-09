package main

import "testing"

func TestComparisonAllowsMovesButRejectsSemanticChanges(t *testing.T) {
	before := map[string][]byte{"a.go": []byte("package p\nconst n = 3\nfunc F(x int) int { again: if x > n { x--; goto again }; return x }\n")}
	moved := map[string][]byte{"b.go": []byte("package p\n// moved\nconst n = 3\n"), "c.go": []byte("package p\nfunc F(x int) int { again: if x > n { x--; goto again }; return x }\n")}
	if err := compare(before, moved); err != nil {
		t.Fatal(err)
	}
	for name, after := range map[string]map[string][]byte{
		"literal":    {"a.go": []byte("package p\nconst n = 4\nfunc F(x int) int { again: if x > n { x--; goto again }; return x }\n")},
		"missing":    {"a.go": []byte("package p\nconst n = 3\n")},
		"label":      {"a.go": []byte("package p\nconst n = 3\nfunc F(x int) int { other: if x > n { x--; goto other }; return x }\n")},
		"constraint": {"a_linux.go": before["a.go"]},
		"duplicate":  {"a.go": before["a.go"], "b.go": before["a.go"]},
	} {
		t.Run(name, func(t *testing.T) {
			if err := compare(before, after); err == nil {
				t.Fatal("semantic change was accepted")
			}
		})
	}
}

func TestImportBindingsArePreserved(t *testing.T) {
	before := map[string][]byte{"a.go": []byte("package p\nimport x \"example.org/one\"\nfunc F() { x.F() }\n")}
	after := map[string][]byte{"b.go": []byte("package p\nimport x \"example.org/two\"\nfunc F() { x.F() }\n")}
	if err := compare(before, after); err == nil {
		t.Fatal("import binding change was accepted")
	}
}

func TestPlatformSuffixUsesOnlyTheFinalComponents(t *testing.T) {
	for name, want := range map[string]string{"foo_linux.go": "linux", "foo_linux_amd64.go": "linux/amd64", "foo_amd64.go": "amd64", "foo_linux_helpers.go": "", "linux.go": ""} {
		if got := platformSuffix(name); got != want {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}
}

func TestReceiverIsPartOfIdentity(t *testing.T) {
	before := map[string][]byte{"a.go": []byte("package p\ntype A int\ntype B int\nfunc (a A) F() {}\nfunc (b B) F() {}\n")}
	if err := compare(before, before); err != nil {
		t.Fatal(err)
	}
	after := map[string][]byte{"a.go": []byte("package p\ntype A int\ntype B int\nfunc (a *A) F() {}\nfunc (b B) F() {}\n")}
	if err := compare(before, after); err == nil {
		t.Fatal("receiver change was accepted")
	}
}

func TestAliasSwapBetweenFilesIsRejected(t *testing.T) {
	before := map[string][]byte{
		"a.go": []byte("package p\nimport x \"example.org/one\"\nfunc F() { x.F() }\n"),
		"b.go": []byte("package p\nimport x \"example.org/two\"\nfunc G() { x.F() }\n"),
	}
	after := map[string][]byte{
		"a.go": []byte("package p\nimport x \"example.org/two\"\nfunc F() { x.F() }\n"),
		"b.go": []byte("package p\nimport x \"example.org/one\"\nfunc G() { x.F() }\n"),
	}
	if err := compare(before, after); err == nil {
		t.Fatal("two files swapping alias bindings were accepted")
	}
}

func TestAliasedImportMovesFreely(t *testing.T) {
	before := map[string][]byte{"a.go": []byte("package p\nimport x \"example.org/one\"\nfunc F() { x.F() }\n")}
	after := map[string][]byte{"b.go": []byte("package p\nimport x \"example.org/one\"\nfunc F() { x.F() }\n")}
	if err := compare(before, after); err != nil {
		t.Fatalf("moving a declaration with its aliased import was rejected: %v", err)
	}
}

func TestMergedPackageQualifiersAreNormalized(t *testing.T) {
	before := map[string][]byte{
		"internal/appt/a.go": []byte("package appt\ntype View struct{}\nfunc F() *View { return &View{} }\n"),
		"internal/ui/b.go":   []byte("package ui\nimport \"github.com/lianxin255/jumpboard/internal/appt\"\nfunc G(v *appt.View) { F() }\n"),
	}
	after := map[string][]byte{
		"internal/app/c.go": []byte("package app\ntype View struct{}\nfunc F() *View { return &View{} }\nfunc G(v *View) { F() }\n"),
	}
	if err := compare(before, after); err != nil {
		t.Fatal(err)
	}
}

func TestFieldNamedAppSurvivesQualifierStripping(t *testing.T) {
	before := map[string][]byte{
		"internal/native/a.go": []byte("package native\ntype App struct{}\ntype Dock struct{ app *App }\nfunc (d *Dock) F() { d.app.SetPage(1); app.Other() }\n"),
	}
	after := map[string][]byte{
		"internal/app/b.go": []byte("package app\ntype App struct{}\ntype Dock struct{ app *App }\nfunc (d *Dock) F() { d.app.SetPage(1); Other() }\n"),
	}
	if err := compare(before, after); err != nil {
		t.Fatal(err)
	}
	broken := map[string][]byte{
		"internal/app/b.go": []byte("package app\ntype App struct{}\ntype Dock struct{ app *App }\nfunc (d *Dock) F() { d.SetPage(1); Other() }\n"),
	}
	if err := compare(before, broken); err == nil {
		t.Fatal("dropping the field read was accepted")
	}
}

package ai

import (
	"fmt"
	"strings"
	"testing"

	"pgregory.net/rapid"
)

const replyRunes = "abcxyz 0123456789，。！？"

func replyString(minRunes, maxRunes int) *rapid.Generator[string] {
	return rapid.Map(rapid.SliceOfN(rapid.RuneFrom([]rune(replyRunes)), minRunes, maxRunes),
		func(rs []rune) string { return string(rs) })
}

func draftJSON(names []string) string {
	items := make([]string, 0, len(names))
	for i, name := range names {
		items = append(items, fmt.Sprintf(
			`{"operation":"create","name":%q,"protocol":"tcp","listenPort":%d,"upstreamHost":"10.0.0.%d","upstreamPort":%d,"explanation":"e"}`,
			name, 9000+i, i+1, 3306+i))
	}
	return `{"drafts":[` + strings.Join(items, ",") + `]}`
}

// builtReply records the expected visible segments and drafts as the reply is built.
type builtReply struct {
	text     string
	visible  []string
	names    []string
	hasEmpty bool
}

func drawReply(t *rapid.T, tag string) builtReply {
	var b builtReply
	var out strings.Builder
	segments := rapid.SliceOfN(rapid.IntRange(0, 3), 1, 8).Draw(t, tag+"segments")
	for i, kind := range segments {
		switch kind {
		case 0:
			line := strings.TrimSpace(replyString(1, 40).Draw(t, fmt.Sprintf("%sline%d", tag, i)))
			if line == "" {
				continue
			}
			b.visible = append(b.visible, line)
			out.WriteString(line + "\n")
		case 1:
			n := rapid.IntRange(1, 3).Draw(t, fmt.Sprintf("%scount%d", tag, i))
			names := make([]string, n)
			for j := range names {
				names[j] = replyString(1, 12).Draw(t, fmt.Sprintf("%sname%d_%d", tag, i, j))
			}
			b.names = append(b.names, names...)
			out.WriteString("```json\n" + draftJSON(names) + "\n```\n")
		case 2:
			b.hasEmpty = true
			out.WriteString("```json\n{\"drafts\":[]}\n```\n")
		case 3:
			block := "```sh\n" + replyString(1, 30).Draw(t, fmt.Sprintf("%scmd%d", tag, i)) + "\n```"
			b.visible = append(b.visible, block)
			out.WriteString(block + "\n")
		}
	}
	b.text = out.String()
	return b
}

// A reply that is nothing but an explicit empty drafts array shows nothing.
func TestPropExplicitEmptyDraftsRenderAsNothing(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		pad := func(s string, label string) string {
			n := rapid.IntRange(0, 3).Draw(t, label)
			return strings.Repeat(" ", n) + s + strings.Repeat(" ", n)
		}
		reply := pad("{", "padOpen") + pad(`"drafts"`, "padKey") + ":" + pad("[", "padList") + pad("]", "padEnd") + "}"
		if got := DraftsFrom(reply); len(got) != 0 {
			t.Fatalf("DraftsFrom(%q) = %d drafts", reply, len(got))
		}
		if got := WithoutDraftBlocks(reply); got != "" {
			t.Fatalf("WithoutDraftBlocks(%q) = %q, want the bubble to show nothing", reply, got)
		}
	})
}

// Rendering keeps prose and ordinary code blocks in their original order.
func TestPropProseSurvivesAndDraftBlocksDoNot(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		r := drawReply(t, "")
		shown := WithoutDraftBlocks(r.text)
		if want := strings.Join(r.visible, "\n"); shown != want {
			t.Fatalf("WithoutDraftBlocks(%q) = %q, want %q", r.text, shown, want)
		}
		if left := DraftsFrom(shown); len(left) != 0 {
			t.Fatalf("%d drafts are still shown in %q", len(left), shown)
		}
	})
}

func TestPropRenderBlankLines(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		var input, want strings.Builder
		input.WriteString("\u00a0\n")
		for _, n := range rapid.SliceOfN(rapid.IntRange(0, 64), 1, 20).Draw(t, "runs") {
			input.WriteString("文\xff" + strings.Repeat("\n", n))
			want.WriteString("文\xff" + strings.Repeat("\n", min(n, 2)))
		}
		input.WriteString("end\n\t")
		want.WriteString("end")
		if got := WithoutDraftBlocks(input.String()); got != want.String() {
			t.Fatalf("WithoutDraftBlocks(%q) = %q, want %q", input.String(), got, want.String())
		}
	})
}

func BenchmarkRenderShortTextWithLongBlankRun(b *testing.B) {
	reply := "a\n\n\nb" + strings.Repeat("\n", 1<<20) + "c"
	b.ReportAllocs()
	for b.Loop() {
		if got := WithoutDraftBlocks(reply); got != "a\n\nb\n\nc" {
			b.Fatalf("unexpected rendered text of length %d", len(got))
		}
	}
}

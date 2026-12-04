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

// builtReply is a reply assembled from prose lines and fenced blocks: the
// prose it carries, the draft names in order, and whether one block was an
// explicit empty drafts array.
type builtReply struct {
	text     string
	prose    []string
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
			b.prose = append(b.prose, line)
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
			out.WriteString("```sh\n" + replyString(1, 30).Draw(t, fmt.Sprintf("%scmd%d", tag, i)) + "\n```\n")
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

// Prose survives a reply, draft blocks do not, and the drafts are found in
// the order the reply holds them.
func TestPropProseSurvivesAndDraftBlocksDoNot(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		r := drawReply(t, "")
		shown := WithoutDraftBlocks(r.text)
		at := 0
		for _, line := range r.prose {
			i := strings.Index(shown[at:], line)
			if i < 0 {
				t.Fatalf("the prose line %q is gone from %q", line, shown)
			}
			at += i + len(line)
		}
		if left := DraftsFrom(shown); len(left) != 0 {
			t.Fatalf("%d drafts are still shown in %q", len(left), shown)
		}
		found := DraftsFrom(r.text)
		limit := min(len(r.names), 5)
		if len(found) != limit {
			t.Fatalf("found %d drafts in %q, want %d", len(found), r.text, limit)
		}
		for i := range found {
			if found[i].Name != r.names[i] {
				t.Fatalf("draft %d is %q, want %q", i, found[i].Name, r.names[i])
			}
		}
	})
}

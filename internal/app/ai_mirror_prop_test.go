package app

import (
	"strings"
	"testing"

	"pgregory.net/rapid"

	"github.com/lianxin255/jumpboard/internal/ai"
	"github.com/lianxin255/jumpboard/internal/model"
	"github.com/lianxin255/jumpboard/internal/store"
)

// storedChatTurns reads the setting the way the store's own default does,
// written out again here so the test does not lean on the code under it.
func storedChatTurns(raw string) int {
	switch raw {
	case "4":
		return 4
	case "8":
		return 8
	case "20":
		return 20
	case "all":
		return 50
	default:
		return 12
	}
}

func expectedChatContextTurns(turns []ChatTurn, rawCap string, hasMappings bool) int {
	var seq []string
	for _, turn := range turns {
		if turn.Role == ai.RoleAssistant && strings.TrimSpace(turn.Content) == "" {
			continue
		}
		seq = append(seq, turn.Role)
	}
	seq = append(seq, ai.RoleUser)
	limit := min(storedChatTurns(rawCap), ai.ChatTurnsMax)
	if hasMappings {
		limit--
	}
	if len(seq) > limit {
		seq = seq[len(seq)-limit:]
		for len(seq) > 0 && seq[0] != ai.RoleUser {
			seq = seq[1:]
		}
	}
	return len(seq)
}

// TestPropAISettingsMirrorTheStore walks every way the AI settings change
// — saved, refused, and wiped — and reads them back the way the frame
// does. What the accessors say has to be what the store holds.
func TestPropAISettingsMirrorTheStore(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		a := propApp(t)
		check := func() {
			t.Helper()
			baseURL := a.Store.Setting(store.SettingAIBaseURL, "")
			model := a.Store.Setting(store.SettingAIModel, "")
			if got := a.AIBaseURL(); got != baseURL {
				t.Fatalf("the base URL mirror reads %q, the store %q", got, baseURL)
			}
			if got := a.AIModel(); got != model {
				t.Fatalf("the model mirror reads %q, the store %q", got, model)
			}
			diagModel := strings.TrimSpace(a.Store.Setting(store.SettingAIDiagModel, ""))
			if got := a.AIDiagModel(); got != diagModel {
				t.Fatalf("the diagnosis model mirror reads %q, the store %q", got, diagModel)
			}
			raw := a.Store.Setting(store.SettingAIChatTurns, "12")
			if got := a.AIChatTurns(); got != storedChatTurns(raw) {
				t.Fatalf("the chat turns mirror reads %d, the store %q", got, raw)
			}
			if ready := a.AIReady(); ready != (baseURL != "" && model != "") {
				t.Fatalf("AIReady reads %v for address %q and model %q", ready, baseURL, model)
			}
		}
		check()
		for range rapid.IntRange(1, 6).Draw(t, "steps") {
			switch rapid.IntRange(0, 2).Draw(t, "setting") {
			case 0:
				baseURL := rapid.SampledFrom([]string{"", "http://127.0.0.1:1", "ftp://refused", " http://127.0.0.1:2 "}).
					Draw(t, "baseURL")
				model := rapid.SampledFrom([]string{"", "m1", " m2 "}).Draw(t, "model")
				_ = a.SetAI(baseURL, model)
			case 1:
				_ = a.SetAIDiagModel(rapid.SampledFrom([]string{"", " diag ", "other"}).Draw(t, "diagModel"))
			case 2:
				_ = a.SetAIChatTurns(rapid.SampledFrom([]string{"4", "8", "12", "20", "all", "refused"}).Draw(t, "turns"))
			}
			check()
		}
		if err := a.Wipe(); err != nil {
			t.Fatal(err)
		}
		check()
	})
}

// TestPropChatContextTurnsFollowsMirroredSetting checks the locked caller path:
// ChatContextTurns holds a.mu while computing the wire window from the mirrored
// turn limit, so it must agree with the store without re-entering a.mu.
func TestPropChatContextTurnsFollowsMirroredSetting(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		a := propApp(t)
		var turns []ChatTurn
		for range rapid.IntRange(0, 26).Draw(t, "turns") {
			role := rapid.SampledFrom([]string{ai.RoleUser, ai.RoleAssistant}).Draw(t, "role")
			content := rapid.SampledFrom([]string{"q", "a", "   "}).Draw(t, "content")
			turns = append(turns, ChatTurn{Role: role, Content: content})
		}
		hasMappings := rapid.Bool().Draw(t, "hasMappings")
		a.mu.Lock()
		a.chatTurns = append([]ChatTurn(nil), turns...)
		if hasMappings {
			a.mappings = []model.Mapping{{ID: "m1", Name: "r1"}}
		} else {
			a.mappings = nil
		}
		a.mu.Unlock()

		check := func() {
			t.Helper()
			raw := a.Store.Setting(store.SettingAIChatTurns, "12")
			want := expectedChatContextTurns(turns, raw, hasMappings)
			if got := a.ChatContextTurns(); got != want {
				t.Fatalf("ChatContextTurns = %d, want %d (stored=%q hasMappings=%v turns=%d)",
					got, want, raw, hasMappings, len(turns))
			}
		}
		check()
		for range rapid.IntRange(1, 5).Draw(t, "changes") {
			_ = a.SetAIChatTurns(rapid.SampledFrom([]string{"4", "8", "12", "20", "all", "bad"}).Draw(t, "cap"))
			check()
		}
	})
}

// TestAIReadsSurviveAClosedStore is what the mirror is for: the frame
// reads these settings on every draw, so the reads cannot depend on the
// database being open.
func TestAIReadsSurviveAClosedStore(t *testing.T) {
	a := newTestApp(t)
	if err := a.SetAI("http://127.0.0.1:1", "m1"); err != nil {
		t.Fatal(err)
	}
	if err := a.SetAIDiagModel("diag"); err != nil {
		t.Fatal(err)
	}
	if err := a.SetAIChatTurns("all"); err != nil {
		t.Fatal(err)
	}
	if err := a.Store.Close(); err != nil {
		t.Fatal(err)
	}
	if !a.AIReady() || a.AIBaseURL() != "http://127.0.0.1:1" || a.AIModel() != "m1" || a.AIDiagModel() != "diag" || a.AIChatTurns() != 50 || a.ChatContextTurns() != 1 {
		t.Fatalf("reads after the store closed: ready=%v address=%q model=%q diagnosis=%q turns=%d context=%d",
			a.AIReady(), a.AIBaseURL(), a.AIModel(), a.AIDiagModel(), a.AIChatTurns(), a.ChatContextTurns())
	}
}

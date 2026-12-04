package ai

import (
	"testing"

	"pgregory.net/rapid"
)

// null 写法只表示「模型没给这个字段」，不算已提供，也不带坏其余字段。
func TestPropNullFieldIsNotProvided(t *testing.T) {
	g := newReplyGateway(t)
	names := sortedKeys(fieldKind)
	rapid.Check(t, func(t *rapid.T) {
		want := drawFields(t)
		nulled := rapid.SampledFrom(names).Draw(t, "nulled")
		want[nulled] = nil
		d, err := g.draft(t, want)
		if err != nil {
			t.Fatalf("%s written as null voided the whole draft: %v", nulled, err)
		}
		if d.Has(nulled) {
			t.Fatalf("%s written as null is still reported as provided", nulled)
		}
		checkDraft(t, d, want, nulled)
	})
}

// 任何别名写成 null，规范名同样不算已提供。
func TestPropNullAliasIsNotProvided(t *testing.T) {
	g := newReplyGateway(t)
	canon := sortedKeys(promisedAliases)
	rapid.Check(t, func(t *rapid.T) {
		field := rapid.SampledFrom(canon).Draw(t, "field")
		alias := rapid.SampledFrom(promisedAliases[field]).Draw(t, "alias")
		obj := map[string]any{
			"name": "x", "protocol": "tcp", "upstreamHost": "1.2.3.4", "upstreamPort": 80,
		}
		delete(obj, field)
		obj[alias] = nil
		if rapid.Bool().Draw(t, "someOtherAliasNull") {
			other := rapid.SampledFrom(promisedAliases[field]).Draw(t, "otherAlias")
			obj[other] = nil
		}
		d, err := g.draft(t, obj)
		if err != nil {
			t.Fatalf("%s written as null: %v", alias, err)
		}
		if d.Has(field) {
			t.Fatalf("%s written as null is still reported as %s", alias, field)
		}
	})
}

// enabled 写成 null 就不设开关，调用方不会误以为模型明确要求停用。
func TestPropNullEnabledLeavesTheSwitchUnset(t *testing.T) {
	g := newReplyGateway(t)
	rapid.Check(t, func(t *rapid.T) {
		obj := map[string]any{
			"name": "x", "protocol": "tcp", "upstreamHost": "1.2.3.4", "upstreamPort": 80,
			"enabled": nil,
		}
		d, err := g.draft(t, obj)
		if err != nil {
			t.Fatalf("enabled written as null: %v", err)
		}
		if d.Enabled != nil {
			t.Fatalf("enabled written as null became %v", *d.Enabled)
		}
	})
}

package runner

import (
	"os"
	"testing"
)

// The definitions shipped in sources/ and the template repos copy must always be valid.
func TestShippedDefinitionsAreValid(t *testing.T) {
	d, err := LoadDefinition("../../sources", "eva")
	if err != nil || d == nil {
		t.Fatalf("eva: %v %v", d, err)
	}
	if d.Smoke.Port != 8747 || d.Smoke.Env["HASURA_URL"] == "" || len(d.Smoke.Touch) != 1 || d.Smoke.Touch[0] != ".env" || len(d.Basic) != 1 {
		t.Fatalf("%+v", d)
	}
	if d.Smoke.Env["ENV"] == "prod" || d.Smoke.Env["HASURA_URL"] == "http://hasura:8080/v1/graphql" {
		t.Fatal("test env must not point at real services")
	}
	b, _ := os.ReadFile("../../templates/pandora-test/feat-test/_template.yaml")
	if cs, err := ParseChecks(b); err != nil || len(cs) != 0 {
		t.Fatalf("template must be valid and run nothing: %v %v", cs, err)
	}
	// repos that are not set up are simply not tested
	for _, s := range []string{"forge", "citadel"} {
		if d, err := LoadDefinition("../../sources", s); d != nil || err != nil {
			t.Fatalf("%s should be skipped for now: %v %v", s, d, err)
		}
	}
}

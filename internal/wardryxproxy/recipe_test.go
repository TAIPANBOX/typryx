package wardryxproxy_test

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// networkDeviceRecipe returns the YAML of the README's policy recipe for agents
// that manage network devices, or fails the test: a recipe that is gone must
// not pass as one that holds.
func networkDeviceRecipe(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	i := strings.Index(s, "### Agents that manage network devices")
	if i < 0 {
		t.Fatal("measured nothing: the README has no section for agents that manage network devices")
	}
	s = s[i:]
	if j := strings.Index(s[1:], "\n## "); j >= 0 {
		s = s[:j+1]
	}
	m := regexp.MustCompile("(?s)```yaml\n(.*?)```").FindStringSubmatch(s)
	if m == nil {
		t.Fatal("measured nothing: the section holds no yaml block")
	}
	return m[1]
}

// recipePolicies splits the recipe into its list items, each as the set of
// keys it writes at any depth, with their values as written.
func recipePolicies(t *testing.T, y string) []map[string]string {
	t.Helper()
	var out []map[string]string
	key := regexp.MustCompile(`^\s*(?:- )?([a-z_]+):\s*(.*)$`)
	for _, line := range strings.Split(y, "\n") {
		if strings.HasPrefix(line, "- ") {
			out = append(out, map[string]string{})
		}
		m := key.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		if len(out) == 0 {
			t.Fatalf("a key before the first policy: %q", line)
		}
		out[len(out)-1][m[1]] = strings.TrimSpace(m[2])
	}
	return out
}

// TestTheNetworkDeviceRecipeHoldsTheFloorAndGrantsOnlyReads checks the recipe's shape
// as wardryx's loader does (scripts/policy-recipe.sh checks its keys against
// wardryx's own fields): the floor and the grant are separate policies, the
// grant names a trust domain, and the signal rule holds reversible_change.
func TestTheNetworkDeviceRecipeHoldsTheFloorAndGrantsOnlyReads(t *testing.T) {
	ps := recipePolicies(t, networkDeviceRecipe(t))
	var floor, grant map[string]string
	for _, p := range ps {
		if _, ok := p["when_no_grant"]; ok {
			if _, both := p["grant_tool"]; both {
				t.Fatalf("policy %s holds the floor and grants in one, which wardryx refuses at load", p["name"])
			}
			floor = p
		}
		if _, ok := p["grant_tool"]; ok {
			grant = p
		}
	}
	if floor == nil || floor["when_no_grant"] != "hold" || floor["require_preview"] != "true" {
		t.Fatalf("no floor policy with when_no_grant: hold and require_preview: true in %v", ps)
	}
	if grant == nil || !regexp.MustCompile(`^"agent://[a-z0-9.-]+\.[a-z]+/`).MatchString(grant["target"]) {
		t.Fatalf("no grant policy on a target that pins a trust domain in %v", ps)
	}
	if strings.Contains(grant["grant_tool"], "*") || strings.Contains(grant["grant_tool"], "uci_apply") || strings.Contains(grant["grant_tool"], "exec") {
		t.Fatalf("grant_tool %s grants a write or every tool", grant["grant_tool"])
	}
	if floor["target"] != grant["target"] {
		t.Fatalf("the floor (%s) and the grant (%s) govern different agents", floor["target"], grant["target"])
	}
	// Keys are flattened, so the grant's last "name" is its signal rule's.
	if !strings.Contains(grant["values"], "reversible_change") || grant["when_absent"] != "hold" || grant["name"] != "action.risk_class" {
		t.Fatalf("the signal rule %v does not hold reversible_change and an absent signal", grant)
	}
}

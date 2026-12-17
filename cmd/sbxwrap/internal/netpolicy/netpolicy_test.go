package netpolicy

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// policyLsOutput mirrors `sbx policy ls --json --type network` on v0.37.0:
// a manual rule carries a UUID name and editable=true; a kit rule is named
// kit:<sandbox> and is not editable.
const policyLsOutput = `{
  "rules": [
    {
      "id": "0640638d-ba16-43ec-b96b-5328cc69c7e9",
      "name": "8dad3374-0366-45c4-8f90-a20d86e8b5b8",
      "scope": "sandbox:claude-sbx-templates",
      "resource_type": "network",
      "decision": "allow",
      "resources": ["docs.docker.com:443"],
      "editable": true,
      "sandbox_id": "claude-sbx-templates"
    },
    {
      "id": "fd962fce-d74c-403a-b813-ea77b58d5b9c",
      "name": "2f8e3664-4e3c-4cca-af02-e396e311f334",
      "scope": "sandbox:claude-website",
      "resource_type": "network",
      "decision": "allow",
      "resources": ["services.gradle.org:443"],
      "editable": true,
      "sandbox_id": "claude-website"
    },
    {
      "id": "44f9dae9-a056-4a90-8f0f-48cc278b2cee",
      "name": "kit:claude-sbx-templates",
      "scope": "sandbox:claude-sbx-templates",
      "resource_type": "network",
      "decision": "allow",
      "resources": ["github.com:443", "api.anthropic.com:443"],
      "editable": false,
      "sandbox_id": "claude-sbx-templates"
    },
    {
      "id": "3b490d23-eceb-43b9-b032-8b04ec76143e",
      "name": "d5223762-3dd2-4fc0-bdb1-4ec65fccbea2",
      "scope": "sandbox:claude-sbx-templates",
      "resource_type": "network",
      "decision": "deny",
      "resources": ["evil.example.test:443"],
      "editable": true,
      "sandbox_id": "claude-sbx-templates"
    },
    {
      "id": "9c2f4a61-0d0f-4d3f-8f66-1f8a4b8f4712",
      "name": "5e441895-53f0-4128-8372-69ee667225c5",
      "scope": "sandbox:claude-sbx-templates",
      "resource_type": "network",
      "decision": "allow",
      "resources": ["andrewlock.net:443"],
      "editable": true,
      "sandbox_id": "claude-sbx-templates"
    }
  ]
}`

// policyActionsOutput is from sbx v0.47.0 `sbx policy ls --json`. From v0.45
// on, each rule lists its transports in actions, and rules with
// --method/--path carry a non-connect action.
const policyActionsOutput = `{
  "rules": [
    {"name": "u1", "resource_type": "network", "decision": "allow", "resources": ["a.example.test:443"],
     "editable": true, "sandbox_id": "sb", "actions": ["net:connect:tcp"]},
    {"name": "u2", "resource_type": "network", "decision": "allow", "resources": ["dns.example.test"],
     "editable": true, "sandbox_id": "sb", "actions": ["net:connect:udp"]},
    {"name": "u3", "resource_type": "network", "decision": "allow", "resources": ["both.example.test"],
     "editable": true, "sandbox_id": "sb", "actions": ["net:connect:udp", "net:connect:tcp"]},
    {"name": "u4", "resource_type": "network", "decision": "allow", "resources": ["split.example.test"],
     "editable": true, "sandbox_id": "sb", "actions": ["net:connect:tcp"]},
    {"name": "u5", "resource_type": "network", "decision": "allow", "resources": ["split.example.test"],
     "editable": true, "sandbox_id": "sb", "actions": ["net:connect:udp"]},
    {"name": "u6", "resource_type": "network", "decision": "allow", "resources": ["api.example.test"],
     "editable": true, "sandbox_id": "sb", "actions": ["http:request:GET"]},
    {"name": "kit:sb", "resource_type": "network", "decision": "deny", "resources": ["evil.example.test"],
     "editable": false, "sandbox_id": "sb", "actions": ["net:connect:tcp", "net:connect:udp"]}
  ]
}`

func TestParseRules(t *testing.T) {
	rules, skipped, err := parseRules([]byte(policyLsOutput), "claude-sbx-templates")
	if err != nil {
		t.Fatalf("parseRules: %v", err)
	}
	want := []Rule{
		{Resource: "andrewlock.net:443", Protocols: []string{"tcp"}},
		{Resource: "docs.docker.com:443", Protocols: []string{"tcp"}},
		{Resource: "evil.example.test:443", Protocols: []string{"tcp"}, Decision: DecisionDeny},
	}
	if !slices.EqualFunc(rules, want, ruleEqual) {
		t.Errorf("rules = %v, want %v", rules, want)
	}
	if len(skipped) != 0 {
		t.Errorf("skipped = %v, want none", skipped)
	}
}

func TestParseRulesReadsProtocolsFromActions(t *testing.T) {
	rules, skipped, err := parseRules([]byte(policyActionsOutput), "sb")
	if err != nil {
		t.Fatalf("parseRules: %v", err)
	}
	want := []Rule{
		{Resource: "a.example.test:443", Protocols: []string{"tcp"}},
		{Resource: "both.example.test", Protocols: []string{"tcp", "udp"}},
		{Resource: "dns.example.test", Protocols: []string{"udp"}},
		{Resource: "split.example.test", Protocols: []string{"tcp", "udp"}},
	}
	if !slices.EqualFunc(rules, want, ruleEqual) {
		t.Errorf("rules = %v, want %v", rules, want)
	}
	if want := []string{"api.example.test"}; !slices.Equal(skipped, want) {
		t.Errorf("skipped = %v, want %v", skipped, want)
	}
}

func TestParseRulesNoMatch(t *testing.T) {
	rules, _, err := parseRules([]byte(policyLsOutput), "claude-data-pipeline-v2")
	if err != nil {
		t.Fatalf("parseRules: %v", err)
	}
	if len(rules) != 0 {
		t.Errorf("rules = %v, want none", rules)
	}
}

func TestStoreRoundTrip(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	rules, err := StoredRules("/w/a")
	if err != nil {
		t.Fatalf("StoredRules on missing store: %v", err)
	}
	if len(rules) != 0 {
		t.Errorf("rules = %v, want none", rules)
	}

	in := []Rule{
		{Resource: "b.example.test", Protocols: []string{"udp", "tcp"}},
		{Resource: "a.example.test", Protocols: []string{"tcp"}},
	}
	if err := SaveRules("/w/a", in); err != nil {
		t.Fatalf("SaveRules: %v", err)
	}
	if err := SaveRules("/w/b", []Rule{{Resource: "c.example.test", Protocols: []string{"tcp"}}}); err != nil {
		t.Fatalf("SaveRules: %v", err)
	}
	rules, err = StoredRules("/w/a")
	if err != nil {
		t.Fatalf("StoredRules: %v", err)
	}
	want := []Rule{
		{Resource: "a.example.test", Protocols: []string{"tcp"}},
		{Resource: "b.example.test", Protocols: []string{"tcp", "udp"}},
	}
	if !slices.EqualFunc(rules, want, ruleEqual) {
		t.Errorf("rules = %v, want %v", rules, want)
	}

	if err := SaveRules("/w/a", nil); err != nil {
		t.Fatalf("SaveRules with no rules: %v", err)
	}
	rules, err = StoredRules("/w/a")
	if err != nil {
		t.Fatalf("StoredRules: %v", err)
	}
	if len(rules) != 0 {
		t.Errorf("rules = %v, want entry removed", rules)
	}
	rules, err = StoredRules("/w/b")
	if err != nil {
		t.Fatalf("StoredRules: %v", err)
	}
	if want := []Rule{{Resource: "c.example.test", Protocols: []string{"tcp"}}}; !slices.EqualFunc(rules, want, ruleEqual) {
		t.Errorf("rules = %v, want %v", rules, want)
	}
}

func TestStoredRulesReadsLegacyHostLists(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	path := filepath.Join(dir, "sbxwrap", "network.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"/w/a": ["a.example.test", "b.example.test"]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	rules, err := StoredRules("/w/a")
	if err != nil {
		t.Fatalf("StoredRules: %v", err)
	}
	want := []Rule{
		{Resource: "a.example.test", Protocols: []string{"tcp"}},
		{Resource: "b.example.test", Protocols: []string{"tcp"}},
	}
	if !slices.EqualFunc(rules, want, ruleEqual) {
		t.Errorf("rules = %v, want %v", rules, want)
	}

	if err := SaveRules("/w/b", []Rule{{Resource: "c.example.test", Protocols: []string{"udp"}}}); err != nil {
		t.Fatalf("SaveRules: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"resource": "a.example.test"`) {
		t.Errorf("store was not rewritten in the new form:\n%s", data)
	}
}

func TestSaveRulesRejectsCorruptStore(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	path := filepath.Join(dir, "sbxwrap", "network.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := SaveRules("/w/a", []Rule{{Resource: "a.example.test", Protocols: []string{"tcp"}}}); err == nil {
		t.Fatal("SaveRules should refuse to overwrite a corrupt store")
	}
}

// A resource both allowed and denied keeps both rules: sbx lets the deny
// win, and merging them would lose which transports each covers.
func TestParseRulesKeepsDeniesApartFromAllows(t *testing.T) {
	out := `{"rules": [
    {"name": "u1", "resource_type": "network", "decision": "allow", "resources": ["x.example.test"],
     "editable": true, "sandbox_id": "sb", "actions": ["net:connect:tcp"]},
    {"name": "u2", "resource_type": "network", "decision": "deny", "resources": ["x.example.test"],
     "editable": true, "sandbox_id": "sb", "actions": ["net:connect:udp", "net:connect:tcp"]},
    {"name": "u3", "resource_type": "network", "decision": "deny", "resources": ["path.example.test"],
     "editable": true, "sandbox_id": "sb", "actions": ["http:request:GET"]},
    {"name": "kit:sb", "resource_type": "network", "decision": "deny", "resources": ["kit.example.test"],
     "editable": false, "sandbox_id": "sb", "actions": ["net:connect:tcp"]}
  ]}`
	rules, skipped, err := parseRules([]byte(out), "sb")
	if err != nil {
		t.Fatalf("parseRules: %v", err)
	}
	want := []Rule{
		{Resource: "x.example.test", Protocols: []string{"tcp"}},
		{Resource: "x.example.test", Protocols: []string{"tcp", "udp"}, Decision: DecisionDeny},
	}
	if !slices.EqualFunc(rules, want, ruleEqual) {
		t.Errorf("rules = %v, want %v", rules, want)
	}
	if want := []string{"path.example.test"}; !slices.Equal(skipped, want) {
		t.Errorf("skipped = %v, want %v", skipped, want)
	}
}

func TestStoreKeepsDenyRules(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	rules := []Rule{
		{Resource: "b.example.test", Protocols: []string{"tcp"}, Decision: DecisionDeny},
		{Resource: "a.example.test", Protocols: []string{"tcp"}},
	}
	if err := SaveRules("/w/x", rules); err != nil {
		t.Fatalf("SaveRules: %v", err)
	}
	got, err := StoredRules("/w/x")
	if err != nil {
		t.Fatalf("StoredRules: %v", err)
	}
	if !slices.EqualFunc(got, normalize(rules), ruleEqual) {
		t.Errorf("stored = %v, want %v", got, normalize(rules))
	}
	// Turning an allow into a deny is a change the store must pick up.
	rules[1].Decision = DecisionDeny
	if err := SaveRules("/w/x", rules); err != nil {
		t.Fatalf("SaveRules: %v", err)
	}
	if got, _ := StoredRules("/w/x"); !got[0].Deny() {
		t.Errorf("stored = %v, want a.example.test denied", got)
	}
}

func TestApplyRulesArgsReplaysDeniesAsDenies(t *testing.T) {
	got := applyRulesArgs("sb", []Rule{
		{Resource: "a.example.test", Protocols: []string{"tcp"}},
		{Resource: "b.example.test", Protocols: []string{"tcp"}, Decision: DecisionDeny},
		{Resource: "c.example.test", Protocols: []string{"tcp", "udp"}, Decision: DecisionDeny},
	})
	want := [][]string{
		{"policy", "allow", "network", "--sandbox", "sb", "--protocol", "tcp", "a.example.test"},
		{"policy", "deny", "network", "--sandbox", "sb", "--protocol", "tcp", "b.example.test"},
		{"policy", "deny", "network", "--sandbox", "sb", "--protocol", "tcp,udp", "c.example.test"},
	}
	if !slices.EqualFunc(got, want, slices.Equal[[]string]) {
		t.Errorf("applyRulesArgs() = %v, want %v", got, want)
	}
}

func TestApplyRulesArgsGroupsByProtocols(t *testing.T) {
	got := applyRulesArgs("sb", []Rule{
		{Resource: "a.example.test", Protocols: []string{"tcp"}},
		{Resource: "b.example.test", Protocols: []string{"tcp", "udp"}},
		{Resource: "c.example.test", Protocols: []string{"tcp"}},
	})
	want := [][]string{
		{"policy", "allow", "network", "--sandbox", "sb", "--protocol", "tcp", "a.example.test,c.example.test"},
		{"policy", "allow", "network", "--sandbox", "sb", "--protocol", "tcp,udp", "b.example.test"},
	}
	if !slices.EqualFunc(got, want, slices.Equal[[]string]) {
		t.Errorf("applyRulesArgs() = %v, want %v", got, want)
	}
}

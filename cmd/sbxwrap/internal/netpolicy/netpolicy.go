// Package netpolicy persists the network rules added to a sandbox by hand
// (sbx policy allow|deny network --sandbox ...) across recreates. Those rules
// are the only creation-independent piece of a sandbox's egress — kits are
// reapplied by the launcher itself — but sbx drops them with the sandbox on
// `sbx rm`. The launcher snapshots them into a per-workspace store under the
// XDG config directory and replays them right after the next create.
package netpolicy

import (
	"cmp"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/akiym/akitools/cmd/sbxwrap/internal/atomicfs"
	"github.com/akiym/akitools/cmd/sbxwrap/internal/sbx"
	"github.com/akiym/akitools/cmd/sbxwrap/internal/xdg"
)

// Rule is a manual rule reduced to what replaying it needs. Protocols is
// sorted and holds the transports sbx names in its actions ("tcp", "udp").
// Decision is "" for an allow, which is all the store held before denies
// were kept, and DecisionDeny for a deny.
type Rule struct {
	Resource  string   `json:"resource"`
	Protocols []string `json:"protocols"`
	Decision  string   `json:"decision,omitempty"`
}

const DecisionDeny = "deny"

// Deny reports whether the rule blocks its resource rather than allowing it.
func (r Rule) Deny() bool { return r.Decision == DecisionDeny }

func (r Rule) verb() string {
	if r.Deny() {
		return "deny"
	}
	return "allow"
}

// String names the rule for a message: the resource, marked when denied.
func (r Rule) String() string {
	if r.Deny() {
		return "deny " + r.Resource
	}
	return r.Resource
}

func ruleEqual(a, b Rule) bool {
	return a.Resource == b.Resource && a.Decision == b.Decision && slices.Equal(a.Protocols, b.Protocols)
}

const connectAction = "net:connect:"

// Rules returns the network rules manually scoped to sandbox, allows and
// denies alike, excluding the rules its kits created. skipped lists the resources of rules that
// restrict more than the transport (--method/--path): replaying them as plain
// allows would widen them to the whole host, so they are left out.
func Rules(sandbox string) (rules []Rule, skipped []string, err error) {
	out, err := sbx.Output("policy", "ls", sandbox, "--json", "--type", "network")
	if err != nil {
		return nil, nil, err
	}
	return parseRules(out, sandbox)
}

// parseRules extracts the manual sandbox-scoped rules from
// `sbx policy ls --json` output. Kit-created rules are named `kit:<sandbox>`
// and are not editable; manual rules carry a UUID name and editable=true.
// Both filters are applied in case either convention changes alone. A
// resource split over a TCP rule and a UDP rule comes back as one Rule, per
// decision: a deny dropped on the way would leave the replacement sandbox
// wider open than the one it replaces.
func parseRules(out []byte, sandbox string) ([]Rule, []string, error) {
	var list struct {
		Rules []struct {
			Name         string   `json:"name"`
			ResourceType string   `json:"resource_type"`
			Decision     string   `json:"decision"`
			Resources    []string `json:"resources"`
			Editable     bool     `json:"editable"`
			SandboxID    string   `json:"sandbox_id"`
			Actions      []string `json:"actions"`
		} `json:"rules"`
	}
	if err := sbx.DecodeJSON(out, &list); err != nil {
		return nil, nil, fmt.Errorf("sbx policy ls %s: %w", sandbox, err)
	}
	type key struct{ decision, resource string }
	byResource := map[key][]string{}
	var skipped []string
	for _, rule := range list.Rules {
		if rule.SandboxID != sandbox || !rule.Editable || strings.HasPrefix(rule.Name, "kit:") {
			continue
		}
		if rule.ResourceType != "network" {
			continue
		}
		decision := ""
		switch rule.Decision {
		case "allow":
		case "deny":
			decision = DecisionDeny
		default:
			continue
		}
		protocols, ok := protocolsOf(rule.Actions)
		if !ok {
			skipped = append(skipped, rule.Resources...)
			continue
		}
		for _, resource := range rule.Resources {
			k := key{decision, resource}
			byResource[k] = append(byResource[k], protocols...)
		}
	}
	var rules []Rule
	for k, protocols := range byResource {
		rules = append(rules, Rule{Resource: k.resource, Protocols: protocols, Decision: k.decision})
	}
	slices.Sort(skipped)
	return normalize(rules), slices.Compact(skipped), nil
}

// protocolsOf reads the transports off a rule's actions. sbx before v0.45
// printed no actions, and every rule was TCP then.
func protocolsOf(actions []string) ([]string, bool) {
	if len(actions) == 0 {
		return []string{"tcp"}, true
	}
	var protocols []string
	for _, action := range actions {
		protocol, ok := strings.CutPrefix(action, connectAction)
		if !ok {
			return nil, false
		}
		protocols = append(protocols, protocol)
	}
	return protocols, true
}

// Allow adds hosts as allow rules scoped to sandbox. They take effect
// immediately; no recreate is involved.
func Allow(sandbox string, hosts []string) error {
	if len(hosts) == 0 {
		return nil
	}
	return sbx.Run("policy", "allow", "network", "--sandbox", sandbox, strings.Join(hosts, ","))
}

// ApplyRules replays rules onto sandbox, one `sbx policy allow` or `deny` per
// distinct protocol set since --protocol applies to every resource of a call.
func ApplyRules(sandbox string, rules []Rule) error {
	for _, args := range applyRulesArgs(sandbox, rules) {
		if err := sbx.Run(args...); err != nil {
			return err
		}
	}
	return nil
}

func applyRulesArgs(sandbox string, rules []Rule) [][]string {
	type group struct{ verb, protocols string }
	groups := map[group][]string{}
	for _, rule := range rules {
		g := group{rule.verb(), strings.Join(rule.Protocols, ",")}
		groups[g] = append(groups[g], rule.Resource)
	}
	order := slices.SortedFunc(maps.Keys(groups), func(a, b group) int {
		return cmp.Or(strings.Compare(a.verb, b.verb), strings.Compare(a.protocols, b.protocols))
	})
	var calls [][]string
	for _, g := range order {
		calls = append(calls, []string{
			"policy", g.verb, "network", "--sandbox", sandbox,
			"--protocol", g.protocols, strings.Join(groups[g], ","),
		})
	}
	return calls
}

// storePath is the per-workspace store.
func storePath() (string, error) {
	return xdg.ConfigDir("sbxwrap", "network.json")
}

func loadStore(path string) (map[string][]Rule, error) {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return map[string][]Rule{}, nil
	}
	if err != nil {
		return nil, err
	}
	raw := map[string]jsontext.Value{}
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	store := make(map[string][]Rule, len(raw))
	for workspace, entry := range raw {
		rules, err := decodeEntry(entry)
		if err != nil {
			return nil, fmt.Errorf("%s: %s: %w", path, workspace, err)
		}
		store[workspace] = rules
	}
	return store, nil
}

// decodeEntry also reads the bare host lists the store held before protocols
// were kept; those rules were all replayed as TCP.
func decodeEntry(raw jsontext.Value) ([]Rule, error) {
	var hosts []string
	if err := json.Unmarshal(raw, &hosts); err == nil {
		rules := make([]Rule, 0, len(hosts))
		for _, host := range hosts {
			rules = append(rules, Rule{Resource: host, Protocols: []string{"tcp"}})
		}
		return rules, nil
	}
	var rules []Rule
	if err := json.Unmarshal(raw, &rules); err != nil {
		return nil, err
	}
	return rules, nil
}

// StoredRules returns the rules saved for workspace, or nil when none are.
func StoredRules(workspace string) ([]Rule, error) {
	path, err := storePath()
	if err != nil {
		return nil, err
	}
	store, err := loadStore(path)
	if err != nil {
		return nil, err
	}
	return store[workspace], nil
}

// SaveRules replaces the stored rules for workspace with the sandbox's
// current state; an empty list removes the entry, so a rule removed with
// `sbx policy rm` stays removed after a recreate. The write goes through a
// sibling temp file and rename so a crash cannot leave the store truncated.
func SaveRules(workspace string, rules []Rule) error {
	path, err := storePath()
	if err != nil {
		return err
	}
	store, err := loadStore(path)
	if err != nil {
		return err
	}
	if len(rules) == 0 {
		if _, ok := store[workspace]; !ok {
			return nil
		}
		delete(store, workspace)
	} else {
		rules = normalize(rules)
		if slices.EqualFunc(store[workspace], rules, ruleEqual) {
			return nil
		}
		store[workspace] = rules
	}
	data, err := json.Marshal(store, json.Deterministic(true), jsontext.WithIndent("  "))
	if err != nil {
		return err
	}
	return atomicfs.WriteFile(path, append(data, '\n'), 0o600)
}

// normalize sorts the rules by resource, allows first, and each rule's protocols, dropping
// duplicate protocols, so two listings of the same state compare equal.
func normalize(rules []Rule) []Rule {
	if len(rules) == 0 {
		return nil
	}
	out := make([]Rule, 0, len(rules))
	for _, rule := range rules {
		protocols := slices.Clone(rule.Protocols)
		slices.Sort(protocols)
		out = append(out, Rule{Resource: rule.Resource, Protocols: slices.Compact(protocols), Decision: rule.Decision})
	}
	slices.SortFunc(out, func(a, b Rule) int {
		return cmp.Or(strings.Compare(a.Resource, b.Resource), strings.Compare(a.Decision, b.Decision))
	})
	return out
}

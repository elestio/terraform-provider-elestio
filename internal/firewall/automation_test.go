package firewall

import (
	"context"
	"slices"
	"testing"

	"github.com/elestio/elestio-go-api-client/v2"
	"github.com/hashicorp/terraform-plugin-framework/diag"
)

func ssh(targets ...string) elestio.ServiceFirewallRule {
	return elestio.ServiceFirewallRule{Port: "22", Protocol: "tcp", Type: "INPUT", Targets: targets}
}

func TestWithAutomationTargets(t *testing.T) {
	const office, a, b, c3 = "203.0.113.10/32", "54.247.157.134/32", "176.34.69.0/32", "167.235.225.84/32"

	for name, c := range map[string]struct{ in, want []string }{
		"open":              {GetDefaultTargets(), GetDefaultTargets()},
		"restricted":        {[]string{office}, []string{office, a, b, c3}},
		"one already given": {[]string{office, "54.247.157.134"}, []string{office, "54.247.157.134", b, c3}},
		"IPv6 only":         {[]string{"::/0"}, []string{"::/0", a, b, c3}},
	} {
		in := []elestio.ServiceFirewallRule{ssh(c.in...)}
		if got := withAutomationTargets(in, 38)[0].Targets; !slices.Equal(got, c.want) {
			t.Errorf("%s: got %v, want %v", name, got, c.want)
		}
		if !slices.Equal(in[0].Targets, c.in) {
			t.Errorf("%s: input was modified", name)
		}
	}
}

func TestExtractUserRulesHidesAutomationTargets(t *testing.T) {
	const office = "203.0.113.10/32"
	var diags diag.Diagnostics
	user := ConvertElestioToTerraform([]elestio.ServiceFirewallRule{ssh(office)}, &diags)

	// What the provider sent reads back as what the user wrote.
	sent := withAutomationTargets([]elestio.ServiceFirewallRule{ssh(office)}, 11)
	if got := ExtractUserRules(context.Background(), 11, sent, user, &diags); !got.Equal(user) {
		t.Errorf("got %v, want %v", got, user)
	}

	// Backend addresses removed outside Terraform: the rule drops out, so the
	// next apply restores them.
	got := ExtractUserRules(context.Background(), 11, []elestio.ServiceFirewallRule{ssh(office)}, user, &diags)
	if len(got.Elements()) != 0 || diags.HasError() {
		t.Errorf("got %v, diags %v", got, diags)
	}
}

func TestLacksAutomationTargets(t *testing.T) {
	restricted := []elestio.ServiceFirewallRule{ssh("203.0.113.10/32")}
	if !lacksAutomationTargets(restricted, 11) {
		t.Error("a restricted rule without the backend must be repaired")
	}
	if lacksAutomationTargets(withAutomationTargets(restricted, 11), 11) || lacksAutomationTargets([]elestio.ServiceFirewallRule{ssh(GetDefaultTargets()...)}, 38) {
		t.Error("nothing to repair when the backend is allowed")
	}
}

// The API compares "0.0.0.0/0","::/0" literally and adds its addresses to
// anything else, so the added addresses must be hidden in every case.
func TestWithoutAutomationTargets(t *testing.T) {
	const office, a = "203.0.113.10/32", "54.247.157.134/32"
	added := apiAddedSSHTargets

	for name, c := range map[string]struct{ user, api, want []string }{
		"IPv4 open only":      {[]string{"0.0.0.0/0"}, append([]string{"0.0.0.0/0"}, added...), []string{"0.0.0.0/0"}},
		"user listed one":     {[]string{office, a}, append([]string{office}, added...), []string{office, a}},
		"user wrote no /32":   {[]string{office, "54.247.157.134"}, append([]string{office, "54.247.157.134"}, added[1:]...), []string{office, "54.247.157.134"}},
		"API spells with /32": {[]string{office, "54.247.157.134"}, append([]string{office}, added...), []string{office, a}},
		// Restricted outside Terraform while the config is open: keep it visible.
		"restricted outside": {GetDefaultTargets(), added, added},
	} {
		got, ok := withoutAutomationTargets(ssh(c.api...), c.user, 38)
		if !ok || !slices.Equal(got.Targets, c.want) {
			t.Errorf("%s: got %v (%v), want %v", name, got.Targets, ok, c.want)
		}
	}
}

func TestHealthCheckAddressDependsOnTemplate(t *testing.T) {
	restricted := []elestio.ServiceFirewallRule{ssh("203.0.113.10/32")}

	for templateID, want := range map[int64]bool{36: true, 38: true, 467: true, 11: false, 0: false} {
		got := withAutomationTargets(restricted, templateID)[0].Targets
		if slices.Contains(got, healthCheckSSHTarget) != want {
			t.Errorf("template %d: got %v", templateID, got)
		}
	}

	// Without the address, only a listed template needs a repair.
	two := []elestio.ServiceFirewallRule{ssh(append([]string{"203.0.113.10/32"}, automationSSHTargets...)...)}
	if !lacksAutomationTargets(two, 38) || lacksAutomationTargets(two, 11) {
		t.Error("the health check address is required by listed templates only")
	}
}

func TestDefaultSSHRuleAllowsOnlyTheBackend(t *testing.T) {
	for templateID, want := range map[int64][]string{
		11: automationSSHTargets,
		38: apiAddedSSHTargets,
	} {
		var diags diag.Diagnostics
		rules := ConvertTerraformToElestio(context.Background(), CreateUserRulesDefaultValue(templateID, nil, true), &diags)
		i := slices.IndexFunc(rules, isSSHRule)
		if i < 0 || diags.HasError() {
			t.Fatalf("template %d: no SSH rule, diags %v", templateID, diags)
		}
		got := slices.Sorted(slices.Values(rules[i].Targets))
		if !slices.Equal(got, slices.Sorted(slices.Values(want))) {
			t.Errorf("template %d: got %v, want %v", templateID, got, want)
		}
	}
}

func TestKeepSSHRule(t *testing.T) {
	ssh := elestio.ServiceFirewallRule{Type: "INPUT", Port: "22", Protocol: "tcp", Targets: []string{"203.0.113.10/32"}}
	web := elestio.ServiceFirewallRule{Type: "INPUT", Port: "80", Protocol: "tcp", Targets: GetDefaultTargets()}

	got := keepSSHRule([]elestio.ServiceFirewallRule{web}, []elestio.ServiceFirewallRule{ssh, web})
	if len(got) != 2 || !isSSHRule(got[1]) {
		t.Errorf("the API's SSH rule must be kept, got %v", got)
	}

	if got := keepSSHRule([]elestio.ServiceFirewallRule{ssh}, []elestio.ServiceFirewallRule{ssh}); len(got) != 1 {
		t.Errorf("an existing SSH rule must not be duplicated, got %v", got)
	}
}

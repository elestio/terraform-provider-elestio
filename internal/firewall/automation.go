package firewall

import (
	"slices"
	"strings"

	"github.com/elestio/elestio-go-api-client/v2"
)

// The Elestio addresses that may need to reach port 22.
var (
	// automationSSHTargets are needed by every service.
	automationSSHTargets = []string{"54.247.157.134/32", "176.34.69.0/32"}

	// healthCheckSSHTarget is needed only by healthCheckSSHTemplates.
	healthCheckSSHTarget    = "167.235.225.84/32"
	healthCheckSSHTemplates = []int64{36, 38, 70, 115, 179, 180, 214, 215, 234, 235, 261, 270, 288, 304, 375, 467}

	// apiAddedSSHTargets are what the API itself adds to a restricted SSH rule,
	// whatever the template (backendIps in the backend). They are hidden from
	// state, otherwise they would show up as drift.
	apiAddedSSHTargets = append(slices.Clone(automationSSHTargets), healthCheckSSHTarget)
)

// requiredSSHTargets returns the addresses a restricted SSH rule must allow.
func requiredSSHTargets(templateID int64) []string {
	if slices.Contains(healthCheckSSHTemplates, templateID) {
		return append(slices.Clone(automationSSHTargets), healthCheckSSHTarget)
	}
	return automationSSHTargets
}

func isSSHRule(rule elestio.ServiceFirewallRule) bool {
	return rule.Port == "22" && rule.Protocol == "tcp" && NormalizeTypeToTerraform(rule.Type) == "input"
}

// hasTarget reports whether targets lists the address, with or without "/32".
func hasTarget(targets []string, target string) bool {
	return slices.ContainsFunc(targets, func(t string) bool {
		return strings.TrimSuffix(t, "/32") == strings.TrimSuffix(target, "/32")
	})
}

// missingAutomationTargets returns the required addresses that targets does not
// allow. 0.0.0.0/0 already allows all of them.
func missingAutomationTargets(targets []string, templateID int64) []string {
	if slices.Contains(targets, defaultTargetIPv4) {
		return nil
	}

	var missing []string
	for _, target := range requiredSSHTargets(templateID) {
		if !hasTarget(targets, target) {
			missing = append(missing, target)
		}
	}
	return missing
}

// lacksAutomationTargets reports whether the API's SSH rule shuts out the backend.
func lacksAutomationTargets(rules []elestio.ServiceFirewallRule, templateID int64) bool {
	return slices.ContainsFunc(rules, func(rule elestio.ServiceFirewallRule) bool {
		return isSSHRule(rule) && len(missingAutomationTargets(rule.Targets, templateID)) > 0
	})
}

// withAutomationTargets returns the rules to send to the API: the SSH rule also
// allows the Elestio backend. The input is not modified.
func withAutomationTargets(rules []elestio.ServiceFirewallRule, templateID int64) []elestio.ServiceFirewallRule {
	out := slices.Clone(rules)
	for i, rule := range out {
		if isSSHRule(rule) {
			out[i].Targets = slices.Concat(rule.Targets, missingAutomationTargets(rule.Targets, templateID))
		}
	}
	return out
}

// keepSSHRule adds the API's SSH rule to rules that have none. A configured rule
// set always has one, but rules the user never set can lose it from state (see
// withoutAutomationTargets), and sending them as they are would remove it.
func keepSSHRule(rules, apiRules []elestio.ServiceFirewallRule) []elestio.ServiceFirewallRule {
	if slices.ContainsFunc(rules, isSSHRule) {
		return rules
	}

	if i := slices.IndexFunc(apiRules, isSSHRule); i >= 0 {
		return append(rules, apiRules[i])
	}
	return rules
}

// withoutAutomationTargets turns an API rule back into what the user wrote, by
// removing the backend addresses that the provider or the API added to the SSH
// rule. userTargets are the targets of the user's SSH rule. It returns false
// when the user restricted SSH but the API no longer allows the backend:
// leaving the rule out of state then makes Terraform plan an update that
// restores the addresses.
func withoutAutomationTargets(rule elestio.ServiceFirewallRule, userTargets []string, templateID int64) (elestio.ServiceFirewallRule, bool) {
	if !isSSHRule(rule) || len(userTargets) == 0 {
		return rule, true
	}

	if !slices.Contains(userTargets, defaultTargetIPv4) && len(missingAutomationTargets(rule.Targets, templateID)) > 0 {
		return rule, false
	}

	// A rule without all of the user's targets was changed outside Terraform:
	// report it as it is.
	if slices.ContainsFunc(userTargets, func(t string) bool { return !hasTarget(rule.Targets, t) }) {
		return rule, true
	}

	all := rule.Targets
	rule.Targets = slices.DeleteFunc(slices.Clone(all), func(t string) bool {
		if slices.Contains(userTargets, t) || !hasTarget(apiAddedSSHTargets, t) {
			return false
		}
		// Keep it when it is the only spelling of an address the user listed.
		return !hasTarget(userTargets, t) || slices.ContainsFunc(all, func(o string) bool {
			return o != t && slices.Contains(userTargets, o) && hasTarget([]string{o}, t)
		})
	})
	return rule, true
}

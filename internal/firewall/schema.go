package firewall

import (
	"context"
	"fmt"
	"strings"

	"github.com/elestio/elestio-go-api-client/v2"
	"github.com/elestio/terraform-provider-elestio/internal/models"
	"github.com/elestio/terraform-provider-elestio/internal/validators"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/defaults"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// TargetsDefaultValue returns the default targets (all IPv4/IPv6)
func TargetsDefaultValue() types.Set {
	defaultTargets := GetDefaultTargets()
	targetsSet, _ := types.SetValue(types.StringType, []attr.Value{
		types.StringValue(defaultTargets[0]),
		types.StringValue(defaultTargets[1]),
	})
	return targetsSet
}

// CreateUserRulesDefaultValue creates the default firewall rules from template rules
func CreateUserRulesDefaultValue(templateID int64, templateRules []elestio.ServiceFirewallRule, hasCustomFirewallPorts bool) types.Set {
	// If firewall is disabled by default (no custom firewall ports), return empty array
	if !hasCustomFirewallPorts {
		emptySet, _ := types.SetValue(types.ObjectType{AttrTypes: models.FirewallRuleAttrTypes}, []attr.Value{})
		return emptySet
	}

	// If firewall is enabled by default, include required system ports + template rules
	var firewallRulesObjs []attr.Value
	diags := &diag.Diagnostics{}

	for _, requiredRule := range GetRequiredSystemPorts() {
		// SSH is open to the Elestio backend only, as on a new service.
		if isSSHRule(requiredRule) {
			requiredRule.Targets = requiredSSHTargets(templateID)
		}

		ruleObj := ConvertRuleToTerraformObject(requiredRule, diags)
		if !diags.HasError() {
			firewallRulesObjs = append(firewallRulesObjs, ruleObj)
		}
	}

	for _, rule := range templateRules {
		ruleObj := ConvertRuleToTerraformObject(rule, diags)
		if !diags.HasError() {
			firewallRulesObjs = append(firewallRulesObjs, ruleObj)
		}
	}

	firewallRulesSet, d := types.SetValue(types.ObjectType{AttrTypes: models.FirewallRuleAttrTypes}, firewallRulesObjs)
	diags.Append(d...)
	return firewallRulesSet
}

// UserRulesSchema returns the schema for firewall_user_rules
func UserRulesSchema(templateID int64, templateRules []elestio.ServiceFirewallRule, hasCustomFirewallPorts bool, supportsCustomDomains bool) schema.SetNestedAttribute {
	description := "Firewall rules for the service. **Required ports:** `22/tcp` (SSH, by default open to the Elestio backend only: add your own IP to connect), and with exactly `[\"0.0.0.0/0\", \"::/0\"]`: `4242/udp` (Nebula VPN)"

	if supportsCustomDomains {
		description += ", `80/tcp` (Let's Encrypt for custom domains)"
	}

	description += ". When `firewall_enabled` is `false`, set to `[]`."

	if len(templateRules) > 0 {
		description += " **Software default ports:** "
		var ruleParts []string
		for _, rule := range templateRules {
			ruleParts = append(ruleParts, fmt.Sprintf("`%s/%s`", rule.Port, rule.Protocol))
		}
		description += strings.Join(ruleParts, ", ") + "."
	}

	defaultRules := CreateUserRulesDefaultValue(templateID, templateRules, hasCustomFirewallPorts)
	defaultFirewallEnabled := hasCustomFirewallPorts

	// Services without a port list have no default: the firewall the API sets up
	// on them is left as it is unless the user configures it.
	var defaultValue defaults.Set
	var planModifiers []planmodifier.Set
	if hasCustomFirewallPorts {
		defaultValue = setdefault.StaticValue(defaultRules)
	} else {
		planModifiers = []planmodifier.Set{setplanmodifier.UseStateForUnknown()}
	}

	attribute := schema.SetNestedAttribute{
		MarkdownDescription: description,
		Optional:            true,
		Computed:            true,
		Default:             defaultValue,
		PlanModifiers:       planModifiers,
		Validators: []validator.Set{
			FirewallRulesConditional(defaultRules, defaultFirewallEnabled),
		},
		NestedObject: schema.NestedAttributeObject{
			Attributes: map[string]schema.Attribute{
				"type": schema.StringAttribute{
					MarkdownDescription: "The firewall rule type. Currently only `input` is supported.",
					Required:            true,
					Validators: []validator.String{
						stringvalidator.OneOf("input"),
					},
				},
				"port": schema.StringAttribute{
					MarkdownDescription: "Port number (`80`, `443`) or range (`8000-9000`).",
					Required:            true,
					Validators: []validator.String{
						validators.IsPortOrRange(),
					},
				},
				"protocol": schema.StringAttribute{
					MarkdownDescription: fmt.Sprintf("The protocol (`%s` or `%s`).", elestio.ServiceFirewallRuleProtocolTCP, elestio.ServiceFirewallRuleProtocolUDP),
					Required:            true,
					Validators: []validator.String{
						stringvalidator.OneOf(elestio.ServiceFirewallRuleProtocolTCP, elestio.ServiceFirewallRuleProtocolUDP),
					},
				},
				"targets": schema.SetAttribute{
					MarkdownDescription: "CIDR blocks allowed to access this port. Use `[\"0.0.0.0/0\", \"::/0\"]` to allow access from all IPv4/IPv6 addresses. **Note:** 4242/udp/input, and 80/tcp/input when using custom domains, must have exactly these two targets. 22/tcp/input can be restricted to your own CIDR blocks. The Elestio backend (`54.247.157.134` and `176.34.69.0`) is always allowed: the provider adds any missing address when it applies the rule. Some services, such as Ubuntu, Debian and CI-CD Target, also need `167.235.225.84` for health checks, which the provider adds for them.",
					Required:            true,
					ElementType:         types.StringType,
				},
			},
		},
	}

	if !hasCustomFirewallPorts {
		keepRulesFromState(&attribute.NestedObject)
	}

	return attribute
}

// keepRulesFromState lets Terraform keep the rules in state when the user sets
// none. Terraform does that only if the nested attributes are computed: with
// required ones it plans a removal, and every plan then shows changes. A
// validator keeps them mandatory in the configuration.
func keepRulesFromState(object *schema.NestedAttributeObject) {
	for name, attribute := range object.Attributes {
		switch a := attribute.(type) {
		case schema.StringAttribute:
			a.Required, a.Optional, a.Computed = false, true, true
			object.Attributes[name] = a
		case schema.SetAttribute:
			a.Required, a.Optional, a.Computed = false, true, true
			object.Attributes[name] = a
		}
	}
	object.Validators = append(object.Validators, completeRule{})
}

type completeRule struct{}

func (completeRule) Description(context.Context) string {
	return "type, port, protocol and targets must all be set"
}

func (v completeRule) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (v completeRule) ValidateObject(ctx context.Context, req validator.ObjectRequest, resp *validator.ObjectResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}

	for name, value := range req.ConfigValue.Attributes() {
		if value.IsNull() {
			resp.Diagnostics.AddAttributeError(req.Path.AtName(name), "Missing Required Argument", v.Description(ctx)+": "+name+" is missing.")
		}
	}
}

// ToolRulesSchema returns the schema for firewall_tool_rules (read-only)
func ToolRulesSchema() schema.SetNestedAttribute {
	return schema.SetNestedAttribute{
		MarkdownDescription: "API-managed tool ports (VS Code, Terminal, File Explorer, etc.) that are not explicitly defined in `firewall_user_rules`." +
			" These ports are automatically managed by the API and will be preserved unless `firewall_remove_tool_ports` is set to `true`." +
			" If you want to manage a tool port yourself, include it explicitly in `firewall_user_rules`.",
		Computed: true,
		NestedObject: schema.NestedAttributeObject{
			Attributes: map[string]schema.Attribute{
				"name": schema.StringAttribute{
					MarkdownDescription: "The tool name.",
					Computed:            true,
				},
				"type": schema.StringAttribute{
					MarkdownDescription: "The firewall rule type.",
					Computed:            true,
				},
				"port": schema.StringAttribute{
					MarkdownDescription: "Port number.",
					Computed:            true,
				},
				"protocol": schema.StringAttribute{
					MarkdownDescription: "The protocol.",
					Computed:            true,
				},
				"targets": schema.SetAttribute{
					MarkdownDescription: "CIDR blocks allowed to access this port.",
					Computed:            true,
					ElementType:         types.StringType,
				},
			},
		},
	}
}

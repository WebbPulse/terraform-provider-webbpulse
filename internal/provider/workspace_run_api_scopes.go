package provider

import (
	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
)

// runAPITokenScopes are the scopes the API lets a workspace grant its runs' API
// token. It never grants admin, runner or runs:apply.
var runAPITokenScopes = []string{
	"workspaces:read",
	"workspaces:write",
	"variables:read",
	"variables:write",
	"registry:read",
	"registry:write",
	"workspaces:factory",
}

// runAPITokenScopesValidators mirror the API's limits on run_api_token_scopes:
// only the scopes it knows, spelled exactly, which a set holds at most once each.
func runAPITokenScopesValidators() []validator.Set {
	return []validator.Set{
		setvalidator.ValueStringsAre(stringvalidator.OneOf(runAPITokenScopes...)),
	}
}

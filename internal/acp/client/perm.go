package client

import acp "github.com/coder/acp-go-sdk"

// PickOrdinaryAllow never promotes an automatic decision to a session grant.
func PickOrdinaryAllow(opts []acp.PermissionOption) string {
	for _, o := range opts {
		id := string(o.OptionId)
		if o.Kind == acp.PermissionOptionKindAllowOnce ||
			(o.Kind == "" && (id == "allow_once" || id == "allow")) {
			return id
		}
	}
	return ""
}

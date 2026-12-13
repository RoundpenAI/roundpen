package assistticket

import (
	"encoding/json"
	"testing"
)

func TestPermissionOption(t *testing.T) {
	payload := json.RawMessage(`{"options":[{"kind":"allow_always","optionId":"allow_all"},{"kind":"allow_once","optionId":"allow"},{"kind":"reject_once","optionId":"reject"}]}`)
	for _, test := range []struct{ resolution, id, want string }{
		{ResAllowOnce, "", "allow"},
		{ResReject, "", "reject"},
		{ResAllowSession, "allow_all", "allow_all"},
		{ResAllowOnce, "allow_all", ""},
		{ResReject, "allow", ""},
		{ResAllowSession, "", ""},
		{ResPermanent, "allow", ""},
		{ResAllowOnce, "forged", ""},
	} {
		got, err := permissionOption(payload, test.resolution, test.id)
		if got != test.want || (err != nil) != (test.want == "") {
			t.Errorf("option %s %q: got %q,%v", test.resolution, test.id, got, err)
		}
	}
}

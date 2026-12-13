package providers

import "testing"

func TestDefaultEnabledProviders(t *testing.T) {
	for _, p := range Default() {
		if p.Enabled != (p.ID == "sysadmin") {
			t.Errorf("unexpected availability for %s: %v", p.ID, p.Enabled)
		}
	}
}

package serviceid

import (
	"strings"
	"testing"
)

func TestSpaceAndPartition(t *testing.T) {
	for _, bad := range []string{"svc-", "svc- demo", "svc-foo/bar", "demo-third-export", "fleet-service", "svc-" + strings.Repeat("s", 41)} {
		if Workspace(bad) {
			t.Fatalf("accepted %q", bad)
		}
	}
	if !Workspace("svc-shop-1") {
		t.Fatal("service slug")
	}
	parent := Prefix("svc-main", "shop", "prod")
	id := parent + ":svc-" + strings.Repeat("0", 64)
	if !Belongs(id, parent) || Belongs(id+"0", parent) || Belongs(id, Prefix("svc-other", "shop", "prod")) ||
		Belongs(id, Prefix("svc-main", "api", "prod")) || Belongs(id, Prefix("svc-main", "shop", "dev")) {
		t.Fatal("partition must bind the complete service scope")
	}
}

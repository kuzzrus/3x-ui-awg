package tproxy

import "testing"

func TestInstanceFromSettings(t *testing.T) {
	settings := `{"routeThroughXray":true,"routeXrayPort":12345,"clients":[` +
		`{"email":"alice","tproxySecret":"00112233445566778899aabbccddeeff","enable":true},` +
		`{"email":"bob","tproxySecret":"","enable":true},` +
		`{"email":"","tproxySecret":"ffeeddccbbaa99887766554433221100","enable":true},` +
		`{"email":"carol","tproxySecret":"0123456789abcdef0123456789abcdef","enable":false}]}`
	inst, ok := InstanceFromSettings(3, "in-tproxy", settings)
	if !ok {
		t.Fatal("expected a usable instance")
	}
	if inst.Id != 3 || inst.Tag != "in-tproxy" || !inst.RouteThroughXray || inst.RouteXrayPort != 12345 {
		t.Fatalf("instance = %+v, want id 3, tag in-tproxy and the Xray route on port 12345", inst)
	}
	if len(inst.Clients) != 1 {
		t.Fatalf("only the enabled client with both an email and a secret should be served, got %d: %+v", len(inst.Clients), inst.Clients)
	}
	if inst.Clients[0].Name != "alice" || inst.Clients[0].Secret != "00112233445566778899aabbccddeeff" {
		t.Fatalf("unexpected client: %+v", inst.Clients[0])
	}
}

func TestInstanceFromSettingsRefusesUnusableSettings(t *testing.T) {
	for name, settings := range map[string]string{
		"no active client": `{"clients":[{"email":"x","tproxySecret":"","enable":true}]}`,
		"not JSON":         `{"clients":`,
		"empty":            ``,
	} {
		t.Run(name, func(t *testing.T) {
			if inst, ok := InstanceFromSettings(1, "t", settings); ok {
				t.Fatalf("got an instance %+v, want none", inst)
			}
		})
	}
}

package service

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
)

// validatedInboundProtocols is the list that the oneof rule of Inbound.Protocol accepts, read
// from the struct tag so that a test over every protocol follows the validator.
func validatedInboundProtocols(t *testing.T) []model.Protocol {
	t.Helper()
	field, ok := reflect.TypeFor[model.Inbound]().FieldByName("Protocol")
	if !ok {
		t.Fatal("model.Inbound has no Protocol field")
	}
	for rule := range strings.SplitSeq(field.Tag.Get("validate"), ",") {
		if list, found := strings.CutPrefix(rule, "oneof="); found {
			var protocols []model.Protocol
			for name := range strings.FieldsSeq(list) {
				protocols = append(protocols, model.Protocol(name))
			}
			return protocols
		}
	}
	t.Fatal("Inbound.Protocol has no oneof rule")
	return nil
}

// requireVerdictForEveryProtocol fails unless the table decides exactly the protocols that the
// inbound validator accepts. A rule keyed on the protocol that falls through to its default is
// how the sidecar protocols of the fork were missed by code that upstream wrote for its own list.
func requireVerdictForEveryProtocol[V any](t *testing.T, verdicts map[model.Protocol]V) {
	t.Helper()
	accepted := validatedInboundProtocols(t)
	for _, protocol := range accepted {
		if _, decided := verdicts[protocol]; !decided {
			t.Errorf("protocol %q is accepted by the inbound validator, but this test decides nothing for it", protocol)
		}
	}
	for protocol := range verdicts {
		if !slices.Contains(accepted, protocol) {
			t.Errorf("protocol %q is decided here, but the inbound validator does not accept it", protocol)
		}
	}
}

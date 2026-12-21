package agentproto

import (
	"errors"
	"reflect"
	"testing"
)

func TestNormalizeTproxyGivesOneFormToTheSameInbounds(t *testing.T) {
	shuffled := TproxySpec{Inbounds: []TproxyInbound{
		{Id: 9, Tag: "nine", Clients: []TproxyClient{{Name: "zed", Secret: "ss"}, {Name: "amy", Secret: "aa"}}},
		{Id: 2, Tag: "nobody", Clients: nil},
		{Id: 5, Tag: "five", Clients: []TproxyClient{{Name: "bob", Secret: "bb"}}},
	}}
	got, err := NormalizeTproxy(shuffled)
	if err != nil {
		t.Fatal(err)
	}
	want := TproxySpec{Inbounds: []TproxyInbound{
		{Id: 5, Tag: "five", Clients: []TproxyClient{{Name: "bob", Secret: "bb"}}},
		{Id: 9, Tag: "nine", Clients: []TproxyClient{{Name: "amy", Secret: "aa"}, {Name: "zed", Secret: "ss"}}},
	}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("normalized = %+v, want %+v", got, want)
	}
	if TproxyRevision(got) != TproxyRevision(want) || TproxyRevision(want) == "" {
		t.Fatal("the same inbounds must give one revision, which is not empty")
	}
	changed := want
	changed.Inbounds = []TproxyInbound{want.Inbounds[0]}
	if TproxyRevision(changed) == TproxyRevision(want) {
		t.Fatal("an inbound that was taken away must change the revision")
	}
}

// An agent that was never given a list reports no revision, which must match a node that asks for none.
func TestTproxyRevisionOfNoInboundsIsEmpty(t *testing.T) {
	got, err := NormalizeTproxy(TproxySpec{Inbounds: []TproxyInbound{{Id: 3, Tag: "empty"}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Inbounds) != 0 || TproxyRevision(got) != "" {
		t.Fatalf("spec = %+v, revision %q; want no inbounds and an empty revision", got, TproxyRevision(got))
	}
}

func TestNormalizeTproxyRefusesAListItCannotServe(t *testing.T) {
	client := []TproxyClient{{Name: "amy", Secret: "aa"}}
	for name, spec := range map[string]TproxySpec{
		"no inbound id":           {Inbounds: []TproxyInbound{{Id: 0, Clients: client}}},
		"the same inbound twice":  {Inbounds: []TproxyInbound{{Id: 4, Clients: client}, {Id: 4, Clients: client}}},
		"a client with no name":   {Inbounds: []TproxyInbound{{Id: 4, Clients: []TproxyClient{{Secret: "aa"}}}}},
		"a client with no secret": {Inbounds: []TproxyInbound{{Id: 4, Clients: []TproxyClient{{Name: "amy"}}}}},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := NormalizeTproxy(spec)
			var refused *TproxyError
			if !errors.As(err, &refused) {
				t.Fatalf("err = %v, want a TproxyError", err)
			}
		})
	}
}

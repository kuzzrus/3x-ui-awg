package agentproto

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// TproxySpec is the body of PathTproxy: every Telegram web proxy inbound the agent serves. It replaces the one
// before it, and none stops them all.
type TproxySpec struct {
	Inbounds []TproxyInbound `json:"inbounds"`
}

// TproxyInbound is one tproxy inbound: one MTProxy engine that serves these clients.
type TproxyInbound struct {
	Id      int            `json:"id"`
	Tag     string         `json:"tag"`
	Clients []TproxyClient `json:"clients"`
}

// TproxyClient is one client's MTProto secret, under a name that is unique across the inbounds.
type TproxyClient struct {
	Name   string `json:"name"`
	Secret string `json:"secret"`
}

// TproxyEngine is how the engine of one inbound stands on the agent; Error is empty when it runs.
type TproxyEngine struct {
	InboundID int    `json:"inboundId"`
	Running   bool   `json:"running"`
	Error     string `json:"error,omitempty"`
}

// Tproxy is the answer of PathTproxy: the list as the agent keeps it, and how each engine stands.
type Tproxy struct {
	Revision string         `json:"revision"`
	Engines  []TproxyEngine `json:"engines"`
}

// TproxyError is a list that cannot be served, as opposed to one that could not be kept.
type TproxyError struct{ Reason string }

func (e *TproxyError) Error() string { return e.Reason }

func tproxyError(format string, args ...any) error {
	return &TproxyError{Reason: fmt.Sprintf(format, args...)}
}

// NormalizeTproxy checks a list and returns it in the form both ends compare and store: inbounds by id, clients by
// name, and no inbound without a client. The secrets are the engine's business, which says what is wrong with one.
func NormalizeTproxy(spec TproxySpec) (TproxySpec, error) {
	var out TproxySpec
	seen := make(map[int]bool, len(spec.Inbounds))
	for _, in := range spec.Inbounds {
		if in.Id <= 0 {
			return TproxySpec{}, tproxyError("a Telegram web proxy inbound needs an id above 0, got %d", in.Id)
		}
		if seen[in.Id] {
			return TproxySpec{}, tproxyError("Telegram web proxy inbound %d is listed twice", in.Id)
		}
		seen[in.Id] = true
		if len(in.Clients) == 0 {
			continue
		}
		clients := slices.Clone(in.Clients)
		for _, c := range clients {
			if strings.TrimSpace(c.Name) == "" || strings.TrimSpace(c.Secret) == "" {
				return TproxySpec{}, tproxyError("a client of Telegram web proxy inbound %d needs a name and a secret", in.Id)
			}
		}
		slices.SortFunc(clients, func(a, b TproxyClient) int {
			return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.Secret, b.Secret))
		})
		out.Inbounds = append(out.Inbounds, TproxyInbound{Id: in.Id, Tag: in.Tag, Clients: clients})
	}
	slices.SortFunc(out.Inbounds, func(a, b TproxyInbound) int { return cmp.Compare(a.Id, b.Id) })
	return out, nil
}

// TproxyRevision identifies a normalized list, and is empty for none, which is what an agent that has never been
// given one reports.
func TproxyRevision(spec TproxySpec) string {
	if len(spec.Inbounds) == 0 {
		return ""
	}
	raw, err := json.Marshal(spec)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

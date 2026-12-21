package service

import (
	"context"
	"errors"
	"net/http"
	"slices"

	"github.com/mhsanaei/3x-ui/v3/internal/agentproto"
	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/portguard"
	"github.com/mhsanaei/3x-ui/v3/internal/web/runtime"
)

// The page of an agent node's closed ports reads the same status as that of the panel's host; the agent keeps the ports,
// their lease and their rules, and the panel only names what the ports are for.

// PortGuardStatus reports what an agent node's firewall has closed and the ports of its inbounds that could be.
func (s *NodeService) PortGuardStatus(ctx context.Context, id int) (PortGuardStatus, error) {
	return s.portGuardCall(id, func(c *runtime.AgentClient, probe []int) (*agentproto.PortGuardStatus, error) {
		return c.PortGuard(ctx, probe)
	})
}

// PortGuardApply closes exactly ports on an agent node; see portguard.Manager.Apply for the lease it may start.
func (s *NodeService) PortGuardApply(ctx context.Context, id int, ports []portguard.Port) (PortGuardStatus, error) {
	return s.portGuardCall(id, func(c *runtime.AgentClient, probe []int) (*agentproto.PortGuardStatus, error) {
		return c.PortGuardApply(ctx, ports, probe)
	})
}

// PortGuardConfirm keeps the change that waits to be confirmed on an agent node.
func (s *NodeService) PortGuardConfirm(ctx context.Context, id int) (PortGuardStatus, error) {
	return s.portGuardCall(id, func(c *runtime.AgentClient, probe []int) (*agentproto.PortGuardStatus, error) {
		return c.PortGuardConfirm(ctx, probe)
	})
}

// PortGuardRollback undoes the change that waits to be confirmed on an agent node.
func (s *NodeService) PortGuardRollback(ctx context.Context, id int) (PortGuardStatus, error) {
	return s.portGuardCall(id, func(c *runtime.AgentClient, probe []int) (*agentproto.PortGuardStatus, error) {
		return c.PortGuardRollback(ctx, probe)
	})
}

// PortGuardPlan says what closing ports on an agent node would do, and does none of it.
func (s *NodeService) PortGuardPlan(ctx context.Context, id int, ports []portguard.Port) (portguard.Plan, error) {
	client, err := s.portGuardClient(id)
	if err != nil {
		return portguard.Plan{}, err
	}
	plan, err := client.PortGuardPlan(ctx, ports)
	if err != nil {
		return portguard.Plan{}, portGuardError(err)
	}
	return *plan, nil
}

func (s *NodeService) portGuardClient(id int) (*runtime.AgentClient, error) {
	n, err := s.GetById(id)
	if err != nil {
		return nil, err
	}
	if n.Kind != model.NodeKindAgent {
		return nil, errors.New("only an agent node closes ports from here: a panel node has its own page for them")
	}
	mgr := runtime.GetManager()
	if mgr == nil {
		return nil, errors.New("runtime manager unavailable")
	}
	rt, err := mgr.AgentFor(n)
	if err != nil {
		return nil, err
	}
	return rt.Client()
}

// portGuardError says that an agent from before the guard has to be updated: it answers 404 to a path it does not know.
func portGuardError(err error) error {
	var answer *runtime.AgentError
	if errors.As(err, &answer) && answer.Status == http.StatusNotFound {
		return errors.New("this agent is too old to close ports: update it")
	}
	return err
}

// portGuardCall asks the agent with call, which probes the node's TCP ports for sshd, and puts the answer into the shape
// of the panel's own status.
func (s *NodeService) portGuardCall(id int, call func(*runtime.AgentClient, []int) (*agentproto.PortGuardStatus, error)) (PortGuardStatus, error) {
	client, err := s.portGuardClient(id)
	if err != nil {
		return PortGuardStatus{}, err
	}
	var rows []model.Inbound
	if err := database.GetDB().Where("enable = ? AND node_id = ?", true, id).Find(&rows).Error; err != nil {
		return PortGuardStatus{}, err
	}
	var probe []int
	for _, row := range rows {
		if row.Port > 0 && inboundTransports(row.Protocol, row.StreamSettings, row.Settings)&transportTCP != 0 {
			probe = append(probe, row.Port)
		}
	}
	slices.Sort(probe)
	view, err := call(client, slices.Compact(probe))
	if err != nil {
		return PortGuardStatus{}, portGuardError(err)
	}
	return nodePortGuardStatus(view, rows), nil
}

// nodePortGuardStatus names the ports of the node's inbounds and of its agent, and marks what the agent says of each.
func nodePortGuardStatus(view *agentproto.PortGuardStatus, rows []model.Inbound) PortGuardStatus {
	candidates := &portCandidates{closed: view.Closed, protected: slices.Concat(view.Protected, view.SSHAnswering)}
	if view.AgentPort > 0 {
		candidates.add(PortGuardCandidate{Port: portguard.Port{Number: view.AgentPort, Proto: portguard.TCP}, Label: "agent"})
	}
	for _, row := range rows {
		candidates.addInbound(row, false)
	}
	out := PortGuardStatus{
		Available:    view.Available,
		Closed:       nonNil(view.Closed),
		Protected:    nonNil(view.Protected),
		Candidates:   candidates.sorted(),
		LeaseSeconds: view.LeaseSeconds,
		RulesMissing: view.RulesMissing,
		Firewall:     view.Firewall,
	}
	if view.Pending != nil {
		out.Pending = &PortGuardPending{
			DeadlineMs:  view.Pending.DeadlineMs,
			RemainingMs: view.Pending.RemainingMs,
			Previous:    nonNil(view.Pending.Previous),
		}
	}
	return out
}

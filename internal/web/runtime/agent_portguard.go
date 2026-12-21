package runtime

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/agentproto"
	"github.com/mhsanaei/3x-ui/v3/internal/portguard"
)

// agentPortGuardTimeout covers a status that probes ports for sshd and reads the node's firewall, or a change of its rules.
const agentPortGuardTimeout = 20 * time.Second

// PortGuard reports what the agent's firewall has closed; probe is the TCP ports it says whether sshd answers on.
func (c *AgentClient) PortGuard(ctx context.Context, probe []int) (*agentproto.PortGuardStatus, error) {
	return c.portGuard(ctx, http.MethodGet, agentproto.PathPortGuard, nil, probe)
}

// PortGuardPlan says what closing exactly ports on the node would do, and changes nothing.
func (c *AgentClient) PortGuardPlan(ctx context.Context, ports []portguard.Port) (*portguard.Plan, error) {
	body, err := portGuardBody(ports)
	if err != nil {
		return nil, err
	}
	var out portguard.Plan
	if err := c.do(ctx, http.MethodPost, agentproto.PathPortGuardPlan, nil, body, agentPortGuardTimeout, maxAnswerBytes, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// PortGuardApply closes exactly ports on the node; a change that closes one waits to be confirmed.
func (c *AgentClient) PortGuardApply(ctx context.Context, ports []portguard.Port, probe []int) (*agentproto.PortGuardStatus, error) {
	body, err := portGuardBody(ports)
	if err != nil {
		return nil, err
	}
	return c.portGuard(ctx, http.MethodPost, agentproto.PathPortGuardApply, body, probe)
}

// PortGuardConfirm keeps the change that waits to be confirmed on the node.
func (c *AgentClient) PortGuardConfirm(ctx context.Context, probe []int) (*agentproto.PortGuardStatus, error) {
	return c.portGuard(ctx, http.MethodPost, agentproto.PathPortGuardConfirm, nil, probe)
}

// PortGuardRollback undoes the change that waits to be confirmed on the node.
func (c *AgentClient) PortGuardRollback(ctx context.Context, probe []int) (*agentproto.PortGuardStatus, error) {
	return c.portGuard(ctx, http.MethodPost, agentproto.PathPortGuardRollback, nil, probe)
}

func portGuardBody(ports []portguard.Port) ([]byte, error) {
	return json.Marshal(agentproto.PortGuardSpec{Ports: append([]portguard.Port{}, ports...)})
}

func (c *AgentClient) portGuard(ctx context.Context, method, path string, body []byte, probe []int) (*agentproto.PortGuardStatus, error) {
	var query url.Values
	if len(probe) > 0 {
		ports := make([]string, len(probe))
		for i, p := range probe {
			ports[i] = strconv.Itoa(p)
		}
		query = url.Values{agentproto.QueryPortGuardProbe: {strings.Join(ports, ",")}}
	}
	var out agentproto.PortGuardStatus
	if err := c.do(ctx, method, path, query, body, agentPortGuardTimeout, maxAnswerBytes, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

package agentproto

import (
	"github.com/mhsanaei/3x-ui/v3/internal/hostfw"
	"github.com/mhsanaei/3x-ui/v3/internal/portguard"
)

const (
	// PathPortGuard reports the ports closed in the node's firewall (GET); the paths below it plan, apply, confirm and roll back.
	PathPortGuard         = "/v1/portguard"
	PathPortGuardPlan     = "/v1/portguard/plan"
	PathPortGuardApply    = "/v1/portguard/apply"
	PathPortGuardConfirm  = "/v1/portguard/confirm"
	PathPortGuardRollback = "/v1/portguard/rollback"

	// QueryPortGuardProbe names, by comma, the TCP ports a status asks whether sshd answers on, so that a page can mark them.
	QueryPortGuardProbe = "probe"
	// MaxPortGuardProbe caps how many of them are asked.
	MaxPortGuardProbe = 256
	// MaxPortGuardBytes caps a plan or apply body, which is a list of ports.
	MaxPortGuardBytes = 64 << 10
)

// PortGuardSpec is all the ports that are to be closed, so an empty list opens every one.
type PortGuardSpec struct {
	Ports []portguard.Port `json:"ports"`
}

// PortGuardPending is a change of the closed ports that waits to be confirmed.
type PortGuardPending struct {
	DeadlineMs int64 `json:"deadlineMs"`
	// RemainingMs is what is left of the lease by the node's clock when the status is made.
	RemainingMs int64            `json:"remainingMs"`
	Previous    []portguard.Port `json:"previous"`
}

// PortGuardStatus is what the agent says of the ports closed in the firewall of its host.
type PortGuardStatus struct {
	// Available is false where nft is missing or may not read the rules.
	Available bool              `json:"available"`
	Closed    []portguard.Port  `json:"closed"`
	Pending   *PortGuardPending `json:"pending"`
	// Protected is the ports that can never be closed; SSHAnswering is those of the probed ones where sshd answers.
	Protected    []portguard.Port `json:"protected"`
	SSHAnswering []portguard.Port `json:"sshAnswering"`
	// AgentPort is the TCP port the agent waits for the panel on, 0 for one that dials the panel.
	AgentPort    int `json:"agentPort"`
	LeaseSeconds int `json:"leaseSeconds"`
	// RulesMissing is true when ports are saved as closed but the agent's table is not in the kernel, so they are open.
	RulesMissing bool          `json:"rulesMissing"`
	Firewall     hostfw.Status `json:"firewall"`
}

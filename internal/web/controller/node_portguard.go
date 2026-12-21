package controller

import (
	"context"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"github.com/mhsanaei/3x-ui/v3/internal/agentproto"
	"github.com/mhsanaei/3x-ui/v3/internal/web/service"
)

// portGuardNode reads the id of an agent node whose closed ports are asked about, and answers itself when it cannot.
func portGuardNode(c *gin.Context) (int, bool) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		jsonMsg(c, I18nWeb(c, "get"), err)
		return 0, false
	}
	return id, true
}

// replyNodePortGuard answers with the status that call leaves of the node, or with why it failed.
func (a *NodeController) replyNodePortGuard(c *gin.Context, title string, call func(context.Context, int) (service.PortGuardStatus, error)) {
	id, ok := portGuardNode(c)
	if !ok {
		return
	}
	st, err := call(c.Request.Context(), id)
	if err != nil {
		jsonMsg(c, I18nWeb(c, title), err)
		return
	}
	jsonObj(c, st, nil)
}

// wantedNodePorts reads the list of a plan or an apply, and answers itself when it cannot.
func wantedNodePorts(c *gin.Context) (portGuardBody, bool) {
	var b portGuardBody
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, agentproto.MaxPortGuardBytes)
	if err := c.ShouldBindJSON(&b); err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return portGuardBody{}, false
	}
	return b, true
}

func (a *NodeController) portGuardStatus(c *gin.Context) {
	a.replyNodePortGuard(c, "get", a.nodeService.PortGuardStatus)
}

func (a *NodeController) portGuardPlan(c *gin.Context) {
	id, ok := portGuardNode(c)
	if !ok {
		return
	}
	b, ok := wantedNodePorts(c)
	if !ok {
		return
	}
	plan, err := a.nodeService.PortGuardPlan(c.Request.Context(), id, b.Ports)
	if err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}
	jsonObj(c, plan, nil)
}

func (a *NodeController) portGuardApply(c *gin.Context) {
	b, ok := wantedNodePorts(c)
	if !ok {
		return
	}
	a.replyNodePortGuard(c, "somethingWentWrong", func(ctx context.Context, id int) (service.PortGuardStatus, error) {
		return a.nodeService.PortGuardApply(ctx, id, b.Ports)
	})
}

func (a *NodeController) portGuardConfirm(c *gin.Context) {
	a.replyNodePortGuard(c, "somethingWentWrong", a.nodeService.PortGuardConfirm)
}

func (a *NodeController) portGuardRollback(c *gin.Context) {
	a.replyNodePortGuard(c, "somethingWentWrong", a.nodeService.PortGuardRollback)
}

package api

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/BAN1ce/skyTree/api/base"
	"github.com/gin-gonic/gin"
)

type RuntimeProvider interface {
	GetClientSubscriptions(ctx context.Context, clientID string) (*RuntimeSubscriptionList, error)
}

type RuntimeSubscriptionList struct {
	Total int                          `json:"total"`
	Items []ConsoleSubscriptionSummary `json:"items"`
}

func registerRuntimeRoutes(v1 *gin.RouterGroup, comp *Component) {
	if comp == nil || comp.Runtime == nil {
		return
	}
	h := &runtimeHandler{provider: comp.Runtime}
	runtimeAPI := v1.Group("/runtime")
	runtimeAPI.GET("/clients/:client_id/subscriptions", h.getClientSubscriptions)
}

type runtimeHandler struct {
	provider RuntimeProvider
}

func (h *runtimeHandler) getClientSubscriptions(c *gin.Context) {
	clientID := strings.TrimSpace(c.Param("client_id"))
	if clientID == "" {
		writeBadRequest(c, errors.New("client_id is required"))
		return
	}
	list, err := h.provider.GetClientSubscriptions(c.Request.Context(), clientID)
	if err != nil {
		writeErr(c, http.StatusInternalServerError, err)
		return
	}
	if list == nil {
		list = &RuntimeSubscriptionList{Items: []ConsoleSubscriptionSummary{}}
	}
	if list.Items == nil {
		list.Items = []ConsoleSubscriptionSummary{}
	}
	list.Total = len(list.Items)
	c.JSON(http.StatusOK, base.WithData(list))
}

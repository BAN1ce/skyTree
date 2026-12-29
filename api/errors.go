package api

import (
	"errors"
	"net/http"

	"github.com/BAN1ce/skyTree/api/base"
	"github.com/gin-gonic/gin"
)

func writeBadRequest(c *gin.Context, err error) {
	writeErr(c, http.StatusBadRequest, err)
}

func writeNotFound(c *gin.Context, msg string) {
	c.JSON(http.StatusNotFound, &base.Response{
		Code:    CodeNotFound,
		Msg:     msg,
		Success: false,
	})
}

func writeErr(c *gin.Context, status int, err error) {
	if err == nil {
		err = errors.New("unknown error")
	}
	c.JSON(status, base.WithError(err))
}

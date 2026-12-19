package api

import (
	"github.com/alireza0/s-ui/service"
	"github.com/gin-gonic/gin"
	"net/http"
)

func subscriptionPolicy(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	var s service.SettingService
	if c.Request.Method == http.MethodPost {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4096)
		var p service.SubscriptionPolicy
		if err := c.ShouldBindJSON(&p); err != nil {
			jsonMsg(c, "", err)
			return
		}
		if err := s.SaveSubscriptionPolicy(p); err != nil {
			jsonMsg(c, "", err)
			return
		}
		jsonObj(c, p, nil)
		return
	}
	jsonObj(c, s.SubscriptionPolicy(), nil)
}

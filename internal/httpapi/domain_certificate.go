package httpapi

import (
	"net/http"

	"github.com/gin-gonic/gin"

	dnsmanager "edo/internal/dns"
)

func (h applicationDomainHandler) certificates(c *gin.Context) {
	user, _ := currentUser(c)
	view, err := h.dns.Certificates(c.Request.Context(), c.Param("id"), user)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, view)
}

func (h applicationDomainHandler) saveCertificate(c *gin.Context) {
	var in dnsmanager.CertificateInput
	if !h.bind(c, &in) {
		return
	}
	// 权限由 HTTP 动作决定，不能通过请求体切换新建和编辑。
	if (c.Request.Method == http.MethodPost) != (in.ID == "") {
		h.fail(c, dnsmanager.ErrVersion)
		return
	}
	user, _ := currentUser(c)
	id, err := h.dns.SaveCertificate(c.Request.Context(), c.Param("id"), user, in)
	if err != nil {
		h.fail(c, err)
		return
	}
	setAuditResourceID(c, id)
	c.Status(http.StatusNoContent)
}

func (h applicationDomainHandler) changeCertificate(c *gin.Context) {
	var in struct {
		Version uint64 `json:"version" binding:"required"`
	}
	if !h.bind(c, &in) {
		return
	}
	id := c.Param("certificate_id")
	if err := h.dns.ChangeCertificate(c.Request.Context(), c.Param("id"), id, in.Version, c.Request.Method == http.MethodDelete); err != nil {
		h.fail(c, err)
		return
	}
	setAuditResourceID(c, id)
	c.Status(http.StatusNoContent)
}

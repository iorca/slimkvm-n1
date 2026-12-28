package api

import (
	_ "embed"
	"net/http"

	"github.com/gin-gonic/gin"
)

//go:embed openapi.json
var OpenAPIJSON []byte

//go:embed docs.html
var DocsHTML []byte

// MountDocs 注册 OpenAPI 与 Swagger UI（无需鉴权）。
func MountDocs(r gin.IRouter) {
	r.GET("/api/openapi.json", func(c *gin.Context) {
		c.Data(http.StatusOK, "application/json; charset=utf-8", OpenAPIJSON)
	})
	r.GET("/api/docs", func(c *gin.Context) {
		c.Data(http.StatusOK, "text/html; charset=utf-8", DocsHTML)
	})
}

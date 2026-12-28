// Package api 提供统一的 REST 响应格式与错误码常量。
//
// 所有响应统一为 {code, message, data}：
//   - code = 0 表示成功；非 0 表示业务错误，HTTP 状态码同步使用 4xx/5xx
//   - data 为业务返回数据，失败时通常为 null
//   - message 在失败时给出可读说明
package api

import "github.com/gin-gonic/gin"

// Response 是所有 REST 接口的标准信封。
type Response struct {
	Code    int    `json:"code"`
	Message string `json:"message,omitempty"`
	Data    any    `json:"data"`
}

// 业务错误码（与 HTTP 状态码无关，前端按 code 判定）
const (
	CodeOK            = 0
	CodeBadRequest    = 4000
	CodeUnauthorized  = 4001
	CodeForbidden     = 4003
	CodeNotFound      = 4004
	CodeConflict      = 4009
	CodeUnavailable   = 4503
	CodeInternalError = 5000
)

// OK 返回 200 + 成功信封。data 可为 nil。
func OK(c *gin.Context, data any) {
	c.JSON(200, Response{Code: CodeOK, Data: data})
}

// Created 返回 201 + 成功信封。
func Created(c *gin.Context, data any) {
	c.JSON(201, Response{Code: CodeOK, Data: data})
}

// Err 返回错误信封。httpStatus 可显式覆盖 HTTP 状态码（默认按 code 推断）。
func Err(c *gin.Context, code int, message string, httpStatusOpt ...int) {
	status := httpStatusForCode(code)
	if len(httpStatusOpt) > 0 && httpStatusOpt[0] > 0 {
		status = httpStatusOpt[0]
	}
	c.AbortWithStatusJSON(status, Response{Code: code, Message: message, Data: nil})
}

func httpStatusForCode(code int) int {
	switch code {
	case CodeOK:
		return 200
	case CodeBadRequest:
		return 400
	case CodeUnauthorized:
		return 401
	case CodeForbidden:
		return 403
	case CodeNotFound:
		return 404
	case CodeConflict:
		return 409
	case CodeUnavailable:
		return 503
	default:
		return 500
	}
}

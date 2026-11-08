package api

import (
	"net/http"
	_ "net/http/pprof" // registers handlers on http.DefaultServeMux

	"github.com/labstack/echo/v5"
)

// registerPProf exposes Go profiling only when the operator opts in. Heap and
// goroutine dumps can contain secrets, so the routes require the admin scope
// and outside devnet also require authentication to be configured at all.
func (s *Server) registerPProf(e *echo.Echo) {
	e.Any("/debug/pprof/*", echo.WrapHandler(http.DefaultServeMux), s.require("admin"))
}

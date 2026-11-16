package api

import (
	_ "embed"
	"net/http"

	"github.com/labstack/echo/v5"
)

//go:embed workspace/workspace.html
var workspaceHTML []byte

//go:embed workspace/channel.js
var workspaceChannelJS []byte

// workspacePage serves the team workspace next to the explorer and wallet.
// It is one HTML document plus same-origin modules; every call it makes is an
// ordinary JSON endpoint, so the page can do exactly what the connected API
// key may do and nothing more.
func (s *Server) workspacePage(c *echo.Context) error {
	c.Response().Header().Set("Cache-Control", "no-store")
	return c.Blob(http.StatusOK, "text/html; charset=utf-8", workspaceHTML)
}

func (s *Server) workspaceChannelScript(c *echo.Context) error {
	c.Response().Header().Set("Cache-Control", "public, max-age=300")
	return c.Blob(http.StatusOK, "text/javascript; charset=utf-8", workspaceChannelJS)
}

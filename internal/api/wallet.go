package api

import (
	_ "embed"
	"net/http"
	"strings"

	"github.com/labstack/echo/v5"

	"github.com/anorebel/coin/internal/protocol"
)

//go:embed wallet/wallet.html
var walletHTML []byte

//go:embed wallet/wallet.js
var walletJS []byte

// walletPage serves a self-custody wallet next to the explorer. Keys are
// generated, stored, and used only in the browser; the page talks to the same
// public JSON endpoints as any other client, and the only write it makes is a
// signed transaction.
func (s *Server) walletPage(c *echo.Context) error {
	c.Response().Header().Set("Cache-Control", "no-store")
	return c.Blob(http.StatusOK, "text/html; charset=utf-8", walletHTML)
}

func (s *Server) walletScript(c *echo.Context) error {
	// Short cache for the same reason as the explorer sheet: a release must
	// not pair new HTML with old JavaScript.
	c.Response().Header().Set("Cache-Control", "public, max-age=300")
	return c.Blob(http.StatusOK, "text/javascript; charset=utf-8", walletJS)
}

// walletWordlist serves the same BIP-39 list the node derives keys from, so
// the browser can generate and validate a recovery phrase without a second
// copy drifting.
func (s *Server) walletWordlist(c *echo.Context) error {
	c.Response().Header().Set("Cache-Control", "public, max-age=86400")
	return c.Blob(http.StatusOK, "text/plain; charset=utf-8",
		[]byte(strings.Join(protocol.EnglishWordlist(), "\n")+"\n"))
}

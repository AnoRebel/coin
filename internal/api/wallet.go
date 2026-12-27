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

// The shielded module and its two dependencies are served separately and
// fetched only when a wallet opens the private pool, so a visitor who never
// does never downloads the curve arithmetic.
//
//go:embed wallet/bls.js
var walletBLS []byte

//go:embed wallet/memo.js
var walletMemo []byte

//go:embed wallet/mlkem.js
var walletMLKEM []byte

//go:embed wallet/shielded.js
var walletShielded []byte

// walletPage serves a self-custody wallet next to the explorer. Keys are
// generated, stored, and used only in the browser; the page talks to the same
// public JSON endpoints as any other client, and the only write it makes is a
// signed transaction.
func (s *Server) walletPage(c *echo.Context) error {
	return s.page(c, walletHTML)
}

func (s *Server) walletScript(c *echo.Context) error {
	// Short cache for the same reason as the explorer sheet: a release must
	// not pair new HTML with old JavaScript.
	c.Response().Header().Set("Cache-Control", "public, max-age=300")
	return c.Blob(http.StatusOK, "text/javascript; charset=utf-8", walletJS)
}

// walletModule serves the lazily imported shielded modules. A module and the
// module it imports must come from one release, so they revalidate.
func (s *Server) walletModule(script []byte) echo.HandlerFunc {
	return func(c *echo.Context) error {
		c.Response().Header().Set("Cache-Control", "no-cache")
		return c.Blob(http.StatusOK, "text/javascript; charset=utf-8", script)
	}
}

// walletWordlist serves the same BIP-39 list the node derives keys from, so
// the browser can generate and validate a recovery phrase without a second
// copy drifting.
func (s *Server) walletWordlist(c *echo.Context) error {
	c.Response().Header().Set("Cache-Control", "public, max-age=86400")
	return c.Blob(http.StatusOK, "text/plain; charset=utf-8",
		[]byte(strings.Join(protocol.EnglishWordlist(), "\n")+"\n"))
}

// JumpBoard keeps intranet forwarding rules for a list of services on the
// internal network, and serves them itself, in this process.
package main

import (
	"embed"
	"log"

	"github.com/lianxin255/jumpboard/internal/app"
)

// builtin holds the templates shipped with the app.
//
//go:embed internal/services/builtin/*.yml
var builtin embed.FS

// appIcon is the app's mark, for the tray on platforms without template
// icons.
//
//go:embed resources/icon.png
var appIcon []byte

func main() {
	if err := app.Run(app.Options{Builtin: builtin, Icon: appIcon}); err != nil {
		log.Fatal(err)
	}
}

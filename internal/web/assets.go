package web

import (
	_ "embed"
	"time"
)

// assetPath serves the dashboard's script (ui-spec §1.7: the pages work without it;
// it adds live updates and dialogs).
const assetPath = "/assets/atelier.js"

//go:embed assets/atelier.js
var atelierJS string

// assetTime is the script's Last-Modified: when this process started, so browsers
// revalidate it (Cache-Control: no-cache) and fetch it again after an upgrade.
var assetTime = time.Now()

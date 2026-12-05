// Package windowssetup carries the recovery scripts in the old updater itself.
// Recovery must not depend on a partly overwritten installation or the network.
package windowssetup

import "embed"

//go:embed common.ps1 transaction.ps1 update-functions.ps1 update-bridge.ps1
var RecoveryScripts embed.FS

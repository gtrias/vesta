// Package deploy embeds the service definitions of this directory, so `vesta service install` writes the very files
// the repository holds: the systemd user unit and the launchd plist template.
package deploy

import _ "embed"

// Unit is vesta.service, the systemd user unit of `vesta serve`.
//
//go:embed vesta.service
var Unit string

// PlistTemplate is app.getvesta.vesta.plist.in, the LaunchAgent of `vesta serve`; @HOME@ stands for the home directory.
//
//go:embed app.getvesta.vesta.plist.in
var PlistTemplate string

// Package launchd holds the launchd job definitions that setup installs.
package launchd

import _ "embed" // for go:embed

// BackupPlist is the template for the hourly backup job. setup replaces @LAUNCHER@, @HOME@ and @LOG@.
//
//go:embed com.swade1987.whatsapp-mcp.backup.plist.in
var BackupPlist string

// ServerPlist is the template for the job that keeps the HTTP server running. setup replaces
// @LAUNCHER@, @HOME@ and @LOG@.
//
//go:embed com.swade1987.whatsapp-mcp.server.plist.in
var ServerPlist string

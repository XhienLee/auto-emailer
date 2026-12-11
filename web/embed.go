// Package web holds the user interface files that are compiled into the program.
package web

import "embed"

//go:embed index.html app.js style.css fonts.css icon.svg tray.ico tray.png fonts/*.ttf
var FS embed.FS

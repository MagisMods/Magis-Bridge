package main

import (
	_ "embed"
	"encoding/base64"
	"strings"
)

//go:embed style.css
var style string

//go:embed Magis_M_Gold.webp
var logo []byte

func init() {
	replace := strings.NewReplacer("__CSS__", style, "__VERSION__", buildVersion, "__LOGO__", base64.StdEncoding.EncodeToString(logo))
	ui = replace.Replace(ui)
	ui = strings.ReplaceAll(ui, "Magis Bridge v1.1.0-preview · Created by MagisMods", "Magis Bridge "+buildVersion+" · Created by MagisMods")
	receive = replace.Replace(receive)
}

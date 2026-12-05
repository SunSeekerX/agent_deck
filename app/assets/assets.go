package assets

import "embed"

//go:embed icon.png
var AppIconPNG []byte

//go:embed tray_icon.png
var TrayIconPNG []byte

//go:embed icon-dev.png
var DevAppIconPNG []byte

//go:embed tray_icon_dev.png
var DevTrayIconPNG []byte

//go:embed brands/*
var BrandsFS embed.FS

//go:embed relays/*
var RelaysFS embed.FS

//go:embed os/*
var OSFS embed.FS

//go:embed fileicons/material/*.svg fileicons/catppuccin_latte/*.svg fileicons/catppuccin_mocha/*.svg
var FileIconsFS embed.FS

//go:embed fonts/Nunito-Variable.ttf
var FontNunitoTTF []byte

//go:embed fonts/Rubik-Variable.ttf
var FontRubikTTF []byte

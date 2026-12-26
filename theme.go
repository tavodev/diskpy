package main

import (
	_ "embed"
	"image/color"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/theme"
)

var (
	//go:embed fonts/Inter-Regular.ttf
	interRegular []byte
	//go:embed fonts/Inter-SemiBold.ttf
	interSemiBold []byte

	regularFont  = fyne.NewStaticResource("Inter-Regular.ttf", interRegular)
	semiBoldFont = fyne.NewStaticResource("Inter-SemiBold.ttf", interSemiBold)
)

// Colors that only this app's widgets use, for segmented.
const (
	colorTrack fyne.ThemeColorName = "track"
	colorThumb fyne.ThemeColorName = "thumb"
)

const cardRadius = 14

// appTheme is mostly grey, so that color stands for data. Its panels have
// ColorNameOverlayBackground, on top of ColorNameBackground.
type appTheme struct{}

func rgb(rgb uint32) color.NRGBA { return rgba(rgb, 0xff) }

func rgba(rgb uint32, a uint8) color.NRGBA {
	return color.NRGBA{uint8(rgb >> 16), uint8(rgb >> 8), uint8(rgb), a}
}

// themeColors has the dark and the light variant of every color.
var themeColors = map[fyne.ThemeColorName][2]color.NRGBA{
	theme.ColorNameBackground:          {rgb(0x0f1013), rgb(0xeceef2)},
	theme.ColorNameOverlayBackground:   {rgb(0x17191e), rgb(0xffffff)},
	theme.ColorNameMenuBackground:      {rgb(0x1f2229), rgb(0xffffff)},
	theme.ColorNameHeaderBackground:    {rgb(0x1f2229), rgb(0xf4f6f9)},
	theme.ColorNameInputBackground:     {rgb(0x1b1e24), rgb(0xf6f7f9)},
	theme.ColorNameInputBorder:         {rgb(0x596273), rgb(0xa7afbd)},
	theme.ColorNameButton:              {rgb(0x262a32), rgb(0xdfe3ea)},
	theme.ColorNameDisabledButton:      {rgb(0x1d2026), rgb(0xe9ecf1)},
	theme.ColorNameForeground:          {rgb(0xf2f4f7), rgb(0x15181e)},
	theme.ColorNamePlaceHolder:         {rgb(0xa6aebb), rgb(0x59616f)},
	theme.ColorNameDisabled:            {rgb(0x8a93a1), rgb(0x626a77)},
	theme.ColorNamePrimary:             {rgb(0xf2f4f7), rgb(0x15181e)},
	theme.ColorNameForegroundOnPrimary: {rgb(0x111317), rgb(0xffffff)},
	theme.ColorNameFocus:               {rgba(0x8fa2ff, 0x55), rgba(0x4b5fd6, 0x40)},
	theme.ColorNameSelection:           {rgba(0x8fa2ff, 0x38), rgba(0x4b5fd6, 0x2a)},
	theme.ColorNameHover:               {rgba(0xffffff, 0x10), rgba(0x15181e, 0x0c)},
	theme.ColorNamePressed:             {rgba(0xffffff, 0x28), rgba(0x15181e, 0x20)},
	theme.ColorNameSeparator:           {rgb(0x2a2e37), rgb(0xdde1e8)},
	theme.ColorNameScrollBar:           {rgba(0xffffff, 0x40), rgba(0x15181e, 0x40)},
	theme.ColorNameShadow:              {rgba(0x000000, 0x70), rgba(0x15181e, 0x30)},
	theme.ColorNameWarning:             {rgb(0xffb27a), rgb(0xa8460b)}, // grew
	theme.ColorNameSuccess:             {rgb(0x7cc7ff), rgb(0x0b5f9e)}, // shrank
	theme.ColorNameForegroundOnError:   {rgb(0xffffff), rgb(0xffffff)},
	colorTrack:                         {rgb(0x0f1013), rgb(0xe6e9ee)},
	colorThumb:                         {rgb(0x2b2f38), rgb(0xffffff)},
}

func (appTheme) Color(name fyne.ThemeColorName, variant fyne.ThemeVariant) color.Color {
	c, ok := themeColors[name]
	if !ok {
		return theme.DefaultTheme().Color(name, variant)
	}
	if variant == theme.VariantLight {
		return c[1]
	}
	return c[0]
}

func (appTheme) Font(style fyne.TextStyle) fyne.Resource {
	switch {
	case style.Monospace || style.Symbol || style.Italic:
		return theme.DefaultTheme().Font(style)
	case style.Bold:
		return semiBoldFont
	default:
		return regularFont
	}
}

func (appTheme) Icon(name fyne.ThemeIconName) fyne.Resource { return theme.DefaultTheme().Icon(name) }

func (appTheme) Size(name fyne.ThemeSizeName) float32 {
	switch name {
	case theme.SizeNameText:
		return 13
	case theme.SizeNameHeadingText:
		return 30
	case theme.SizeNameInlineIcon:
		return 18
	case theme.SizeNameButtonRadius, theme.SizeNameInputRadius, theme.SizeNameSelectionRadius:
		return 9
	case theme.SizeNameMenuRadius:
		return 8
	case theme.SizeNamePopupRadius, theme.SizeNameDialogRadius, theme.SizeNameCardRadius:
		return cardRadius
	case theme.SizeNameScrollBar:
		return 10
	case theme.SizeNameScrollBarRadius:
		return 5
	case theme.SizeNameModalBlurRadius:
		return 6
	}
	return theme.DefaultTheme().Size(name)
}

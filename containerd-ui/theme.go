package main

import (
	"image/color"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/theme"
)

// Цветовая палитра — современный тёмный дизайн

var (
	bgPrimary     = color.NRGBA{0x0f, 0x11, 0x1a, 0xff}
	bgSecondary   = color.NRGBA{0x16, 0x1b, 0x28, 0xff}
	bgTertiary    = color.NRGBA{0x1e, 0x25, 0x38, 0xff}
	bgHover       = color.NRGBA{0x25, 0x2d, 0x42, 0xff}
	bgActive      = color.NRGBA{0x2a, 0x35, 0x50, 0xff}

	accentPrimary = color.NRGBA{0x86, 0x7f, 0xea, 0xff}
	accentSuccess = color.NRGBA{0x4d, 0xcc, 0xb0, 0xff}
	accentWarning = color.NRGBA{0xf0, 0xd3, 0x66, 0xff}
	accentDanger  = color.NRGBA{0xf2, 0x8b, 0x8b, 0xff}

	textPrimary   = color.NRGBA{0xe8, 0xec, 0xf1, 0xff}
	textSecondary = color.NRGBA{0x8b, 0x95, 0xa5, 0xff}
	textMuted     = color.NRGBA{0x5a, 0x65, 0x78, 0xff}

	borderColor  = color.NRGBA{0x2a, 0x30, 0x40, 0xff}
	borderAccent = color.NRGBA{0x6c, 0x5c, 0xe7, 0xff}
)

// Кастомная тёмная тема

type darkTheme struct{}

func (d *darkTheme) Color(name fyne.ThemeColorName, v fyne.ThemeVariant) color.Color {
	switch name {
	case theme.ColorNameBackground:
		return bgPrimary
	case theme.ColorNameForeground:
		return textPrimary
	case theme.ColorNamePrimary:
		return accentPrimary
	case theme.ColorNameButton:
		return bgTertiary
	case theme.ColorNameHeaderBackground:
		return bgSecondary
	case theme.ColorNameInputBackground:
		return bgSecondary
	case theme.ColorNameHover:
		return bgHover
	case theme.ColorNamePressed:
		return bgActive
	case theme.ColorNameSelection:
		return accentPrimary
	case theme.ColorNameSeparator, theme.ColorNameShadow:
		return borderColor
	case theme.ColorNameDisabled:
		return textMuted
	case theme.ColorNameScrollBar:
		return borderColor
	default:
		return theme.DefaultTheme().Color(name, v)
	}
}

func (d *darkTheme) Icon(name fyne.ThemeIconName) fyne.Resource {
	return theme.DefaultTheme().Icon(name)
}

func (d *darkTheme) Font(style fyne.TextStyle) fyne.Resource {
	return theme.DefaultTheme().Font(style)
}

func (d *darkTheme) Size(name fyne.ThemeSizeName) float32 {
	switch name {
	case theme.SizeNamePadding:
		return 12
	case theme.SizeNameInnerPadding:
		return 8
	default:
		return theme.DefaultTheme().Size(name)
	}
}

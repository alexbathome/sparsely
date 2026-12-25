package sparsely

import (
	"charm.land/fang/v2"
	"charm.land/lipgloss/v2"
)

var (
	NoTheme = fang.WithColorSchemeFunc(func(lipgloss.LightDarkFunc) fang.ColorScheme {
		return fang.ColorScheme{}
	})
)

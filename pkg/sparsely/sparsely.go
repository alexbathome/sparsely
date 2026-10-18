package sparsely

import (
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/fang"
)

var (
	NoTheme = fang.WithColorSchemeFunc(func(lipgloss.LightDarkFunc) fang.ColorScheme {
		return fang.ColorScheme{}
	})
)

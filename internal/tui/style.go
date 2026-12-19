package tui

import "github.com/charmbracelet/lipgloss"

var (
	accent = lipgloss.Color("#D97757")
	dim    = lipgloss.NewStyle().Foreground(lipgloss.Color("244"))
	// accountStyle marks the account name next to a provider in limits.
	accountStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("252"))
	bold         = lipgloss.NewStyle().Bold(true)
	title        = lipgloss.NewStyle().Bold(true).Foreground(accent)
	okStyle      = lipgloss.NewStyle().Foreground(lipgloss.Color("#4CAF7A"))
	warnStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("#E0A030"))
	badStyle     = lipgloss.NewStyle().Foreground(lipgloss.Color("#E05555"))
	tabOn        = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#1A1A1A")).Background(accent).Padding(0, 1)
	tabOff       = lipgloss.NewStyle().Foreground(lipgloss.Color("250")).Padding(0, 1)
	section      = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("252"))
	card         = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(lipgloss.Color("240")).Padding(0, 1)
	bigNum       = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("255"))

	providerColors = map[string]lipgloss.Color{
		"claude-code": lipgloss.Color("#D97757"),
		"codex":       lipgloss.Color("#10A37F"),
		"opencode":    lipgloss.Color("#4F8EF7"),
		"pi":          lipgloss.Color("#B07CF0"),
		"omp":         lipgloss.Color("#3CC6C6"),
		"copilot":     lipgloss.Color("#E86A9A"),
		"hermes":      lipgloss.Color("#E8C547"),
		"kilocode":    lipgloss.Color("#F2A33C"),
		"cline":       lipgloss.Color("#5BC0EB"),
		"qwen":        lipgloss.Color("#9B8CFF"),
		"deepseek":    lipgloss.Color("#5A7DFF"),
	}
)

func providerStyle(p string) lipgloss.Style {
	c, ok := providerColors[p]
	if !ok {
		c = lipgloss.Color("245")
	}
	return lipgloss.NewStyle().Foreground(c)
}

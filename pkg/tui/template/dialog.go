package template

import (
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// DialogType represents the type of dialog
type DialogType int

const (
	DialogTypeConfirmation DialogType = iota
	DialogTypeInput
)

// DialogConfig contains configuration for a dialog
type DialogConfig struct {
	Type         DialogType
	Title        string
	Content      string
	InputPrompt  string
	DefaultValue string
	Width        int
}

// DialogResult represents the result of a dialog interaction
type DialogResult struct {
	Confirmed bool
	Value     string
	Cancelled bool
}

// DialogModel represents a reusable dialog component
type DialogModel struct {
	config    DialogConfig
	textinput textinput.Model
	result    *DialogResult
	isActive  bool
	// cursorIndex tracks which confirmation option is focused (0=yes, 1=no)
	cursorIndex int
}

// Dialog color resolver — called at render time so the dialog tracks the
// currently applied theme. Defaults to a sensible built-in palette until
// tui wires it to TC(theme key).
var dialogColor func(key string) string

// SetDialogColorResolver lets the tui package route dialog colors through
// TC(theme key) so the dialog follows the applied theme. Must be called
// before rendering; the resolver is invoked at View() time.
func SetDialogColorResolver(fn func(key string) string) {
	dialogColor = fn
}

func dColor(key, fallback string) string {
	if dialogColor != nil {
		if c := dialogColor(key); c != "" {
			return c
		}
	}
	return fallback
}

// Dialog color builders — invoked at render time so the dialog tracks the
// currently applied theme (TC is called at call time, not var init time).
func dialogPanelStyle() lipgloss.Style {
	return lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(lipgloss.Color(dColor("primary", "#8daea5"))).
		Padding(1, 2)
}

func dialogTitleStyle() lipgloss.Style {
	return lipgloss.NewStyle().
		Bold(true).
		Foreground(lipgloss.Color(dColor("primary", "#8daea5"))).
		MarginBottom(1)
}

func dialogBodyStyle() lipgloss.Style {
	return lipgloss.NewStyle().
		Foreground(lipgloss.Color(dColor("text", "#F8F8F2"))).
		MarginBottom(1)
}

func dialogHintStyle() lipgloss.Style {
	return lipgloss.NewStyle().
		Foreground(lipgloss.Color(dColor("dim", "#6272A4"))).
		MarginTop(1)
}

// Focused option follows the app-wide selection convention used by
// StatusBadge/sidebar: bold text on a semantic background, so the exit dialog
// highlight matches the rest of the TUI under the active theme.
func dialogOptionActiveStyle() lipgloss.Style {
	return lipgloss.NewStyle().
		Padding(0, 1).
		Bold(true).
		Foreground(lipgloss.Color(dColor("text", "#F8F8F2"))).
		Background(lipgloss.Color(dColor("primary", "#8daea5")))
}

func dialogOptionInactiveStyle() lipgloss.Style {
	return lipgloss.NewStyle().
		Padding(0, 1).
		Foreground(lipgloss.Color(dColor("dim", "#6272A4")))
}

// NewDialog creates a new dialog with the given configuration
func NewDialog(config DialogConfig) *DialogModel {
	if config.Width == 0 {
		config.Width = 42
	}

	model := &DialogModel{
		config:      config,
		isActive:    false, // Dialogs should not be active by default
		cursorIndex: 0,
	}

	if config.Type == DialogTypeInput {
		ti := textinput.New()
		ti.Placeholder = config.InputPrompt
		if config.InputPrompt == "" {
			ti.Placeholder = "Enter value..."
		}
		ti.Cursor.Style = lipgloss.NewStyle().Foreground(lipgloss.Color(dColor("primary", "#8daea5")))
		ti.CharLimit = 100
		ti.Width = max(0, config.Width-4) // Account for padding
		ti.SetValue(config.DefaultValue)
		ti.Focus()
		model.textinput = ti
	}

	return model
}

// Show shows the dialog
func (d *DialogModel) Show() {
	d.isActive = true
	d.result = nil
	d.cursorIndex = 0
}

// Hide hides the dialog
func (d *DialogModel) Hide() {
	d.isActive = false
}

// IsActive returns whether the dialog is currently active
func (d *DialogModel) IsActive() bool {
	return d.isActive
}

// GetResult returns the dialog result if completed, nil otherwise
func (d *DialogModel) GetResult() *DialogResult {
	return d.result
}

// Update handles dialog updates
func (d *DialogModel) Update(msg tea.Msg) tea.Cmd {
	if !d.isActive {
		return nil
	}

	switch d.config.Type {
	case DialogTypeConfirmation:
		if keyMsg, ok := msg.(tea.KeyMsg); ok {
			switch keyMsg.String() {
			case "left", "h":
				d.cursorIndex = 0
			case "right", "l":
				d.cursorIndex = 1
			case "y", "Y":
				d.cursorIndex = 0
				d.result = &DialogResult{Confirmed: true}
				d.isActive = false
				return nil
			case "n", "N", "esc":
				d.cursorIndex = 1
				d.result = &DialogResult{Confirmed: false, Cancelled: true}
				d.isActive = false
				return nil
			case "enter":
				if d.cursorIndex == 0 {
					d.result = &DialogResult{Confirmed: true}
				} else {
					d.result = &DialogResult{Confirmed: false, Cancelled: true}
				}
				d.isActive = false
				return nil
			}
		}
	case DialogTypeInput:
		if keyMsg, ok := msg.(tea.KeyMsg); ok {
			switch keyMsg.String() {
			case "enter":
				d.result = &DialogResult{
					Confirmed: true,
					Value:     d.textinput.Value(),
				}
				d.isActive = false
				return nil
			case "esc":
				d.result = &DialogResult{Cancelled: true}
				d.isActive = false
				return nil
			default:
				var cmd tea.Cmd
				d.textinput, cmd = d.textinput.Update(msg)
				return cmd
			}
		}
	}

	return nil
}

// View renders the dialog
func (d *DialogModel) View(width, height int) string {
	if !d.isActive {
		return ""
	}
	if width < 0 {
		width = 0
	}
	if height < 0 {
		height = 0
	}

	var content strings.Builder

	if d.config.Title != "" {
		content.WriteString(dialogTitleStyle().Render(d.config.Title))
		content.WriteString("\n")
	}

	switch d.config.Type {
	case DialogTypeConfirmation:
		if d.config.Content != "" {
			content.WriteString(dialogBodyStyle().Render(d.config.Content))
		} else {
			content.WriteString(dialogBodyStyle().Render("Are you sure you want to exit?"))
		}

		yesStyle := dialogOptionInactiveStyle()
		noStyle := dialogOptionInactiveStyle()
		if d.cursorIndex == 0 {
			yesStyle = dialogOptionActiveStyle()
		} else {
			noStyle = dialogOptionActiveStyle()
		}

		options := lipgloss.JoinHorizontal(
			lipgloss.Center,
			yesStyle.Render("  Yes  "),
			noStyle.Render("  No  "),
		)
		content.WriteString("\n")
		content.WriteString(dialogHintStyle().Render("Use ← → to choose, Enter to confirm, Esc to cancel"))
		content.WriteString("\n\n")
		content.WriteString(options)

	case DialogTypeInput:
		inputField := d.textinput.View()
		content.WriteString(inputField)
		content.WriteString("\n\n")

		instructions := d.config.Content
		if instructions == "" {
			instructions = "Enter: confirm ● Esc: cancel"
		}
		content.WriteString(dialogHintStyle().Render(instructions))
	}

	body := content.String()
	maxContentWidth := d.config.Width

	// Wrap body lines to maxContentWidth so lipgloss draws a connected border.
	lines := wrapLines(body, maxContentWidth)
	body = strings.Join(lines, "\n")

	// Panel width includes the 2-cell horizontal padding (1 each side).
	panelWidth := maxContentWidth
	if panelWidth < 10 {
		panelWidth = 10
	}

	panel := dialogPanelStyle().Width(panelWidth).Render(body)

	panelLines := strings.Split(panel, "\n")
	dialogHeight := len(panelLines)
	startY := (height - dialogHeight) / 2
	if startY < 0 {
		startY = 0
	}

	startX := (width - panelWidth) / 2
	if startX < 0 {
		startX = 0
	}

	leading := strings.Repeat(" ", startX)

	// Build full-height output: vertical padding, then horizontally centered
	// panel lines. Never slice a panel line (box-drawing runes are multi-byte;
	// slicing corrupts them and disconnects the border). Only prepend centering
	// spaces; trailing fill is optional and omitted.
	out := make([]string, 0, height)
	for i := 0; i < height; i++ {
		idx := i - startY
		if idx >= 0 && idx < len(panelLines) {
			out = append(out, leading+panelLines[idx])
		} else {
			out = append(out, strings.Repeat(" ", width))
		}
	}
	return strings.Join(out, "\n")
}

// wrapLines splits text into lines no wider than maxWidth cells, respecting
// existing newlines.
func wrapLines(text string, maxWidth int) []string {
	if maxWidth <= 0 {
		maxWidth = 40
	}
	var out []string
	for _, paragraph := range strings.Split(text, "\n") {
		if paragraph == "" {
			out = append(out, "")
			continue
		}
		words := strings.Fields(paragraph)
		if len(words) == 0 {
			out = append(out, "")
			continue
		}
		line := words[0]
		for _, word := range words[1:] {
			if lipgloss.Width(line+" "+word) <= maxWidth {
				line += " " + word
			} else {
				out = append(out, line)
				line = word
			}
		}
		out = append(out, line)
	}
	return out
}

// Helper functions for common dialogs

// NewConfirmationDialog creates a confirmation dialog
func NewConfirmationDialog(title, message string) *DialogModel {
	return NewDialog(DialogConfig{
		Type:    DialogTypeConfirmation,
		Title:   title,
		Content: message,
	})
}

// NewInputDialog creates an input dialog
func NewInputDialog(title, prompt, defaultValue string) *DialogModel {
	return NewDialog(DialogConfig{
		Type:         DialogTypeInput,
		Title:        title,
		InputPrompt:  prompt,
		DefaultValue: defaultValue,
		Content:      "Enter: confirm ● Esc: cancel",
	})
}

// NewExitConfirmationDialog creates the beautified exit confirmation dialog
func NewExitConfirmationDialog() *DialogModel {
	return NewConfirmationDialog("Exit stackyrd", "Are you sure you want to exit?")
}

// NewFilterDialog creates a filter input dialog
func NewFilterDialog(defaultValue string) *DialogModel {
	return NewInputDialog("Filter Logs", "Filter logs...", defaultValue)
}

// NewQueryDialog creates a query input dialog
func NewQueryDialog(defaultValue string) *DialogModel {
	return NewInputDialog("Command Query", "Enter Command...", defaultValue)
}

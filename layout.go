package main

import (
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/mattn/go-runewidth"
)

// ── Palette: every colour adapts to light and dark terminals ──

var (
	colAccent = lipgloss.AdaptiveColor{Light: "#0969DA", Dark: "#58A6FF"}
	colText   = lipgloss.AdaptiveColor{Light: "#1F2328", Dark: "#E6EDF3"}
	colMuted  = lipgloss.AdaptiveColor{Light: "#6E7781", Dark: "#8B949E"}
	colBorder = lipgloss.AdaptiveColor{Light: "#D0D7DE", Dark: "#3D444D"}
	colSelBg  = lipgloss.AdaptiveColor{Light: "#DDF4FF", Dark: "#1C2D41"}
	colError  = lipgloss.AdaptiveColor{Light: "#CF222E", Dark: "#F85149"}
	colOK     = lipgloss.AdaptiveColor{Light: "#1A7F37", Dark: "#3FB950"}
	colFolder = lipgloss.AdaptiveColor{Light: "#8250DF", Dark: "#BC8CFF"}
	colBadge  = lipgloss.AdaptiveColor{Light: "#FFFFFF", Dark: "#0D1117"}
)

var (
	titleStyle  = lipgloss.NewStyle().Bold(true).Foreground(colBadge).Background(colAccent).Padding(0, 1)
	headerStyle = lipgloss.NewStyle().Bold(true).Foreground(colMuted)
	folderStyle = lipgloss.NewStyle().Bold(true).Foreground(colFolder)
	helpKey     = lipgloss.NewStyle().Bold(true).Foreground(colAccent)
	helpText    = lipgloss.NewStyle().Foreground(colMuted)
	infoStyle   = lipgloss.NewStyle().Foreground(colText)
	okStyle     = lipgloss.NewStyle().Foreground(colOK)
	errStyle    = lipgloss.NewStyle().Foreground(colError)
	boxStyle    = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(colAccent).Padding(1, 2)
	focusStyle  = lipgloss.NewStyle().Bold(true).Foreground(colAccent)
	mutedStyle  = lipgloss.NewStyle().Foreground(colMuted)
	labelStyle  = lipgloss.NewStyle().Foreground(colMuted).Width(11)
)

// Keys shown in the footer; "?" shows them all (helpGroups).
var footerKeys = [][2]string{
	{"enter", "details"}, {"s", "start"}, {"t", "stop"}, {"l", "clone"}, {"f", "move"},
	{"d", "delete"}, {"h", "SSH"}, {"?", "all keys"}, {"q", "quit"},
}

var helpGroups = []struct {
	title string
	keys  [][2]string
}{
	{"Power", [][2]string{{"s", "start (no window)"}, {"t", "stop"}, {"r", "reset"}, {"o", "open in Workstation"}}},
	{"Manage", [][2]string{{"l", "clone"}, {"f", "move to a folder"}, {"d", "delete"}, {"a", "add a VM"}}},
	{"Connect", [][2]string{{"i", "show the IP"}, {"h", "SSH in a new tab"}, {"k", "copy SSH key"}}},
	{"View", [][2]string{{"enter", "details / fold folder"}, {"← →", "fold / unfold"}, {"↑ ↓", "move"}, {"u", "refresh"}}},
	{"App", [][2]string{{"m", "minimise to the tray"}, {"q", "quit (tray too)"}, {"U", "update (when available)"}, {"?", "this help"}}},
}

const (
	noticeLines = 2 // footer lines kept for messages, so the layout does not jump
	previewMin  = 100
)

// ── Sizes ──

func (m model) totalWidth() int {
	if m.width <= 0 {
		return 120
	}
	return m.width
}

func (m model) showPreview() bool { return m.totalWidth() >= previewMin }

func (m model) previewWidth() int {
	if !m.showPreview() {
		return 0
	}
	return max(34, min(52, m.totalWidth()*38/100))
}

func (m model) listPanelWidth() int { return m.totalWidth() - m.previewWidth() }

// panelHeight: the screen minus the header and the footer (messages and keys).
func (m model) panelHeight() int {
	if m.height <= 0 {
		return 24
	}
	return max(6, m.height-1-noticeLines-1)
}

// listHeight is the number of rows that fit in the list panel (borders and column titles off).
func (m model) listHeight() int { return max(3, m.panelHeight()-3) }

// nameWidth fits the longest name (with its tree guides), from 30 up to what the panel allows.
func (m model) nameWidth() int {
	w := 30
	for _, r := range m.rows {
		w = max(w, runewidth.StringWidth(r.label())+2)
	}
	inner := m.listPanelWidth() - 2
	return max(12, min(w, 60, inner-2-2-stateWidth))
}

func fit(s string, w int) string {
	if w <= 0 {
		return ""
	}
	return runewidth.FillRight(runewidth.Truncate(s, w, "…"), w)
}

// padANSI pads or cuts a styled line to exactly w columns.
func padANSI(s string, w int) string {
	if lipgloss.Width(s) > w {
		s = ansi.Truncate(s, w, "…")
	}
	return s + strings.Repeat(" ", max(0, w-lipgloss.Width(s)))
}

// panel draws a rounded box of w×h with the title in the top border.
func panel(title string, body []string, w, h int, active bool) string {
	bc := colBorder
	if active {
		bc = colAccent
	}
	b := lipgloss.NewStyle().Foreground(bc)
	inner := w - 2
	if lipgloss.Width(title) > inner-4 {
		title = ansi.Truncate(title, inner-4, "…")
	}
	tw := lipgloss.Width(title)
	var out strings.Builder
	out.WriteString(b.Render("╭─") + " " + title + " " + b.Render(strings.Repeat("─", max(0, inner-3-tw))+"╮") + "\n")
	for i := 0; i < h-2; i++ {
		line := ""
		if i < len(body) {
			line = body[i]
		}
		out.WriteString(b.Render("│") + padANSI(line, inner) + b.Render("│") + "\n")
	}
	out.WriteString(b.Render("╰" + strings.Repeat("─", inner) + "╯"))
	return out.String()
}

// ── Main screen ──

func (m model) mainView() string {
	w := m.totalWidth()
	list := panel(m.listTitle(), m.listBody(), m.listPanelWidth(), m.panelHeight(), true)
	body := list
	if m.showPreview() {
		title, lines := m.previewBody()
		body = lipgloss.JoinHorizontal(lipgloss.Top, list, panel(title, lines, m.previewWidth(), m.panelHeight(), false))
	}
	return m.headerView(w) + "\n" + body + "\n" + m.noticesView(w) + m.footerView(w)
}

func (m model) headerView(w int) string {
	left := titleStyle.Render("▣ " + appTitle)
	on, susp, off := 0, 0, 0
	for _, v := range m.vms {
		switch v.State {
		case StateOn:
			on++
		case StateSuspended:
			susp++
		default:
			off++
		}
	}
	var parts []string
	if on > 0 {
		parts = append(parts, stateStyles[StateOn].Render(fmt.Sprintf("● %d running", on)))
	}
	if susp > 0 {
		parts = append(parts, stateStyles[StateSuspended].Render(fmt.Sprintf("◐ %d suspended", susp)))
	}
	if off > 0 {
		parts = append(parts, stateStyles[StateOff].Render(fmt.Sprintf("○ %d stopped", off)))
	}
	if m.newRelease != nil {
		parts = append(parts, lipgloss.NewStyle().Bold(true).Foreground(colAccent).Render("⬆ "+m.newRelease.Version+" · press U"))
	}
	right := strings.Join(parts, "   ") + " "
	gap := max(1, w-lipgloss.Width(left)-lipgloss.Width(right))
	return left + strings.Repeat(" ", gap) + right
}

func (m model) listTitle() string {
	t := lipgloss.NewStyle().Bold(true).Foreground(colText).Render("Virtual machines")
	n := len(m.vms)
	count := mutedStyle.Render(fmt.Sprintf("%d", n))
	if len(m.rows) > m.listHeight() {
		end := min(len(m.rows), m.offset+m.listHeight())
		count = mutedStyle.Render(fmt.Sprintf("%d · rows %d–%d of %d", n, m.offset+1, end, len(m.rows)))
	}
	return t + " " + count
}

func (m model) listBody() []string {
	inner := m.listPanelWidth() - 2
	nw := m.nameWidth()
	lines := []string{headerStyle.Render(fit("  NAME", nw+2) + "  " + "STATE")}
	if len(m.rows) == 0 {
		return append(lines, "", mutedStyle.Render("  No virtual machines found yet."),
			mutedStyle.Render("  Press a to add a .vmx file."))
	}
	end := min(len(m.rows), m.offset+m.listHeight())
	for i := m.offset; i < end; i++ {
		r := m.rows[i]
		style := folderStyle
		if r.vm != nil {
			style = stateStyles[r.vm.State]
		}
		marker := "  "
		if i == m.cursor {
			marker = "▌ "
			style = style.Bold(true).Background(colSelBg)
		}
		text := fit(marker+r.label(), nw+2) + "  " + r.stateText()
		lines = append(lines, style.Render(fit(text, inner)))
	}
	return lines
}

// previewBody is the side panel: a summary of the selected VM (or folder).
func (m model) previewBody() (string, []string) {
	r, ok := m.current()
	if !ok {
		return mutedStyle.Render("Nothing selected"), nil
	}
	if r.folder != nil {
		title := folderStyle.Render(r.folder.Name)
		lines := []string{
			"",
			field("Folder", m.folderPath(r.folder.ID)),
			field("VMs", fmt.Sprintf("%d", r.total)),
			field("Running", fmt.Sprintf("%d", r.running)),
			"",
			mutedStyle.Render(" enter / ← → to fold or unfold"),
		}
		return title, lines
	}
	vm := *r.vm
	title := stateStyles[vm.State].Bold(true).Render(vm.Name)
	lines := []string{" " + stateStyles[vm.State].Render(stateLabels[vm.State]), ""}
	p, loaded := m.preview[vmKey(vm.Path)]
	switch {
	case !loaded:
		lines = append(lines, mutedStyle.Render(" Reading…"))
	case p.err != nil:
		lines = append(lines, errStyle.Render(" Could not read the .vmx file"))
	default:
		i := p.info
		lines = append(lines,
			field("Guest OS", firstNonEmpty(i.GuestOS, "unknown")),
			field("CPU", i.cpuText()),
			field("Memory", i.memoryText()),
		)
		var capacity, used int64
		for _, d := range i.Disks {
			capacity += d.Capacity
			used += d.Used
		}
		disks := "none"
		if len(i.Disks) > 0 {
			disks = humanBytes(capacity) + " · " + humanBytes(used) + " used"
			if len(i.Disks) > 1 {
				disks = fmt.Sprintf("%d disks, %s", len(i.Disks), disks)
			}
		}
		lines = append(lines, field("Disk", disks))
		network := "none"
		if len(i.Networks) > 0 {
			network = i.Networks[0].Type
			if len(i.Networks) > 1 {
				network += fmt.Sprintf(" +%d", len(i.Networks)-1)
			}
		}
		lines = append(lines, field("Network", network))
	}
	lines = append(lines,
		field("Folder", m.folderPath(vm.Parent)),
		field("SSH user", sshUserFor(vm.Path)),
		"",
		mutedStyle.Render(" enter for all the details"),
	)
	return title, lines
}

func field(label, value string) string {
	return " " + labelStyle.Render(label) + infoStyle.Render(value)
}

func (m model) noticesView(w int) string {
	var lines []string
	start := max(0, len(m.notices)-noticeLines)
	for _, n := range m.notices[start:] {
		icon, style := okStyle.Render("✓"), infoStyle
		switch {
		case n.err:
			icon, style = errStyle.Render("✗"), errStyle
		case strings.HasSuffix(n.text, "…") || strings.HasSuffix(n.text, "…)"):
			icon = focusStyle.Render("…")
		}
		lines = append(lines, padANSI(" "+icon+" "+mutedStyle.Render(n.at.Format("15:04:05"))+"  "+style.Render(n.text), w))
	}
	for len(lines) < noticeLines {
		lines = append(lines, "")
	}
	return strings.Join(lines, "\n") + "\n"
}

func (m model) footerView(w int) string {
	var parts []string
	for _, k := range footerKeys {
		parts = append(parts, helpKey.Render(k[0])+" "+helpText.Render(k[1]))
	}
	// Drop keys from the end (keeping "?" and "q") until it fits.
	for len(parts) > 3 && lipgloss.Width(" "+strings.Join(parts, "  ")) > w {
		parts = append(parts[:len(parts)-3], parts[len(parts)-2:]...)
	}
	return padANSI(" "+strings.Join(parts, "  "), w)
}

// ── Help screen (?) ──

func (m model) helpView() string {
	var cols []string
	for _, g := range helpGroups {
		lines := []string{focusStyle.Render(g.title), ""}
		for _, k := range g.keys {
			lines = append(lines, helpKey.Render(fit(k[0], 6))+" "+infoStyle.Render(k[1]))
		}
		cols = append(cols, lipgloss.NewStyle().MarginRight(4).Render(strings.Join(lines, "\n")))
	}
	var rows []string
	// Two or three groups per row, depending on the width.
	perRow := 3
	if m.totalWidth() < 110 {
		perRow = 2
	}
	for i := 0; i < len(cols); i += perRow {
		rows = append(rows, lipgloss.JoinHorizontal(lipgloss.Top, cols[i:min(i+perRow, len(cols))]...))
	}
	body := lipgloss.NewStyle().Bold(true).Render("Keys") + "\n\n" + strings.Join(rows, "\n\n") +
		"\n\n" + mutedStyle.Render("press any key to close")
	return boxStyle.Render(body)
}

// ── Preview data ──

type previewEntry struct {
	info VMInfo
	err  error
	at   time.Time
}

type previewMsg struct {
	key   string
	entry previewEntry
}

func loadPreview(vm VM) tea.Cmd {
	return func() tea.Msg {
		info, err := vmInfo(vm.Path)
		return previewMsg{key: vmKey(vm.Path), entry: previewEntry{info: info, err: err}}
	}
}

// withPreview asks for the summary of the selected VM if the side panel shows it and it is not loaded.
func (m model) withPreview(cmd tea.Cmd) (tea.Model, tea.Cmd) {
	if m.mode != modeList || !m.showPreview() {
		return m, cmd
	}
	vm, ok := m.selected()
	if !ok {
		return m, cmd
	}
	k := vmKey(vm.Path)
	if p, done := m.preview[k]; (done && time.Since(p.at) < previewTTL) || m.previewLoading[k] {
		return m, cmd
	}
	m.previewLoading[k] = true
	return m, tea.Batch(cmd, loadPreview(vm))
}

// previewTTL: the summary is read again after this long (disks grow, settings change).
var previewTTL = 2 * time.Minute

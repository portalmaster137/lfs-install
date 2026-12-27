package main

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

var (
	accent = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.AdaptiveColor{Light: "25", Dark: "81"})
	muted  = lipgloss.NewStyle().Foreground(lipgloss.AdaptiveColor{Light: "242", Dark: "248"})
)

type menu struct {
	config                Config
	host                  Host
	page                  string
	cursor, height, width int
	status                string
	editing               string
	input                 []rune
}

type row struct{ label, value, action string }

func (m menu) Init() tea.Cmd { return nil }

func (m menu) rows() []row {
	c := m.config
	jobs := fmt.Sprintf("%d", c.Jobs)
	if c.Jobs == 0 {
		jobs = fmt.Sprintf("auto (%d)", m.host.autoJobs())
	}
	var storage = "Not configured"
	for _, d := range m.host.Disks {
		if c.Disk != "" && c.Disk == d.ID {
			storage = d.Path + " · " + size(d.Bytes)
		}
	}
	switch m.page {
	case "Storage":
		sources := "On root (0)"
		if c.SourcesMiB != 0 {
			sources = fmt.Sprintf("%d MiB · ext4", c.SourcesMiB)
		}
		return []row{
			{"Target disk", storage, "Disks"},
			{"EFI size (MiB)", strconv.FormatInt(c.ESPMiB, 10), "EFI size (MiB)"},
			{"Sources partition (MiB)", sources, "Sources partition (MiB)"},
			{"Swap size (MiB, 0 disables)", strconv.FormatInt(c.SwapMiB, 10), "Swap size (MiB, 0 disables)"},
			{"Review proposed layout", "", "Review"},
		}
	case "Disks":
		rows := make([]row, 0, len(m.host.Disks))
		for _, d := range m.host.Disks {
			state := d.Blocked
			if state == "" {
				state = clean(d.Model) + " · " + size(d.Bytes) + " · serial " + clean(d.Serial)
			}
			if d.ID != "" && d.ID == c.Disk {
				state += " [selected]"
			}
			rows = append(rows, row{clean(d.Path), state, "disk"})
		}
		return rows
	case "Build options":
		return []row{{"Parallel jobs", jobs, "Parallel jobs"}, {"Test policy", c.Tests, "Toggle tests"}}
	case "System settings":
		return []row{{"Hostname", c.Hostname, "Hostname"}, {"Timezone", c.Timezone, "Timezone"}, {"Locale", c.Locale, "Locale"}, {"Console keymap", c.Keymap, "Console keymap"}, {"Wired DHCP", strconv.FormatBool(c.WiredDHCP), "Toggle DHCP"}}
	case "Source cache":
		return []row{{"Cache directory", c.CacheDir, "Cache directory"}}
	case "Host checks", "Bootloader", "Review", "Help":
		return nil
	default:
		checks := "Basic checks passed"
		if n := len(m.host.blockers()); n > 0 {
			checks = fmt.Sprintf("%d issue(s)", n)
		}
		return []row{{"Storage", storage, "Storage"}, {"Build options", jobs + " jobs · " + c.Tests + " tests", "Build options"}, {"System settings", c.Hostname + " · " + c.Timezone + " · " + c.Locale, "System settings"}, {"Bootloader", "GRUB · UEFI fallback path", "Bootloader"}, {"Source cache", c.CacheDir, "Source cache"}, {"Host checks", checks, "Host checks"}, {"Review plan", "No disk writes in this preview", "Review"}, {"Save config", "JSON · no credentials", "Save config"}}
	}
}

func (m menu) report() string {
	switch m.page {
	case "Host checks":
		return hostReport(m.host)
	case "Review":
		return planReport(makePlan(m.config, m.host))
	case "Bootloader":
		return "Firmware: " + m.host.Firmware + "\nSecure Boot: " + m.host.SecureBoot + "\n\nGRUB fallback path: EFI/BOOT/BOOTX64.EFI\nNo NVRAM entries will be required. Secure Boot must be off."
	case "Help":
		return "Enter opens a section or edits its setting.\nUse ↑/↓ or j/k to navigate; Esc goes back.\nEnter accepts edits; Esc cancels them.\n\nThis preview cannot erase, format, download or build.\nSaved configs never include credentials."
	}
	return ""
}

func (m menu) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case tea.KeyMsg:
		key := msg.String()
		if key == "ctrl+c" {
			return m, tea.Quit
		}
		if m.editing != "" {
			switch key {
			case "esc":
				m.editing, m.status = "", ""
			case "enter":
				if err := m.applyEdit(strings.TrimSpace(string(m.input))); err != nil {
					m.status = err.Error()
				} else {
					m.editing = ""
				}
			case "backspace":
				if n := len(m.input); n != 0 {
					m.input = m.input[:n-1]
				}
			case "ctrl+u":
				m.input = nil
			default:
				if msg.Type == tea.KeyRunes {
					for _, r := range msg.Runes {
						if unicode.IsPrint(r) && len(m.input) < 4096 {
							m.input = append(m.input, r)
						}
					}
				} else if key == " " && len(m.input) < 4096 {
					m.input = append(m.input, ' ')
				}
			}
			return m, nil
		}
		rows := m.rows()
		count := len(rows)
		if count == 0 && m.report() != "" {
			count = max(1, len(strings.Split(m.report(), "\n"))-m.bodyHeight()+1)
		}
		switch key {
		case "q":
			return m, tea.Quit
		case "f1", "?":
			m.open("Help")
		case "esc":
			if m.page == "Disks" {
				m.open("Storage")
			} else if m.page != "" {
				m.open("")
			} else {
				return m, tea.Quit
			}
		case "up", "k":
			m.cursor = max(0, m.cursor-1)
		case "down", "j":
			m.cursor = min(max(0, count-1), m.cursor+1)
		case "enter":
			if m.cursor < len(rows) {
				m.activate(rows[m.cursor])
			}
		}
	}
	return m, nil
}

func (m *menu) open(page string) { m.page, m.cursor, m.status = page, 0, "" }

func (m *menu) activate(r row) {
	switch r.action {
	case "Storage", "Disks", "Build options", "System settings", "Source cache", "Bootloader", "Host checks", "Review":
		m.open(r.action)
	case "Toggle tests":
		if m.config.Tests == "book" {
			m.config.Tests = "extended"
		} else {
			m.config.Tests = "book"
		}
	case "Toggle DHCP":
		m.config.WiredDHCP = !m.config.WiredDHCP
	case "disk":
		d := m.host.Disks[m.cursor]
		if d.Blocked != "" {
			m.status = d.Blocked
			return
		}
		m.config.Disk = d.ID
		m.open("Storage")
	default:
		m.editing, m.status = r.action, ""
		value := r.value
		if r.action == "Parallel jobs" && m.config.Jobs == 0 {
			value = "auto"
		}
		if r.action == "Sources partition (MiB)" {
			value = strconv.FormatInt(m.config.SourcesMiB, 10)
			m.status = "0 keeps /sources on root; 32768 MiB is a starting point for a separate partition."
		}
		if r.action == "Save config" {
			value = "lfs-config.json"
		}
		m.input = []rune(clean(value))
	}
}

func (m *menu) applyEdit(value string) error {
	c := &m.config
	switch m.editing {
	case "Save config":
		if value == "" {
			return fmt.Errorf("enter a filename")
		}
		if err := saveConfig(value, *c); err != nil {
			return err
		}
		m.status = "Saved " + value
		return nil
	case "Parallel jobs":
		n, err := parseJobs(value)
		if err != nil {
			return err
		}
		c.Jobs = n
	case "Sources partition (MiB)":
		n, err := strconv.ParseInt(value, 10, 64)
		if err != nil || (n != 0 && (n < 16*1024 || n > 1048576)) {
			return fmt.Errorf("enter 0 (on root) or 16384–1048576 MiB")
		}
		c.SourcesMiB = n
	case "EFI size (MiB)", "Swap size (MiB, 0 disables)":
		n, err := strconv.ParseInt(value, 10, 64)
		if m.editing == "EFI size (MiB)" {
			if err != nil || n < 260 || n > 4096 {
				return fmt.Errorf("enter 260–4096 MiB")
			}
			c.ESPMiB = n
		} else {
			if err != nil || n < 0 || n > 1048576 {
				return fmt.Errorf("enter 0–1048576 MiB")
			}
			c.SwapMiB = n
		}
	case "Hostname":
		if !validHostname(value) {
			return fmt.Errorf("enter a single DNS label such as lfs")
		}
		c.Hostname = value
	case "Timezone":
		if !validZone(value) {
			return fmt.Errorf("enter an installed timezone such as UTC or Europe/London")
		}
		c.Timezone = value
	case "Locale":
		if !validToken(value, "_.@-") {
			return fmt.Errorf("enter a locale name such as en_US.UTF-8")
		}
		c.Locale = value
	case "Console keymap":
		if !validToken(value, "_+-") {
			return fmt.Errorf("enter a keymap name such as us")
		}
		c.Keymap = value
	case "Cache directory":
		if value != "" {
			if err := checkCache(value); err != nil {
				return err
			}
		}
		c.CacheDir = value
	}
	m.status = ""
	return nil
}

func (m menu) bodyHeight() int { return max(1, m.height-8) }

func (m menu) View() string {
	page := m.page
	if page == "" {
		page = "Configuration"
	}
	width := m.width
	if width < 1 {
		width = 80
	}
	var b strings.Builder
	fmt.Fprintln(&b, accent.Render(clip(" LFS Installer  /  "+release+"  /  "+page, width)))
	fmt.Fprintln(&b, muted.Render(clip(" Planning preview · no disk writes", width)))
	fmt.Fprintln(&b)
	if report := m.report(); report != "" {
		lines := strings.Split(report, "\n")
		start := min(m.cursor, max(0, len(lines)-m.bodyHeight()))
		for _, line := range lines[start:min(len(lines), start+m.bodyHeight())] {
			fmt.Fprintln(&b, clip(line, width))
		}
	} else if rows := m.rows(); len(rows) > 0 {
		start := max(0, m.cursor-m.bodyHeight()+1)
		for i := start; i < min(len(rows), start+m.bodyHeight()); i++ {
			r := rows[i]
			line := "  " + r.label
			if r.value != "" {
				line += "   " + clean(r.value)
			}
			if i == m.cursor {
				fmt.Fprintln(&b, accent.Render(clip("› "+line[2:], width)))
			} else {
				fmt.Fprintln(&b, clip(line, width))
			}
		}
	} else {
		fmt.Fprintln(&b, clip(" No disks detected. See Host checks.", width))
	}
	fmt.Fprintln(&b)
	if m.editing != "" {
		fmt.Fprintln(&b, accent.Render(clip(m.editing+": "+clean(string(m.input))+"▏", width)))
		fmt.Fprintln(&b, muted.Render(clip("Enter Apply  ·  Esc Cancel  ·  Ctrl+U Clear", width)))
	} else {
		fmt.Fprintln(&b, muted.Render(clip("↑↓ Navigate  ·  Enter Select  ·  Esc Back  ·  ? Help", width)))
	}
	if m.status != "" {
		fmt.Fprint(&b, clip(clean(m.status), width))
	}
	return b.String()
}

func clip(s string, width int) string {
	if lipgloss.Width(s) <= width {
		return s
	}
	var b strings.Builder
	for _, r := range s {
		if lipgloss.Width(b.String()+string(r)) >= width {
			break
		}
		b.WriteRune(r)
	}
	return b.String() + "…"
}

func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) {
			return '�'
		}
		return r
	}, s)
}

func size(bytes int64) string { return fmt.Sprintf("%.1f GiB", float64(bytes)/float64(gib)) }

func hostReport(h Host) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Firmware: %s · Secure Boot: %s\nCPUs: %d · Memory available: %s · Auto jobs: %d\n", h.Firmware, h.SecureBoot, h.CPUs, size(h.RAM), h.autoJobs())
	for _, p := range h.blockers() {
		fmt.Fprintln(&b, "!", clean(p))
	}
	fmt.Fprintln(&b, "\nBasic checks only; LFS tool versions and live-media ancestry are not yet checked.")
	for _, d := range h.Disks {
		fmt.Fprintf(&b, "\n%s · %s · %s · serial %s\n  %s\n", clean(d.Path), clean(d.Model), size(d.Bytes), clean(d.Serial), clean(d.ID))
		if d.Blocked != "" {
			fmt.Fprintln(&b, "  Excluded:", d.Blocked)
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

func planReport(p Plan) string {
	var b strings.Builder
	c := p.Config
	fmt.Fprintf(&b, "Release: LFS %s\nFirmware: %s\nBoot: %s\n", clean(c.Release), p.Firmware, p.Bootloader)
	fmt.Fprintf(&b, "Build: %d jobs · %s tests\nSystem: %s · %s · %s · keymap %s · wired DHCP %t\nPre-install cache: %s\n", p.Jobs, clean(c.Tests), clean(c.Hostname), clean(c.Timezone), clean(c.Locale), clean(c.Keymap), c.WiredDHCP, clean(c.CacheDir))
	if c.SourcesMiB > 0 {
		fmt.Fprintf(&b, "Target workspace: %s on a separate ext4 partition\n", p.BuildDir)
	} else {
		fmt.Fprintf(&b, "Target workspace: %s on root\n", p.BuildDir)
	}
	if p.Disk != nil {
		d := p.Disk
		fmt.Fprintf(&b, "\nTarget: %s · %s · %s\nSerial: %s\nIdentity: %s\n", clean(d.Path), clean(d.Model), size(d.Bytes), clean(d.Serial), clean(d.ID))
		fmt.Fprintln(&b, "Existing partitions:")
		if len(d.Partitions) == 0 {
			fmt.Fprintln(&b, "  None detected")
		}
		for _, part := range d.Partitions {
			fmt.Fprintf(&b, "  %s  %s  %s\n", clean(part.Path), clean(part.FS), size(part.Bytes))
		}
		if len(p.Layout) > 0 {
			fmt.Fprintln(&b, "Proposed GPT (would replace the entire disk):")
		}
		for _, part := range p.Layout {
			fmt.Fprintf(&b, "  #%d  %-10s %-5s  ~%d MiB  %s\n", part.Number, part.Role, part.FS, part.MiB, part.Mount)
		}
	}
	fmt.Fprintln(&b)
	for _, problem := range p.Problems {
		fmt.Fprintln(&b, "!", clean(problem))
	}
	for _, warning := range p.Warnings {
		fmt.Fprintln(&b, "Note:", clean(warning))
	}
	fmt.Fprint(&b, "Preview only. A passing plan is not authorization to erase a disk.")
	return b.String()
}

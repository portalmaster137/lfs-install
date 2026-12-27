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
	partitionIndex        int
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
		return []row{
			{"Target disk", storage, "Disks"},
			{"Edit partitions", fmt.Sprintf("%d GPT entries", len(c.Partitions)), "Partitions"},
			{"Review proposed layout", "", "Review"},
		}
	case "Partitions":
		rows := make([]row, 0, len(c.Partitions)+1)
		for i, p := range c.Partitions {
			mount := p.Mount
			if mount == "" && p.hasMount() {
				mount = "(mount point needed)"
			}
			rows = append(rows, row{fmt.Sprintf("#%d  %s", i+1, clean(p.Type)), p.sizeText() + "  " + mount, "Edit partition"})
		}
		return append(rows, row{"Add partition", "", "Add partition"})
	case "Edit partition":
		p := c.Partitions[m.partitionIndex]
		rows := []row{{"Type (Enter to cycle)", p.Type, "Cycle partition type"}, {"Size (MiB or remaining)", p.sizeText(), "Partition size"}}
		if p.hasMount() {
			rows = append(rows, row{"Mount point (relative to LFS root)", p.Mount, "Partition mount"})
		}
		if m.partitionIndex > 0 {
			rows = append(rows, row{"Move earlier", "", "Move earlier"})
		}
		if m.partitionIndex+1 < len(c.Partitions) {
			rows = append(rows, row{"Move later", "", "Move later"})
		}
		return append(rows, row{"Remove partition", "", "Remove partition"})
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
	case "Sources":
		rows := []row{
			{"Download method (Enter to toggle)", c.Sources.mode(), "Toggle source method"},
			{"Package mirror", c.Sources.mirrorLabel(), "Package mirrors"},
			{"Prefetch cache directory", c.CacheDir, "Cache directory"},
		}
		if c.Sources.mirror() == "upstream" && c.Sources.mode() == "individual" {
			rows = append(rows, row{"GNU mirror override", c.Sources.GNUMirror, "GNU mirror override"})
		}
		return rows
	case "Package mirrors":
		rows := make([]row, 0, len(packageMirrors)+2)
		if c.Sources.mode() != "bundle" {
			rows = append(rows, row{"Book upstream URLs", "", "mirror:upstream"})
		}
		for _, mirror := range packageMirrors {
			rows = append(rows, row{mirror.Label, mirror.Base, "mirror:" + mirror.ID})
		}
		custom := ""
		if strings.HasPrefix(c.Sources.Mirror, "https://") {
			custom = c.Sources.Mirror
		}
		return append(rows, row{"Custom HTTPS mirror", custom, "Custom HTTPS mirror"})
	case "Host checks", "Bootloader", "Review", "Install", "Help":
		return nil
	default:
		checks := "Basic checks passed"
		if n := len(m.host.blockers()); n > 0 {
			checks = fmt.Sprintf("%d issue(s)", n)
		}
		return []row{{"Storage", storage, "Storage"}, {"Build options", jobs + " jobs · " + c.Tests + " tests", "Build options"}, {"System settings", c.Hostname + " · " + c.Timezone + " · " + c.Locale, "System settings"}, {"Bootloader", "GRUB · UEFI fallback path", "Bootloader"}, {"Sources", c.Sources.mode() + " · " + c.Sources.mirrorLabel(), "Sources"}, {"Host checks", checks, "Host checks"}, {"Review plan", "No disk writes in this preview", "Review"}, {"Save config", "JSON · no credentials", "Save config"}, {"Install instructions", "Apply the saved layout on a blank spare disk", "Install"}}
	}
}

func (m menu) report() string {
	switch m.page {
	case "Host checks":
		return hostReport(m.host)
	case "Review":
		return planReport(makePlan(m.config, m.host))
	case "Install":
		return "Save the configuration, then exit the menu and run:\n\n  sudo ./lfs-install install --config lfs-config.json\n\nUse only a blank, disposable disk in an Arch live VM for now.\nThe command reviews the disk again and requires typed confirmation.\nIt partitions, mounts, downloads to /sources, and builds temporary tools.\nIt does not yet produce a bootable LFS system."
	case "Bootloader":
		esp := mountForType(m.config.Partitions, "efi")
		if esp == "" {
			esp = "not set"
		}
		return "Firmware: " + m.host.Firmware + "\nSecure Boot: " + m.host.SecureBoot + "\n\nEFI mount inside LFS: " + clean(esp) + "\nGRUB fallback path (on EFI partition): EFI/BOOT/BOOTX64.EFI\nNo NVRAM entries will be required. Secure Boot must be off."
	case "Help":
		return "Enter opens a section or edits its setting.\nUse ↑/↓ or j/k to navigate; Esc goes back.\nEnter accepts edits; Esc cancels them.\n\nIn Storage → Edit partitions, add entries and choose a type,\nsize, and mount such as /boot, /sources, or /home.\nUse 'remaining' for at most one partition.\n\nThis preview cannot erase, format, download or build.\nSaved configs never include credentials."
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
			switch m.page {
			case "Edit partition":
				m.open("Partitions")
				m.cursor = m.partitionIndex
			case "Partitions", "Disks":
				m.open("Storage")
			case "Package mirrors":
				m.open("Sources")
			case "":
				return m, tea.Quit
			default:
				m.open("")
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
	case "Storage", "Partitions", "Disks", "Build options", "System settings", "Sources", "Package mirrors", "Bootloader", "Host checks", "Review", "Install":
		m.open(r.action)
	case "Edit partition":
		m.partitionIndex = m.cursor
		m.open("Edit partition")
	case "Add partition":
		if len(m.config.Partitions) >= maxPartitions {
			m.status = "The GPT entry limit is 128."
			return
		}
		m.config.Partitions = append(m.config.Partitions, PartitionSpec{Type: "ext4", SizeMiB: 1024})
		m.partitionIndex = len(m.config.Partitions) - 1
		m.open("Edit partition")
	case "Cycle partition type":
		p := &m.config.Partitions[m.partitionIndex]
		next := partitionTypes[0]
		for i, kind := range partitionTypes {
			if kind == p.Type {
				next = partitionTypes[(i+1)%len(partitionTypes)]
				break
			}
		}
		p.Type = next
		if !p.hasMount() {
			p.Mount = ""
		}
		m.status = ""
	case "Move earlier", "Move later":
		i, j := m.partitionIndex, m.partitionIndex+1
		if r.action == "Move earlier" {
			j = i - 1
		}
		m.config.Partitions[i], m.config.Partitions[j] = m.config.Partitions[j], m.config.Partitions[i]
		m.partitionIndex, m.cursor = j, 0
	case "Remove partition":
		i := m.partitionIndex
		m.config.Partitions = append(m.config.Partitions[:i], m.config.Partitions[i+1:]...)
		m.open("Partitions")
		m.cursor = i
	case "Toggle source method":
		if m.config.Sources.mode() == "individual" {
			if m.config.Sources.mirror() == "upstream" {
				m.config.Sources.Mirror = ""
			}
			m.config.Sources.Mode = "bundle"
		} else {
			m.config.Sources.Mode = "individual"
		}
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
		if id, ok := strings.CutPrefix(r.action, "mirror:"); ok {
			m.config.Sources.Mirror = id
			m.open("Sources")
			return
		}
		m.editing, m.status = r.action, ""
		value := r.value
		if r.action == "Custom HTTPS mirror" {
			m.status = "Enter the HTTPS directory containing lfs-packages-13.1.tar."
		}
		if r.action == "GNU mirror override" {
			m.status = "Enter the GNU mirror root (e.g. https://ftp.gnu.org/gnu/) or leave blank."
		}
		if r.action == "Parallel jobs" && m.config.Jobs == 0 {
			value = "auto"
		}
		if r.action == "Partition size" {
			value = strings.TrimSuffix(value, " MiB")
			m.status = "Enter MiB or 'remaining'; at most one entry can use the remainder."
		}
		if r.action == "Partition mount" {
			m.status = "Use / for the LFS root or a path such as /boot, /sources, or /home."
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
	case "Partition size":
		n, err := parsePartitionSize(value)
		if err != nil {
			return err
		}
		c.Partitions[m.partitionIndex].SizeMiB = n
	case "Partition mount":
		if !validMount(value) {
			return fmt.Errorf("enter a canonical LFS path such as /home")
		}
		if reservedMount(value) {
			return fmt.Errorf("that mount point is reserved by LFS")
		}
		c.Partitions[m.partitionIndex].Mount = value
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
	case "Custom HTTPS mirror":
		if _, err := httpsBase(value); err != nil {
			return err
		}
		c.Sources.Mirror = value
		m.open("Sources")
	case "GNU mirror override":
		if value != "" {
			if _, err := httpsBase(value); err != nil {
				return err
			}
		}
		c.Sources.GNUMirror = value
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
	} else if page == "Edit partition" {
		page = fmt.Sprintf("Partition #%d", m.partitionIndex+1)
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
	fmt.Fprintf(&b, "Source retrieval: %s · %s\n", clean(c.Sources.mode()), clean(c.Sources.mirrorLabel()))
	if c.Sources.mode() == "individual" && c.Sources.mirror() == "upstream" && c.Sources.GNUMirror != "" {
		fmt.Fprintf(&b, "GNU mirror: %s\n", clean(c.Sources.GNUMirror))
	}
	if hasMountAt(c.Partitions, p.BuildDir) {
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
			fmt.Fprintf(&b, "  #%d  %-11s %-5s  ~%d MiB  %s\n", part.Number, part.Type, part.FS, part.MiB, part.Mount)
		}
		if len(p.MountOrder) > 0 {
			fmt.Fprintln(&b, "Mount order (inside LFS):")
			for _, n := range p.MountOrder {
				fmt.Fprintf(&b, "  #%d  %s\n", n, p.Layout[n-1].Mount)
			}
		}
		if p.UnallocatedMiB > 0 {
			fmt.Fprintf(&b, "Unallocated: ~%d MiB\n", p.UnallocatedMiB)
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

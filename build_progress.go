package main

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

const phaseMarker = "[lfs-phase] "

var buildPhases = []string{"verify", "unpack", "configure", "build", "install", "check", "done"}

type buildProgress struct {
	mu           sync.Mutex
	out          io.Writer
	steps        []buildRecipe
	terminal     *os.File
	drawn        bool
	index, phase int
	started      time.Time
}

func newBuildProgress(out io.Writer, steps []buildRecipe) *buildProgress {
	p := &buildProgress{out: out, steps: steps}
	if f, ok := out.(*os.File); ok && os.Getenv("TERM") != "dumb" && os.Getenv("TERM") != "" {
		if terminalColumns(f) > 0 {
			p.terminal = f
		}
	}
	return p
}

func terminalColumns(f *os.File) int {
	var size struct{ rows, cols, x, y uint16 }
	_, _, err := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), syscall.TIOCGWINSZ, uintptr(unsafe.Pointer(&size)))
	if err != 0 {
		return 0
	}
	return int(size.cols)
}

func countBar(done, total, width int) string {
	filled := 0
	if total > 0 {
		filled = min(width, max(0, done*width/total))
	}
	return "[" + strings.Repeat("=", filled) + strings.Repeat("-", width-filled) + "]"
}

func (p *buildProgress) begin(index int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.index, p.phase, p.started = index, 0, time.Now()
	p.renderLocked()
}

func (p *buildProgress) update(name string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for i, phase := range buildPhases {
		if name == phase && i > p.phase {
			p.phase = i
			p.renderLocked()
			break
		}
	}
}

func (p *buildProgress) refresh(stop <-chan struct{}) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-stop:
			return
		case <-tick.C:
			p.mu.Lock()
			if p.terminal != nil && p.drawn && p.phase < len(buildPhases)-1 {
				p.renderLocked()
			}
			p.mu.Unlock()
		}
	}
}

func (p *buildProgress) renderLocked() {
	step := p.steps[p.index]
	completed := p.index
	if p.phase == len(buildPhases)-1 {
		completed++
	}
	chapterDone, chapterTotal := 0, 0
	for i, other := range p.steps {
		if other.chapter != step.chapter {
			continue
		}
		chapterTotal++
		if i < completed {
			chapterDone++
		}
	}
	if p.terminal == nil {
		fmt.Fprintf(p.out, "[overall %d/%d] [chapter %d %d/%d] %s: %s\n", completed, len(p.steps), step.chapter, chapterDone, chapterTotal, step.name, buildPhases[p.phase])
		return
	}
	if p.drawn {
		fmt.Fprint(p.out, "\x1b[3A")
	}
	p.drawn = true
	cols := terminalColumns(p.terminal)
	if cols == 0 {
		cols = 80
	}
	width := max(4, min(22, cols-52))
	lines := []string{
		fmt.Sprintf("Overall    %s  %d/%d recipes", countBar(completed, len(p.steps), width), completed, len(p.steps)),
		fmt.Sprintf("Chapter %-2d %s  %d/%d recipes", step.chapter, countBar(chapterDone, chapterTotal, width), chapterDone, chapterTotal),
		fmt.Sprintf("Package    %s  %s · %s · %s", countBar(p.phase, len(buildPhases)-1, width), step.name, buildPhases[p.phase], time.Since(p.started).Round(time.Second)),
	}
	for _, line := range lines {
		fmt.Fprintf(p.out, "\r\x1b[2K%s\n", clip(line, max(1, cols-1)))
	}
}

// Preserve full command output in the build log. Only explicit, recognized
// phase messages affect the terminal; compiler output never redraws the bars.
type buildOutput struct {
	log         io.Writer
	progress    *buildProgress
	pending     []byte
	discardLine bool
}

func (w *buildOutput) Write(b []byte) (int, error) {
	n, err := w.log.Write(b)
	if err != nil {
		return n, err
	}
	if n != len(b) {
		return n, io.ErrShortWrite
	}
	for len(b) != 0 {
		i := bytes.IndexByte(b, '\n')
		line := b
		if i >= 0 {
			line = b[:i]
		}
		if !w.discardLine && len(w.pending)+len(line) <= 256 {
			w.pending = append(w.pending, line...)
		} else {
			w.discardLine = true
		}
		if i < 0 {
			break
		}
		if !w.discardLine {
			if phase, ok := strings.CutPrefix(string(w.pending), phaseMarker); ok && phase != "done" {
				w.progress.update(phase)
			}
		}
		w.pending = w.pending[:0]
		w.discardLine = false
		b = b[i+1:]
	}
	return n, nil
}

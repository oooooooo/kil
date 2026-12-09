// Package ui runs kil's picker on a tcell screen.
package ui

import (
	"fmt"
	"os"
	"os/signal"
	"slices"
	"syscall"
	"unicode"
	"unicode/utf8"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/uniseg"

	"github.com/oooooooo/kil/internal/picker"
)

// Options are what the picker shows.
type Options struct {
	Items []picker.Item
	// Query is the initial query.
	Query string
	// Exact makes plain terms match substrings, as fzf --exact.
	Exact bool
	// Signal names the signal Enter sends, for the header.
	Signal string
	// Reload lists the items again, for Ctrl-R.
	Reload func() ([]picker.Item, error)
}

// Result is how the picker ended.
type Result struct {
	// Targets are the items Enter chose.
	Targets []picker.Item
	// Aborted is set when the user left with Esc or Ctrl-C.
	Aborted bool
	// Signal is set when a signal ended the picker.
	Signal syscall.Signal
}

// The screen's first rows, before the list.
const (
	promptRow = iota
	infoRow
	headerRow
	listRow
)

// hscrollOff is how many columns after the last match stay on screen.
const hscrollOff = 10

var (
	matchStyle  = tcell.StyleDefault.Foreground(tcell.ColorGreen).Bold(true)
	cursorStyle = tcell.StyleDefault.Bold(true)
	markStyle   = tcell.StyleDefault.Foreground(tcell.ColorFuchsia)
	dimStyle    = tcell.StyleDefault.Dim(true)
)

type model struct {
	picker  *picker.Picker
	opts    Options
	query   []rune
	caret   int
	top     int
	message string
	// pasting is set between a bracketed paste's start and end.
	pasting bool
}

// Run shows the picker until the user presses Enter, Esc, or Ctrl-C, or
// until SIGINT, SIGTERM, or SIGHUP arrives, and restores the terminal.
func Run(screen tcell.Screen, opts Options) (Result, error) {
	if err := screen.Init(); err != nil {
		return Result{}, err
	}
	defer screen.Fini()
	screen.EnablePaste()
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(signals)
	events := make(chan tcell.Event)
	quit := make(chan struct{})
	defer close(quit)
	go screen.ChannelEvents(events, quit)

	m := &model{picker: picker.New(opts.Items), opts: opts, query: []rune(opts.Query)}
	m.caret = len(m.query)
	m.picker.SetExact(opts.Exact)
	m.picker.SetQuery(opts.Query)
	for {
		m.draw(screen)
		select {
		case s := <-signals:
			return Result{Signal: s.(syscall.Signal)}, nil
		case ev := <-events:
			switch ev := ev.(type) {
			case *tcell.EventResize:
				screen.Sync()
			case *tcell.EventPaste:
				m.pasting = ev.Start()
			case *tcell.EventKey:
				if result, done := m.key(ev); done {
					return result, nil
				}
			}
		}
	}
}

// key handles a key, and reports whether it ends the picker.
func (m *model) key(ev *tcell.EventKey) (Result, bool) {
	p := m.picker
	// Pasted text only goes into the query: a pasted newline must not act
	// as Enter and signal processes.
	if m.pasting && ev.Key() != tcell.KeyRune {
		return Result{}, false
	}
	switch ev.Key() {
	case tcell.KeyEnter:
		return Result{Targets: p.Targets()}, true
	case tcell.KeyEscape, tcell.KeyCtrlC:
		return Result{Aborted: true}, true
	case tcell.KeyTab:
		p.Toggle(1)
	case tcell.KeyBacktab:
		p.Toggle(-1)
	case tcell.KeyUp, tcell.KeyCtrlP:
		p.Prev()
	case tcell.KeyDown, tcell.KeyCtrlN:
		p.Next()
	case tcell.KeyCtrlR:
		items, err := m.opts.Reload()
		if err != nil {
			m.message = "Ctrl-R failed: " + err.Error()
		} else {
			m.message = ""
			p.Reload(items)
		}
	case tcell.KeyLeft, tcell.KeyCtrlB:
		m.caret = max(m.caret-1, 0)
	case tcell.KeyRight, tcell.KeyCtrlF:
		m.caret = min(m.caret+1, len(m.query))
	case tcell.KeyHome, tcell.KeyCtrlA:
		m.caret = 0
	case tcell.KeyEnd, tcell.KeyCtrlE:
		m.caret = len(m.query)
	case tcell.KeyBackspace:
		if m.caret > 0 {
			m.edit(m.caret-1, m.caret, "")
		}
	case tcell.KeyDelete, tcell.KeyCtrlD:
		if m.caret < len(m.query) {
			m.edit(m.caret, m.caret+1, "")
		}
	case tcell.KeyCtrlU:
		m.edit(0, m.caret, "")
	case tcell.KeyCtrlK:
		m.edit(m.caret, len(m.query), "")
	case tcell.KeyCtrlW:
		start := m.caret
		for start > 0 && unicode.IsSpace(m.query[start-1]) {
			start--
		}
		for start > 0 && !unicode.IsSpace(m.query[start-1]) {
			start--
		}
		m.edit(start, m.caret, "")
	case tcell.KeyRune:
		if ev.Modifiers()&tcell.ModAlt != 0 {
			if ev.Rune() == 'a' {
				p.ToggleAll()
			}
			break
		}
		m.edit(m.caret, m.caret, string(ev.Rune()))
	}
	return Result{}, false
}

// edit replaces the query's runes from start to end with text, leaves the
// caret after it, and filters the rows again.
func (m *model) edit(start, end int, text string) {
	m.query = slices.Concat(m.query[:start], []rune(text), m.query[end:])
	m.caret = start + len([]rune(text))
	m.picker.SetQuery(string(m.query))
}

func (m *model) draw(s tcell.Screen) {
	s.Clear()
	w, h := s.Size()
	p := m.picker

	// The prompt shows the end of a query too long for it, up to the caret.
	start := 0
	for start < m.caret && width(string(m.query[start:m.caret])) > w-3 {
		start++
	}
	x := put(s, 0, promptRow, w, "> ", tcell.StyleDefault, nil)
	caretX := x + width(string(m.query[start:m.caret]))
	put(s, x, promptRow, w, string(m.query[start:]), tcell.StyleDefault, nil)
	s.ShowCursor(caretX, promptRow)

	info := fmt.Sprintf("%d/%d (%d)", len(p.Rows()), p.Total(), p.SelectedCount())
	if p.Exact() {
		info += "  exact"
	}
	if m.message != "" {
		info += "  " + m.message
	}
	put(s, 0, infoRow, w, info, dimStyle, nil)
	put(s, 0, headerRow, w, "Tab: select  Alt-A: all  Enter: "+m.opts.Signal+"  Esc: quit", dimStyle, nil)

	rows := p.Rows()
	height := max(h-listRow, 1)
	m.top = min(m.top, p.Cursor())
	m.top = max(m.top, p.Cursor()-height+1, 0)
	for i := m.top; i < len(rows) && i < m.top+height; i++ {
		m.drawRow(s, listRow+i-m.top, w, rows[i], i == p.Cursor())
	}
	s.Show()
}

// drawRow draws a row as a cursor mark, a selection mark, and the line. When
// the last match is past the right edge, the command line is shifted left,
// after the PID and user columns, which stay.
func (m *model) drawRow(s tcell.Screen, y, w int, row picker.Row, focused bool) {
	style := tcell.StyleDefault
	if focused {
		style = cursorStyle
		put(s, 0, y, w, ">", style, nil)
	}
	if row.Selected {
		put(s, 1, y, w, "+", markStyle, nil)
	}
	line := row.Item.Text
	matched := map[int]bool{}
	last := -1
	for _, i := range m.picker.Query().Positions(line) {
		matched[i] = true
		last = max(last, i)
	}
	frozen, args := line[:row.Item.Frozen], line[row.Item.Frozen:]
	x := put(s, 2, y, w, frozen, style, matched)
	first := utf8.RuneCountInString(frozen)
	if last >= 0 && runeOffset(line, last+1) > row.Item.Frozen {
		end := runeOffset(line, last+1)
		// As fzf's --hscroll-off, up to 10 columns after the match stay on
		// screen too.
		after := min(width(line[end:]), hscrollOff)
		if 2+width(line[:end])+after > w {
			// Drop the command line's start until the match ends on screen.
			x = put(s, x, y, w, "..", dimStyle, nil)
			shown := line[row.Item.Frozen:end]
			shownWidth := width(shown)
			for shown != "" && x+shownWidth+after > w {
				cluster, rest, cw, _ := uniseg.FirstGraphemeClusterInString(shown, -1)
				shown = rest
				shownWidth -= cw
				args = args[len(cluster):]
				first += utf8.RuneCountInString(cluster)
			}
		}
	}
	putRunes(s, x, y, w, args, first, style, matched)
}

// put draws text from column x on row y, up to column w, and returns the
// column after it. Runes whose indexes are in matched are highlighted.
func put(s tcell.Screen, x, y, w int, text string, style tcell.Style, matched map[int]bool) int {
	return putRunes(s, x, y, w, text, 0, style, matched)
}

// putRunes draws text as put does, where text's first rune has index first
// in matched.
func putRunes(s tcell.Screen, x, y, w int, text string, first int, style tcell.Style, matched map[int]bool) int {
	i := first
	state := -1
	for text != "" {
		var cluster string
		var cw int
		cluster, text, cw, state = uniseg.FirstGraphemeClusterInString(text, state)
		st := style
		for range []rune(cluster) {
			if matched[i] {
				st = matchStyle
			}
			i++
		}
		if x+cw > w {
			break
		}
		if cw > 0 {
			s.Put(x, y, cluster, st)
			x += cw
		}
	}
	return x
}

// width is the number of columns text takes, measured as tcell measures it.
func width(text string) int {
	return uniseg.StringWidth(text)
}

// runeOffset returns the byte offset of rune index n in s.
func runeOffset(s string, n int) int {
	for i := range s {
		if n == 0 {
			return i
		}
		n--
	}
	return len(s)
}

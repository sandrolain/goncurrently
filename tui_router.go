package main

import (
	"fmt"
	"io"
	"math"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/fatih/color"
	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
)

type tuiRouter struct {
	app         *tview.Application
	baseName    string
	views       map[string]*tview.TextView
	defaultView *tview.TextView
	stopOnce    sync.Once
	runDone     chan struct{}
	runErr      error
	wg          sync.WaitGroup
	stopRequest chan struct{}
	mu          sync.Mutex
	stopped     bool
	pending     []tuiWrite
}

func newTUIRouter(baseName string, commandNames []string, styles map[string]panelAppearance) (*tuiRouter, error) {
	app := tview.NewApplication()
	sectionNames := make([]string, 0, len(commandNames)+1)
	sectionNames = append(sectionNames, baseName)
	sectionNames = append(sectionNames, commandNames...)
	if len(sectionNames) == 0 {
		sectionNames = []string{baseName}
	}
	seen := make(map[string]struct{}, len(sectionNames))
	unique := make([]string, 0, len(sectionNames))
	for _, name := range sectionNames {
		if _, ok := seen[name]; ok {
			continue
		}
		seen[name] = struct{}{}
		unique = append(unique, name)
	}
	sectionNames = unique
	layout, views := buildTUILayout(sectionNames, styles)

	defaultView := views[sectionNames[0]]
	if _, ok := views[baseName]; !ok {
		baseName = sectionNames[0]
	}

	t := &tuiRouter{
		app:         app,
		baseName:    baseName,
		views:       views,
		defaultView: defaultView,
		runDone:     make(chan struct{}),
	}

	app.SetRoot(layout, true)
	if focusView, ok := views[baseName]; ok {
		app.SetFocus(focusView)
	}

	t.start()

	return t, nil
}

func buildTUILayout(sectionNames []string, styles map[string]panelAppearance) (*tview.Flex, map[string]*tview.TextView) {
	rows, cols := calculateGridDimensions(len(sectionNames))
	rootFlex := tview.NewFlex().SetDirection(tview.FlexRow)
	rowFlexes := make([]*tview.Flex, rows)
	for r := 0; r < rows; r++ {
		rowFlex := tview.NewFlex().SetDirection(tview.FlexColumn)
		rootFlex.AddItem(rowFlex, 0, 1, false)
		rowFlexes[r] = rowFlex
	}

	views := make(map[string]*tview.TextView, len(sectionNames))
	for idx, name := range sectionNames {
		style := styles[name]
		view := createPanelView(name, style)
		rowFlexes[idx/cols].AddItem(view, 0, 1, idx == 0)
		views[name] = view
	}
	return rootFlex, views
}

func calculateGridDimensions(total int) (rows int, cols int) {
	if total <= 0 {
		return 1, 1
	}
	cols = int(math.Ceil(math.Sqrt(float64(total))))
	if cols < 1 {
		cols = 1
	}
	rows = int(math.Ceil(float64(total) / float64(cols)))
	if rows < 1 {
		rows = 1
	}
	return rows, cols
}

func createPanelView(name string, style panelAppearance) *tview.TextView {
	textView := tview.NewTextView()
	textView.SetDynamicColors(true)
	textView.SetBorder(true)
	textView.SetTitle(name)
	if style.BorderColor != tcell.ColorDefault {
		textView.SetBorderColor(style.BorderColor)
	}
	if style.TitleColor != tcell.ColorDefault {
		textView.SetTitleColor(style.TitleColor)
	}
	if style.BackgroundColor != tcell.ColorDefault {
		textView.SetBackgroundColor(style.BackgroundColor)
	}
	textView.SetScrollable(true)
	textView.SetWrap(true)
	return textView
}

var ansiSequence = regexp.MustCompile(`\x1b\[[0-9;?]*[a-zA-Z]`)

// escapePanelText keeps bracketed text such as "[INFO]" from being parsed as a
// tview style tag. ANSI sequences are left intact for tview.ANSIWriter.
func escapePanelText(text string) string {
	var escaped strings.Builder
	start := 0
	for _, seq := range ansiSequence.FindAllStringIndex(text, -1) {
		escaped.WriteString(tview.Escape(text[start:seq[0]]))
		escaped.WriteString(text[seq[0]:seq[1]])
		start = seq[1]
	}
	escaped.WriteString(tview.Escape(text[start:]))
	return escaped.String()
}

type tuiWrite struct {
	draw     func()
	fallback func()
}

func (t *tuiRouter) start() {
	t.stopRequest = make(chan struct{})
	screenReady := make(chan tcell.Screen, 1)
	var ready sync.Once
	t.app.SetBeforeDrawFunc(func(screen tcell.Screen) bool {
		ready.Do(func() { screenReady <- screen })
		t.drain(false)
		return false
	})
	// Use a private key event to wake tview. PostEvent never waits for the UI loop.
	wake := tcell.NewEventKey(tcell.KeyNUL, 0, tcell.ModNone)
	t.app.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
		if event != wake {
			return event
		}
		select {
		case <-t.stopRequest:
			t.app.Stop()
		default:
		}
		return nil
	})

	go t.refresh(screenReady, wake)
	go func() {
		t.runErr = t.app.Run()
		t.app.Stop()
		t.drain(true)
		close(t.runDone)
	}()
}

func (t *tuiRouter) refresh(screenReady <-chan tcell.Screen, wake *tcell.EventKey) {
	var screen tcell.Screen
	select {
	case screen = <-screenReady:
	case <-t.runDone:
		return
	}
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	stop := (<-chan struct{})(t.stopRequest)
	for {
		select {
		case <-t.runDone:
			return
		case <-stop:
			stop = nil
		case <-ticker.C:
			t.mu.Lock()
			pending := len(t.pending) > 0
			t.mu.Unlock()
			if !pending && stop != nil {
				continue
			}
		}
		_ = screen.PostEvent(wake) //nolint:errcheck // A full queue is retried on the next tick.
	}
}

func (t *tuiRouter) drain(stopped bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.stopped = stopped
	for _, write := range t.pending {
		if stopped {
			write.fallback()
		} else {
			write.draw()
		}
	}
	t.pending = nil
}

func (t *tuiRouter) write(draw, fallback func()) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.stopped {
		fallback()
		return
	}
	t.pending = append(t.pending, tuiWrite{draw, fallback})
}

func (t *tuiRouter) BaseWriter() io.Writer {
	view := t.views[t.baseName]
	if view == nil {
		view = t.defaultView
	}
	return &textViewWriter{
		router:      t,
		view:        view,
		fallback:    (&consoleRouter{}).BaseWriter(),
		prefix:      color.New(color.FgHiCyan).Sprint("[gonc] "),
		atLineStart: true,
	}
}

func (t *tuiRouter) LineWriter(name string, col *color.Color, prefix string) func(string) {
	view := t.views[name]
	if view == nil {
		view = t.defaultView
	}
	fallback := (&consoleRouter{}).LineWriter(name, col, prefix)
	panelPrefix := prefix
	if name != t.baseName {
		panelPrefix = ""
		if strings.Contains(prefix, " stderr] ") {
			panelPrefix = "[stderr] "
		}
	}
	return func(line string) {
		t.write(func() {
			fmt.Fprintf(tview.ANSIWriter(view), lineJoinFormat, escapePanelText(panelPrefix), escapePanelText(line)) //nolint:errcheck
			view.ScrollToEnd()
		}, func() { fallback(line) })
	}
}

func (t *tuiRouter) Stop() {
	t.stopOnce.Do(func() { close(t.stopRequest) })
	<-t.runDone
}

func (t *tuiRouter) Add() { t.wg.Add(1) }

func (t *tuiRouter) Done() { t.wg.Done() }

func (t *tuiRouter) Wait() { t.wg.Wait() }

type textViewWriter struct {
	router      *tuiRouter
	view        *tview.TextView
	fallback    io.Writer
	prefix      string
	atLineStart bool
}

func (w *textViewWriter) Write(p []byte) (int, error) {
	text := string(p)
	panelText := escapePanelText(text)
	panelPrefix := escapePanelText(w.prefix)
	w.router.write(func() {
		tvWriter := tview.ANSIWriter(w.view)
		remaining := panelText
		for len(remaining) > 0 {
			line, rest, newline := strings.Cut(remaining, "\n")
			if w.atLineStart {
				fmt.Fprint(tvWriter, panelPrefix) //nolint:errcheck
			}
			if newline {
				fmt.Fprintln(tvWriter, line) //nolint:errcheck
			} else {
				fmt.Fprint(tvWriter, line) //nolint:errcheck
			}
			w.atLineStart = newline
			remaining = rest
		}
		w.view.ScrollToEnd()
	}, func() {
		fmt.Fprint(w.fallback, text) //nolint:errcheck
	})
	return len(p), nil
}

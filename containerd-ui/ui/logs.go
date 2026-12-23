package ui

import (
	"containerd-ui/i18n"
	"containerd-ui/wsl"
	"context"
	"fmt"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
)

func appendLogLines(raw string, incoming []string, limit int) (string, bool) {
	raw = sanitizeLogText(raw)
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	raw = strings.TrimRight(raw, "\r\n")
	var lines []string
	if raw != "" {
		lines = strings.Split(raw, "\n")
	}

	added := 0
	for _, message := range incoming {
		message = sanitizeLogText(message)
		message = strings.ReplaceAll(message, "\r\n", "\n")
		message = strings.TrimRight(message, "\r\n")
		for _, line := range strings.Split(message, "\n") {
			line = strings.TrimSuffix(line, "\r")
			if strings.TrimSpace(line) == "" {
				continue
			}
			lines = append(lines, line)
			added++
		}
	}
	if added == 0 {
		return raw, false
	}
	if limit > 0 && len(lines) > limit {
		lines = lines[len(lines)-limit:]
	}
	return strings.Join(lines, "\n"), true
}

func sanitizeLogText(text string) string {
	text = strings.ToValidUTF8(text, "")
	var cleaned strings.Builder
	cleaned.Grow(len(text))
	for _, char := range text {
		if char == '\uFFFD' || char == 0 || (unicode.IsControl(char) && char != '\n' && char != '\r' && char != '\t') {
			continue
		}
		cleaned.WriteRune(char)
	}
	return cleaned.String()
}

func BuildLogsTab(win fyne.Window) fyne.CanvasObject {
	var containers []wsl.Container
	var rawLogs string
	var visibleLogs string
	var lastUpdated time.Time

	selectedID := ""
	liveRequested := false
	lastLogTimestamp := ""
	var lastLogTime time.Time
	var liveCancel context.CancelFunc
	var stopLiveLogs func()
	var startLiveLogs func()
	var loadGeneration uint64
	var refreshInProgress atomic.Bool

	placeholder := i18n.T("logs.select_container")
	selectorUpdating := false
	containerLabels := make(map[string]string)

	logGrid := widget.NewRichText()
	logGrid.Wrapping = fyne.TextWrapBreak
	logScroll := container.NewVScroll(logGrid)
	logScroll.Hide()
	followTail := true

	emptyLogs := widget.NewLabel(i18n.T("logs.select_hint"))
	emptyLogs.Wrapping = fyne.TextWrapWord
	emptyLogs.Alignment = fyne.TextAlignCenter

	statusLabel := widget.NewLabel(i18n.T("logs.status_idle"))
	statsLabel := widget.NewLabel(i18n.T("logs.stats_compact", 0, 0, 0))

	searchEntry := widget.NewEntry()
	searchEntry.SetPlaceHolder(i18n.T("logs.search_placeholder"))

	levelOptions := []string{
		i18n.T("logs.level_all"),
		i18n.T("logs.level_error"),
		i18n.T("logs.level_warning"),
		i18n.T("logs.level_info"),
		i18n.T("logs.level_debug"),
	}
	levelKeys := map[string]string{
		levelOptions[0]: "all",
		levelOptions[1]: "error",
		levelOptions[2]: "warning",
		levelOptions[3]: "info",
		levelOptions[4]: "debug",
	}
	selectedLevel := "all"

	classifyLogLine := func(line string) string {
		lower := strings.ToLower(line)
		switch {
		case strings.Contains(lower, "fatal"), strings.Contains(lower, "panic"),
			strings.Contains(lower, "exception"), strings.Contains(lower, "error"),
			strings.Contains(lower, "failed"):
			return "error"
		case strings.Contains(lower, "warning"), strings.Contains(lower, "warn"):
			return "warning"
		case strings.Contains(lower, "debug"), strings.Contains(lower, "trace"):
			return "debug"
		default:
			return "info"
		}
	}

	showLogGrid := func() {
		emptyLogs.Hide()
		logScroll.Show()
		logGrid.Refresh()
		if followTail {
			logScroll.ScrollToBottom()
		}
	}

	showEmptyLogs := func(message string) {
		logScroll.Hide()
		emptyLogs.SetText(message)
		emptyLogs.Show()
	}

	renderLogs := func() {
		lines := make([]string, 0)
		trimmed := strings.TrimRight(rawLogs, "\r\n")
		if trimmed != "" {
			lines = strings.Split(trimmed, "\n")
		}

		errorCount := 0
		warningCount := 0
		query := strings.ToLower(strings.TrimSpace(searchEntry.Text))
		filtered := make([]string, 0, len(lines))
		for _, line := range lines {
			level := classifyLogLine(line)
			switch level {
			case "error":
				errorCount++
			case "warning":
				warningCount++
			}

			if selectedLevel != "all" && level != selectedLevel {
				continue
			}
			if query != "" && !strings.Contains(strings.ToLower(line), query) {
				continue
			}
			filtered = append(filtered, line)
		}

		visibleLogs = strings.Join(filtered, "\n")
		segments := make([]widget.RichTextSegment, 0, len(filtered)*2)
		for row, line := range filtered {
			numberStyle := widget.RichTextStyle{
				ColorName: theme.ColorNameDisabled,
				Inline:    true,
				SizeName:  theme.SizeNameText,
				TextStyle: fyne.TextStyle{Monospace: true},
			}
			messageStyle := widget.RichTextStyle{
				ColorName: theme.ColorNameForeground,
				Inline:    true,
				SizeName:  theme.SizeNameText,
				TextStyle: fyne.TextStyle{Monospace: true},
			}
			switch classifyLogLine(line) {
			case "error":
				messageStyle.ColorName = theme.ColorNameError
			case "warning":
				messageStyle.ColorName = theme.ColorNameWarning
			case "debug":
				messageStyle.ColorName = theme.ColorNameDisabled
			}
			ending := ""
			if row < len(filtered)-1 {
				ending = "\n"
			}
			segments = append(segments,
				&widget.TextSegment{Style: numberStyle, Text: fmt.Sprintf("%4d | ", row+1)},
				&widget.TextSegment{Style: messageStyle, Text: line + ending},
			)
		}
		logGrid.Segments = segments
		logGrid.Refresh()
		if followTail && len(filtered) > 0 {
			logScroll.ScrollToBottom()
		}
		stats := i18n.T("logs.stats_compact", len(lines), errorCount, warningCount)
		if query != "" || selectedLevel != "all" {
			stats += " · " + i18n.T("logs.shown_short", len(filtered), len(lines))
		}
		if !lastUpdated.IsZero() {
			stats += " · " + lastUpdated.Format("15:04:05")
		}
		statsLabel.SetText(stats)

		switch {
		case selectedID == "":
			showEmptyLogs(i18n.T("logs.select_hint"))
		case len(lines) == 0:
			showEmptyLogs(i18n.T("logs.no_logs"))
		case len(filtered) == 0:
			showEmptyLogs(i18n.T("logs.no_results"))
		default:
			showLogGrid()
		}
	}

	setRawLogs := func(text string) {
		rawLogs = strings.TrimRight(strings.ReplaceAll(sanitizeLogText(text), "\r\n", "\n"), "\r\n")
		lastUpdated = time.Now()
		renderLogs()
	}

	appendLiveLogs := func(messages []string) {
		updated, changed := appendLogLines(rawLogs, messages, wsl.GetLogTail())
		if !changed {
			return
		}
		rawLogs = updated
		lastUpdated = time.Now()
		renderLogs()
	}

	updateStatus := func() {
		switch {
		case selectedID == "":
			statusLabel.SetText(i18n.T("logs.status_idle"))
		case liveRequested && economyMode.Load():
			statusLabel.SetText(i18n.T("logs.status_suspended"))
		case liveRequested && liveCancel != nil:
			statusLabel.SetText(i18n.T("logs.status_live"))
		case liveRequested:
			statusLabel.SetText(i18n.T("logs.status_paused"))
		default:
			statusLabel.SetText(i18n.T("logs.status_paused"))
		}
	}

	loadLogs := func(id string) {
		loadGeneration++
		generation := loadGeneration
		if id == "" {
			if stopLiveLogs != nil {
				stopLiveLogs()
			}
			lastLogTimestamp = ""
			lastLogTime = time.Time{}
			lastUpdated = time.Time{}
			rawLogs = ""
			renderLogs()
			updateStatus()
			return
		}
		if stopLiveLogs != nil {
			stopLiveLogs()
		}
		lastLogTimestamp = ""
		lastLogTime = time.Time{}
		lastUpdated = time.Time{}
		rawLogs = ""
		renderLogs()
		statusLabel.SetText(i18n.T("logs.loading"))

		go func() {
			select {
			case <-wsl.AppContext().Done():
				return
			default:
			}
			logs, timestamp, err := wsl.GetContainerLogsWithTimestamp(id, wsl.GetLogTail())
			safeUI(func() {
				if selectedID != id || generation != loadGeneration {
					return
				}
				if err == nil {
					lastLogTimestamp = timestamp
					lastLogTime, _ = time.Parse(time.RFC3339Nano, timestamp)
					setRawLogs(logs)
					if liveRequested && startLiveLogs != nil {
						startLiveLogs()
					} else {
						updateStatus()
					}
				} else {
					setRawLogs(i18n.T("op.error", err.Error()))
					updateStatus()
				}
			})
		}()
	}

	stopLiveLogs = func() {
		if liveCancel != nil {
			liveCancel()
			liveCancel = nil
		}
	}

	startLiveLogs = func() {
		stopLiveLogs()
		if selectedID == "" || economyMode.Load() {
			updateStatus()
			return
		}
		id := selectedID
		since := lastLogTimestamp
		if since == "" {
			since = time.Now().UTC().Format(time.RFC3339Nano)
		}
		ctx, cancel := context.WithCancel(wsl.AppContext())
		liveCancel = cancel
		updateStatus()
		go func() {
			type liveLogEntry struct {
				timestamp string
				message   string
			}
			var pendingMu sync.Mutex
			pending := make([]liveLogEntry, 0, wsl.GetLogTail())
			flushScheduled := false
			enqueue := func(entry liveLogEntry) {
				pendingMu.Lock()
				pending = append(pending, entry)
				limit := wsl.GetLogTail()
				if len(pending) > limit {
					copy(pending, pending[len(pending)-limit:])
					pending = pending[:limit]
				}
				scheduleFlush := !flushScheduled
				flushScheduled = true
				pendingMu.Unlock()
				if !scheduleFlush {
					return
				}
				safeUI(func() {
					if ctx.Err() != nil || selectedID != id {
						pendingMu.Lock()
						pending = pending[:0]
						flushScheduled = false
						pendingMu.Unlock()
						return
					}
					pendingMu.Lock()
					batch := pending
					pending = make([]liveLogEntry, 0, wsl.GetLogTail())
					flushScheduled = false
					pendingMu.Unlock()

					messages := make([]string, 0, len(batch))
					for _, entry := range batch {
						if entry.timestamp != "" {
							parsed, parseErr := time.Parse(time.RFC3339Nano, entry.timestamp)
							if parseErr == nil && !lastLogTime.IsZero() && !parsed.After(lastLogTime) {
								continue
							}
							if parseErr == nil {
								lastLogTime = parsed
								lastLogTimestamp = entry.timestamp
							}
						}
						messages = append(messages, entry.message)
					}
					appendLiveLogs(messages)
				})
			}

			err := wsl.StreamContainerLogs(ctx, id, since, func(timestamp, message string) {
				if ctx.Err() == nil {
					enqueue(liveLogEntry{timestamp: timestamp, message: message})
				}
			})
			if ctx.Err() == nil {
				safeUI(func() {
					if selectedID != id {
						return
					}
					if err != nil {
						appendLiveLogs([]string{i18n.T("op.error", err.Error())})
					}
					liveCancel = nil
					updateStatus()
				})
			}
		}()
	}

	selector := widget.NewSelect([]string{placeholder}, func(name string) {
		if selectorUpdating {
			return
		}
		if name == placeholder || name == "" {
			selectedID = ""
			stopLiveLogs()
			lastLogTimestamp = ""
			lastLogTime = time.Time{}
			rawLogs = ""
			lastUpdated = time.Time{}
			renderLogs()
			updateStatus()
			return
		}
		for id, label := range containerLabels {
			if label == name {
				selectedID = id
				loadLogs(selectedID)
				return
			}
		}
	})
	selector.SetSelected(placeholder)

	levelSelect := widget.NewSelect(levelOptions, func(value string) {
		if level, ok := levelKeys[value]; ok {
			selectedLevel = level
			renderLogs()
		}
	})
	levelSelect.SetSelected(levelOptions[0])
	searchEntry.OnChanged = func(string) {
		renderLogs()
	}

	var refresh func()

	liveCheck := widget.NewCheck(i18n.T("logs.live"), func(checked bool) {
		liveRequested = checked
		if checked {
			startLiveLogs()
		} else {
			stopLiveLogs()
			updateStatus()
		}
	})
	followCheck := widget.NewCheck(i18n.T("logs.follow_tail"), func(checked bool) {
		followTail = checked
		if checked {
			logScroll.ScrollToBottom()
		}
	})
	followCheck.SetChecked(true)

	clearSearch := func() {
		searchEntry.SetText("")
		levelSelect.SetSelected(levelOptions[0])
		selectedLevel = "all"
		renderLogs()
	}

	copyLogs := func() {
		if strings.TrimSpace(visibleLogs) == "" {
			statusLabel.SetText(i18n.T("logs.nothing_to_copy"))
			return
		}
		win.Clipboard().SetContent(visibleLogs)
		statusLabel.SetText(i18n.T("logs.copy_success"))
	}
	exportLogs := func() {
		if strings.TrimSpace(visibleLogs) == "" {
			statusLabel.SetText(i18n.T("logs.nothing_to_export"))
			return
		}
		exportContent := visibleLogs
		dialog.ShowFileSave(func(writer fyne.URIWriteCloser, err error) {
			if err != nil {
				showAppError(win, err)
				return
			}
			if writer == nil {
				return
			}
			_, writeErr := io.WriteString(writer, exportContent)
			closeErr := writer.Close()
			if writeErr != nil {
				showAppError(win, writeErr)
				return
			}
			if closeErr != nil {
				showAppError(win, closeErr)
				return
			}
			statusLabel.SetText(i18n.T("logs.export_success"))
		}, win)
	}
	clearLogs := func() {
		if selectedID == "" {
			statusLabel.SetText(i18n.T("logs.select_clear_hint"))
			return
		}
		id := selectedID
		name := containerLabels[id]
		confirmDialog := dialog.NewCustomConfirm(
			i18n.T("logs.clear_confirm_title"),
			i18n.T("dialogs.ok"),
			i18n.T("dialogs.cancel"),
			widget.NewLabel(i18n.T("logs.clear_confirm", name)),
			func(ok bool) {
				if ok {
					stopLiveLogs()
					go func() {
						select {
						case <-wsl.AppContext().Done():
							return
						default:
						}
						err := wsl.ClearContainerLogs(id)
						safeUI(func() {
							if selectedID != id {
								return
							}
							if err != nil {
								appendLiveLogs([]string{i18n.T("logs.clear_error", err.Error())})
								if liveRequested {
									startLiveLogs()
								} else {
									updateStatus()
								}
								return
							}
							lastLogTimestamp = ""
							lastLogTime = time.Time{}
							lastUpdated = time.Time{}
							rawLogs = ""
							renderLogs()
							statusLabel.SetText(i18n.T("logs.clear_success"))
							if liveRequested {
								loadLogs(id)
							}
						})
					}()
				}
			}, win)
		confirmDialog.Show()
	}
	refresh = func() {
		if !refreshInProgress.CompareAndSwap(false, true) {
			return
		}
		go func() {
			select {
			case <-wsl.AppContext().Done():
				refreshInProgress.Store(false)
				return
			default:
			}
			data, err := wsl.ListContainers(true)
			safeUI(func() {
				defer refreshInProgress.Store(false)
				if err != nil {
					statusLabel.SetText(i18n.T("op.error", err.Error()))
					return
				}

				previousSelectedID := selectedID
				containers = data
				nameCounts := make(map[string]int)
				for _, c := range containers {
					name := strings.TrimSpace(c.Name)
					if name == "" {
						name = c.ID
					}
					nameCounts[name]++
				}

				containerLabels = make(map[string]string, len(containers))
				names := make([]string, 0, len(containers))
				newSelectedID := ""
				for _, c := range containers {
					name := strings.TrimSpace(c.Name)
					if name == "" {
						name = c.ID
					}
					label := name
					if nameCounts[name] > 1 {
						shortID := c.ID
						if len(shortID) > 8 {
							shortID = shortID[:8]
						}
						label += " · " + shortID
					}
					containerLabels[c.ID] = label
					names = append(names, label)
					if c.ID == previousSelectedID {
						newSelectedID = c.ID
					}
				}

				selectorUpdating = true
				if len(names) == 0 {
					stopLiveLogs()
					selectedID = ""
					selector.Options = []string{placeholder}
					selector.Refresh()
					selector.SetSelected(placeholder)
				} else {
					selector.Options = names
					selector.Refresh()
					if newSelectedID != "" {
						selector.SetSelected(containerLabels[newSelectedID])
					} else {
						selector.SetSelected(placeholder)
					}
				}
				selectorUpdating = false

				if len(names) == 0 || newSelectedID == "" {
					selectedID = ""
					stopLiveLogs()
					lastLogTimestamp = ""
					lastLogTime = time.Time{}
					loadLogs("")
					return
				}

				selectedID = newSelectedID
				loadLogs(newSelectedID)
			})
		}()
	}

	tab := registerPassiveTabNamed(i18n.T("tabs.logs"), func() {
		if liveRequested {
			startLiveLogs()
		}
	}, stopLiveLogs)
	unsubscribeEconomyMode := RegisterEconomyModeListener(func(enabled bool) {
		safeUI(func() {
			if enabled {
				stopLiveLogs()
				updateStatus()
			} else if liveRequested && tab.IsActive() {
				startLiveLogs()
			}
		})
	})
	context.AfterFunc(wsl.AppContext(), unsubscribeEconomyMode)

	// Keep the control area to three compact rows. Less frequently used actions
	// are represented by toolbar icons so the log viewer gets more width.
	actionsToolbar := widget.NewToolbar(
		widget.NewToolbarAction(theme.ViewRefreshIcon(), func() { refresh() }),
		widget.NewToolbarSeparator(),
		widget.NewToolbarAction(theme.ContentClearIcon(), clearSearch),
		widget.NewToolbarAction(theme.ContentCopyIcon(), copyLogs),
		widget.NewToolbarAction(theme.DocumentSaveIcon(), exportLogs),
		widget.NewToolbarAction(theme.DeleteIcon(), clearLogs),
	)
	selectorRow := container.NewBorder(nil, nil, nil, actionsToolbar, selector)
	searchRow := container.NewBorder(
		nil, nil,
		container.NewHBox(liveCheck, followCheck),
		levelSelect,
		searchEntry,
	)
	metaRow := container.NewHBox(statusLabel, layout.NewSpacer(), statsLabel)
	topPanel := container.NewVBox(selectorRow, searchRow, metaRow)

	refresh()

	logPanel := container.NewStack(logScroll, emptyLogs)
	return container.NewBorder(topPanel, nil, nil, nil, logPanel)
}

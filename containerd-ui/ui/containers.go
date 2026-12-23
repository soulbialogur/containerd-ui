package ui

import (
	"containerd-ui/i18n"
	"containerd-ui/wsl"
	"context"
	"errors"
	"fmt"
	"image/color"
	"sort"
	"strings"
	"sync"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
)

func withSelectionOrAll(selectedID string, onSelected, onAll func()) {
	if selectedID != "" {
		onSelected()
		return
	}
	onAll()
}

func selectedContainersFromRows(rows []wsl.Container, selectedIDs map[string]struct{}, selectedID string) []wsl.Container {
	selected := make([]wsl.Container, 0, len(selectedIDs))
	if len(selectedIDs) > 0 {
		for _, row := range rows {
			if _, ok := selectedIDs[row.ID]; ok {
				selected = append(selected, row)
			}
		}
		return selected
	}
	if selectedID != "" {
		for _, row := range rows {
			if row.ID == selectedID {
				return append(selected, row)
			}
		}
	}
	return nil
}

func selectedContainerID(containers []wsl.Container) string {
	if len(containers) == 0 {
		return ""
	}
	return containers[0].ID
}

func stoppedContainers(containers []wsl.Container) []wsl.Container {
	var stopped []wsl.Container
	for _, container := range containers {
		status := strings.ToLower(container.Status)
		if !strings.Contains(status, "running") && !strings.Contains(status, "up") {
			stopped = append(stopped, container)
		}
	}
	return stopped
}

type tableData struct {
	mu            sync.RWMutex
	rows          []wsl.Container
	idx           map[string]int
	sortField     containerSortField
	sortAscending bool
	sortActive    bool
}

type containerSortField uint8

const (
	sortByID containerSortField = iota
	sortByName
	sortByImage
	sortByStatus
	sortByPorts
)

type containerColumnsLayout struct{}

func (containerColumnsLayout) Layout(objects []fyne.CanvasObject, size fyne.Size) {
	widths := containerColumnsLayout{}.columnWidths(size.Width)
	x := float32(0)
	for index, object := range objects {
		object.Move(fyne.NewPos(x, 0))
		object.Resize(fyne.NewSize(widths[index], size.Height))
		x += widths[index] + containerColumnsGap
	}
}

func (containerColumnsLayout) MinSize(objects []fyne.CanvasObject) fyne.Size {
	height := float32(0)
	for _, object := range objects {
		height = fyne.Max(height, object.MinSize().Height)
	}
	return fyne.NewSize(containerColumnsMinWidth, height)
}

func (containerColumnsLayout) columnWidths(availableWidth float32) []float32 {
	remaining := availableWidth - containerSelectionColumnWidth - containerColumnsGap*5
	if remaining < 0 {
		remaining = 0
	}
	return []float32{
		containerSelectionColumnWidth,
		remaining * 0.18,
		remaining * 0.19,
		remaining * 0.26,
		remaining * 0.14,
		remaining * 0.23,
	}
}

const (
	containerSelectionColumnWidth = 28
	containerColumnsGap           = 4
	containerColumnsMinWidth      = 568
)

func runContainerOperations(ctx context.Context, containers []wsl.Container, operation func(context.Context, string) error) error {
	if len(containers) == 0 {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	workerCount := wsl.GetContainerOperationConcurrency()
	if workerCount > len(containers) {
		workerCount = len(containers)
	}
	jobs := make(chan wsl.Container)
	var workers sync.WaitGroup
	var errorMu sync.Mutex
	var firstErr error

	worker := func() {
		defer workers.Done()
		for {
			select {
			case <-ctx.Done():
				return
			case <-wsl.AppContext().Done():
				return
			case container, ok := <-jobs:
				if !ok {
					return
				}
				if ctx.Err() != nil {
					return
				}
				if err := operation(ctx, container.ID); err != nil {
					errorMu.Lock()
					if firstErr == nil {
						firstErr = err
					}
					errorMu.Unlock()
				}
			}
		}
	}

	workers.Add(workerCount)
	for i := 0; i < workerCount; i++ {
		go worker()
	}

	for _, container := range containers {
		if err := ctx.Err(); err != nil {
			close(jobs)
			workers.Wait()
			return err
		}
		select {
		case <-ctx.Done():
			close(jobs)
			workers.Wait()
			return ctx.Err()
		case <-wsl.AppContext().Done():
			close(jobs)
			workers.Wait()
			return context.Canceled
		case jobs <- container:
		}
	}
	close(jobs)
	workers.Wait()
	if err := ctx.Err(); err != nil {
		return err
	}
	return firstErr
}

func waitForOperation(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func containerRowSelectionColor(selected bool) color.Color {
	if !selected {
		return color.NRGBA{}
	}
	fill := color.NRGBAModel.Convert(theme.Color(theme.ColorNameSuccess)).(color.NRGBA)
	fill.A = 32
	return fill
}

func runningContainers(containers []wsl.Container) []wsl.Container {
	var running []wsl.Container
	for _, container := range containers {
		status := strings.ToLower(container.Status)
		if strings.Contains(status, "running") || strings.Contains(status, "up") {
			running = append(running, container)
		}
	}
	return running
}

func newDataTable() *tableData {
	return &tableData{
		rows: make([]wsl.Container, 0, 32),
		idx:  make(map[string]int, 32),
	}
}

func (td *tableData) getRows() []wsl.Container {
	td.mu.RLock()
	defer td.mu.RUnlock()
	result := make([]wsl.Container, len(td.rows))
	copy(result, td.rows)
	return result
}

func (td *tableData) setRows(rows []wsl.Container) {
	td.mu.Lock()
	td.rows = append([]wsl.Container(nil), rows...)
	if td.sortActive {
		td.sortRowsLocked()
	}
	td.rebuildIndexLocked()
	td.mu.Unlock()
}

func (td *tableData) rebuildIndexLocked() {
	if td.idx == nil {
		td.idx = make(map[string]int, len(td.rows))
	} else {
		for k := range td.idx {
			delete(td.idx, k)
		}
	}
	for i, c := range td.rows {
		td.idx[c.ID] = i
	}
}

func (td *tableData) toggleSort(field containerSortField) bool {
	td.mu.Lock()
	if td.sortActive && td.sortField == field {
		td.sortAscending = !td.sortAscending
	} else {
		td.sortField = field
		td.sortAscending = true
		td.sortActive = true
	}
	td.sortRowsLocked()
	td.rebuildIndexLocked()
	ascending := td.sortAscending
	td.mu.Unlock()
	return ascending
}

func (td *tableData) sortRowsLocked() {
	valueFor := func(row wsl.Container) string {
		switch td.sortField {
		case sortByID:
			return row.ID
		case sortByName:
			if row.Name == "" {
				return "—"
			}
			return row.Name
		case sortByImage:
			return row.Image
		case sortByStatus:
			return row.Status
		case sortByPorts:
			return row.Ports
		default:
			return ""
		}
	}
	sort.SliceStable(td.rows, func(left, right int) bool {
		comparison := strings.Compare(
			strings.ToLower(valueFor(td.rows[left])),
			strings.ToLower(valueFor(td.rows[right])),
		)
		if td.sortAscending {
			return comparison < 0
		}
		return comparison > 0
	})
}

func (td *tableData) getIndex(id string) (int, bool) {
	td.mu.RLock()
	defer td.mu.RUnlock()
	idx, ok := td.idx[id]
	return idx, ok
}

func (td *tableData) getRowCount() int {
	td.mu.RLock()
	defer td.mu.RUnlock()
	return len(td.rows)
}

func (td *tableData) getRow(index int) (wsl.Container, bool) {
	td.mu.RLock()
	defer td.mu.RUnlock()
	if index < 0 || index >= len(td.rows) {
		return wsl.Container{}, false
	}
	return td.rows[index], true
}

func (td *tableData) clear() {
	td.mu.Lock()
	td.rows = td.rows[:0]
	td.mu.Unlock()
}

func BuildContainersTab(win fyne.Window) fyne.CanvasObject {
	data := newDataTable()
	var allRows []wsl.Container
	var selectedID string
	selectedIDs := make(map[string]struct{})
	selectedCount := widget.NewLabel(i18n.T("containers.selected_count", 0))
	var updatingSelection bool
	var applyFilters func()
	updateSelectionCount := func() {
		count := len(selectedIDs)
		if count == 0 && selectedID != "" {
			count = 1
		}
		selectedCount.SetText(i18n.T("containers.selected_count", count))
	}

	progressBar := NewProgressBarComponent()
	opManager := NewOperationManager()

	opManager.SetOnUpdate(func() {
		safeUI(func() {
			ops := opManager.GetActiveOperations()
			if len(ops) == 0 {
				if latest := opManager.GetLatestFinished(); latest != nil && latest.Error != nil {
					ops = []*OperationProgress{latest}
				}
			}
			if len(ops) > 0 {
				progressBar.Update(ops[0])
			} else {
				progressBar.Hide()
			}
		})
	})

	searchEntry := widget.NewEntry()
	searchEntry.SetPlaceHolder(i18n.T("containers.search_placeholder"))
	statusFilter := widget.NewSelect([]string{
		i18n.T("containers.filter_all"),
		i18n.T("containers.filter_running"),
		i18n.T("containers.filter_stopped"),
	}, nil)
	statusFilter.SetSelected(i18n.T("containers.filter_all"))

	summaryTotal := widget.NewLabel(i18n.T("containers.summary_total", 0))
	summaryRunning := widget.NewLabel(i18n.T("containers.summary_running", 0))
	summaryStopped := widget.NewLabel(i18n.T("containers.summary_stopped", 0))

	var containerList *widget.List
	var emptyLabel *widget.Label

	newContainerRow := func() fyne.CanvasObject {
		background := canvas.NewRectangle(containerRowSelectionColor(false))
		labels := make([]fyne.CanvasObject, 6)
		labels[0] = widget.NewCheck("", nil)
		idButton := widget.NewButton("", nil)
		idButton.Alignment = widget.ButtonAlignLeading
		idButton.Importance = widget.LowImportance
		labels[1] = idButton
		for i := 2; i < len(labels); i++ {
			label := widget.NewLabel("")
			label.Wrapping = fyne.TextTruncate
			labels[i] = label
		}
		grid := container.New(&containerColumnsLayout{}, labels...)
		return container.NewStack(background, grid)
	}

	containerList = widget.NewList(
		func() int { return data.getRowCount() },
		newContainerRow,
		func(id widget.ListItemID, object fyne.CanvasObject) {
			row, ok := data.getRow(int(id))
			if !ok {
				return
			}
			rowContainer := object.(*fyne.Container)
			background := rowContainer.Objects[0].(*canvas.Rectangle)
			grid := rowContainer.Objects[1].(*fyne.Container)
			labels := grid.Objects
			check := labels[0].(*widget.Check)
			rowID := row.ID
			check.OnChanged = func(checked bool) {
				if updatingSelection {
					return
				}
				selectedID = ""
				if checked {
					selectedIDs[rowID] = struct{}{}
				} else {
					delete(selectedIDs, rowID)
				}
				background.FillColor = containerRowSelectionColor(checked)
				background.Refresh()
				updateSelectionCount()
			}
			updatingSelection = true
			_, selected := selectedIDs[rowID]
			check.SetChecked(selected)
			background.FillColor = containerRowSelectionColor(selected)
			updatingSelection = false

			imageName := row.Image
			if slash := strings.LastIndex(imageName, "/"); slash >= 0 && slash+1 < len(imageName) {
				imageName = imageName[slash+1:]
			}
			values := []string{"", row.ID, row.Name, imageName, wsl.TranslateStatus(row.Status), row.Ports}
			for i, value := range values {
				if i == 0 {
					continue
				}
				if i == 1 {
					id := row.ID
					button := labels[i].(*widget.Button)
					button.SetText(value)
					button.OnTapped = func() {
						fyne.CurrentApp().Clipboard().SetContent(id)
					}
					continue
				}
				label := labels[i].(*widget.Label)
				if value == "" {
					value = "—"
				}
				if i == 3 && len(value) > 30 {
					value = value[:27] + "..."
				}
				label.SetText(value)
				label.TextStyle = fyne.TextStyle{Bold: i == 4}
			}
		},
	)

	var sortHeaders []struct {
		button *widget.Button
		title  string
	}
	makeSortHeader := func(title string, field containerSortField) fyne.CanvasObject {
		button := widget.NewButton(title, nil)
		button.Alignment = widget.ButtonAlignLeading
		button.Importance = widget.LowImportance
		sortHeaders = append(sortHeaders, struct {
			button *widget.Button
			title  string
		}{button: button, title: title})
		button.OnTapped = func() {
			ascending := data.toggleSort(field)
			for _, header := range sortHeaders {
				header.button.SetText(header.title)
			}
			direction := " ↓"
			if ascending {
				direction = " ↑"
			}
			button.SetText(title + direction)
			containerList.Refresh()
			containerList.UnselectAll()
			if index, ok := data.getIndex(selectedID); ok {
				containerList.Select(widget.ListItemID(index))
			}
		}
		return button
	}

	header := container.New(&containerColumnsLayout{},
		widget.NewLabel(""),
		makeSortHeader(i18n.T("containers.id"), sortByID),
		makeSortHeader(i18n.T("containers.name"), sortByName),
		makeSortHeader(i18n.T("containers.image"), sortByImage),
		makeSortHeader(i18n.T("containers.status"), sortByStatus),
		makeSortHeader(i18n.T("containers.ports"), sortByPorts),
	)

	applyFilters = func() {
		query := strings.ToLower(strings.TrimSpace(searchEntry.Text))
		filter := statusFilter.Selected
		filtered := make([]wsl.Container, 0, len(allRows))
		runningCount := len(runningContainers(allRows))
		summaryTotal.SetText(i18n.T("containers.summary_total", len(allRows)))
		summaryRunning.SetText(i18n.T("containers.summary_running", runningCount))
		summaryStopped.SetText(i18n.T("containers.summary_stopped", len(allRows)-runningCount))
		for _, row := range allRows {
			isRunning := strings.Contains(strings.ToLower(row.Status), "running") || strings.Contains(strings.ToLower(row.Status), "up")
			if filter == i18n.T("containers.filter_running") && !isRunning {
				continue
			}
			if filter == i18n.T("containers.filter_stopped") && isRunning {
				continue
			}
			if query != "" {
				searchable := strings.ToLower(strings.Join([]string{row.ID, row.Name, row.Image, row.Status, row.Ports}, " "))
				if !strings.Contains(searchable, query) {
					continue
				}
			}
			filtered = append(filtered, row)
		}
		data.setRows(filtered)
		containerList.Refresh()
		containerList.UnselectAll()
		if index, ok := data.getIndex(selectedID); ok {
			containerList.Select(widget.ListItemID(index))
		}
		if emptyLabel != nil {
			if len(filtered) == 0 {
				emptyLabel.Show()
			} else {
				emptyLabel.Hide()
			}
		}
		updateSelectionCount()
	}
	searchEntry.OnChanged = func(string) { applyFilters() }
	statusFilter.OnChanged = func(string) { applyFilters() }

	updateRows := func(rows []wsl.Container) {
		allRows = append([]wsl.Container(nil), rows...)
		availableIDs := make(map[string]struct{}, len(rows))
		for _, row := range rows {
			availableIDs[row.ID] = struct{}{}
		}
		for id := range selectedIDs {
			if _, exists := availableIDs[id]; !exists {
				delete(selectedIDs, id)
			}
		}
		if selectedID != "" {
			if _, exists := availableIDs[selectedID]; !exists {
				selectedID = ""
			}
		}
		applyFilters()
	}

	var refreshTimer *time.Timer
	var btnRefresh *widget.Button
	refresh := func(reportErrors bool) {
		if refreshTimer != nil {
			refreshTimer.Stop()
		}
		refreshTimer = time.AfterFunc(100*time.Millisecond, func() {
			safeUI(func() { setRefreshButtonLoading(btnRefresh, i18n.T("containers.refresh"), true) })
			defer safeUI(func() { setRefreshButtonLoading(btnRefresh, i18n.T("containers.refresh"), false) })
			select {
			case <-wsl.AppContext().Done():
				return
			default:
			}
			wsl.CDInvalidateContainersCache()
			containers, err := wsl.ListContainers(true)
			if err != nil {
				if reportErrors {
					safeUI(func() {
						showErrorDialog(win, i18n.T("containers.refresh_error", localizedWslError(err)))
					})
				}
				return
			}
			safeUI(func() { updateRows(containers) })
		})
	}

	containerList.OnSelected = func(id widget.ListItemID) {
		row, ok := data.getRow(int(id))
		if !ok {
			return
		}
		selectedID = row.ID
		updateSelectionCount()
	}

	asyncAction := func(targetID string, action func(context.Context, *OperationManager) error, opType OperationType) {
		go func() {
			select {
			case <-wsl.AppContext().Done():
				return
			default:
			}
			ctx, cancel := context.WithCancel(wsl.AppContext())
			defer cancel()
			var wg sync.WaitGroup

			safeUI(func() {
				progressBar.SetCancelHandler(func() { cancel() })
				progressBar.SetCloseHandler(func() {
					safeUI(func() {
						progressBar.Hide()
						containerList.Refresh()
					})
				})
			})

			opID, started := opManager.StartOperation(targetID, opType)
			if !started {
				safeUI(func() {
					showAppInfo(
						win,
						i18n.T("containers.operation_in_progress_title"),
						i18n.T("containers.operation_in_progress"),
					)
				})
				return
			}

			progressTicker := time.NewTicker(TickerProgress)
			defer progressTicker.Stop()
			wg.Add(1)
			go func() {
				defer wg.Done()
				for {
					select {
					case <-progressTicker.C:
						currentOp := opManager.GetOperation(opID)
						if currentOp != nil {
							currentOp.Progress += 0.05
							if currentOp.Progress > 0.95 {
								currentOp.Progress = 0.95
							}
							opManager.SetOperation(opID, currentOp)
						}
					case <-ctx.Done():
						return
					case <-wsl.AppContext().Done():
						return
					}
				}
			}()

			err := action(ctx, opManager)
			if err != nil {
				opManager.FinishOperation(opID, false, err.Error())
			} else {
				currentOp := opManager.GetOperation(opID)
				if currentOp != nil {
					currentOp.Progress = 1.0
					currentOp.Status = i18n.T("op.done")
					opManager.SetOperation(opID, currentOp)
				}
				opManager.FinishOperation(opID, true, "")
			}

			cancel()
			wg.Wait()
			containers, listErr := wsl.ListContainers(true)
			if listErr == nil {
				safeUI(func() { updateRows(containers) })
			}
		}()
	}

	showConfirm := func(title, message string, onConfirm func()) {
		confirmDialog := dialog.NewCustomConfirm(
			title,
			i18n.T("dialogs.ok"),
			i18n.T("dialogs.cancel"),
			widget.NewLabel(message),
			func(ok bool) {
				if ok {
					onConfirm()
				}
			},
			win,
		)
		confirmDialog.Resize(fyne.NewSize(420, 180))
		confirmDialog.Show()
	}
	showSelectFirst := func() {
		showAppInfo(win, i18n.T("containers.select_first_title"), i18n.T("containers.select_first"))
	}
	selectedForAction := func() []wsl.Container {
		return selectedContainersFromRows(allRows, selectedIDs, selectedID)
	}

	selectVisibleButton := widget.NewButton(i18n.T("containers.select_visible"), func() {
		selectedID = ""
		visible := data.getRows()
		if len(visible) == 0 {
			return
		}
		allVisibleSelected := true
		for _, row := range visible {
			if _, ok := selectedIDs[row.ID]; !ok {
				allVisibleSelected = false
				break
			}
		}
		for _, row := range visible {
			if allVisibleSelected {
				delete(selectedIDs, row.ID)
			} else {
				selectedIDs[row.ID] = struct{}{}
			}
		}
		updateSelectionCount()
		containerList.Refresh()
	})
	clearSelectionButton := widget.NewButton(i18n.T("containers.clear_selection"), func() {
		clear(selectedIDs)
		selectedID = ""
		updateSelectionCount()
		containerList.UnselectAll()
		containerList.Refresh()
	})
	btnRefresh = widget.NewButton(i18n.T("containers.refresh"), func() { refresh(true) })

	startButton := widget.NewButton(i18n.T("containers.start"), func() {
		selected := selectedForAction()
		if len(selected) == 0 {
			showSelectFirst()
			return
		}
		stopped := stoppedContainers(selected)
		if len(stopped) == 0 {
			showAppInfo(win, i18n.T("containers.no_action_title"), i18n.T("containers.no_stopped_selected"))
			return
		}
		asyncAction(selectedContainerID(selected), func(ctx context.Context, _ *OperationManager) error {
			return runContainerOperations(ctx, stopped, wsl.StartContainerContext)
		}, OpStart)
	})
	stopButton := widget.NewButton(i18n.T("containers.stop"), func() {
		selected := selectedForAction()
		if len(selected) == 0 {
			showSelectFirst()
			return
		}
		running := runningContainers(selected)
		if len(running) == 0 {
			showAppInfo(win, i18n.T("containers.no_action_title"), i18n.T("containers.no_running_selected"))
			return
		}
		asyncAction(selectedContainerID(selected), func(ctx context.Context, _ *OperationManager) error {
			return runContainerOperations(ctx, running, wsl.StopContainerContext)
		}, OpStop)
	})
	restartButton := widget.NewButton(i18n.T("containers.restart"), func() {
		selected := selectedForAction()
		if len(selected) == 0 {
			showSelectFirst()
			return
		}
		running := runningContainers(selected)
		if len(running) == 0 {
			showAppInfo(win, i18n.T("containers.no_action_title"), i18n.T("containers.no_running_selected"))
			return
		}
		restartContainer := func(ctx context.Context, id string, progress *OperationManager) error {
			if progress != nil {
				progress.UpdateOperation(id, 0.1, i18n.T("containers.progress_stop"))
			}
			if err := waitForOperation(ctx, SleepOperation); err != nil {
				return err
			}
			if err := wsl.StopContainerContext(ctx, id); err != nil {
				return fmt.Errorf("%s: %w", i18n.T("containers.err_stop_container", id), err)
			}
			if progress != nil {
				progress.UpdateOperation(id, 0.5, i18n.T("containers.progress_start"))
			}
			if err := waitForOperation(ctx, SleepOperation); err != nil {
				return err
			}
			if err := wsl.StartContainerContext(ctx, id); err != nil {
				return fmt.Errorf("%s: %w", i18n.T("containers.err_start_container", id), err)
			}
			return nil
		}
		asyncAction(selectedContainerID(selected), func(ctx context.Context, progress *OperationManager) error {
			return runContainerOperations(ctx, running, func(ctx context.Context, id string) error {
				return restartContainer(ctx, id, progress)
			})
		}, OpRestart)
	})
	removeButton := widget.NewButton(i18n.T("containers.remove"), func() {
		selected := selectedForAction()
		if len(selected) == 0 {
			showSelectFirst()
			return
		}
		confirmMessage := i18n.T("containers.confirm_remove", selected[0].ID)
		if len(selected) > 1 {
			confirmMessage = i18n.T("containers.confirm_remove_selected", len(selected))
		}
		showConfirm(i18n.T("containers.remove_title"), confirmMessage, func() {
			asyncAction(selectedContainerID(selected), func(ctx context.Context, _ *OperationManager) error {
				return runContainerOperations(ctx, selected, wsl.RemoveContainerContext)
			}, OpRemove)
		})
	})

	buildButton := widget.NewButton(i18n.T("containers.build"), func() {
		radio := widget.NewRadioGroup([]string{i18n.T("containers.build_full"), i18n.T("containers.build_only_run")}, nil)
		radio.Horizontal = true
		radio.SetSelected(i18n.T("containers.build_full"))
		content := fyne.NewContainerWithLayout(
			layout.NewVBoxLayout(),
			widget.NewLabel(i18n.T("containers.build_mode")),
			radio,
		)
		dlg := dialog.NewCustomConfirm(
			i18n.T("containers.build_title"),
			i18n.T("containers.build"),
			i18n.T("dialogs.cancel"),
			content,
			func(ok bool) {
				if !ok {
					return
				}
				go func() {
					select {
					case <-wsl.AppContext().Done():
						return
					default:
					}
					opID, started := opManager.StartOperation("build", OpBuild)
					if !started {
						safeUI(func() {
							showAppInfo(
								win,
								i18n.T("containers.operation_in_progress_title"),
								i18n.T("containers.operation_in_progress"),
							)
						})
						return
					}
					buildMode := radio.Selected == i18n.T("containers.build_full")
					wsl.InvalidateWSLCache()
					ctx, cancel := context.WithCancel(wsl.AppContext())
					defer cancel()
					safeUI(func() {
						progressBar.SetCancelHandler(func() { cancel() })
						progressBar.SetCloseHandler(func() {
							safeUI(func() {
								progressBar.Hide()
								containerList.Refresh()
							})
						})
						progressBar.Show("build", OpBuild)
					})

					wsl.ResetBuildProgress()
					var outMu sync.Mutex
					var outTail []string
					lastPhaseUpdate := time.Now()
					onLine := func(line string) {
						if strings.Contains(line, "BUILDKIT_READY") {
							refreshStatusTab()
						}
						outMu.Lock()
						outTail = append(outTail, line)
						if len(outTail) > 200 {
							outTail = outTail[len(outTail)-200:]
						}
						recent := strings.Join(outTail, "\n")
						outMu.Unlock()
						if time.Since(lastPhaseUpdate) < 500*time.Millisecond {
							return
						}
						lastPhaseUpdate = time.Now()
						phase := wsl.DetectBuildPhase(recent)
						currentOp := opManager.GetOperation(opID)
						if currentOp == nil || currentOp.Finished {
							return
						}
						if phase.Progress > currentOp.Progress {
							currentOp.Progress = phase.Progress
						}
						if currentOp.Progress > 0.95 {
							currentOp.Progress = 0.95
						}
						currentOp.Status = wsl.FormatBuildStatus(phase)
						opManager.SetOperation(opID, currentOp)
					}

					var out string
					var err error
					if buildMode {
						defer refreshStatusTab()
						out, err = wsl.BuildAndRunProject(ctx, onLine)
					} else {
						out, err = wsl.RunProject(ctx, onLine)
					}
					if out != "" {
						lines := strings.Split(out, "\n")
						start := 0
						if len(lines) > 20 {
							start = len(lines) - 20
						}
						recentOutput := strings.Join(lines[start:], "\n")
						phase := wsl.DetectBuildPhase(recentOutput)
						opManager.UpdateOperation("build", phase.Progress, wsl.FormatBuildStatus(phase))
					}
					if err != nil {
						errorText := err.Error()
						var buildErr *wsl.BuildError
						if !errors.As(err, &buildErr) {
							if cleanedOutput := strings.TrimSpace(wsl.CleanWSLUserOutput(out)); cleanedOutput != "" && !strings.Contains(errorText, cleanedOutput) {
								outputLines := strings.Split(cleanedOutput, "\n")
								if len(outputLines) > 30 {
									outputLines = outputLines[len(outputLines)-30:]
								}
								errorText += "\n\n" + i18n.T("containers.build_output_tail") + "\n" + strings.Join(outputLines, "\n")
							}
						}
						opManager.FinishOperationWithStatus(opID, false, errorText, i18n.T("build_phase.error"))
						safeUI(func() { showBuildErrorDialog(win, errorText) })
					} else {
						currentOp := opManager.GetOperation(opID)
						if currentOp != nil {
							currentOp.Progress = 1.0
							currentOp.Status = i18n.T("containers.build_done")
							opManager.SetOperation(opID, currentOp)
						}
						opManager.FinishOperation(opID, true, "")
					}
					containers, _ := wsl.ListContainers(true)
					safeUI(func() { updateRows(containers) })
				}()
			},
			win,
		)
		dlg.Show()
	})

	emptyLabel = widget.NewLabel(i18n.T("containers.no_results"))
	emptyLabel.Alignment = fyne.TextAlignCenter
	emptyLabel.Hide()

	listPane := container.NewBorder(header, nil, nil, nil, container.NewStack(containerList, emptyLabel))

	filterRow := container.NewBorder(nil, nil, nil, statusFilter, searchEntry)
	actionRow := container.NewAdaptiveGrid(5, startButton, stopButton, restartButton, removeButton, buildButton)
	selectionRow := container.NewHBox(selectedCount, selectVisibleButton, clearSelectionButton, btnRefresh)
	summaryRow := container.NewHBox(summaryTotal, summaryRunning, summaryStopped)
	topBar := container.NewVBox(
		progressBar.Widget(),
		summaryRow,
		actionRow,
		filterRow,
		selectionRow,
	)

	registerPassiveTabNamed(i18n.T("tabs.containers"), nil, func() {
		if refreshTimer != nil {
			refreshTimer.Stop()
		}
	})
	refresh(false)

	return withResponsiveScroll(container.NewBorder(topBar, nil, nil, nil, listPane))
}

func showErrorDialog(win fyne.Window, errMsg string) {
	showErrorDialogWithTitle(win, i18n.T("dialogs.error"), errMsg)
}

func showBuildErrorDialog(win fyne.Window, errMsg string) {
	showErrorDialogWithTitle(win, i18n.T("containers.build_error_title"), errMsg)
}

func showErrorDialogWithTitle(win fyne.Window, title, errMsg string) {
	entry := widget.NewMultiLineEntry()
	entry.SetText(errMsg)
	entry.Disable()
	entry.Wrapping = fyne.TextWrapWord

	scroll := container.NewScroll(entry)
	scroll.SetMinSize(fyne.NewSize(600, 400))

	dlg := dialog.NewCustom(title, i18n.T("dialogs.ok"), scroll, win)
	dlg.Resize(fyne.NewSize(650, 450))
	dlg.Show()
}

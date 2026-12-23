package ui

import (
	"containerd-ui/i18n"
	"containerd-ui/wsl"
	"context"
	"sort"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/widget"
)

type volumeSortField uint8

const (
	sortVolumesByName volumeSortField = iota
	sortVolumesByDriver
	sortVolumesByMountpoint
	sortVolumesBySize
)

func BuildVolumesTab(win fyne.Window) fyne.CanvasObject {
	var volumes []wsl.Volume
	var visibleVolumes []int
	var volumeLoadGeneration uint64
	selectedName := ""
	selectedIsBindMount := false
	selectionGuard := false
	operationInProgress := false
	refreshInProgress := false
	sortField := sortVolumesByName
	sortAscending := true

	var volumeList *widget.List
	var summaryLabel *widget.Label
	var btnRemove *widget.Button
	var btnDetails *widget.Button
	var btnCopyMount *widget.Button
	var btnRefresh *widget.Button

	searchEntry := widget.NewEntry()
	searchEntry.PlaceHolder = i18n.T("volumes.search_placeholder")
	filterAll := i18n.T("volumes.filter_all")
	filterNamed := i18n.T("volumes.filter_named")
	filterBind := i18n.T("volumes.filter_bind")
	filterSelect := widget.NewSelect([]string{filterAll, filterNamed, filterBind}, nil)
	filterSelect.SetSelected(filterAll)

	sortVolumes := func() {
		sort.SliceStable(volumes, func(left, right int) bool {
			var comparison int
			switch sortField {
			case sortVolumesByName:
				comparison = strings.Compare(strings.ToLower(volumes[left].Name), strings.ToLower(volumes[right].Name))
			case sortVolumesByDriver:
				comparison = strings.Compare(strings.ToLower(volumes[left].Driver), strings.ToLower(volumes[right].Driver))
			case sortVolumesByMountpoint:
				comparison = strings.Compare(strings.ToLower(volumes[left].Mountpoint), strings.ToLower(volumes[right].Mountpoint))
			case sortVolumesBySize:
				leftSize, leftOK := sizeSortValue(volumes[left].Size)
				rightSize, rightOK := sizeSortValue(volumes[right].Size)
				if leftOK && rightOK {
					if leftSize < rightSize {
						comparison = -1
					} else if leftSize > rightSize {
						comparison = 1
					}
				} else if leftOK {
					comparison = -1
				} else if rightOK {
					comparison = 1
				} else {
					comparison = strings.Compare(strings.ToLower(volumes[left].Size), strings.ToLower(volumes[right].Size))
				}
			}
			if sortAscending {
				return comparison < 0
			}
			return comparison > 0
		})
	}

	volumeList = widget.NewList(
		func() int { return len(visibleVolumes) },
		func() fyne.CanvasObject {
			labels := make([]fyne.CanvasObject, 4)
			for i := range labels {
				label := widget.NewLabel("")
				label.Wrapping = fyne.TextTruncate
				labels[i] = label
			}
			return container.NewGridWithColumns(4, labels...)
		},
		func(id widget.ListItemID, object fyne.CanvasObject) {
			if id < 0 || id >= len(visibleVolumes) {
				return
			}
			volumeIndex := visibleVolumes[id]
			if volumeIndex < 0 || volumeIndex >= len(volumes) {
				return
			}
			v := volumes[volumeIndex]
			labels := object.(*fyne.Container).Objects
			name := truncateVolumeText(v.Name, 35, false)
			mount := truncateVolumeText(v.Mountpoint, 45, true)
			volumeType := v.Type
			if volumeType == "" {
				volumeType = v.Driver
			}
			values := []string{name, volumeType, mount, v.Size}
			for i, value := range values {
				labels[i].(*widget.Label).SetText(value)
			}
		},
	)

	updateButtonState := func() {
		selected := selectedName != ""
		if btnRemove != nil {
			if !selected || selectedIsBindMount || operationInProgress {
				btnRemove.Disable()
			} else {
				btnRemove.Enable()
			}
		}
		if btnDetails != nil {
			if !selected || operationInProgress {
				btnDetails.Disable()
			} else {
				btnDetails.Enable()
			}
		}
		if btnCopyMount != nil {
			if !selected || operationInProgress {
				btnCopyMount.Disable()
			} else {
				btnCopyMount.Enable()
			}
		}
		if btnRefresh != nil {
			if operationInProgress || refreshInProgress {
				btnRefresh.Disable()
			} else {
				btnRefresh.Enable()
			}
		}
	}

	clearSelection := func() {
		selectionGuard = true
		volumeList.UnselectAll()
		selectionGuard = false
		selectedName = ""
		selectedIsBindMount = false
		updateButtonState()
	}

	rebuildVisible := func() {
		query := strings.ToLower(strings.TrimSpace(searchEntry.Text))
		filter := filterSelect.Selected
		visibleVolumes = visibleVolumes[:0]
		bindCount := 0
		for index, volume := range volumes {
			isBind := isVolumeBindMount(volume)
			if isBind {
				bindCount++
			}
			if filter == filterNamed && isBind {
				continue
			}
			if filter == filterBind && !isBind {
				continue
			}
			searchable := strings.ToLower(strings.Join([]string{
				volume.Name,
				volume.Driver,
				volume.Type,
				volume.Mountpoint,
				volume.Size,
			}, " "))
			if query == "" || strings.Contains(searchable, query) {
				visibleVolumes = append(visibleVolumes, index)
			}
		}

		if summaryLabel != nil {
			summaryLabel.SetText(i18n.T("volumes.summary", len(volumes), len(visibleVolumes), bindCount))
		}

		selectionVisible := false
		selectedVisibleIndex := -1
		for visibleIndex, volumeIndex := range visibleVolumes {
			if volumes[volumeIndex].Name == selectedName {
				selectionVisible = true
				selectedVisibleIndex = visibleIndex
				selectedIsBindMount = isVolumeBindMount(volumes[volumeIndex])
				break
			}
		}
		if !selectionVisible && selectedName != "" {
			selectedName = ""
			selectedIsBindMount = false
		}

		selectionGuard = true
		volumeList.UnselectAll()
		volumeList.Refresh()
		if selectedVisibleIndex >= 0 {
			volumeList.Select(widget.ListItemID(selectedVisibleIndex))
		}
		selectionGuard = false
		updateButtonState()
	}

	var sortHeaders []struct {
		button *widget.Button
		title  string
	}
	makeSortHeader := func(title string, field volumeSortField) fyne.CanvasObject {
		button := widget.NewButton(title, nil)
		button.Alignment = widget.ButtonAlignLeading
		button.Importance = widget.LowImportance
		sortHeaders = append(sortHeaders, struct {
			button *widget.Button
			title  string
		}{button: button, title: title})
		button.OnTapped = func() {
			if sortField == field {
				sortAscending = !sortAscending
			} else {
				sortField = field
				sortAscending = true
			}
			for _, header := range sortHeaders {
				header.button.SetText(header.title)
			}
			direction := " ↓"
			if sortAscending {
				direction = " ↑"
			}
			button.SetText(title + direction)
			sortVolumes()
			rebuildVisible()
		}
		return button
	}

	header := container.NewGridWithColumns(4,
		makeSortHeader(i18n.T("volumes.header_name"), sortVolumesByName),
		makeSortHeader(i18n.T("volumes.header_type"), sortVolumesByDriver),
		makeSortHeader(i18n.T("volumes.header_mount"), sortVolumesByMountpoint),
		makeSortHeader(i18n.T("volumes.header_size"), sortVolumesBySize),
	)
	sortHeaders[0].button.SetText(sortHeaders[0].title + " ↑")

	loadVolumes := func(data []wsl.Volume) {
		volumeLoadGeneration++
		generation := volumeLoadGeneration
		volumes = append([]wsl.Volume(nil), data...)
		sortVolumes()
		for index := range volumes {
			volumes[index].Size = volumeDisplaySize(volumes[index], "...")
		}
		rebuildVisible()
		snapshot := append([]wsl.Volume(nil), volumes...)
		go func() {
			ctx, cancel := context.WithCancel(wsl.AppContext())
			defer cancel()
			sizes, sizeErr := wsl.GetVolumeSizes(ctx, snapshot)
			if ctx.Err() != nil {
				return
			}
			safeUI(func() {
				if generation != volumeLoadGeneration {
					return
				}
				for index := range volumes {
					volumes[index].Size = volumeDisplaySize(volumes[index], sizes[volumes[index].Name])
				}
				sortVolumes()
				rebuildVisible()
				if sizeErr != nil {
					showAppError(win, sizeErr)
				}
			})
		}()
	}

	findSelectedVolume := func() (wsl.Volume, bool) {
		for _, volume := range volumes {
			if volume.Name == selectedName {
				return volume, true
			}
		}
		return wsl.Volume{}, false
	}

	btnRemove = widget.NewButton(i18n.T("volumes.remove"), func() {
		volume, ok := findSelectedVolume()
		if !ok || isVolumeBindMount(volume) || operationInProgress {
			return
		}
		volumeName := volume.Name
		confirmDialog := dialog.NewCustomConfirm(
			i18n.T("volumes.remove_title"),
			i18n.T("dialogs.ok"),
			i18n.T("dialogs.cancel"),
			widget.NewLabel(i18n.T("volumes.confirm_remove", volumeName)),
			func(confirmed bool) {
				if !confirmed {
					return
				}
				operationInProgress = true
				updateButtonState()
				go func() {
					removeErr := wsl.RemoveVolume(volumeName)
					data, listErr := wsl.ListVolumes()
					safeUI(func() {
						operationInProgress = false
						if listErr == nil {
							if removeErr == nil {
								selectedName = ""
								selectedIsBindMount = false
							}
							loadVolumes(data)
						} else if removeErr == nil {
							for index, current := range volumes {
								if current.Name == volumeName {
									volumes = append(volumes[:index], volumes[index+1:]...)
									break
								}
							}
							selectedName = ""
							selectedIsBindMount = false
							rebuildVisible()
						} else {
							updateButtonState()
						}
						if removeErr != nil {
							showAppError(win, removeErr)
						} else if listErr != nil {
							showAppError(win, listErr)
						}
					})
				}()
			},
			win,
		)
		confirmDialog.Resize(fyne.NewSize(500, 180))
		confirmDialog.Show()
	})
	btnRemove.Disable()

	btnDetails = widget.NewButton(i18n.T("volumes.details"), func() {
		volume, ok := findSelectedVolume()
		if !ok {
			return
		}
		volumeType := volume.Type
		if volumeType == "" {
			volumeType = volume.Driver
		}
		kind := i18n.T("volumes.kind_named")
		if isVolumeBindMount(volume) {
			kind = i18n.T("volumes.kind_bind")
		}
		content := strings.Join([]string{
			i18n.T("volumes.name") + ": " + volume.Name,
			i18n.T("volumes.details_kind") + ": " + kind,
			i18n.T("volumes.header_type") + ": " + volumeType,
			i18n.T("volumes.driver") + ": " + volume.Driver,
			i18n.T("volumes.mountpoint") + ": " + volume.Mountpoint,
			i18n.T("volumes.size") + ": " + volume.Size,
		}, "\n")
		showAppInfo(win, i18n.T("volumes.details"), content)
	})
	btnDetails.Disable()

	btnCopyMount = widget.NewButton(i18n.T("volumes.copy_mountpoint"), func() {
		volume, ok := findSelectedVolume()
		if !ok || strings.TrimSpace(volume.Mountpoint) == "" {
			return
		}
		win.Clipboard().SetContent(volume.Mountpoint)
		showAppInfo(win, i18n.T("volumes.copy_mountpoint"), i18n.T("volumes.copy_success"))
	})
	btnCopyMount.Disable()

	var refreshTimer *time.Timer
	var lastRefresh time.Time
	btnRefresh = widget.NewButton(i18n.T("volumes.refresh"), nil)
	refresh := func() {
		if operationInProgress || refreshInProgress || time.Since(lastRefresh) < 2*time.Second {
			return
		}
		lastRefresh = time.Now()
		if refreshTimer != nil {
			refreshTimer.Stop()
		}
		refreshInProgress = true
		updateButtonState()
		refreshTimer = time.AfterFunc(DebounceVolumeRefresh, func() {
			safeUI(func() {
				setRefreshButtonLoading(btnRefresh, i18n.T("volumes.refresh"), true)
			})
			select {
			case <-wsl.AppContext().Done():
				safeUI(func() {
					refreshInProgress = false
					setRefreshButtonLoading(btnRefresh, i18n.T("volumes.refresh"), false)
					updateButtonState()
				})
				return
			default:
			}
			data, err := wsl.ListVolumes()
			safeUI(func() {
				refreshInProgress = false
				setRefreshButtonLoading(btnRefresh, i18n.T("volumes.refresh"), false)
				if err != nil {
					showAppError(win, err)
				} else {
					loadVolumes(data)
				}
				updateButtonState()
			})
		})
	}
	btnRefresh.OnTapped = refresh

	volumeList.OnSelected = func(id widget.ListItemID) {
		if selectionGuard || id < 0 || id >= len(visibleVolumes) {
			return
		}
		volumeIndex := visibleVolumes[id]
		if volumeIndex < 0 || volumeIndex >= len(volumes) {
			return
		}
		selectedName = strings.TrimSpace(volumes[volumeIndex].Name)
		selectedIsBindMount = isVolumeBindMount(volumes[volumeIndex])
		updateButtonState()
	}
	volumeList.OnUnselected = func(_ widget.ListItemID) {
		if selectionGuard {
			return
		}
		selectedName = ""
		selectedIsBindMount = false
		updateButtonState()
	}

	searchEntry.OnChanged = func(string) {
		clearSelection()
		rebuildVisible()
	}
	filterSelect.OnChanged = func(string) {
		clearSelection()
		rebuildVisible()
	}

	summaryLabel = widget.NewLabel(i18n.T("volumes.summary", 0, 0, 0))
	searchBar := container.NewBorder(nil, nil, nil, summaryLabel, searchEntry)
	filterBar := container.NewHBox(widget.NewLabel(i18n.T("volumes.filter_label")), filterSelect)
	actions := container.NewHBox(btnRemove, btnDetails, btnCopyMount, btnRefresh)
	topBar := container.NewVBox(searchBar, filterBar, actions)

	registerPassiveTabNamed(i18n.T("tabs.volumes"), nil, func() {
		if refreshTimer != nil {
			refreshTimer.Stop()
		}
		volumeLoadGeneration++
	})
	refresh()

	return withResponsiveScroll(container.NewBorder(topBar, nil, nil, nil, container.NewBorder(header, nil, nil, nil, volumeList)))
}

func isVolumeBindMount(volume wsl.Volume) bool {
	return volume.IsBindMount || strings.EqualFold(volume.Type, "bind") || strings.EqualFold(volume.Driver, "bind")
}

func volumeDisplaySize(volume wsl.Volume, measuredSize string) string {
	if isVolumeBindMount(volume) {
		return "0"
	}
	if measuredSize != "" {
		return measuredSize
	}
	return "—"
}

func truncateVolumeText(text string, maxRunes int, keepSuffix bool) string {
	runes := []rune(text)
	if len(runes) <= maxRunes {
		return text
	}
	const ellipsis = "..."
	visibleRunes := maxRunes - len([]rune(ellipsis))
	if visibleRunes <= 0 {
		return ellipsis
	}
	if keepSuffix {
		return ellipsis + string(runes[len(runes)-visibleRunes:])
	}
	return string(runes[:visibleRunes]) + ellipsis
}

package ui

import (
	"containerd-ui/i18n"
	"containerd-ui/wsl"
	"sort"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/widget"
)

type imageSortField uint8

const (
	sortImagesByID imageSortField = iota
	sortImagesByRepository
	sortImagesByTag
	sortImagesBySize
	sortImagesByCreated
)

func BuildImagesTab(win fyne.Window) fyne.CanvasObject {
	var images []wsl.Image
	var visibleImages []int
	selectedID := ""
	selectedImageRef := ""
	sortField := sortImagesByRepository
	sortAscending := true
	operationInProgress := false
	refreshInProgress := false
	selectionGuard := false

	var imageList *widget.List
	var summaryLabel *widget.Label
	var btnRemove *widget.Button
	var btnUpdate *widget.Button
	var btnCopyRef *widget.Button
	var btnRefresh *widget.Button

	sortImages := func() {
		sort.SliceStable(images, func(left, right int) bool {
			var comparison int
			switch sortField {
			case sortImagesByID:
				comparison = strings.Compare(strings.ToLower(images[left].ID), strings.ToLower(images[right].ID))
			case sortImagesByRepository:
				comparison = strings.Compare(strings.ToLower(images[left].Repository), strings.ToLower(images[right].Repository))
			case sortImagesByTag:
				comparison = strings.Compare(strings.ToLower(images[left].Tag), strings.ToLower(images[right].Tag))
			case sortImagesBySize:
				leftSize, leftOK := sizeSortValue(images[left].Size)
				rightSize, rightOK := sizeSortValue(images[right].Size)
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
					comparison = strings.Compare(strings.ToLower(images[left].Size), strings.ToLower(images[right].Size))
				}
			case sortImagesByCreated:
				comparison = strings.Compare(images[left].CreatedAt, images[right].CreatedAt)
			}
			if sortAscending {
				return comparison < 0
			}
			return comparison > 0
		})
	}

	searchEntry := widget.NewEntry()
	searchEntry.PlaceHolder = i18n.T("images.search_placeholder")
	filterAll := i18n.T("images.filter_all")
	filterTagged := i18n.T("images.filter_tagged")
	filterDangling := i18n.T("images.filter_dangling")
	filterSelect := widget.NewSelect([]string{filterAll, filterTagged, filterDangling}, nil)
	filterSelect.SetSelected(filterAll)

	imageList = widget.NewList(
		func() int { return len(visibleImages) },
		func() fyne.CanvasObject {
			labels := make([]fyne.CanvasObject, 5)
			for i := range labels {
				label := widget.NewLabel("")
				label.Wrapping = fyne.TextTruncate
				labels[i] = label
			}
			return container.NewGridWithColumns(5, labels...)
		},
		func(id widget.ListItemID, object fyne.CanvasObject) {
			if id < 0 || id >= len(visibleImages) {
				return
			}
			imageIndex := visibleImages[id]
			if imageIndex < 0 || imageIndex >= len(images) {
				return
			}
			img := images[imageIndex]
			labels := object.(*fyne.Container).Objects
			values := []string{
				img.ID,
				truncateImageText(img.Repository, 42),
				img.Tag,
				img.Size,
				wsl.FormatDateShort(img.CreatedAt),
			}
			for i, value := range values {
				labels[i].(*widget.Label).SetText(value)
			}
		},
	)

	updateButtonState := func() {
		selected := selectedID != ""
		if btnRemove != nil {
			if !selected || operationInProgress {
				btnRemove.Disable()
			} else {
				btnRemove.Enable()
			}
		}
		if btnUpdate != nil {
			if selectedImageRef == "" || operationInProgress {
				btnUpdate.Disable()
			} else {
				btnUpdate.Enable()
			}
		}
		if btnCopyRef != nil {
			if !selected || operationInProgress {
				btnCopyRef.Disable()
			} else {
				btnCopyRef.Enable()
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
		imageList.UnselectAll()
		selectionGuard = false
		selectedID = ""
		selectedImageRef = ""
		updateButtonState()
	}

	rebuildVisible := func() {
		query := strings.ToLower(strings.TrimSpace(searchEntry.Text))
		filter := filterSelect.Selected
		visibleImages = visibleImages[:0]
		danglingCount := 0
		for index, img := range images {
			dangling := isDanglingImage(img)
			if dangling {
				danglingCount++
			}
			if filter == filterTagged && dangling {
				continue
			}
			if filter == filterDangling && !dangling {
				continue
			}
			searchable := strings.ToLower(strings.Join([]string{
				img.ID,
				img.Repository,
				img.Tag,
				img.Size,
				img.CreatedAt,
			}, " "))
			if query == "" || strings.Contains(searchable, query) {
				visibleImages = append(visibleImages, index)
			}
		}

		if summaryLabel != nil {
			summaryLabel.SetText(i18n.T("images.summary", len(images), len(visibleImages), danglingCount))
		}

		selectionVisible := false
		selectedVisibleIndex := -1
		for visibleIndex, imageIndex := range visibleImages {
			if images[imageIndex].ID == selectedID {
				selectionVisible = true
				selectedVisibleIndex = visibleIndex
				break
			}
		}
		if !selectionVisible && selectedID != "" {
			selectedID = ""
			selectedImageRef = ""
		}

		selectionGuard = true
		imageList.UnselectAll()
		imageList.Refresh()
		if selectedVisibleIndex >= 0 {
			imageList.Select(widget.ListItemID(selectedVisibleIndex))
		}
		selectionGuard = false
		updateButtonState()
	}

	var sortHeaders []struct {
		button *widget.Button
		title  string
	}
	makeSortHeader := func(title string, field imageSortField) fyne.CanvasObject {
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
			sortImages()
			rebuildVisible()
		}
		return button
	}

	header := container.NewGridWithColumns(5,
		makeSortHeader(i18n.T("images.id"), sortImagesByID),
		makeSortHeader(i18n.T("images.repository"), sortImagesByRepository),
		makeSortHeader(i18n.T("images.tag"), sortImagesByTag),
		makeSortHeader(i18n.T("images.size"), sortImagesBySize),
		makeSortHeader(i18n.T("images.created"), sortImagesByCreated),
	)
	sortHeaders[1].button.SetText(sortHeaders[1].title + " ↑")

	findSelectedImage := func() (wsl.Image, bool) {
		for _, img := range images {
			if img.ID == selectedID {
				return img, true
			}
		}
		return wsl.Image{}, false
	}

	imageList.OnSelected = func(id widget.ListItemID) {
		if selectionGuard || id < 0 || id >= len(visibleImages) {
			return
		}
		imageIndex := visibleImages[id]
		if imageIndex < 0 || imageIndex >= len(images) {
			return
		}
		selectedID = images[imageIndex].ID
		selectedImageRef, _ = imagePullReference(images[imageIndex])
		updateButtonState()
	}
	imageList.OnUnselected = func(_ widget.ListItemID) {
		if selectionGuard {
			return
		}
		selectedID = ""
		selectedImageRef = ""
		updateButtonState()
	}

	btnRemove = widget.NewButton(i18n.T("images.remove"), func() {
		img, ok := findSelectedImage()
		if !ok || operationInProgress {
			return
		}
		imageID := img.ID
		confirmDialog := dialog.NewCustomConfirm(
			i18n.T("images.remove"),
			i18n.T("dialogs.ok"),
			i18n.T("dialogs.cancel"),
			widget.NewLabel(i18n.T("images.confirm_remove", imageID)),
			func(confirmed bool) {
				if !confirmed {
					return
				}
				operationInProgress = true
				updateButtonState()
				go func() {
					removeErr := wsl.RemoveImage(imageID)
					if removeErr == nil {
						wsl.ClearImageSizeCache()
					}
					data, listErr := wsl.ListImages()
					safeUI(func() {
						operationInProgress = false
						if listErr == nil {
							images = data
							if removeErr == nil {
								selectedID = ""
								selectedImageRef = ""
							}
							sortImages()
							rebuildVisible()
						} else if removeErr == nil {
							for index, current := range images {
								if current.ID == imageID {
									images = append(images[:index], images[index+1:]...)
									break
								}
							}
							selectedID = ""
							selectedImageRef = ""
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

	btnUpdate = widget.NewButton(i18n.T("images.update"), func() {
		imageRef := selectedImageRef
		if imageRef == "" || operationInProgress {
			return
		}
		operationInProgress = true
		updateButtonState()
		btnUpdate.SetText(i18n.T("images.updating"))
		go func() {
			err := wsl.UpdateImageContext(wsl.AppContext(), imageRef)
			var updatedImages []wsl.Image
			if err == nil {
				updatedImages, err = wsl.ListImages()
			}
			safeUI(func() {
				operationInProgress = false
				btnUpdate.SetText(i18n.T("images.update"))
				if err == nil {
					images = updatedImages
					selectedID = ""
					selectedImageRef = ""
					for _, img := range images {
						if ref, ok := imagePullReference(img); ok && ref == imageRef {
							selectedID = img.ID
							selectedImageRef = imageRef
							break
						}
					}
					sortImages()
					rebuildVisible()
				} else {
					updateButtonState()
					showAppError(win, err)
				}
			})
		}()
	})
	btnUpdate.Disable()

	btnCopyRef = widget.NewButton(i18n.T("images.copy_reference"), func() {
		img, ok := findSelectedImage()
		if !ok {
			return
		}
		value, hasReference := imagePullReference(img)
		if !hasReference {
			value = img.ID
		}
		win.Clipboard().SetContent(value)
		showAppInfo(win, i18n.T("images.copy_reference"), i18n.T("images.copy_success"))
	})
	btnCopyRef.Disable()

	var refresh func()
	btnRefresh = widget.NewButton(i18n.T("images.refresh"), func() { refresh() })
	refresh = func() {
		if refreshInProgress || operationInProgress {
			return
		}
		refreshInProgress = true
		updateButtonState()
		setRefreshButtonLoading(btnRefresh, i18n.T("images.refresh"), true)
		go func() {
			select {
			case <-wsl.AppContext().Done():
				safeUI(func() {
					refreshInProgress = false
					setRefreshButtonLoading(btnRefresh, i18n.T("images.refresh"), false)
					updateButtonState()
				})
				return
			default:
			}
			data, err := wsl.ListImages()
			safeUI(func() {
				refreshInProgress = false
				setRefreshButtonLoading(btnRefresh, i18n.T("images.refresh"), false)
				if err != nil {
					showAppError(win, err)
				} else {
					images = data
					sortImages()
					rebuildVisible()
				}
				updateButtonState()
			})
		}()
	}

	searchEntry.OnChanged = func(string) {
		clearSelection()
		rebuildVisible()
	}
	filterSelect.OnChanged = func(string) {
		clearSelection()
		rebuildVisible()
	}

	summaryLabel = widget.NewLabel(i18n.T("images.summary", 0, 0, 0))
	searchBar := container.NewBorder(nil, nil, nil, summaryLabel, searchEntry)
	filterBar := container.NewHBox(widget.NewLabel(i18n.T("images.filter_label")), filterSelect)
	actions := container.NewHBox(btnRemove, btnUpdate, btnCopyRef, btnRefresh)
	topBar := container.NewVBox(searchBar, filterBar, actions)

	registerPassiveTabNamed(i18n.T("tabs.images"), nil, nil)
	refresh()

	return withResponsiveScroll(container.NewBorder(topBar, nil, nil, nil, container.NewBorder(header, nil, nil, nil, imageList)))
}

func isDanglingImage(image wsl.Image) bool {
	repository := strings.TrimSpace(image.Repository)
	tag := strings.TrimSpace(image.Tag)
	return repository == "" || tag == "" || repository == "<none>" || tag == "<none>"
}

func imagePullReference(image wsl.Image) (string, bool) {
	repository := strings.TrimSpace(image.Repository)
	tag := strings.TrimSpace(image.Tag)
	if repository == "" || tag == "" || repository == "<none>" || tag == "<none>" {
		return "", false
	}
	return repository + ":" + tag, true
}

func truncateImageText(value string, maxRunes int) string {
	runes := []rune(value)
	if len(runes) <= maxRunes {
		return value
	}
	if maxRunes <= 3 {
		return string(runes[:maxRunes])
	}
	return string(runes[:maxRunes-3]) + "..."
}

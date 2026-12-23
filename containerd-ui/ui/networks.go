package ui

import (
	"containerd-ui/i18n"
	"containerd-ui/wsl"
	"context"
	"fmt"
	"strings"
	"sync"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
)

const networkContainersPerPage = 5

func networkDriverOptions() []string {
	return []string{"bridge", "host", "macvlan", "ipvlan"}
}

// networkRow is a compact, selectable network card. It deliberately avoids a
// widget.List so the whole Networks tab can use one outer scroll container.
type networkRow struct {
	widget.BaseWidget
	name     string
	driver   string
	selected bool
	onSelect func()
}

func newNetworkRow(name, driver string, selected bool, onSelect func()) *networkRow {
	row := &networkRow{name: name, driver: driver, selected: selected, onSelect: onSelect}
	row.ExtendBaseWidget(row)
	return row
}

func (row *networkRow) Tapped(_ *fyne.PointEvent) {
	if row.onSelect != nil {
		row.onSelect()
	}
}

func (row *networkRow) CreateRenderer() fyne.WidgetRenderer {
	row.ExtendBaseWidget(row)

	background := canvas.NewRectangle(theme.Color(theme.ColorNameInputBackground))
	background.CornerRadius = 8
	background.StrokeColor = theme.Color(theme.ColorNameSeparator)
	background.StrokeWidth = 1

	accent := canvas.NewRectangle(theme.Color(theme.ColorNamePrimary))
	accent.CornerRadius = 2
	name := canvas.NewText(row.name, theme.Color(theme.ColorNameForeground))
	name.TextSize = 13
	name.TextStyle = fyne.TextStyle{Bold: true}
	driver := canvas.NewText(row.driver, theme.Color(theme.ColorNamePlaceHolder))
	driver.TextSize = 11

	objects := []fyne.CanvasObject{background, accent, name, driver}
	return &networkRowRenderer{row: row, background: background, accent: accent, name: name, driver: driver, objects: objects}
}

type networkRowRenderer struct {
	row        *networkRow
	background *canvas.Rectangle
	accent     *canvas.Rectangle
	name       *canvas.Text
	driver     *canvas.Text
	objects    []fyne.CanvasObject
}

func (renderer *networkRowRenderer) Layout(size fyne.Size) {
	renderer.background.Move(fyne.NewPos(0, 0))
	renderer.background.Resize(size)
	renderer.accent.Move(fyne.NewPos(7, 11))
	renderer.accent.Resize(fyne.NewSize(3, max(float32(0), size.Height-22)))
	renderer.name.Move(fyne.NewPos(19, 8))
	renderer.name.Resize(fyne.NewSize(max(float32(0), size.Width-31), 20))
	renderer.driver.Move(fyne.NewPos(19, 30))
	renderer.driver.Resize(fyne.NewSize(max(float32(0), size.Width-31), 16))
}

func (renderer *networkRowRenderer) MinSize() fyne.Size {
	return fyne.NewSize(210, 56)
}

func (renderer *networkRowRenderer) Refresh() {
	renderer.background.FillColor = theme.Color(theme.ColorNameInputBackground)
	renderer.background.StrokeColor = theme.Color(theme.ColorNameSeparator)
	renderer.accent.FillColor = theme.Color(theme.ColorNamePrimary)
	renderer.accent.Hidden = !renderer.row.selected
	if renderer.row.selected {
		renderer.background.StrokeColor = theme.Color(theme.ColorNamePrimary)
	}
	renderer.name.Text = renderer.row.name
	renderer.name.Color = theme.Color(theme.ColorNameForeground)
	renderer.driver.Text = renderer.row.driver
	renderer.driver.Color = theme.Color(theme.ColorNamePlaceHolder)
	renderer.Layout(renderer.row.Size())
	for _, object := range renderer.objects {
		object.Refresh()
	}
}

func (renderer *networkRowRenderer) Objects() []fyne.CanvasObject { return renderer.objects }
func (renderer *networkRowRenderer) Destroy()                     {}

func networkIsBuiltIn(name string) bool {
	switch name {
	case "bridge", "host", "none":
		return true
	default:
		return false
	}
}

func BuildNetworksTab(win fyne.Window) fyne.CanvasObject {
	var (
		networks      []wsl.Network
		selectedName  string
		refreshMu     sync.Mutex
		btnRefresh    *widget.Button
		btnRemove     *widget.Button
		networkRows   = container.NewVBox()
		detailsBody   = container.NewVBox()
		totalValue    = widget.NewLabelWithStyle("0", fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
		builtInValue  = widget.NewLabelWithStyle("0", fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
		customValue   = widget.NewLabelWithStyle("0", fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
		networkCount  = widget.NewLabel("0")
		containerRows = container.NewVBox()
	)
	var connectedContainers []string
	containerPage := 0
	containerMessage := ""
	containerSearch := widget.NewEntry()
	containerSearch.SetPlaceHolder(i18n.T("networks.containers_search"))
	containerTotal := widget.NewLabel("")
	containerActive := canvas.NewText("", theme.Color(theme.ColorNameSuccess))
	containerActive.TextStyle = fyne.TextStyle{Bold: true}
	containerActive.Alignment = fyne.TextAlignTrailing
	containerSummary := widget.NewLabel("")
	containerPageLabel := widget.NewLabel("")
	var renderConnectedContainers func()
	previousPage := widget.NewButtonWithIcon("", theme.NavigateBackIcon(), func() {
		containerPage--
		renderConnectedContainers()
	})
	nextPage := widget.NewButtonWithIcon("", theme.NavigateNextIcon(), func() {
		containerPage++
		renderConnectedContainers()
	})
	renderConnectedContainers = func() {
		query := strings.ToLower(strings.TrimSpace(containerSearch.Text))
		filtered := make([]string, 0, len(connectedContainers))
		for _, name := range connectedContainers {
			if strings.Contains(strings.ToLower(name), query) {
				filtered = append(filtered, name)
			}
		}

		pageCount := max(1, (len(filtered)+networkContainersPerPage-1)/networkContainersPerPage)
		containerPage = min(max(0, containerPage), pageCount-1)
		start := containerPage * networkContainersPerPage
		end := min(start+networkContainersPerPage, len(filtered))
		rows := make([]fyne.CanvasObject, 0, max(1, (end-start)*2-1))
		switch {
		case containerMessage != "":
			rows = append(rows, widget.NewLabel(containerMessage))
		case len(filtered) == 0:
			message := i18n.T("networks.no_containers")
			if len(connectedContainers) > 0 {
				message = i18n.T("networks.containers_no_results")
			}
			rows = append(rows, widget.NewLabel(message))
		default:
			for index, name := range filtered[start:end] {
				runningStatus := canvas.NewText(i18n.T("networks.container_running"), theme.Color(theme.ColorNameSuccess))
				runningStatus.TextSize = 12
				runningStatus.TextStyle = fyne.TextStyle{Bold: true}
				row := container.NewHBox(
					container.NewGridWrap(fyne.NewSize(9, 9), canvas.NewCircle(theme.Color(theme.ColorNameSuccess))),
					widget.NewLabelWithStyle(name, fyne.TextAlignLeading, fyne.TextStyle{Bold: true}),
					layout.NewSpacer(),
					runningStatus,
				)
				rows = append(rows, container.NewPadded(row))
				if index < end-start-1 {
					rows = append(rows, widget.NewSeparator())
				}
			}
		}

		containerRows.Objects = rows
		containerRows.Refresh()
		containerTotal.SetText(i18n.T("networks.containers_total", len(connectedContainers)))
		containerActive.Text = i18n.T("networks.containers_connected", len(connectedContainers))
		containerActive.Refresh()
		containerSummary.SetText(i18n.T("networks.containers_shown", end-start, len(filtered)))
		containerPageLabel.SetText(i18n.T("networks.containers_page", containerPage+1, pageCount))
		previousPage.Disable()
		nextPage.Disable()
		if containerPage > 0 {
			previousPage.Enable()
		}
		if containerPage < pageCount-1 {
			nextPage.Enable()
		}
	}
	containerSearch.OnChanged = func(string) {
		containerPage = 0
		renderConnectedContainers()
	}
	containerSearchRow := container.NewBorder(nil, nil, widget.NewIcon(theme.SearchIcon()), nil, containerSearch)
	connectedHeader := container.NewHBox(
		widget.NewLabelWithStyle(i18n.T("networks.containers_list"), fyne.TextAlignLeading, fyne.TextStyle{Bold: true}),
		layout.NewSpacer(),
		containerActive,
	)
	connectedPanel := container.NewVBox(
		connectedHeader,
		containerTotal,
		containerSearchRow,
		containerRows,
		widget.NewSeparator(),
		container.NewHBox(containerSummary, layout.NewSpacer(), previousPage, containerPageLabel, nextPage),
	)
	connections := newResourcePanel(connectedPanel)

	setDetailsHint := func(message string) {
		detailsBody.Objects = []fyne.CanvasObject{
			container.NewCenter(container.NewVBox(
				widget.NewLabelWithStyle(i18n.T("networks.details_empty_title"), fyne.TextAlignCenter, fyne.TextStyle{Bold: true}),
				widget.NewLabelWithStyle(message, fyne.TextAlignCenter, fyne.TextStyle{}),
			)),
		}
		detailsBody.Refresh()
	}

	updateSummary := func() {
		builtIn, custom := 0, 0
		for _, network := range networks {
			if networkIsBuiltIn(network.Name) {
				builtIn++
			} else {
				custom++
			}
		}
		totalValue.SetText(fmt.Sprintf("%d", len(networks)))
		builtInValue.SetText(fmt.Sprintf("%d", builtIn))
		customValue.SetText(fmt.Sprintf("%d", custom))
		networkCount.SetText(fmt.Sprintf("%d", len(networks)))
	}

	var refreshDetails func(string)
	var rebuildNetworkRows func()
	var selectNetwork func(string)

	showNetworkDetails := func(network wsl.Network, containers []string, loading bool, detailError string) {
		connectedContainers = append(connectedContainers[:0], containers...)
		containerPage = 0
		containerMessage = ""
		if loading {
			containerMessage = i18n.T("networks.loading_containers")
		} else if detailError != "" {
			containerMessage = i18n.T("networks.containers_error", detailError)
		}
		renderConnectedContainers()

		driverLabel := widget.NewLabelWithStyle(network.Driver, fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
		meta := newResourcePanel(container.NewVBox(
			widget.NewLabelWithStyle(i18n.T("networks.overview"), fyne.TextAlignLeading, fyne.TextStyle{Bold: true}),
			widget.NewLabelWithStyle(network.Name, fyne.TextAlignLeading, fyne.TextStyle{Bold: true}),
			container.NewHBox(widget.NewLabel(i18n.T("networks.driver")+":"), driverLabel),
		))

		detailsBody.Objects = []fyne.CanvasObject{meta, connections}
		detailsBody.Refresh()
	}

	refreshDetails = func(name string) {
		ctx, cancel := context.WithCancel(wsl.AppContext())
		defer cancel()
		connected, err := wsl.GetNetworkContainers(ctx, name)
		safeUI(func() {
			if selectedName != name {
				return
			}
			var selected *wsl.Network
			for index := range networks {
				if networks[index].Name == name {
					selected = &networks[index]
					break
				}
			}
			if selected == nil {
				return
			}
			if err != nil {
				showNetworkDetails(*selected, nil, false, err.Error())
				return
			}
			showNetworkDetails(*selected, connected, false, "")
		})
	}

	selectNetwork = func(name string) {
		selectedName = name
		var selected *wsl.Network
		for index := range networks {
			if networks[index].Name == name {
				selected = &networks[index]
				break
			}
		}
		if selected == nil {
			return
		}
		rebuildNetworkRows()
		showNetworkDetails(*selected, nil, true, "")
		go refreshDetails(name)
		if networkIsBuiltIn(name) {
			btnRemove.Disable()
		} else {
			btnRemove.Enable()
		}
	}

	rebuildNetworkRows = func() {
		rows := make([]fyne.CanvasObject, 0, len(networks))
		for _, network := range networks {
			current := network
			rows = append(rows, newNetworkRow(current.Name, current.Driver, current.Name == selectedName, func() {
				selectNetwork(current.Name)
			}))
		}
		if len(rows) == 0 {
			rows = append(rows, container.NewPadded(widget.NewLabel(i18n.T("networks.empty_list"))))
		}
		networkRows.Objects = rows
		networkRows.Refresh()
	}

	var refresh func()
	refresh = func() {
		go func() {
			if !refreshMu.TryLock() {
				return
			}
			defer refreshMu.Unlock()
			safeUI(func() { setRefreshButtonLoading(btnRefresh, i18n.T("networks.refresh"), true) })
			defer safeUI(func() { setRefreshButtonLoading(btnRefresh, i18n.T("networks.refresh"), false) })

			ctx, cancel := context.WithCancel(wsl.AppContext())
			defer cancel()
			data, err := wsl.ListNetworks(ctx)
			if err != nil {
				safeUI(func() {
					detailsBody.Objects = []fyne.CanvasObject{
						widget.NewLabelWithStyle(i18n.T("networks.load_error", err.Error()), fyne.TextAlignLeading, fyne.TextStyle{}),
					}
					detailsBody.Refresh()
				})
				return
			}

			safeUI(func() {
				networks = append(networks[:0], data...)
				selectedStillExists := false
				var selected wsl.Network
				for _, network := range networks {
					if network.Name == selectedName {
						selectedStillExists = true
						selected = network
						break
					}
				}
				if !selectedStillExists {
					selectedName = ""
					btnRemove.Disable()
					setDetailsHint(i18n.T("networks.select_hint"))
				} else {
					showNetworkDetails(selected, nil, true, "")
					go refreshDetails(selected.Name)
					if networkIsBuiltIn(selected.Name) {
						btnRemove.Disable()
					} else {
						btnRemove.Enable()
					}
				}
				updateSummary()
				rebuildNetworkRows()
			})
		}()
	}

	btnCreate := widget.NewButtonWithIcon(i18n.T("networks.create"), theme.ContentAddIcon(), func() {
		nameEntry := widget.NewEntry()
		nameEntry.SetPlaceHolder(i18n.T("networks.name_placeholder"))
		driver := widget.NewSelect(networkDriverOptions(), nil)
		driver.SetSelected("bridge")
		content := container.NewVBox(
			widget.NewLabel(i18n.T("networks.name")),
			nameEntry,
			widget.NewLabel(i18n.T("networks.driver")),
			driver,
		)
		dlg := dialog.NewCustomConfirm(i18n.T("networks.create_title"), i18n.T("dialogs.ok"), i18n.T("dialogs.cancel"), content, func(ok bool) {
			name := strings.TrimSpace(nameEntry.Text)
			selectedDriver := driver.Selected
			if !ok || name == "" {
				return
			}
			go func() {
				ctx, cancel := context.WithCancel(wsl.AppContext())
				defer cancel()
				if err := wsl.CreateNetwork(ctx, name, selectedDriver); err != nil {
					safeUI(func() {
						detailsBody.Objects = []fyne.CanvasObject{widget.NewLabel(i18n.T("networks.create_error", err.Error()))}
						detailsBody.Refresh()
					})
					return
				}
				safeUI(func() { selectedName = name })
				refresh()
			}()
		}, win)
		dlg.Resize(fyne.NewSize(420, 230))
		dlg.Show()
	})
	btnCreate.Importance = widget.HighImportance

	btnRemove = widget.NewButtonWithIcon(i18n.T("networks.remove"), theme.DeleteIcon(), func() {
		if selectedName == "" || networkIsBuiltIn(selectedName) {
			dialog.ShowCustom(i18n.T("networks.remove_title"), i18n.T("dialogs.ok"), widget.NewLabel(i18n.T("networks.select_custom")), win)
			return
		}
		networkName := selectedName
		dialog.ShowCustomConfirm(i18n.T("networks.remove_title"), i18n.T("dialogs.ok"), i18n.T("dialogs.cancel"), widget.NewLabel(i18n.T("networks.confirm_remove", networkName)), func(ok bool) {
			if !ok {
				return
			}
			go func() {
				ctx, cancel := context.WithCancel(wsl.AppContext())
				defer cancel()
				if err := wsl.RemoveNetwork(ctx, networkName); err != nil {
					safeUI(func() {
						detailsBody.Objects = []fyne.CanvasObject{widget.NewLabel(i18n.T("networks.remove_error", err.Error()))}
						detailsBody.Refresh()
					})
					return
				}
				safeUI(func() {
					if selectedName == networkName {
						selectedName = ""
					}
				})
				refresh()
			}()
		}, win)
	})
	btnRemove.Importance = widget.DangerImportance
	btnRemove.Disable()

	btnRefresh = widget.NewButtonWithIcon(i18n.T("networks.refresh"), theme.ViewRefreshIcon(), refresh)

	pageHeading := widget.NewLabelWithStyle(i18n.T("tabs.networks"), fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
	pageSubtitle := widget.NewLabel(i18n.T("networks.subtitle"))
	actions := container.NewAdaptiveGrid(3, btnCreate, btnRemove, btnRefresh)
	header := newResourcePanel(container.NewVBox(
		container.NewHBox(pageHeading, layout.NewSpacer()),
		pageSubtitle,
		actions,
	))

	metrics := container.NewAdaptiveGrid(3,
		newResourcePanel(container.NewVBox(widget.NewLabel(i18n.T("networks.total")), totalValue)),
		newResourcePanel(container.NewVBox(widget.NewLabel(i18n.T("networks.built_in")), builtInValue)),
		newResourcePanel(container.NewVBox(widget.NewLabel(i18n.T("networks.custom")), customValue)),
	)

	listHeader := container.NewHBox(
		widget.NewLabelWithStyle(i18n.T("networks.list_title"), fyne.TextAlignLeading, fyne.TextStyle{Bold: true}),
		layout.NewSpacer(),
		networkCount,
	)
	listPanel := newResourcePanel(container.NewVBox(
		listHeader,
		widget.NewSeparator(),
		networkRows,
	))

	setDetailsHint(i18n.T("networks.select_hint"))
	detailsPanel := newResourcePanel(container.NewVBox(
		widget.NewLabelWithStyle(i18n.T("networks.details_title"), fyne.TextAlignLeading, fyne.TextStyle{Bold: true}),
		widget.NewSeparator(),
		detailsBody,
	))

	workspace := container.NewAdaptiveGrid(2, listPanel, detailsPanel)
	content := container.NewVBox(header, metrics, workspace)

	registerPassiveTabNamed(i18n.T("tabs.networks"), nil, nil)
	refresh()
	return container.NewVScroll(container.NewPadded(content))
}

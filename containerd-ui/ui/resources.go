package ui

import (
	"containerd-ui/i18n"
	"containerd-ui/wsl"
	"fmt"
	"image/color"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
)

const resourceHistoryLimit = 60
const resourceTableRowHeight float32 = 44

type resourceSample struct {
	timestamp                     time.Time
	ram, cpu, disk                float64
	ramValid, cpuValid, diskValid bool
}

func appendResourceSample(samples []resourceSample, sample resourceSample, limit int) []resourceSample {
	if limit <= 0 {
		return nil
	}
	if len(samples) >= limit {
		copy(samples, samples[len(samples)-limit+1:])
		samples = samples[:limit-1]
	}
	return append(samples, sample)
}

func resourceUsagePercent(used, total string) (float64, bool) {
	usedValue, usedOK := parseResourceQuantity(used)
	totalValue, totalOK := parseResourceQuantity(total)
	if !usedOK || !totalOK || totalValue <= 0 || usedValue < 0 {
		return 0, false
	}
	return min(100, max(0, usedValue*100/totalValue)), true
}

func parseResourceQuantity(value string) (float64, bool) {
	value = strings.TrimSpace(value)
	end := 0
	for end < len(value) && (value[end] == '.' || value[end] == ',' || value[end] >= '0' && value[end] <= '9') {
		end++
	}
	if end == 0 {
		return 0, false
	}
	number, err := strconv.ParseFloat(strings.ReplaceAll(value[:end], ",", "."), 64)
	if err != nil {
		return 0, false
	}
	unit := strings.ToLower(strings.TrimSpace(value[end:]))
	unit = strings.TrimSuffix(unit, "ib")
	unit = strings.TrimSuffix(unit, "b")
	unit = strings.TrimSuffix(unit, "i")
	multipliers := map[string]float64{
		"":  1,
		"k": 1 << 10,
		"m": 1 << 20,
		"g": 1 << 30,
		"t": 1 << 40,
		"p": 1 << 50,
		"e": 1 << 60,
	}
	multiplier, ok := multipliers[unit]
	if !ok {
		return 0, false
	}
	return number * multiplier, true
}

func resourceSampleFromSystem(resources *wsl.SystemResources, timestamp time.Time) resourceSample {
	if resources == nil {
		return resourceSample{timestamp: timestamp}
	}
	ram, ramValid := resourceUsagePercent(resources.RAMUsed, resources.RAMTotal)
	disk, diskValid := resourceUsagePercent(resources.DiskUsed, resources.DiskTotal)
	return resourceSample{
		timestamp: timestamp,
		ram:       ram,
		cpu:       clampPercent(resources.CPUPercent),
		disk:      disk,
		ramValid:  ramValid,
		cpuValid:  resources.CPUPercentValid,
		diskValid: diskValid,
	}
}

func clampPercent(value float64) float64 {
	return min(100, max(0, value))
}

type resourceRing struct {
	widget.BaseWidget
	title     string
	detail    string
	color     color.Color
	value     float64
	available bool
}

func newResourceRing(title string, color color.Color) *resourceRing {
	ring := &resourceRing{title: title, color: color}
	ring.ExtendBaseWidget(ring)
	return ring
}

func (ring *resourceRing) SetData(value float64, available bool, detail string) {
	ring.value = clampPercent(value)
	ring.available = available
	ring.detail = detail
	ring.Refresh()
}

func (ring *resourceRing) CreateRenderer() fyne.WidgetRenderer {
	ring.ExtendBaseWidget(ring)
	renderer := &resourceRingRenderer{
		ring:     ring,
		track:    canvas.NewCircle(color.Transparent),
		progress: canvas.NewImageFromResource(resourceRingSVG(ring.value, ring.color)),
		percent:  canvas.NewText("—", theme.Color(theme.ColorNameForeground)),
		title:    canvas.NewText(ring.title, theme.Color(theme.ColorNameForeground)),
		detail:   canvas.NewText("", theme.Color(theme.ColorNamePlaceHolder)),
	}
	renderer.track.StrokeColor = theme.Color(theme.ColorNameInputBorder)
	renderer.track.StrokeWidth = 6
	renderer.progress.FillMode = canvas.ImageFillContain
	renderer.progress.ScaleMode = canvas.ImageScaleSmooth
	renderer.percent.Alignment = fyne.TextAlignCenter
	renderer.percent.TextStyle = fyne.TextStyle{Bold: true}
	renderer.percent.TextSize = 17
	renderer.title.Alignment = fyne.TextAlignCenter
	renderer.title.TextStyle = fyne.TextStyle{Bold: true}
	renderer.title.TextSize = 14
	renderer.detail.Alignment = fyne.TextAlignCenter
	renderer.detail.TextSize = 11

	objects := []fyne.CanvasObject{renderer.track, renderer.progress, renderer.percent, renderer.title, renderer.detail}
	renderer.objects = objects
	return renderer
}

type resourceRingRenderer struct {
	ring     *resourceRing
	track    *canvas.Circle
	progress *canvas.Image
	percent  *canvas.Text
	title    *canvas.Text
	detail   *canvas.Text
	objects  []fyne.CanvasObject
}

func (renderer *resourceRingRenderer) Layout(size fyne.Size) {
	diameter := min(size.Width-16, size.Height-48, float32(108))
	if diameter < 60 {
		diameter = 60
	}
	position := fyne.NewPos((size.Width-diameter)/2, 0)
	renderer.track.Move(position)
	renderer.track.Resize(fyne.NewSize(diameter, diameter))
	renderer.progress.Move(position)
	renderer.progress.Resize(fyne.NewSize(diameter, diameter))
	centerY := diameter / 2

	renderer.percent.Move(fyne.NewPos(0, centerY-renderer.percent.MinSize().Height/2))
	renderer.percent.Resize(fyne.NewSize(size.Width, 24))
	renderer.title.Move(fyne.NewPos(0, diameter+5))
	renderer.title.Resize(fyne.NewSize(size.Width, 20))
	renderer.detail.Move(fyne.NewPos(0, diameter+25))
	renderer.detail.Resize(fyne.NewSize(size.Width, 18))
}

func (renderer *resourceRingRenderer) MinSize() fyne.Size {
	return fyne.NewSize(150, 158)
}

func (renderer *resourceRingRenderer) Refresh() {
	renderer.track.StrokeColor = theme.Color(theme.ColorNameInputBorder)
	renderer.progress.Resource = resourceRingSVG(renderer.ring.value, renderer.ring.color)
	if renderer.ring.available && renderer.ring.value > 0 {
		renderer.progress.Show()
	} else {
		renderer.progress.Hide()
	}
	renderer.percent.Color = theme.Color(theme.ColorNameForeground)
	renderer.title.Color = theme.Color(theme.ColorNameForeground)
	renderer.detail.Color = theme.Color(theme.ColorNamePlaceHolder)
	if renderer.ring.available {
		renderer.percent.Text = strconv.Itoa(int(math.Round(renderer.ring.value))) + "%"
	} else {
		renderer.percent.Text = "—"
	}
	renderer.title.Text = renderer.ring.title
	renderer.detail.Text = renderer.ring.detail
	renderer.Layout(renderer.ring.Size())
	for _, object := range renderer.objects {
		object.Refresh()
	}
}

func (renderer *resourceRingRenderer) Objects() []fyne.CanvasObject {
	return renderer.objects
}

func (renderer *resourceRingRenderer) Destroy() {}

type resourceHistoryChart struct {
	widget.BaseWidget
	samples []resourceSample
}

func newResourceHistoryChart() *resourceHistoryChart {
	chart := &resourceHistoryChart{}
	chart.ExtendBaseWidget(chart)
	return chart
}

func (chart *resourceHistoryChart) SetSamples(samples []resourceSample) {
	chart.samples = append(chart.samples[:0], samples...)
	chart.Refresh()
}

func (chart *resourceHistoryChart) CreateRenderer() fyne.WidgetRenderer {
	chart.ExtendBaseWidget(chart)
	renderer := &resourceHistoryChartRenderer{chart: chart}
	renderer.grid = make([]*canvas.Line, 3)
	renderer.axisLabels = make([]*canvas.Text, 5)
	renderer.series = make([][]*canvas.Line, 3)
	colors := resourceSeriesColors()
	for index := range renderer.grid {
		renderer.grid[index] = canvas.NewLine(theme.Color(theme.ColorNameSeparator))
		renderer.grid[index].StrokeWidth = 1
	}
	for index := range renderer.axisLabels {
		renderer.axisLabels[index] = canvas.NewText("", theme.Color(theme.ColorNamePlaceHolder))
		renderer.axisLabels[index].TextSize = 10
	}
	for series := range renderer.series {
		renderer.series[series] = make([]*canvas.Line, resourceHistoryLimit-1)
		for index := range renderer.series[series] {
			line := canvas.NewLine(colors[series])
			line.StrokeWidth = 2
			renderer.series[series][index] = line
		}
	}

	renderer.objects = make([]fyne.CanvasObject, 0, len(renderer.grid)+len(renderer.axisLabels)+3*(resourceHistoryLimit-1))
	for _, line := range renderer.grid {
		renderer.objects = append(renderer.objects, line)
	}
	for _, label := range renderer.axisLabels {
		renderer.objects = append(renderer.objects, label)
	}
	for _, lines := range renderer.series {
		for _, line := range lines {
			renderer.objects = append(renderer.objects, line)
		}
	}
	return renderer
}

func resourceRingSVG(value float64, strokeColor color.Color) fyne.Resource {
	normalized := color.NRGBA{A: 255}
	if strokeColor != nil {
		if converted, ok := color.NRGBAModel.Convert(strokeColor).(color.NRGBA); ok {
			normalized = converted
		}
	}
	percent := math.Round(clampPercent(value))
	arcPath := ""
	switch {
	case percent >= 100:
		arcPath = "M 50 3 A 47 47 0 0 1 50 97 A 47 47 0 0 1 50 3"
	case percent > 0:
		angle := -math.Pi/2 + 2*math.Pi*percent/100
		largeArc := 0
		if percent > 50 {
			largeArc = 1
		}
		endX := 50 + 47*math.Cos(angle)
		endY := 50 + 47*math.Sin(angle)
		arcPath = fmt.Sprintf("M 50 3 A 47 47 0 %d 1 %.3f %.3f", largeArc, endX, endY)
	}
	content := fmt.Sprintf(
		`<svg xmlns="http://www.w3.org/2000/svg" width="100" height="100" viewBox="0 0 100 100"><path d="%s" fill="none" stroke="#%02x%02x%02x" stroke-width="6" stroke-linecap="round"/></svg>`,
		arcPath, normalized.R, normalized.G, normalized.B,
	)
	name := fmt.Sprintf("resource-ring-%03.0f-%02x%02x%02x.svg", percent, normalized.R, normalized.G, normalized.B)
	return fyne.NewStaticResource(name, []byte(content))
}

type resourceHistoryChartRenderer struct {
	chart      *resourceHistoryChart
	grid       []*canvas.Line
	axisLabels []*canvas.Text
	series     [][]*canvas.Line
	objects    []fyne.CanvasObject
}

func resourceSeriesColors() []color.Color {
	return []color.Color{
		theme.Color(theme.ColorNameSuccess),
		theme.Color(theme.ColorNamePrimary),
		theme.Color(theme.ColorNameWarning),
	}
}

func (renderer *resourceHistoryChartRenderer) Layout(size fyne.Size) {
	const left, right, top, bottom = float32(38), float32(8), float32(12), float32(28)
	plotWidth := max(float32(1), size.Width-left-right)
	plotHeight := max(float32(1), size.Height-top-bottom)
	levels := []float32{0, 50, 100}
	for index, level := range levels {
		y := top + (100-level)/100*plotHeight
		line := renderer.grid[index]
		line.Position1 = fyne.NewPos(left, y)
		line.Position2 = fyne.NewPos(left+plotWidth, y)
		line.Refresh()
		renderer.axisLabels[index].Text = strconv.Itoa(int(level)) + "%"
		renderer.axisLabels[index].Move(fyne.NewPos(0, y-7))
		renderer.axisLabels[index].Resize(fyne.NewSize(left-5, 14))
	}
	renderer.axisLabels[3].Text = i18n.T("resources.history_start")
	renderer.axisLabels[3].Alignment = fyne.TextAlignLeading
	renderer.axisLabels[3].Move(fyne.NewPos(left, size.Height-bottom+4))
	renderer.axisLabels[3].Resize(fyne.NewSize(plotWidth/2, 18))
	renderer.axisLabels[4].Text = i18n.T("resources.history_now")
	renderer.axisLabels[4].Alignment = fyne.TextAlignTrailing
	renderer.axisLabels[4].Move(fyne.NewPos(left+plotWidth/2, size.Height-bottom+4))
	renderer.axisLabels[4].Resize(fyne.NewSize(plotWidth/2, 18))

	values := [][]float64{
		make([]float64, len(renderer.chart.samples)),
		make([]float64, len(renderer.chart.samples)),
		make([]float64, len(renderer.chart.samples)),
	}
	valid := [][]bool{
		make([]bool, len(renderer.chart.samples)),
		make([]bool, len(renderer.chart.samples)),
		make([]bool, len(renderer.chart.samples)),
	}
	for index, sample := range renderer.chart.samples {
		values[0][index], valid[0][index] = sample.ram, sample.ramValid
		values[1][index], valid[1][index] = sample.cpu, sample.cpuValid
		values[2][index], valid[2][index] = sample.disk, sample.diskValid
	}
	firstSampleTime, lastSampleTime := time.Time{}, time.Time{}
	if len(renderer.chart.samples) > 1 {
		firstSampleTime = renderer.chart.samples[0].timestamp
		lastSampleTime = renderer.chart.samples[len(renderer.chart.samples)-1].timestamp
	}
	timeSpan := lastSampleTime.Sub(firstSampleTime)
	xPosition := func(index int) float32 {
		if timeSpan > 0 {
			elapsed := renderer.chart.samples[index].timestamp.Sub(firstSampleTime)
			return left + float32(float64(elapsed)/float64(timeSpan))*plotWidth
		}
		return left + float32(index)/float32(max(1, len(renderer.chart.samples)-1))*plotWidth
	}
	for seriesIndex, lines := range renderer.series {
		for index, line := range lines {
			line.Hidden = true
			if index+1 >= len(renderer.chart.samples) || !valid[seriesIndex][index] || !valid[seriesIndex][index+1] {
				line.Refresh()
				continue
			}
			x1 := xPosition(index)
			x2 := xPosition(index + 1)
			y1 := top + float32(100-clampPercent(values[seriesIndex][index]))/100*plotHeight
			y2 := top + float32(100-clampPercent(values[seriesIndex][index+1]))/100*plotHeight
			line.Position1 = fyne.NewPos(x1, y1)
			line.Position2 = fyne.NewPos(x2, y2)
			line.Hidden = false
			line.Refresh()
		}
	}
}

func (renderer *resourceHistoryChartRenderer) MinSize() fyne.Size {
	return fyne.NewSize(360, 184)
}

func (renderer *resourceHistoryChartRenderer) Refresh() {
	colors := resourceSeriesColors()
	for _, line := range renderer.grid {
		line.StrokeColor = theme.Color(theme.ColorNameSeparator)
		line.StrokeWidth = 1
	}
	for index, label := range renderer.axisLabels {
		if index < 3 {
			label.Alignment = fyne.TextAlignTrailing
		}
		label.Color = theme.Color(theme.ColorNamePlaceHolder)
	}
	for series, lines := range renderer.series {
		for _, line := range lines {
			line.StrokeColor = colors[series]
			line.StrokeWidth = 2
		}
	}
	renderer.Layout(renderer.chart.Size())
	for _, object := range renderer.objects {
		object.Refresh()
	}
}

func (renderer *resourceHistoryChartRenderer) Objects() []fyne.CanvasObject {
	return renderer.objects
}

func (renderer *resourceHistoryChartRenderer) Destroy() {}

func BuildResourcesTab() fyne.CanvasObject {
	var history []resourceSample
	var refreshMu sync.Mutex
	var btnRefresh *widget.Button
	var tab *tabActive
	var tableContent *fyne.Container
	var dashboard *container.Scroll

	ramRing := newResourceRing(i18n.T("resources.ram_label"), theme.Color(theme.ColorNameSuccess))
	cpuRing := newResourceRing(i18n.T("resources.cpu_label"), theme.Color(theme.ColorNamePrimary))
	diskRing := newResourceRing(i18n.T("resources.disk_label"), theme.Color(theme.ColorNameWarning))
	chart := newResourceHistoryChart()

	refresh := func() {
		go func() {
			if !refreshMu.TryLock() {
				return
			}
			defer refreshMu.Unlock()
			safeUI(func() { setRefreshButtonLoading(btnRefresh, i18n.T("resources.refresh"), true) })
			defer safeUI(func() { setRefreshButtonLoading(btnRefresh, i18n.T("resources.refresh"), false) })
			select {
			case <-wsl.AppContext().Done():
				return
			default:
			}

			snapshot := wsl.GetResourceSnapshot()
			system := snapshot.System
			sample := resourceSampleFromSystem(system, time.Now())
			safeUI(func() {
				if system != nil {
					ramRing.SetData(sample.ram, sample.ramValid, i18n.T("resources.capacity", system.RAMUsed, system.RAMTotal))
					cpuRing.SetData(sample.cpu, sample.cpuValid, i18n.T("resources.cpu_cores_detail", system.CPUCores))
					diskRing.SetData(sample.disk, sample.diskValid, i18n.T("resources.capacity", system.DiskUsed, system.DiskTotal))
					history = appendResourceSample(history, sample, resourceHistoryLimit)
					chart.SetSamples(history)
				}
				if snapshot.StatsErr == nil {
					currentStats := append([]wsl.ContainerStat(nil), snapshot.Stats...)
					tableContent.Objects = resourceTableRows(currentStats)
					tableContent.Refresh()
					dashboard.Refresh()
				}
			})
		}()
	}

	btnRefresh = widget.NewButton(i18n.T("resources.refresh"), refresh)
	autoRefresh := widget.NewCheck(i18n.T("resources.auto_refresh"), nil)
	autoRefresh.SetChecked(true)
	autoRefresh.OnChanged = func(enabled bool) {
		if tab != nil {
			tab.SetAutoRefreshEnabled(enabled)
		}
	}

	pageTitle := widget.NewLabelWithStyle(
		i18n.T("tabs.resources"),
		fyne.TextAlignLeading,
		fyne.TextStyle{Bold: true},
	)
	toolbar := newResourcePanel(container.NewHBox(
		pageTitle,
		layout.NewSpacer(),
		btnRefresh,
		autoRefresh,
	))

	metricCards := container.NewGridWithColumns(3,
		newResourcePanel(ramRing),
		newResourcePanel(cpuRing),
		newResourcePanel(diskRing),
	)

	legend := container.NewHBox(
		newResourceLegend(theme.Color(theme.ColorNameSuccess), i18n.T("resources.ram_label")),
		newResourceLegend(theme.Color(theme.ColorNamePrimary), i18n.T("resources.cpu_label")),
		newResourceLegend(theme.Color(theme.ColorNameWarning), i18n.T("resources.disk_label")),
	)
	chartSection := newResourcePanel(container.NewVBox(
		widget.NewLabelWithStyle(i18n.T("resources.chart_title"), fyne.TextAlignLeading, fyne.TextStyle{Bold: true}),
		legend,
		chart,
	))

	tableContent = newResourceTableContent(nil)
	tableSection := newResourcePanel(container.NewVBox(
		widget.NewLabelWithStyle(i18n.T("tabs.containers"), fyne.TextAlignLeading, fyne.TextStyle{Bold: true}),
		tableContent,
	))

	content := container.NewVBox(
		toolbar,
		metricCards,
		chartSection,
		tableSection,
	)

	tab = newTabActive(false, TickerResources, refresh)
	registerTabNamed(i18n.T("tabs.resources"), tab)
	dashboard = newResourceDashboardLayout(content, nil)
	refresh()
	return dashboard
}

// newResourcePanel gives related content a quiet surface and consistent inset.
// The panel uses theme colors so it remains readable in both dark and light themes.
func newResourcePanel(content fyne.CanvasObject) *fyne.Container {
	background := canvas.NewRectangle(theme.Color(theme.ColorNameInputBackground))
	background.CornerRadius = 9
	background.StrokeColor = theme.Color(theme.ColorNameSeparator)
	background.StrokeWidth = 1
	return container.NewStack(background, container.NewPadded(content))
}

func newResourceLegend(swatchColor color.Color, label string) fyne.CanvasObject {
	swatch := canvas.NewCircle(swatchColor)
	return container.NewHBox(
		container.NewGridWrap(fyne.NewSize(9, 9), swatch),
		widget.NewLabel(label),
	)
}

func newResourceTableContent(stats []wsl.ContainerStat) *fyne.Container {
	return container.New(&resourceTableContentLayout{}, resourceTableRows(stats)...)
}

func resourceTableRows(stats []wsl.ContainerStat) []fyne.CanvasObject {
	headers := []string{
		i18n.T("containers.id"),
		i18n.T("containers.name"),
		i18n.T("resources.cpu_percent"),
		i18n.T("resources.memory"),
		i18n.T("resources.net_io"),
		i18n.T("resources.pids"),
	}

	rows := make([]fyne.CanvasObject, 0, len(stats)+1)
	rows = append(rows, newResourceTableRow(headers, true, false))
	for index, stat := range stats {
		rows = append(rows, newResourceTableRow([]string{
			stat.ID,
			stat.Name,
			stat.CPU,
			stat.Memory,
			stat.NetIO,
			stat.PIDs,
		}, false, index%2 == 1))
	}
	return rows
}

// resourceTableRowLayout renders regular rows rather than a widget.Table.
// This keeps the page's outer VScroll as the only scrollable area.
type resourceTableRowLayout struct{}

var resourceTableColumnWeights = [...]float32{1.05, 1.0, 0.8, 1.7, 1.5, 0.65}

func (layout *resourceTableRowLayout) Layout(objects []fyne.CanvasObject, size fyne.Size) {
	if len(objects) < 8 {
		return
	}

	background := objects[0].(*canvas.Rectangle)
	background.Move(fyne.NewPos(0, 0))
	background.Resize(size)

	var totalWeight float32
	for _, weight := range resourceTableColumnWeights {
		totalWeight += weight
	}

	const horizontalInset float32 = 12
	x := float32(0)
	for column, weight := range resourceTableColumnWeights {
		width := size.Width * weight / totalWeight
		if column == len(resourceTableColumnWeights)-1 {
			width = size.Width - x
		}

		cell := objects[column+1]
		cell.Move(fyne.NewPos(x+horizontalInset, 0))
		cell.Resize(fyne.NewSize(max(0, width-2*horizontalInset), size.Height))
		x += width
	}

	bottom := objects[len(objects)-1].(*canvas.Line)
	bottom.Position1 = fyne.NewPos(0, size.Height-1)
	bottom.Position2 = fyne.NewPos(size.Width, size.Height-1)
}

func (layout *resourceTableRowLayout) MinSize([]fyne.CanvasObject) fyne.Size {
	return fyne.NewSize(0, resourceTableRowHeight)
}

func newResourceTableRow(values []string, header, alternate bool) fyne.CanvasObject {
	backgroundColor := theme.Color(theme.ColorNameBackground)
	if header || alternate {
		backgroundColor = theme.Color(theme.ColorNameInputBackground)
	}
	background := canvas.NewRectangle(backgroundColor)

	objects := make([]fyne.CanvasObject, 0, 8)
	objects = append(objects, background)
	for column := 0; column < len(resourceTableColumnWeights); column++ {
		value := ""
		if column < len(values) {
			value = values[column]
		}
		label := widget.NewLabel(value)
		label.Wrapping = fyne.TextTruncate
		if header {
			label.TextStyle = fyne.TextStyle{Bold: true}
		} else if column == 1 {
			label.TextStyle = fyne.TextStyle{Bold: true}
		}
		if column == 2 || column == 5 {
			label.Alignment = fyne.TextAlignCenter
		}
		objects = append(objects, label)
	}

	bottom := canvas.NewLine(theme.Color(theme.ColorNameSeparator))
	bottom.StrokeWidth = 1
	objects = append(objects, bottom)
	return container.New(&resourceTableRowLayout{}, objects...)
}

type resourceTableContentLayout struct{}

func (layout *resourceTableContentLayout) Layout(objects []fyne.CanvasObject, size fyne.Size) {
	for index, row := range objects {
		row.Move(fyne.NewPos(0, float32(index)*resourceTableRowHeight))
		row.Resize(fyne.NewSize(size.Width, resourceTableRowHeight))
	}
}

func (layout *resourceTableContentLayout) MinSize(objects []fyne.CanvasObject) fyne.Size {
	return fyne.NewSize(0, float32(len(objects))*resourceTableRowHeight)
}

func newResourceDashboardLayout(top, table fyne.CanvasObject) *container.Scroll {
	if table == nil {
		return container.NewVScroll(top)
	}
	return container.NewVScroll(container.NewVBox(top, table))
}

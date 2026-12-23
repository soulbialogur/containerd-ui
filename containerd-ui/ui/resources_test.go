package ui

import (
	"image"
	"image/color"
	"math"
	"strings"
	"testing"
	"time"

	"containerd-ui/wsl"
	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"
)

func TestResourceUsagePercent(t *testing.T) {
	tests := []struct {
		name  string
		used  string
		total string
		want  float64
		ok    bool
	}{
		{name: "binary memory units", used: "2Gi", total: "8Gi", want: 25, ok: true},
		{name: "disk units", used: "6.3G", total: "1006.9G", want: 6.3 / 1006.9 * 100, ok: true},
		{name: "clamp over capacity", used: "12G", total: "10G", want: 100, ok: true},
		{name: "unknown unit", used: "2XB", total: "8XB", ok: false},
		{name: "zero capacity", used: "1G", total: "0G", ok: false},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, ok := resourceUsagePercent(test.used, test.total)
			if ok != test.ok {
				t.Fatalf("resourceUsagePercent() valid = %t, want %t", ok, test.ok)
			}
			if ok && math.Abs(got-test.want) > 0.001 {
				t.Fatalf("resourceUsagePercent() = %v, want %v", got, test.want)
			}
		})
	}
}

func TestAppendResourceSampleKeepsLatestSamples(t *testing.T) {
	var samples []resourceSample
	for index := 0; index < resourceHistoryLimit+10; index++ {
		samples = appendResourceSample(samples, resourceSample{ram: float64(index)}, resourceHistoryLimit)
	}

	if len(samples) != resourceHistoryLimit {
		t.Fatalf("history length = %d, want %d", len(samples), resourceHistoryLimit)
	}
	if got := samples[0].ram; got != 10 {
		t.Fatalf("oldest sample = %v, want 10", got)
	}
	if got := samples[len(samples)-1].ram; got != resourceHistoryLimit+9 {
		t.Fatalf("latest sample = %v, want %d", got, resourceHistoryLimit+9)
	}
}

func TestResourceDashboardRenderersLayout(t *testing.T) {
	app := test.NewApp()
	defer app.Quit()

	ring := newResourceRing("CPU", nil)
	ring.value = 50
	ring.available = true
	ringRenderer := ring.CreateRenderer().(*resourceRingRenderer)
	ringRenderer.Layout(fyne.NewSize(150, 158))
	if svg := string(ringRenderer.progress.Resource.Content()); !strings.Contains(svg, `d="M 50 3 A 47 47 0 0 1 50.000 97.000"`) {
		t.Fatalf("50%% ring SVG has incorrect arc proportions: %s", svg)
	}

	chart := newResourceHistoryChart()
	chart.samples = []resourceSample{
		{timestamp: time.Unix(1, 0), ram: 20, cpu: 10, disk: 30, ramValid: true, cpuValid: true, diskValid: true},
		{timestamp: time.Unix(2, 0), ram: 40, cpu: 20, disk: 30, ramValid: true, cpuValid: true, diskValid: true},
	}
	chartRenderer := chart.CreateRenderer().(*resourceHistoryChartRenderer)
	chartRenderer.Layout(fyne.NewSize(400, 200))
	for index, lines := range chartRenderer.series {
		if lines[0].Hidden {
			t.Errorf("chart series %d is hidden with two valid samples", index)
		}
	}
}

func TestResourceRingRendersSmoothSVGArc(t *testing.T) {
	app := test.NewApp()
	defer app.Quit()

	ring := newResourceRing("CPU", color.NRGBA{R: 255, A: 255})
	ring.value = 50
	ring.available = true
	window := test.NewWindow(ring)
	defer window.Close()
	window.SetPadded(false)
	window.Resize(fyne.NewSize(150, 158))

	canvasWithCapture, ok := window.Canvas().(interface{ Capture() image.Image })
	if !ok {
		t.Fatal("test canvas does not support image capture")
	}
	rendered := canvasWithCapture.Capture()
	centerX, centerY := 75.0, 54.0
	var rightArcPixels, leftArcPixels int
	for y := 0; y < rendered.Bounds().Dy(); y++ {
		for x := 0; x < rendered.Bounds().Dx(); x++ {
			r, g, b, _ := rendered.At(x, y).RGBA()
			if r < 60000 || g > 10000 || b > 10000 {
				continue
			}
			radius := math.Hypot(float64(x)-centerX, float64(y)-centerY)
			if radius < 48 || radius > 54 {
				continue
			}
			if x > int(centerX) {
				rightArcPixels++
			} else if x < int(centerX) {
				leftArcPixels++
			}
		}
	}
	if rightArcPixels < 100 {
		t.Fatalf("rendered right-side arc pixels = %d, want a visible SVG arc", rightArcPixels)
	}
	if leftArcPixels > 30 {
		t.Fatalf("rendered left-side arc pixels = %d, want only rounded arc endpoints on the unfilled half", leftArcPixels)
	}
}

func TestResourceDashboardScrollsTableWithPage(t *testing.T) {
	app := test.NewApp()
	defer app.Quit()

	dataRows := 12
	stats := make([]wsl.ContainerStat, dataRows)
	tableContent := newResourceTableContent(stats)
	top := container.NewGridWrap(fyne.NewSize(300, 300), widget.NewLabel("dashboard header"))
	dashboard := newResourceDashboardLayout(top, tableContent)
	window := test.NewWindow(dashboard)
	defer window.Close()
	window.SetPadded(false)
	window.Resize(fyne.NewSize(800, 600))

	wantTableHeight := float32(dataRows+1) * resourceTableRowHeight
	if got := tableContent.MinSize().Height; got != wantTableHeight {
		t.Fatalf("table content height = %v, want all rows (%v)", got, wantTableHeight)
	}
	if got := tableContent.Size().Height; got < wantTableHeight {
		t.Fatalf("table content height = %v, want all rows visible to the outer scroll (%v)", got, wantTableHeight)
	}
	if got := dashboard.Size().Height; got != 600 {
		t.Fatalf("dashboard viewport height = %v, want 600", got)
	}
	if got := tableContent.Size().Width; got < 790 {
		t.Fatalf("table content width = %v, want it to fill the viewport", got)
	}

	dataRows += 4
	stats = append(stats, make([]wsl.ContainerStat, 4)...)
	tableContent.Objects = resourceTableRows(stats)
	tableContent.Refresh()
	dashboard.Refresh()
	wantTableHeight = float32(dataRows+1) * resourceTableRowHeight
	if got := tableContent.MinSize().Height; got != wantTableHeight {
		t.Fatalf("updated table content height = %v, want %v", got, wantTableHeight)
	}
	if got := tableContent.Size().Height; got < wantTableHeight {
		t.Fatalf("updated table content height = %v, want all rows (%v)", got, wantTableHeight)
	}
}

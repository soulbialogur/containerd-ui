package main

import (
	"context"
	_ "embed"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strconv"
	"sync/atomic"
	"syscall"
	"time"

	"containerd-ui/i18n"
	"containerd-ui/ui"
	"containerd-ui/wsl"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/app"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/widget"
	"golang.org/x/sys/windows"
)

//go:embed app.ico
var embeddedIcon []byte

type windowContentLayout struct{}

func (windowContentLayout) Layout(objects []fyne.CanvasObject, size fyne.Size) {
	if len(objects) == 0 {
		return
	}
	objects[0].Move(fyne.NewPos(0, 0))
	objects[0].Resize(size)
}

func (windowContentLayout) MinSize([]fyne.CanvasObject) fyne.Size {
	return fyne.NewSize(640, 0)
}

func panelWrap(obj fyne.CanvasObject) fyne.CanvasObject {
	bg := canvas.NewRectangle(bgSecondary)
	bg.CornerRadius = 10
	bg.StrokeColor = borderColor
	bg.StrokeWidth = 1

	inner := container.New(layout.NewCustomPaddedLayout(14, 14, 16, 16), obj)
	panel := container.NewStack(bg, inner)

	return container.New(layout.NewCustomPaddedLayout(8, 8, 8, 8), panel)
}

func runVHDXCompactionWorker(args []string) {
	const title = "Containerd UI"
	var (
		message string
		icon    = uint32(windows.MB_ICONERROR)
	)
	if len(args) != 5 {
		message = "Некорректные параметры помощника сжатия VHDX."
	} else if parentPID, err := strconv.Atoi(args[3]); err != nil {
		message = fmt.Sprintf("Некорректный идентификатор приложения: %v", err)
	} else {
		if args[4] == string(i18n.LocaleEN) {
			i18n.SetLocale(i18n.LocaleEN)
		} else {
			i18n.SetLocale(i18n.LocaleRU)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
		defer cancel()
		result, err := wsl.CompactVHDXWorker(ctx, args[2], parentPID)
		if err != nil {
			message = i18n.T("clean.vhdx_worker_error", err.Error())
		} else {
			message = i18n.T("clean.vhdx_completed", formatBytes(result.Before), formatBytes(result.After))
			if result.TrimWarning != "" {
				message += "\n\n" + i18n.T("clean.vhdx_trim_warning", result.TrimWarning)
			}
			icon = uint32(windows.MB_ICONINFORMATION)
		}
	}

	textPointer, err := windows.UTF16PtrFromString(message)
	if err != nil {
		return
	}
	titlePointer, err := windows.UTF16PtrFromString(title)
	if err != nil {
		return
	}
	_, _ = windows.MessageBox(0, textPointer, titlePointer, windows.MB_OK|icon)
}

func formatBytes(size int64) string {
	const gib = int64(1024 * 1024 * 1024)
	return fmt.Sprintf("%.2f GB", float64(size)/float64(gib))
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "--compact-vhdx-worker" {
		runVHDXCompactionWorker(os.Args)
		return
	}

	myApp := app.New()
	myApp.Settings().SetTheme(&darkTheme{})

	icon := fyne.NewStaticResource("app.ico", embeddedIcon)

	win := myApp.NewWindow(i18n.T("app.title"))
	win.Resize(fyne.NewSize(1100, 700))

	if icon != nil {
		myApp.SetIcon(icon)
		win.SetIcon(icon)
	}

	win.SetOnClosed(func() {
		_ = ui.Shutdown(false)
		myApp.Quit()
	})

	var closing atomic.Bool
	closeApp := func(shutdownWSL bool) {
		if !closing.CompareAndSwap(false, true) {
			return
		}
		if err := ui.Shutdown(shutdownWSL); err != nil {
			log.Printf("could not shut down WSL2: %v", err)
		}
		myApp.Quit()
	}
	askBeforeClose := func() {
		config := wsl.GetConfig()
		if config == nil {
			config, _ = wsl.LoadConfig()
		}
		if config == nil {
			config = wsl.DefaultConfig()
		}

		switch wsl.NormalizeCloseWSLMode(config.CloseWSLMode) {
		case wsl.CloseWSLModeShutdown:
			closeApp(true)
		case wsl.CloseWSLModeKeep:
			closeApp(false)
		default:
			choice := widget.NewRadioGroup([]string{
				i18n.T("settings.close_wsl_shutdown"),
				i18n.T("settings.close_wsl_keep"),
			}, nil)
			choice.Horizontal = false
			choice.SetSelected(i18n.T("settings.close_wsl_shutdown"))
			dialog.NewCustomConfirm(
				i18n.T("settings.close_wsl_title"),
				i18n.T("settings.close_wsl_confirm"),
				i18n.T("dialogs.cancel"),
				container.NewVBox(
					widget.NewLabel(i18n.T("settings.close_wsl_question")),
					choice,
				),
				func(confirm bool) {
					if confirm {
						closeApp(choice.Selected == i18n.T("settings.close_wsl_shutdown"))
					}
				},
				win,
			).Show()
		}
	}
	win.SetCloseIntercept(askBeforeClose)

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-sigCh
		fyne.Do(askBeforeClose)
	}()

	win.SetContent(container.NewCenter(widget.NewLabel(i18n.T("common.loading"))))

	// Config loading validates the selected WSL distro, so keep it off the UI
	// thread along with the initial service check.
	go func() {
		config, err := wsl.LoadConfig()
		if err != nil {
			config = wsl.DefaultConfig()
		}
		if wsl.AppContext().Err() != nil {
			return
		}

		locale := i18n.LocaleRU
		if config.Language == "en" {
			locale = i18n.LocaleEN
		}
		i18n.SetLocale(locale)
		wsl.InitConfigCache(config)
		ui.SetEconomyMode(config.EconomyMode)

		wsl.CheckService()
		if wsl.AppContext().Err() != nil {
			return
		}

		newPlaceholder := func() fyne.CanvasObject {
			return panelWrap(container.NewCenter(widget.NewLabel(i18n.T("common.loading"))))
		}
		statusTabItem := container.NewTabItem(i18n.T("tabs.status"), newPlaceholder())
		containersTabItem := container.NewTabItem(i18n.T("tabs.containers"), newPlaceholder())
		imagesTabItem := container.NewTabItem(i18n.T("tabs.images"), newPlaceholder())
		volumesTabItem := container.NewTabItem(i18n.T("tabs.volumes"), newPlaceholder())
		networksTabItem := container.NewTabItem(i18n.T("tabs.networks"), newPlaceholder())
		resourcesTabItem := container.NewTabItem(i18n.T("tabs.resources"), newPlaceholder())
		logsTabItem := container.NewTabItem(i18n.T("tabs.logs"), newPlaceholder())
		cleanTabItem := container.NewTabItem(i18n.T("tabs.clean"), newPlaceholder())
		deployTabItem := container.NewTabItem(i18n.T("tabs.deploy"), newPlaceholder())
		settingsTabItem := container.NewTabItem(i18n.T("tabs.settings"), newPlaceholder())

		tabs := container.NewAppTabs(
			statusTabItem,
			containersTabItem,
			imagesTabItem,
			volumesTabItem,
			networksTabItem,
			resourcesTabItem,
			logsTabItem,
			cleanTabItem,
			deployTabItem,
			settingsTabItem,
		)
		tabs.SetTabLocation(container.TabLocationLeading)
		ui.SetStatusMetricNavigation(func(tabName string) {
			for _, item := range tabs.Items {
				if item.Text == tabName {
					tabs.Select(item)
					return
				}
			}
		})
		tabs.OnSelected = func(item *container.TabItem) {
			ui.DeactivateAllTabs()
			if item != nil {
				ui.ActivateTabByName(item.Text)
			}
		}
		fyne.Do(func() {
			win.SetTitle(i18n.T("app.title"))
			win.SetContent(container.New(windowContentLayout{}, tabs))
		})

		loadTab := func(item *container.TabItem, build func() fyne.CanvasObject) {
			content := panelWrap(build())
			fyne.Do(func() {
				item.Content = content
				tabs.Refresh()
			})
		}
		loadTab(statusTabItem, func() fyne.CanvasObject { return ui.BuildStatusTab(win) })
		loadTab(containersTabItem, func() fyne.CanvasObject { return ui.BuildContainersTab(win) })
		loadTab(imagesTabItem, func() fyne.CanvasObject { return ui.BuildImagesTab(win) })
		loadTab(volumesTabItem, func() fyne.CanvasObject { return ui.BuildVolumesTab(win) })
		loadTab(networksTabItem, func() fyne.CanvasObject { return ui.BuildNetworksTab(win) })
		loadTab(resourcesTabItem, func() fyne.CanvasObject { return ui.BuildResourcesTab() })
		loadTab(logsTabItem, func() fyne.CanvasObject { return ui.BuildLogsTab(win) })
		loadTab(cleanTabItem, func() fyne.CanvasObject { return ui.BuildCleanTab(win) })
		loadTab(deployTabItem, func() fyne.CanvasObject { return ui.BuildDeployTab(win) })
		loadTab(settingsTabItem, func() fyne.CanvasObject { return ui.BuildSettingsTab(win) })
	}()

	win.ShowAndRun()
}

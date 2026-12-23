package ui

import (
	"containerd-ui/i18n"
	"containerd-ui/wsl"
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/widget"
)

func containsAnySubstring(value string, substrings []string) bool {
	return slices.ContainsFunc(substrings, func(substring string) bool {
		return strings.Contains(value, substring)
	})
}

func BuildCleanTab(win fyne.Window) fyne.CanvasObject {
	lblResult := widget.NewLabel("")
	lblResult.TextStyle = fyne.TextStyle{Bold: false}
	lblResult.Wrapping = fyne.TextWrapWord
	var resultTimer *time.Timer
	var resultVersion uint64
	var setResult func(string, bool)
	setResult = func(text string, autoHide bool) {
		resultVersion++
		version := resultVersion
		if resultTimer != nil {
			resultTimer.Stop()
			resultTimer = nil
		}
		lblResult.SetText(text)
		lblResult.Refresh()
		if !autoHide || text == "" {
			return
		}
		resultTimer = time.AfterFunc(20*time.Second, func() {
			safeUI(func() {
				if resultVersion != version {
					return
				}
				resultVersion++
				resultTimer = nil
				lblResult.SetText("")
				lblResult.Refresh()
			})
		})
	}

	var formatCleanupError func(string, error) string

	formatCacheResult := func(result string, err error) string {
		result = wsl.CleanCleanupOutput(result)
		if err != nil {
			return formatCleanupError(i18n.T("clean.result_cache"), fmt.Errorf("%s\n%s", err.Error(), result))
		}

		lines := make([]string, 0)
		for _, line := range strings.Split(strings.TrimSpace(result), "\n") {
			line = strings.TrimSpace(line)
			if line != "" {
				lines = append(lines, line)
			}
		}
		if len(lines) == 0 {
			lines = append(lines, i18n.T("clean.nothing_to_remove"))
		}

		return i18n.T("clean.cleaned") + "\n\n" +
			i18n.T("clean.cache") + "\n" +
			strings.Join(lines, "\n")
	}

	formatCleanupError = func(operation string, err error) string {
		message := strings.ToLower(wsl.CleanCleanupOutput(err.Error()))
		switch {
		case containsAnySubstring(message, []string{
			"buildkit is not running",
			"no buildkit host",
			"buildkitd не запущен",
			"buildctl needs to be installed",
			"buildkitd.sock",
		}):
			return i18n.T("clean.buildkit_skipped", operation)
		case strings.Contains(message, "failed to ping to host"):
			return i18n.T("clean.containerd_unavailable", operation)
		default:
			return i18n.T("common.error") + "\n\n" + wsl.CleanCleanupOutput(err.Error())
		}
	}

	formatCleanupResult := func(operation, result string, err error) string {
		if err != nil {
			return formatCleanupError(operation, err)
		}
		cleaned := wsl.CleanCleanupOutput(result)
		lower := strings.ToLower(cleaned)
		if cleaned == "" || strings.Contains(lower, "не найдены") || strings.Contains(lower, "нечего") {
			return i18n.T("clean.result_nothing", operation)
		}
		if strings.Contains(lower, "не удалось удалить сеть") {
			return i18n.T("clean.result_network_in_use", operation)
		}
		return i18n.T("clean.result_completed", operation)
	}

	btnCache := widget.NewButton(i18n.T("clean.cache"), nil)
	btnCache.OnTapped = func() {
		safeUI(func() {
			setResult(i18n.T("clean.cleaning_cache"), false)
			btnCache.Disable()
		})
		go func() {
			defer func() {
				if r := recover(); r != nil {
					safeUI(func() {
						setResult(i18n.T("clean.panic", r), true)
						btnCache.Enable()
						btnCache.Refresh()
						lblResult.Refresh()
					})
				}
			}()
			select {
			case <-wsl.AppContext().Done():
				return
			default:
			}
			res, err := wsl.CleanNerdctlCache()
			safeUI(func() {
				setResult(formatCacheResult(res, err), true)
				btnCache.Enable()
				btnCache.Refresh()
				lblResult.Refresh()
			})
		}()
	}

	btnVolumes := widget.NewButton(i18n.T("clean.volumes"), nil)
	btnVolumes.OnTapped = func() {
		safeUI(func() {
			setResult(i18n.T("clean.cleaning_volumes"), false)
			btnVolumes.Disable()
		})
		go func() {
			defer func() {
				if r := recover(); r != nil {
					safeUI(func() {
						setResult(i18n.T("clean.panic", r), true)
						btnVolumes.Enable()
						btnVolumes.Refresh()
						lblResult.Refresh()
					})
				}
			}()
			select {
			case <-wsl.AppContext().Done():
				return
			default:
			}
			ctx, cancel := context.WithCancel(wsl.AppContext())
			defer cancel()
			res, err := wsl.CleanUnusedVolumes(ctx)
			safeUI(func() {
				setResult(formatCleanupResult(i18n.T("clean.result_volumes"), res, err), true)
				btnVolumes.Enable()
				btnVolumes.Refresh()
				lblResult.Refresh()
			})
		}()
	}

	btnNetworks := widget.NewButton(i18n.T("clean.networks"), nil)
	btnNetworks.OnTapped = func() {
		safeUI(func() {
			setResult(i18n.T("clean.cleaning_networks"), false)
			btnNetworks.Disable()
		})
		go func() {
			defer func() {
				if r := recover(); r != nil {
					safeUI(func() {
						setResult(i18n.T("clean.panic", r), true)
						btnNetworks.Enable()
						btnNetworks.Refresh()
						lblResult.Refresh()
					})
				}
			}()
			select {
			case <-wsl.AppContext().Done():
				return
			default:
			}
			ctx, cancel := context.WithCancel(wsl.AppContext())
			defer cancel()
			res, err := wsl.CleanUnusedNetworks(ctx)
			safeUI(func() {
				setResult(formatCleanupResult(i18n.T("clean.result_networks"), res, err), true)
				btnNetworks.Enable()
				btnNetworks.Refresh()
				lblResult.Refresh()
			})
		}()
	}

	btnImages := widget.NewButton(i18n.T("clean.images"), nil)
	btnImages.OnTapped = func() {
		safeUI(func() {
			setResult(i18n.T("clean.cleaning_images"), false)
			btnImages.Disable()
		})
		go func() {
			defer func() {
				if r := recover(); r != nil {
					safeUI(func() {
						setResult(i18n.T("clean.panic", r), true)
						btnImages.Enable()
						btnImages.Refresh()
						lblResult.Refresh()
					})
				}
			}()
			select {
			case <-wsl.AppContext().Done():
				return
			default:
			}
			ctx, cancel := context.WithCancel(wsl.AppContext())
			defer cancel()
			res, err := wsl.CleanUntaggedImages(ctx)
			safeUI(func() {
				setResult(formatCleanupResult(i18n.T("clean.result_images"), res, err), true)
				btnImages.Enable()
				btnImages.Refresh()
				lblResult.Refresh()
			})
		}()
	}

	btnBuildkit := widget.NewButton(i18n.T("clean.buildkit"), nil)
	btnBuildkit.OnTapped = func() {
		safeUI(func() {
			setResult(i18n.T("clean.cleaning_buildkit"), false)
			btnBuildkit.Disable()
		})
		go func() {
			defer func() {
				if r := recover(); r != nil {
					safeUI(func() {
						setResult(i18n.T("clean.panic", r), true)
						btnBuildkit.Enable()
						btnBuildkit.Refresh()
						lblResult.Refresh()
					})
				}
			}()
			select {
			case <-wsl.AppContext().Done():
				return
			default:
			}
			ctx, cancel := context.WithCancel(wsl.AppContext())
			defer cancel()
			res, err := wsl.CleanBuildkitCache(ctx)
			safeUI(func() {
				setResult(formatCleanupResult(i18n.T("clean.result_buildkit"), res, err), true)
				btnBuildkit.Enable()
				btnBuildkit.Refresh()
				lblResult.Refresh()
			})
		}()
	}

	btnVHDX := widget.NewButton(i18n.T("clean.vhdx"), nil)
	btnVHDX.OnTapped = func() {
		warning := widget.NewLabel(i18n.T("clean.vhdx_warning"))
		warning.Wrapping = fyne.TextWrapWord
		warningArea := container.NewGridWrap(fyne.NewSize(500, 100), warning)
		confirmDialog := dialog.NewCustomConfirm(
			i18n.T("clean.vhdx_title"),
			i18n.T("clean.vhdx_confirm"),
			i18n.T("dialogs.cancel"),
			warningArea,
			func(ok bool) {
				if !ok {
					return
				}
				safeUI(func() {
					setResult(i18n.T("clean.cleaning_vhdx"), false)
					btnVHDX.Disable()
				})
				go func() {
					err := wsl.StartVHDXCompactionWorker(wsl.GetWslDistro(), string(i18n.GetCurrentLocale()), os.Getpid())
					if err != nil {
						safeUI(func() {
							setResult(i18n.T("clean.vhdx_error", err.Error()), true)
							btnVHDX.Enable()
							btnVHDX.Refresh()
						})
						return
					}
					safeUI(func() {
						win.Close()
					})
				}()
			},
			win,
		)
		confirmDialog.Resize(fyne.NewSize(560, 250))
		confirmDialog.Show()
	}

	btnFull := widget.NewButton(i18n.T("clean.full"), nil)
	btnFull.OnTapped = func() {
		safeUI(func() {
			setResult(i18n.T("clean.cleaning_full"), false)
			btnFull.Disable()
		})
		go func() {
			defer func() {
				if r := recover(); r != nil {
					safeUI(func() {
						setResult(i18n.T("clean.panic", r), true)
						btnFull.Enable()
						btnFull.Refresh()
						lblResult.Refresh()
					})
				}
			}()
			select {
			case <-wsl.AppContext().Done():
				return
			default:
			}
			ctx, cancel := context.WithCancel(wsl.AppContext())
			defer cancel()

			var results []string

			if res, err := wsl.CleanNerdctlCache(); err == nil {
				results = append(results, i18n.T("clean.cache")+": "+wsl.CleanCleanupOutput(res))
			}
			if res, err := wsl.CleanContainerdLogs(); err == nil {
				results = append(results, i18n.T("clean.result_logs")+": "+wsl.CleanCleanupOutput(res))
			}
			if res, err := wsl.CleanUnusedVolumes(ctx); err == nil {
				results = append(results, i18n.T("clean.volumes")+": "+wsl.CleanCleanupOutput(res))
			}
			if res, err := wsl.CleanUnusedNetworks(ctx); err == nil {
				results = append(results, i18n.T("clean.networks")+": "+wsl.CleanCleanupOutput(res))
			}
			if res, err := wsl.CleanUntaggedImages(ctx); err == nil {
				results = append(results, i18n.T("clean.images")+": "+wsl.CleanCleanupOutput(res))
			}
			if res, err := wsl.CleanBuildkitCache(ctx); err == nil {
				results = append(results, i18n.T("clean.buildkit")+":\n"+wsl.CleanCleanupOutput(res))
			}

			safeUI(func() {
				if len(results) > 0 {
					setResult(i18n.T("clean.cleaned")+":\n"+strings.Join(results, "\n"), true)
				} else {
					setResult(i18n.T("clean.cleaned_all"), true)
				}
				btnFull.Enable()
				btnFull.Refresh()
				lblResult.Refresh()
			})
		}()
	}

	infoLabel := widget.NewLabel(i18n.T("clean.info"))

	registerPassiveTabNamed(i18n.T("tabs.clean"), nil, func() {
		if resultTimer != nil {
			resultTimer.Stop()
			resultTimer = nil
		}
	})
	return withResponsiveScroll(container.NewVBox(
		widget.NewLabelWithStyle(i18n.T("clean.title"), fyne.TextAlignLeading, fyne.TextStyle{Bold: true}),
		infoLabel,
		container.NewVBox(
			container.NewHBox(btnCache, btnBuildkit),
			container.NewHBox(btnVolumes, btnImages),
			container.NewHBox(btnNetworks, btnVHDX),
			container.NewBorder(nil, nil, nil, nil, btnFull),
		),
		widget.NewSeparator(),
		container.NewVBox(
			widget.NewLabelWithStyle(i18n.T("clean.result_title"), fyne.TextAlignLeading, fyne.TextStyle{Bold: true}),
			lblResult,
		),
	))
}

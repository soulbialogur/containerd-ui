package ui

import (
	"containerd-ui/i18n"
	"containerd-ui/wsl"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/widget"
)

type ScrollableEntry struct {
	widget.Entry
}

func NewScrollableEntry() *ScrollableEntry {
	entry := &ScrollableEntry{}
	entry.Entry.ExtendBaseWidget(entry)
	return entry
}

func (e *ScrollableEntry) Scrolled(_ *fyne.ScrollEvent) {}

func makeSettingEntry(placeHolder string) *ScrollableEntry {
	entry := NewScrollableEntry()
	entry.Wrapping = fyne.TextWrapOff
	entry.Scroll = fyne.ScrollNone
	entry.SetPlaceHolder(placeHolder)
	return entry
}

func makeScrollableSettingEntry(placeHolder string) *ScrollableEntry {
	entry := NewScrollableEntry()
	entry.SetPlaceHolder(placeHolder)
	return entry
}

func (e *ScrollableEntry) MinSize() fyne.Size {
	return fyne.NewSize(360, 32)
}

func makeSettingRow(labelText string, entry *ScrollableEntry) fyne.CanvasObject {
	label := widget.NewLabelWithStyle(labelText, fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
	label.Wrapping = fyne.TextTruncate
	return container.NewGridWithColumns(2,
		label,
		container.NewCenter(container.NewMax(entry)),
	)
}

func makeWideSettingRow(labelText string, entry *ScrollableEntry) fyne.CanvasObject {
	label := widget.NewLabelWithStyle(labelText, fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
	label.Wrapping = fyne.TextTruncate
	return container.NewBorder(nil, nil, label, nil, container.NewMax(entry))
}

func deploymentProxyUIValue(configValue string) string {
	switch configValue {
	case "cloudflare":
		return "Cloudflare Tunnel"
	default:
		return "Traefik + Let's Encrypt"
	}
}

func deploymentProxyConfigValue(uiValue string) string {
	switch uiValue {
	case "Cloudflare Tunnel":
		return "cloudflare"
	default:
		return "traefik"
	}
}

func BuildSettingsTab(win fyne.Window) fyne.CanvasObject {
	config, err := wsl.LoadConfig()
	if err != nil || config == nil {
		config = wsl.DefaultConfig()
	}

	// --- Переключатель языка ---
	langRadio := widget.NewRadioGroup([]string{i18n.T("app.lang_ru"), i18n.T("app.lang_en")}, nil)
	langRadio.Horizontal = true
	currentLang := i18n.GetCurrentLocale()
	if currentLang == i18n.LocaleEN {
		langRadio.SetSelected(i18n.T("app.lang_en"))
	} else {
		langRadio.SetSelected(i18n.T("app.lang_ru"))
	}
	langRadio.OnChanged = func(value string) {
		var locale i18n.Locale
		if value == i18n.T("app.lang_en") {
			locale = i18n.LocaleEN
		} else {
			locale = i18n.LocaleRU
		}
		i18n.SetLocale(locale)
		go func() {
			cfg := wsl.GetConfig()
			if cfg == nil {
				cfg = wsl.DefaultConfig()
			}
			cfg.Language = string(locale)
			if err := wsl.SaveConfig(cfg); err != nil {
				safeUI(func() { showAppError(win, err) })
				return
			}
			safeUI(func() {
				// Большинство виджетов создаёт переведённый текст один раз.
				dlg := dialog.NewCustom(i18n.T("settings.lang_restart"), i18n.T("dialogs.ok"),
					widget.NewLabel(i18n.T("settings.lang_restart_msg")), win)
				dlg.Show()
			})
		}()
	}
	langHint := widget.NewLabel(i18n.T("settings.lang_hint"))
	langHint.TextStyle = fyne.TextStyle{Italic: true}

	entryPath := makeScrollableSettingEntry(i18n.T("settings.project_path_placeholder"))
	entryPath.SetText(wsl.GetActiveProjectPath())

	projectsList := widget.NewList(
		func() int {
			return len(wsl.GetProjects())
		},
		func() fyne.CanvasObject {
			label := widget.NewLabel("template")
			label.Wrapping = fyne.TextTruncate
			return label
		},
		func(id widget.ListItemID, item fyne.CanvasObject) {
			projects := wsl.GetProjects()
			if id < len(projects) {
				label := item.(*widget.Label)
				label.SetText(projects[id].NameWithFallback())
			}
		},
	)

	btnAddProject := widget.NewButton(i18n.T("settings.add_project"), nil)
	btnRemoveProject := widget.NewButton(i18n.T("settings.remove_project"), nil)
	btnRenameProject := widget.NewButton(i18n.T("settings.rename_project"), nil)

	var selectedProjectPath string

	updateProjectsList := func() {
		projectsList.Refresh()
	}

	btnAddProject.OnTapped = func() {
		folderDialog := dialog.NewFolderOpen(func(uri fyne.ListableURI, err error) {
			if err != nil || uri == nil {
				return
			}
			path := uri.Path()
			if path == "" {
				return
			}

			btnAddProject.Disable()
			go func() {
				composeExists := false
				for _, name := range []string{"compose.yaml", "docker-compose.yml"} {
					if _, err := os.Stat(filepath.Join(path, name)); err == nil {
						composeExists = true
						break
					}
				}

				err := wsl.AddProject(path)
				safeUI(func() {
					btnAddProject.Enable()
					if err != nil {
						showAppError(win, err)
						return
					}

					entryPath.SetText(path)
					updateProjectsList()

					msgKey := "settings.project_added_warn"
					if composeExists {
						msgKey = "settings.project_added_ok"
					}
					dialog.ShowCustom(i18n.T("settings.project_added"), i18n.T("dialogs.ok"), widget.NewLabel(i18n.T(msgKey, path)), win)
				})
			}()
		}, win)
		folderDialog.SetTitleText(i18n.T("settings.select_project_folder"))
		folderDialog.SetConfirmText(i18n.T("dialogs.select"))
		folderDialog.SetDismissText(i18n.T("dialogs.cancel"))
		folderDialog.Show()
	}

	btnRemoveProject.OnTapped = func() {
		if selectedProjectPath == "" {
			showAppInfo(win, i18n.T("dialogs.warning"), i18n.T("settings.no_selection_remove"))
			return
		}

		confirmDialog := dialog.NewCustomConfirm(
			i18n.T("settings.confirm_remove_project"),
			i18n.T("settings.remove_project"),
			i18n.T("dialogs.cancel"),
			widget.NewLabel(i18n.T("settings.confirm_remove_project_text")+selectedProjectPath),
			func(confirmed bool) {
				if !confirmed {
					return
				}
				projectPath := selectedProjectPath
				btnRemoveProject.Disable()
				go func() {
					err := wsl.RemoveProject(projectPath)
					safeUI(func() {
						btnRemoveProject.Enable()
						if err != nil {
							showAppError(win, err)
							return
						}
						selectedProjectPath = ""
						entryPath.SetText(wsl.GetActiveProjectPath())
						updateProjectsList()
						dialog.ShowCustom(i18n.T("settings.project_removed"), i18n.T("dialogs.ok"), widget.NewLabel(i18n.T("settings.project_removed_msg")), win)
					})
				}()
			},
			win,
		)
		confirmDialog.Show()
	}

	btnRenameProject.OnTapped = func() {
		if selectedProjectPath == "" {
			showAppInfo(win, i18n.T("dialogs.warning"), i18n.T("settings.no_selection_rename"))
			return
		}

		renameEntry := widget.NewEntry()
		renameEntry.SetPlaceHolder(i18n.T("settings.rename_placeholder"))
		renameEntry.SetText(wsl.ActiveProject().NameWithFallback())

		dlg := dialog.NewCustomConfirm(i18n.T("settings.rename"), i18n.T("settings.rename"), i18n.T("dialogs.cancel"), renameEntry, func(ok bool) {
			if !ok || renameEntry.Text == "" {
				return
			}
			projectPath := selectedProjectPath
			newName := renameEntry.Text
			btnRenameProject.Disable()
			go func() {
				err := wsl.RenameProject(projectPath, newName)
				safeUI(func() {
					btnRenameProject.Enable()
					if err != nil {
						showAppError(win, err)
						return
					}
					updateProjectsList()
					dialog.ShowCustom(i18n.T("settings.renamed"), i18n.T("dialogs.ok"), widget.NewLabel(i18n.T("settings.renamed_msg")), win)
				})
			}()
		}, win)
		dlg.Show()
	}

	projectsList.OnSelected = func(id widget.ListItemID) {
		projects := wsl.GetProjects()
		if id < len(projects) {
			selectedProjectPath = projects[id].Path
			entryPath.SetText(projects[id].Path)
		}
	}
	projectsList.OnUnselected = func(id widget.ListItemID) {
		_ = id
	}

	entryDistro := makeSettingEntry(i18n.T("settings.wsl_distro_placeholder"))
	entryShell := makeSettingEntry(i18n.T("settings.shell_placeholder"))
	entryInitSystem := makeSettingEntry(i18n.T("settings.init_system_placeholder"))
	entryPkgManager := makeSettingEntry(i18n.T("settings.pkg_manager_placeholder"))
	entryPrivilegeCmd := makeSettingEntry(i18n.T("settings.privilege_cmd_placeholder"))
	entryCdPort := makeSettingEntry(i18n.T("settings.grpc_port_placeholder"))
	entryCdNamespace := makeSettingEntry(i18n.T("settings.namespace_placeholder"))
	entryLogTail := makeSettingEntry(i18n.T("settings.log_tail_placeholder"))
	entryCacheTTL := makeSettingEntry(i18n.T("settings.cache_ttl_placeholder"))
	entryMaxWSLCacheSize := makeSettingEntry(i18n.T("settings.max_cache_size_placeholder"))
	entryWSLCacheCleanupAt := makeSettingEntry(i18n.T("settings.cache_cleanup_placeholder"))
	entryRefreshInterval := makeSettingEntry(i18n.T("settings.auto_refresh_placeholder"))

	checkEconomyMode := widget.NewCheck(i18n.T("settings.economy_mode"), nil)
	checkEconomyMode.SetChecked(config.EconomyMode)

	closeWSLModeLabels := map[string]string{
		wsl.CloseWSLModeShutdown: i18n.T("settings.close_wsl_shutdown"),
		wsl.CloseWSLModeKeep:     i18n.T("settings.close_wsl_keep"),
		wsl.CloseWSLModeAsk:      i18n.T("settings.close_wsl_ask"),
	}
	closeWSLModeValues := make(map[string]string, len(closeWSLModeLabels))
	for mode, label := range closeWSLModeLabels {
		closeWSLModeValues[label] = mode
	}
	selectedCloseWSLMode := wsl.NormalizeCloseWSLMode(config.CloseWSLMode)
	closeWSLMode := widget.NewRadioGroup([]string{
		closeWSLModeLabels[wsl.CloseWSLModeShutdown],
		closeWSLModeLabels[wsl.CloseWSLModeKeep],
		closeWSLModeLabels[wsl.CloseWSLModeAsk],
	}, nil)
	closeWSLMode.Horizontal = false
	closeWSLMode.SetSelected(closeWSLModeLabels[selectedCloseWSLMode])
	closeWSLMode.OnChanged = func(label string) {
		if mode, ok := closeWSLModeValues[label]; ok {
			config := wsl.GetConfig()
			if config == nil {
				var err error
				config, err = wsl.LoadConfig()
				if err != nil {
					showAppError(win, err)
					return
				}
			}
			previousMode := wsl.NormalizeCloseWSLMode(config.CloseWSLMode)
			if mode == previousMode {
				selectedCloseWSLMode = mode
				return
			}
			config.CloseWSLMode = mode
			if err := wsl.SaveConfig(config); err != nil {
				closeWSLMode.SetSelected(closeWSLModeLabels[previousMode])
				showAppError(win, err)
				return
			}
			selectedCloseWSLMode = mode
		}
	}

	entryCPU := makeSettingEntry(i18n.T("settings.cpu_placeholder"))
	entryMemory := makeSettingEntry(i18n.T("settings.memory_placeholder"))
	entryMaxParallel := makeSettingEntry(i18n.T("settings.parallel_builds_placeholder"))
	entryContainerConcurrency := makeSettingEntry(i18n.T("settings.container_concurrency_placeholder"))
	entryBuildkitTTL := makeSettingEntry(i18n.T("settings.buildkit_ttl_placeholder"))
	entryBuildkitSize := makeSettingEntry(i18n.T("settings.buildkit_max_size_placeholder"))
	entryBuildkitSize.SetText(config.BuildkitMaxSize)

	proxyRadio := widget.NewRadioGroup([]string{i18n.T("deploy.traefik"), i18n.T("deploy.cloudflare")}, nil)
	proxyRadio.Horizontal = true
	proxyRadio.SetSelected(deploymentProxyUIValue(config.DeploymentProxy))
	if config.DeploymentProxy == "" || (config.DeploymentProxy != "traefik" && config.DeploymentProxy != "cloudflare") {
		proxyRadio.SetSelected("Traefik + Let's Encrypt")
	}
	proxyHint := widget.NewLabel(i18n.T("deploy.proxy_hint"))
	proxyHint.TextStyle = fyne.TextStyle{Italic: true}

	entryBackendService := makeSettingEntry(i18n.T("settings.backend_service_placeholder"))
	entryBackendService.SetText(config.DeployServiceBackend)
	if config.DeployServiceBackend == "" {
		entryBackendService.SetText("backend")
	}

	entryBackendPort := makeSettingEntry(i18n.T("settings.backend_port"))
	entryBackendPort.SetText(strconv.Itoa(config.DeployServiceBackendPort))
	if config.DeployServiceBackendPort == 0 {
		entryBackendPort.SetText("8000")
	}

	entryDeployEmail := makeSettingEntry(i18n.T("settings.deploy_email"))
	entryDeployEmail.SetPlaceHolder(i18n.T("settings.deploy_email_placeholder"))
	if config.DeployEmail != "" {
		entryDeployEmail.SetText(config.DeployEmail)
	}

	entryDeployNetwork := makeSettingEntry(i18n.T("settings.deploy_network_placeholder"))
	entryDeployNetwork.SetText(config.DeployNetwork)

	entryFrontendService := makeSettingEntry(i18n.T("settings.frontend_service_placeholder"))
	entryFrontendService.SetText(config.DeployServiceFrontend)
	if config.DeployServiceFrontend == "" {
		entryFrontendService.SetText("frontend")
	}

	entryFrontendPort := makeSettingEntry(i18n.T("settings.frontend_port"))
	entryFrontendPort.SetText(strconv.Itoa(config.DeployServiceFrontendPort))
	if config.DeployServiceFrontendPort == 0 {
		entryFrontendPort.SetText("80")
	}
	serviceHint := widget.NewLabel(i18n.T("settings.project_name_hint"))
	serviceHint.TextStyle = fyne.TextStyle{Italic: true}

	checkSquash := widget.NewCheck(i18n.T("settings.squash_layers"), nil)
	checkSquash.SetChecked(config.SquashLayers)

	compressionRadio := widget.NewRadioGroup([]string{"gzip", "zstd", "none"}, nil)
	compressionRadio.Horizontal = true
	compressionRadio.SetSelected(config.Compression)

	compressionLevel := widget.NewEntry()
	compressionLevel.Wrapping = fyne.TextWrapOff
	compressionLevel.Scroll = fyne.ScrollNone
	compressionLevel.SetPlaceHolder("1-9")
	compressionLevel.SetText(strconv.Itoa(config.CompressionLevel))
	if config.Compression == "gzip" || config.Compression == "zstd" {
		compressionLevel.Enable()
	} else {
		compressionLevel.Disable()
	}
	compressionLevelLabel := widget.NewLabel(i18n.T("settings.compression_level", float64(config.CompressionLevel)))

	compressionLevel.OnChanged = func(value string) {
		level, err := strconv.Atoi(value)
		if err == nil && level >= 1 && level <= 9 {
			compressionLevelLabel.SetText(i18n.T("settings.compression_level", float64(level)))
		}
	}

	compressionRadio.OnChanged = func(value string) {
		if value == "gzip" || value == "zstd" {
			compressionLevel.Enable()
		} else {
			compressionLevel.Disable()
		}
	}

	btnOpenExplorer := widget.NewButton(i18n.T("settings.open_explorer"), nil)
	btnCheckPath := widget.NewButton(i18n.T("settings.check_path"), nil)
	btnDetect := widget.NewButton(i18n.T("settings.auto_detect"), nil)
	btnDetectEnv := widget.NewButton(i18n.T("settings.detect_env"), nil)
	btnSave := widget.NewButton(i18n.T("settings.save"), nil)
	btnReset := widget.NewButton(i18n.T("settings.reset"), nil)

	updateUI := func() {
		go func() {
			cfg, err := wsl.LoadConfig()
			if err != nil || cfg == nil {
				cfg = wsl.DefaultConfig()
			}
			safeUI(func() {
				entryPath.SetText(wsl.GetActiveProjectPath())
				entryDistro.SetText(cfg.WslDistro)
				entryShell.SetText(cfg.Shell)
				entryInitSystem.SetText(cfg.InitSystem)
				entryPkgManager.SetText(cfg.PkgManager)
				entryPrivilegeCmd.SetText(cfg.PrivilegeCmd)
				entryCdPort.SetText(strconv.Itoa(cfg.CdPort))
				entryCdNamespace.SetText(cfg.CdNamespace)
				entryLogTail.SetText(strconv.Itoa(cfg.LogTail))
				entryCacheTTL.SetText(strconv.Itoa(cfg.WslCacheTTL))
				entryMaxWSLCacheSize.SetText(strconv.FormatInt(cfg.MaxWSLCacheSize, 10))
				entryWSLCacheCleanupAt.SetText(strconv.Itoa(cfg.WSLCacheCleanupAt))
				entryRefreshInterval.SetText(strconv.Itoa(cfg.AutoRefreshInterval))
				checkEconomyMode.SetChecked(cfg.EconomyMode)
				entryCPU.SetText(cfg.DefaultCPU)
				entryMemory.SetText(cfg.DefaultMemory)
				entryMaxParallel.SetText(strconv.Itoa(cfg.MaxParallelism))
				entryContainerConcurrency.SetText(strconv.Itoa(cfg.ContainerOperationConcurrency))
				entryBuildkitTTL.SetText(strconv.Itoa(cfg.BuildkitCacheTTL))
				entryBuildkitSize.SetText(cfg.BuildkitMaxSize)
				checkSquash.SetChecked(cfg.SquashLayers)
				compressionRadio.SetSelected(cfg.Compression)
				compressionLevel.SetText(strconv.Itoa(cfg.CompressionLevel))
				compressionLevelLabel.SetText(i18n.T("settings.compression_level", float64(cfg.CompressionLevel)))
				if cfg.Compression == "gzip" || cfg.Compression == "zstd" {
					compressionLevel.Enable()
				} else {
					compressionLevel.Disable()
				}
				proxyRadio.SetSelected(deploymentProxyUIValue(cfg.DeploymentProxy))
				entryDeployEmail.SetText(cfg.DeployEmail)
				entryBackendService.SetText(cfg.DeployServiceBackend)
				entryBackendPort.SetText(strconv.Itoa(cfg.DeployServiceBackendPort))
				entryFrontendService.SetText(cfg.DeployServiceFrontend)
				entryFrontendPort.SetText(strconv.Itoa(cfg.DeployServiceFrontendPort))
				entryDeployNetwork.SetText(cfg.DeployNetwork)
			})
		}()
	}

	btnOpenExplorer.OnTapped = func() {
		go func() {
			select {
			case <-wsl.AppContext().Done():
				return
			default:
			}
			cmd := exec.Command("explorer.exe")
			_ = cmd.Run()
		}()
	}

	btnCheckPath.OnTapped = func() {
		path := entryPath.Text
		if path == "" {
			showAppInfo(win, i18n.T("dialogs.warning"), i18n.T("settings.no_path_msg"))
			return
		}

		path = filepath.Clean(path)

		btnCheckPath.Disable()
		go func() {
			dirInfo, err := os.Stat(path)
			if err != nil || !dirInfo.IsDir() {
				safeUI(func() {
					btnCheckPath.Enable()
					dialog.ShowCustom(i18n.T("settings.path_not_found"), i18n.T("dialogs.ok"), widget.NewLabel(i18n.T("settings.path_not_found_msg", path, localizedErrorMessage(err))), win)
				})
				return
			}

			composeExists := false
			for _, name := range []string{"compose.yaml", "docker-compose.yml"} {
				if _, err := os.Stat(filepath.Join(path, name)); err == nil {
					composeExists = true
					break
				}
			}
			safeUI(func() {
				btnCheckPath.Enable()
				if composeExists {
					dialog.ShowCustom(i18n.T("settings.path_checked_ok"), i18n.T("dialogs.ok"),
						widget.NewLabel(i18n.T("settings.path_ok", path)),
						win)
				} else {
					dialog.ShowCustom(i18n.T("settings.path_checked_warn"), i18n.T("dialogs.ok"),
						widget.NewLabel(i18n.T("settings.path_warn", path)),
						win)
				}
			})
		}()
	}

	btnDetect.OnTapped = func() {
		btnDetect.Disable()
		btnDetect.SetText(i18n.T("settings.searching"))
		btnDetect.Refresh()

		go func() {
			ctx, cancel := context.WithTimeout(wsl.AppContext(), 2*time.Minute)
			defer cancel()
			path := wsl.DetectProjectPathContext(ctx)
			searchErr := ctx.Err()
			if wsl.AppContext().Err() != nil {
				return
			}

			var setPathErr error
			if searchErr == nil && path != "" {
				setPathErr = wsl.SetProjectPath(path)
			}
			safeUI(func() {
				btnDetect.Enable()
				btnDetect.SetText(i18n.T("settings.auto_detect"))
				btnDetect.Refresh()
				switch {
				case searchErr == context.DeadlineExceeded:
					dialog.ShowCustom(i18n.T("settings.not_detected"), i18n.T("dialogs.ok"), widget.NewLabel(i18n.T("settings.detect_timeout")), win)
				case searchErr != nil:
					return
				case setPathErr != nil:
					showAppError(win, setPathErr)
				case path != "":
					updateUI()
					dialog.ShowCustom(i18n.T("settings.detected"), i18n.T("dialogs.ok"), widget.NewLabel(i18n.T("settings.detected_msg", path)), win)
				default:
					dialog.ShowCustom(i18n.T("settings.not_detected"), i18n.T("dialogs.ok"), widget.NewLabel(i18n.T("settings.not_detected_msg")), win)
				}
			})
		}()
	}

	btnDetectEnv.OnTapped = func() {
		btnDetectEnv.Disable()
		btnDetectEnv.SetText(i18n.T("settings.searching"))
		btnDetectEnv.Refresh()

		go func() {
			select {
			case <-wsl.AppContext().Done():
				return
			default:
			}

			env := wsl.DetectEnvironment()
			msg := i18n.T("settings.environment_detected_details",
				env.Shell, env.PkgManager, env.InitSystem, env.PrivilegeCmd)
			safeUI(func() {
				dialog.ShowCustom(i18n.T("settings.env_detected"), i18n.T("dialogs.ok"), widget.NewLabel(msg), win)
				btnDetectEnv.Enable()
				btnDetectEnv.SetText(i18n.T("settings.detect_env"))
				btnDetectEnv.Refresh()
			})
		}()
	}

	btnSave.OnTapped = func() {
		cfg := wsl.GetConfig()
		if cfg == nil {
			cfg = wsl.DefaultConfig()
		}
		previousDistro := strings.TrimSpace(cfg.WslDistro)
		projectPath := strings.TrimSpace(entryPath.Text)
		requestedDistro := strings.TrimSpace(entryDistro.Text)
		if shell := entryShell.Text; shell != "" {
			cfg.Shell = shell
		}
		if initSys := entryInitSystem.Text; initSys != "" {
			cfg.InitSystem = initSys
		}
		if pkgMgr := entryPkgManager.Text; pkgMgr != "" {
			cfg.PkgManager = pkgMgr
		}
		if privCmd := entryPrivilegeCmd.Text; privCmd != "" {
			cfg.PrivilegeCmd = privCmd
		}
		if portStr := entryCdPort.Text; portStr != "" {
			if port, err := strconv.Atoi(portStr); err == nil {
				cfg.CdPort = port
			}
		}
		if namespace := strings.TrimSpace(entryCdNamespace.Text); namespace != "" {
			cfg.CdNamespace = namespace
		}
		if tailStr := entryLogTail.Text; tailStr != "" {
			if tail, err := strconv.Atoi(tailStr); err == nil {
				cfg.LogTail = tail
			}
		}
		if ttlStr := entryCacheTTL.Text; ttlStr != "" {
			if ttl, err := strconv.Atoi(ttlStr); err == nil {
				cfg.WslCacheTTL = ttl
			}
		}
		if maxSizeStr := entryMaxWSLCacheSize.Text; maxSizeStr != "" {
			if maxSize, err := strconv.ParseInt(maxSizeStr, 10, 64); err == nil && maxSize >= 0 {
				cfg.MaxWSLCacheSize = maxSize
			}
		}
		if cleanupAtStr := entryWSLCacheCleanupAt.Text; cleanupAtStr != "" {
			if cleanupAt, err := strconv.Atoi(cleanupAtStr); err == nil && cleanupAt >= 0 {
				cfg.WSLCacheCleanupAt = cleanupAt
			}
		}
		if refreshStr := entryRefreshInterval.Text; refreshStr != "" {
			if refresh, err := strconv.Atoi(refreshStr); err == nil {
				cfg.AutoRefreshInterval = refresh
			}
		}
		cfg.EconomyMode = checkEconomyMode.Checked
		cfg.CloseWSLMode = selectedCloseWSLMode

		cfg.DefaultCPU = entryCPU.Text
		cfg.DefaultMemory = entryMemory.Text

		if parallelStr := entryMaxParallel.Text; parallelStr != "" {
			if parallel, err := strconv.Atoi(parallelStr); err == nil && parallel >= 0 {
				cfg.MaxParallelism = parallel
			}
		}
		if concurrencyStr := entryContainerConcurrency.Text; concurrencyStr != "" {
			if concurrency, err := strconv.Atoi(concurrencyStr); err == nil && concurrency >= 1 {
				cfg.ContainerOperationConcurrency = concurrency
			}
		}

		if ttlStr := entryBuildkitTTL.Text; ttlStr != "" {
			if ttl, err := strconv.Atoi(ttlStr); err == nil && ttl >= 0 {
				cfg.BuildkitCacheTTL = ttl
			}
		}
		cfg.BuildkitMaxSize = entryBuildkitSize.Text

		cfg.SquashLayers = checkSquash.Checked
		cfg.Compression = compressionRadio.Selected
		compressionLevelValue, err := strconv.Atoi(compressionLevel.Text)
		if err != nil || compressionLevelValue < 1 || compressionLevelValue > 9 {
			showErrorDialog(win, i18n.T("settings.compression_level_invalid"))
			return
		}
		cfg.CompressionLevel = compressionLevelValue
		cfg.DeploymentProxy = deploymentProxyConfigValue(proxyRadio.Selected)
		cfg.DeployEmail = strings.TrimSpace(entryDeployEmail.Text)
		cfg.DeployServiceBackend = strings.TrimSpace(entryBackendService.Text)
		cfg.DeployServiceFrontend = strings.TrimSpace(entryFrontendService.Text)
		if network := strings.TrimSpace(entryDeployNetwork.Text); network != "" {
			cfg.DeployNetwork = network
		}
		if port, err := strconv.Atoi(entryBackendPort.Text); err == nil && port > 0 {
			cfg.DeployServiceBackendPort = port
		}
		if port, err := strconv.Atoi(entryFrontendPort.Text); err == nil && port > 0 {
			cfg.DeployServiceFrontendPort = port
		}

		btnSave.Disable()
		btnSave.SetText(i18n.T("common.loading"))
		go func() {
			var operationErr error
			var validationMessage string
			if previousDistro == "" {
				previousDistro = wsl.DetectWslDistro()
			}

			if projectPath != "" {
				path := filepath.Clean(projectPath)
				if operationErr = wsl.AddProject(path); operationErr != nil {
					operationErr = wsl.SetActiveProject(path)
				}
				if operationErr == nil {
					if latest := wsl.GetConfig(); latest != nil {
						cfg.Projects = latest.Projects
						cfg.ActiveProjectPath = latest.ActiveProjectPath
						cfg.ProjectPath = latest.ProjectPath
					}
				}
				projectPath = path
			}

			distro := requestedDistro
			if operationErr == nil && distro != "" && !wsl.IsWslDistroAvailable(distro) {
				distro = wsl.DetectWslDistro()
				if distro == "" {
					validationMessage = i18n.T("settings.wsl_distro_not_found", requestedDistro)
				}
			} else if operationErr == nil && distro == "" {
				distro = wsl.DetectWslDistro()
			}
			if operationErr == nil && validationMessage == "" && distro != "" && !wsl.IsSupportedWslDistro(distro) {
				validationMessage = i18n.T("settings.wsl_distro_unsupported", strings.Join(wsl.GetSupportedWslDistroNames(), ", "))
			}

			distroChanged := !strings.EqualFold(previousDistro, strings.TrimSpace(distro))
			if operationErr == nil && validationMessage == "" {
				cfg.WslDistro = distro
				if distroChanged {
					cfg.Shell = ""
					cfg.InitSystem = ""
					cfg.PkgManager = ""
					cfg.PrivilegeCmd = ""
				}
				operationErr = wsl.SaveConfig(cfg)
			}

			if operationErr == nil && validationMessage == "" {
				wsl.InitConfigCache(cfg)
				if distroChanged {
					wsl.InvalidateEnvironmentCache()
				}
				SetEconomyMode(cfg.EconomyMode)
			}

			safeUI(func() {
				btnSave.Enable()
				btnSave.SetText(i18n.T("settings.save"))
				if operationErr != nil {
					showAppError(win, operationErr)
					return
				}
				if validationMessage != "" {
					showErrorDialog(win, validationMessage)
					return
				}
				if projectPath != "" {
					entryPath.SetText(projectPath)
				}
				entryDistro.SetText(cfg.WslDistro)
				if distroChanged {
					entryShell.SetText("")
					entryInitSystem.SetText("")
					entryPkgManager.SetText("")
					entryPrivilegeCmd.SetText("")
				}
				dialog.ShowCustom(i18n.T("settings.saved"), i18n.T("dialogs.ok"), widget.NewLabel(i18n.T("settings.saved_hint")), win)
			})
		}()
	}

	btnReset.OnTapped = func() {
		confirmDialog := dialog.NewCustomConfirm(
			i18n.T("settings.confirm_reset"),
			i18n.T("settings.reset"),
			i18n.T("dialogs.cancel"),
			widget.NewLabel(i18n.T("settings.confirm_reset_text")),
			func(confirmed bool) {
				if !confirmed {
					return
				}
				btnReset.Disable()
				go func() {
					cfg := wsl.DefaultConfig()
					err := wsl.SaveConfig(cfg)
					if err == nil {
						wsl.InitConfigCache(cfg)
						wsl.InvalidateEnvironmentCache()
						SetEconomyMode(cfg.EconomyMode)
					}
					safeUI(func() {
						btnReset.Enable()
						if err != nil {
							showAppError(win, err)
							return
						}
						updateUI()
						selectedCloseWSLMode = wsl.CloseWSLModeAsk
						closeWSLMode.SetSelected(closeWSLModeLabels[selectedCloseWSLMode])
						dialog.ShowCustom(i18n.T("settings.reset_done"), i18n.T("dialogs.ok"), widget.NewLabel(i18n.T("settings.reset_hint")), win)
					})
				}()
			},
			win,
		)
		confirmDialog.Show()
	}

	infoLabel := widget.NewLabel(i18n.T("settings.info_text"))
	infoLabel.Wrapping = fyne.TextTruncate

	basicCard := widget.NewCard(i18n.T("settings.basic"), "",
		container.NewVBox(
			makeWideSettingRow(i18n.T("settings.project_path"), entryPath),
			container.NewHBox(btnOpenExplorer, btnCheckPath, btnDetect),
			widget.NewSeparator(),

			makeSettingRow(i18n.T("settings.wsl_distro"), entryDistro),
			widget.NewSeparator(),

			makeSettingRow(i18n.T("settings.grpc_port"), entryCdPort),
			widget.NewSeparator(),

			makeSettingRow(i18n.T("settings.namespace"), entryCdNamespace),
			widget.NewSeparator(),

			makeSettingRow(i18n.T("settings.log_tail"), entryLogTail),
			widget.NewSeparator(),

			makeSettingRow(i18n.T("settings.cache_ttl"), entryCacheTTL),
			widget.NewSeparator(),

			makeSettingRow(i18n.T("settings.max_cache_size"), entryMaxWSLCacheSize),
			widget.NewSeparator(),

			makeSettingRow(i18n.T("settings.cache_cleanup"), entryWSLCacheCleanupAt),
			widget.NewSeparator(),

			makeSettingRow(i18n.T("settings.auto_refresh"), entryRefreshInterval),
		),
	)

	buildCard := widget.NewCard(i18n.T("settings.build"), "",
		container.NewVBox(
			checkSquash,
			widget.NewSeparator(),
			widget.NewLabelWithStyle(i18n.T("settings.compression"), fyne.TextAlignLeading, fyne.TextStyle{Bold: true}),
			compressionRadio,
			container.NewHBox(container.NewGridWrap(fyne.NewSize(56, 32), compressionLevel), compressionLevelLabel),
			container.NewHBox(
				widget.NewLabel(i18n.T("settings.compression_hint")),
			),
		),
	)

	cpuHint := widget.NewLabel(i18n.T("settings.cpu_hint"))
	cpuHint.TextStyle = fyne.TextStyle{Italic: true}
	memoryHint := widget.NewLabel(i18n.T("settings.memory_hint"))
	memoryHint.TextStyle = fyne.TextStyle{Italic: true}
	parallelHint := widget.NewLabel(i18n.T("settings.parallel_hint"))
	parallelHint.TextStyle = fyne.TextStyle{Italic: true}
	buildkitTTLLimit := widget.NewLabel(i18n.T("settings.buildkit_ttl_hint"))
	buildkitTTLLimit.TextStyle = fyne.TextStyle{Italic: true}
	buildkitSizeLimit := widget.NewLabel(i18n.T("settings.buildkit_size_hint"))
	buildkitSizeLimit.TextStyle = fyne.TextStyle{Italic: true}

	proxyCard := widget.NewCard(i18n.T("settings.proxy"), "",
		container.NewVBox(
			proxyRadio,
			proxyHint,
		),
	)

	serviceCard := widget.NewCard(i18n.T("settings.services"), i18n.T("settings.project_name_hint"),
		container.NewVBox(
			makeSettingRow(i18n.T("settings.deploy_network"), entryDeployNetwork),
			widget.NewLabel(i18n.T("settings.network_hint")),
			widget.NewSeparator(),
			makeSettingRow(i18n.T("settings.backend_service"), entryBackendService),
			widget.NewSeparator(),
			makeSettingRow(i18n.T("settings.frontend_service"), entryFrontendService),
			serviceHint,
		),
	)

	limitCard := widget.NewCard(i18n.T("settings.limits"), "",
		container.NewVBox(
			makeSettingRow(i18n.T("settings.cpu_limit"), entryCPU),
			cpuHint,
			widget.NewSeparator(),
			makeSettingRow(i18n.T("settings.memory_limit"), entryMemory),
			memoryHint,
			widget.NewSeparator(),
			makeSettingRow(i18n.T("settings.parallel_builds"), entryMaxParallel),
			parallelHint,
			widget.NewSeparator(),
			makeSettingRow(i18n.T("settings.container_concurrency"), entryContainerConcurrency),
			widget.NewLabel(i18n.T("settings.container_concurrency_hint")),
			widget.NewSeparator(),
			makeSettingRow(i18n.T("settings.buildkit_ttl"), entryBuildkitTTL),
			buildkitTTLLimit,
			widget.NewSeparator(),
			makeSettingRow(i18n.T("settings.buildkit_max_size"), entryBuildkitSize),
			buildkitSizeLimit,
		),
	)

	projectCard := widget.NewCard(i18n.T("settings.projects"), i18n.T("settings.project_list_hint"),
		container.NewVBox(
			makeWideSettingRow(i18n.T("settings.active_project"), entryPath),
			container.NewHBox(btnAddProject, btnRemoveProject, btnRenameProject),
			widget.NewSeparator(),
			widget.NewLabelWithStyle(i18n.T("settings.project_list"), fyne.TextAlignLeading, fyne.TextStyle{Bold: true}),
			container.NewMax(projectsList),
			widget.NewLabel(i18n.T("settings.project_list_hint")),
		),
	)

	envCard := widget.NewCard(i18n.T("settings.environment"), i18n.T("settings.environment_hint"),
		container.NewVBox(
			makeSettingRow(i18n.T("settings.shell"), entryShell),
			widget.NewSeparator(),
			makeSettingRow(i18n.T("settings.init_system"), entryInitSystem),
			widget.NewSeparator(),
			makeSettingRow(i18n.T("settings.pkg_manager"), entryPkgManager),
			widget.NewSeparator(),
			makeSettingRow(i18n.T("settings.privilege_cmd"), entryPrivilegeCmd),
			container.NewHBox(btnDetectEnv),
		),
	)

	// Управление конфигурацией всегда находится в самом низу страницы.
	actionsCard := widget.NewCard("", "",
		container.NewVBox(
			container.NewHBox(btnSave, btnReset),
			checkEconomyMode,
			widget.NewSeparator(),
			widget.NewLabelWithStyle(i18n.T("settings.close_wsl_mode"), fyne.TextAlignLeading, fyne.TextStyle{Bold: true}),
			widget.NewLabel(i18n.T("settings.close_wsl_hint")),
			closeWSLMode,
			widget.NewSeparator(),
			infoLabel,
		),
	)

	langCard := widget.NewCard(i18n.T("settings.language"), "",
		container.NewVBox(
			langRadio,
			langHint,
		),
	)

	content := container.NewVBox(
		container.NewPadded(wrapRoundedCard(langCard)),
		container.NewPadded(wrapRoundedCard(basicCard)),
		container.NewPadded(wrapRoundedCard(envCard)),
		container.NewPadded(wrapRoundedCard(buildCard)),
		container.NewPadded(wrapRoundedCard(proxyCard)),
		container.NewPadded(wrapRoundedCard(serviceCard)),
		container.NewPadded(wrapRoundedCard(limitCard)),
		container.NewPadded(wrapRoundedCard(projectCard)),
		container.NewPadded(wrapRoundedCard(actionsCard)),
	)

	updateUI()

	registerPassiveTabNamed(i18n.T("tabs.settings"), nil, nil)
	return container.NewBorder(
		nil, nil, nil, nil,
		container.NewScroll(content),
	)
}

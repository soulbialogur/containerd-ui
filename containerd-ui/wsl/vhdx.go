package wsl

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

type VHDXCompactResult struct {
	Before      int64
	After       int64
	Path        string
	TrimWarning string
}

func findWslVHDX(distro string) (string, error) {
	root, err := registry.OpenKey(
		registry.CURRENT_USER,
		`Software\Microsoft\Windows\CurrentVersion\Lxss`,
		registry.READ,
	)
	if err != nil {
		return "", fmt.Errorf("не удалось открыть реестр WSL: %w", err)
	}
	defer root.Close()

	ids, err := root.ReadSubKeyNames(-1)
	if err != nil {
		return "", fmt.Errorf("не удалось прочитать список дистрибутивов WSL: %w", err)
	}
	for _, id := range ids {
		entry, err := registry.OpenKey(root, id, registry.READ)
		if err != nil {
			continue
		}
		name, _, nameErr := entry.GetStringValue("DistributionName")
		base, _, baseErr := entry.GetStringValue("BasePath")
		entry.Close()
		if nameErr != nil || baseErr != nil || !strings.EqualFold(strings.TrimSpace(name), strings.TrimSpace(distro)) {
			continue
		}

		vhdx := filepath.Join(base, "ext4.vhdx")
		if _, err := os.Stat(vhdx); err != nil {
			return "", fmt.Errorf("не удалось открыть VHDX дистрибутива %s: %w", distro, err)
		}
		return vhdx, nil
	}
	return "", fmt.Errorf("VHDX-файл дистрибутива %s не найден", distro)
}

func StartVHDXCompactionWorker(distro, locale string, parentPID int) error {
	if !IsSupportedWslDistro(distro) {
		return fmt.Errorf("недопустимый WSL-дистрибутив: %s", distro)
	}
	if locale != "ru" && locale != "en" {
		return fmt.Errorf("недопустимый язык интерфейса: %s", locale)
	}
	if parentPID <= 0 {
		return fmt.Errorf("недопустимый идентификатор приложения: %d", parentPID)
	}
	executable, err := os.Executable()
	if err != nil {
		return fmt.Errorf("не удалось определить путь приложения: %w", err)
	}
	arguments := strings.Join([]string{
		"--compact-vhdx-worker",
		windows.EscapeArg(distro),
		strconv.Itoa(parentPID),
		windows.EscapeArg(locale),
	}, " ")
	verb, err := windows.UTF16PtrFromString("runas")
	if err != nil {
		return err
	}
	file, err := windows.UTF16PtrFromString(executable)
	if err != nil {
		return err
	}
	args, err := windows.UTF16PtrFromString(arguments)
	if err != nil {
		return err
	}
	if err := windows.ShellExecute(0, verb, file, args, nil, windows.SW_HIDE); err != nil {
		return fmt.Errorf("не удалось запустить помощник с правами администратора: %w", err)
	}
	return nil
}

func CompactVHDXWorker(ctx context.Context, distro string, parentPID int) (VHDXCompactResult, error) {
	var result VHDXCompactResult
	if !IsSupportedWslDistro(distro) {
		return result, fmt.Errorf("недопустимый WSL-дистрибутив: %s", distro)
	}
	if parentPID <= 0 {
		return result, fmt.Errorf("недопустимый идентификатор приложения: %d", parentPID)
	}

	vhdx, err := findWslVHDX(distro)
	if err != nil {
		return result, err
	}
	beforeInfo, err := os.Stat(vhdx)
	if err != nil {
		return result, err
	}
	result.Before = beforeInfo.Size()
	result.Path = vhdx

	if err := waitForProcessExit(ctx, uint32(parentPID)); err != nil {
		return result, fmt.Errorf("не удалось дождаться закрытия приложения: %w", err)
	}

	trimCtx, cancelTrim := context.WithTimeout(ctx, 2*time.Minute)
	trimCommand := exec.CommandContext(trimCtx, WslExecutable(), "-d", distro, "-u", "root", "--exec", "fstrim", "-v", "/")
	trimCommand.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if output, err := trimCommand.CombinedOutput(); err != nil {
		result.TrimWarning = strings.TrimSpace(string(output))
		if result.TrimWarning == "" {
			result.TrimWarning = err.Error()
		}
	}
	cancelTrim()

	shutdownCtx, cancelShutdown := context.WithTimeout(ctx, 45*time.Second)
	defer cancelShutdown()
	if err := runVHDXCommand(shutdownCtx, WslExecutable(), "--shutdown"); err != nil {
		return result, fmt.Errorf("не удалось остановить WSL: %w", err)
	}
	if err := runVHDXCommand(shutdownCtx, WslExecutable(), "--manage", distro, "--set-sparse", "true"); err != nil {
		return result, fmt.Errorf("не удалось включить sparse-режим VHDX: %w", err)
	}
	if err := runVHDXCommand(shutdownCtx, WslExecutable(), "--shutdown"); err != nil {
		return result, fmt.Errorf("не удалось остановить WSL перед сжатием: %w", err)
	}

	diskpartScript, err := os.CreateTemp("", "containerd-ui-compact-*.txt")
	if err != nil {
		return result, fmt.Errorf("не удалось создать временный скрипт DiskPart: %w", err)
	}
	scriptPath := diskpartScript.Name()
	defer os.Remove(scriptPath)
	if strings.ContainsRune(vhdx, '"') {
		diskpartScript.Close()
		return result, fmt.Errorf("путь VHDX содержит недопустимый символ кавычки")
	}
	if _, err := fmt.Fprintf(diskpartScript, "select vdisk file=\"%s\"\r\ncompact vdisk\r\nexit\r\n", vhdx); err != nil {
		diskpartScript.Close()
		return result, fmt.Errorf("не удалось записать скрипт DiskPart: %w", err)
	}
	if err := diskpartScript.Close(); err != nil {
		return result, fmt.Errorf("не удалось закрыть скрипт DiskPart: %w", err)
	}

	windowsDir := os.Getenv("WINDIR")
	if windowsDir == "" {
		return result, fmt.Errorf("переменная WINDIR не задана")
	}
	diskpartPath := filepath.Join(windowsDir, "System32", "diskpart.exe")
	diskpartCtx, cancelDiskpart := context.WithTimeout(ctx, 5*time.Minute)
	defer cancelDiskpart()
	if err := runVHDXCommand(diskpartCtx, diskpartPath, "/s", scriptPath); err != nil {
		return result, fmt.Errorf("DiskPart не смог сжать VHDX: %w", err)
	}

	afterInfo, err := os.Stat(vhdx)
	if err != nil {
		return result, fmt.Errorf("не удалось проверить размер VHDX после сжатия: %w", err)
	}
	result.After = afterInfo.Size()
	return result, nil
}

func waitForProcessExit(ctx context.Context, pid uint32) error {
	process, err := windows.OpenProcess(windows.SYNCHRONIZE, false, pid)
	if err != nil {
		if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
			return nil
		}
		return err
	}
	defer windows.CloseHandle(process)

	for {
		state, err := windows.WaitForSingleObject(process, 250)
		if err != nil {
			return err
		}
		if state == windows.WAIT_OBJECT_0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
	}
}

func runVHDXCommand(ctx context.Context, executable string, args ...string) error {
	command := exec.CommandContext(ctx, executable, args...)
	command.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if output, err := command.CombinedOutput(); err != nil {
		detail := strings.TrimSpace(string(output))
		if detail == "" {
			detail = err.Error()
		}
		return fmt.Errorf("%s: %s", filepath.Base(executable), detail)
	}
	return nil
}

package main

import (
	"bytes"
	"compress/gzip"
	"embed"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"containerd-ui/wsl"
)

const distroName = "Alpine-ContainerdUI"

//go:embed assets
var installerAssets embed.FS

func main() {
	if err := install(); err != nil {
		fmt.Fprintf(os.Stderr, "\nОшибка установки: %v\n", err)
		os.Exit(1)
	}
}

func install() error {
	fmt.Println("Установка Alpine + OpenRC + containerd + nerdctl + BuildKit в WSL2")

	distros, err := listWSLDistros()
	if err != nil {
		return err
	}
	if distroExists(distros, distroName) {
		return fmt.Errorf("дистрибутив %q уже существует; он не был изменён", distroName)
	}

	cacheDir, err := os.UserCacheDir()
	if err != nil {
		return fmt.Errorf("не удалось определить локальный каталог данных пользователя: %w", err)
	}
	installDir := filepath.Join(cacheDir, "ContainerdUI", "WSL", distroName)
	if entries, err := os.ReadDir(installDir); err == nil {
		if len(entries) != 0 {
			return fmt.Errorf("каталог установки уже существует и не пуст; он не был изменён: %s", installDir)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("не удалось проверить каталог установки %s: %w", installDir, err)
	}

	archive, err := installerAssets.ReadFile("assets/alpine-wsl-rootfs.tar.gz")
	if err != nil {
		return fmt.Errorf("в установщик не включён образ Alpine: %w", err)
	}
	rootfsPath, err := extractRootfs(archive)
	if err != nil {
		return err
	}
	defer os.Remove(rootfsPath)

	if err := os.MkdirAll(filepath.Dir(installDir), 0755); err != nil {
		return fmt.Errorf("не удалось создать каталог установки: %w", err)
	}
	if err := os.MkdirAll(installDir, 0755); err != nil {
		return fmt.Errorf("не удалось создать каталог дистрибутива: %w", err)
	}

	fmt.Printf("Импорт образа (%s) в %s...\n", formatBytes(int64(len(archive))), installDir)
	if err := runWSL("--import", distroName, installDir, rootfsPath, "--version", "2"); err != nil {
		return fmt.Errorf("не удалось импортировать образ в WSL2: %w", err)
	}

	fmt.Println("Проверка установленного runtime...")
	if err := verifyRuntime(); err != nil {
		return fmt.Errorf("образ импортирован, но проверка runtime завершилась ошибкой; данные дистрибутива оставлены для диагностики: %w", err)
	}

	fmt.Printf("\nГотово. WSL-дистрибутив %q установлен в:\n%s\n", distroName, installDir)
	fmt.Println("Исходный дистрибутив Alpine не изменён. В Containerd UI выберите Alpine-ContainerdUI в Settings.")
	return nil
}

func verifyRuntime() error {
	script := `containerd --version && nerdctl --version && buildctl --version
i=0
while [ "$i" -lt 30 ]; do
	if nerdctl info >/dev/null 2>&1; then
		echo "containerd is ready"
		nerdctl info
		exit 0
	fi
	sleep 1
	i=$((i + 1))
done
nerdctl info`
	encoded := base64.StdEncoding.EncodeToString([]byte(script))
	command := "printf %s " + encoded + " | base64 -d | sh"
	return runWSL("--distribution", distroName, "--user", "root", "--exec", "sh", "-lc", command)
}

func listWSLDistros() ([]string, error) {
	output, err := exec.Command("wsl.exe", "--list", "--quiet").CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("не удалось получить список WSL-дистрибутивов: %w: %s", err, wsl.DecodeWSLOutput(output))
	}

	lines := strings.Split(wsl.DecodeWSLOutput(output), "\n")
	distros := make([]string, 0, len(lines))
	for _, line := range lines {
		if distro := strings.TrimSpace(line); distro != "" {
			distros = append(distros, distro)
		}
	}
	return distros, nil
}

func distroExists(distros []string, name string) bool {
	for _, distro := range distros {
		if strings.EqualFold(strings.TrimSpace(distro), name) {
			return true
		}
	}
	return false
}

func extractRootfs(archive []byte) (string, error) {
	reader, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return "", fmt.Errorf("не удалось открыть включённый архив Alpine: %w", err)
	}
	defer reader.Close()

	file, err := os.CreateTemp("", "alpine-containerdui-*.tar")
	if err != nil {
		return "", fmt.Errorf("не удалось создать временный файл образа: %w", err)
	}
	path := file.Name()
	if _, err := io.Copy(file, reader); err != nil {
		file.Close()
		os.Remove(path)
		return "", fmt.Errorf("не удалось распаковать образ Alpine: %w", err)
	}
	if err := file.Close(); err != nil {
		os.Remove(path)
		return "", fmt.Errorf("не удалось записать образ Alpine: %w", err)
	}
	return path, nil
}

func runWSL(args ...string) error {
	command := exec.Command("wsl.exe", args...)
	command.Stdout = os.Stdout
	command.Stderr = os.Stderr
	if err := command.Run(); err != nil {
		return fmt.Errorf("wsl.exe %s: %w", strings.Join(args, " "), err)
	}
	return nil
}

func formatBytes(size int64) string {
	const mib = 1024 * 1024
	return fmt.Sprintf("%.1f MiB", float64(size)/mib)
}

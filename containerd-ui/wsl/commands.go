package wsl

import (
	"bufio"
	"bytes"
	"container/list"
	"containerd-ui/i18n"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/distribution/reference"
	"golang.org/x/text/encoding/charmap"
	"gopkg.in/yaml.v3"
)

type Container struct {
	ID     string `json:"ID"`
	Name   string `json:"Names"`
	Image  string `json:"Image"`
	Status string `json:"Status"`
	Uptime string `json:"-"`
	Health string `json:"-"`
	Ports  string `json:"Ports"`
}

type Network struct {
	Name       string   `json:"Name"`
	Driver     string   `json:"Driver"`
	Scope      string   `json:"Scope"`
	Containers []string `json:"Containers"`
}

// ShellQuote экранирует строку для sh. Экспортирован для внешних пакетов.
func ShellQuote(value string) string { return shellQuote(value) }

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'"
}

func withAppContext(parent context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(parent)
	appCtx := AppContext()
	if appCtx.Err() != nil {
		cancel()
	}
	stopAppCancel := context.AfterFunc(appCtx, cancel)
	return ctx, func() {
		stopAppCancel()
		cancel()
	}
}

func cleanWSLUserOutput(output string) string {
	return strings.TrimSpace(string(filterWSLNoise([]byte(output), false, true)))
}

func withCommandOutput(err error, output string) error {
	if err == nil {
		return nil
	}

	details := strings.TrimSpace(decodeWSLOutput(filterWSLDiagnosticBytes([]byte(output))))
	if details == "" {
		return err
	}

	const maxErrorDetailsRunes = 4096
	runes := []rune(details)
	if len(runes) > maxErrorDetailsRunes {
		details = "[...truncated...]\n" + string(runes[len(runes)-maxErrorDetailsRunes:])
	}
	return fmt.Errorf("%w: %s", err, details)
}

// CleanWSLUserOutput removes host-level WSL diagnostics from text shown in UI.
func CleanWSLUserOutput(output string) string { return cleanWSLUserOutput(output) }

// CleanCleanupOutput removes WSL diagnostics and internal tool logs from cleanup results.
func CleanCleanupOutput(output string) string {
	return strings.TrimSpace(string(filterWSLNoise([]byte(output), true, true)))
}

func filterWSLDiagnosticBytes(raw []byte) []byte {
	return filterWSLNoise(raw, false, false)
}

func filterWSLNoise(raw []byte, removeInternalLogs, matchWSLAnywhere bool) []byte {
	decoded := decodeWSLOutput(raw)
	lines := strings.Split(decoded, "\n")
	filtered := make([]string, 0, len(lines))
	for _, line := range lines {
		if isWSLDiagnosticLine([]byte(line), matchWSLAnywhere) {
			continue
		}
		if removeInternalLogs && isInternalToolLogLine([]byte(line)) {
			continue
		}
		filtered = append(filtered, line)
	}
	return []byte(strings.Join(filtered, "\n"))
}

func isWSLDiagnosticLine(line []byte, matchAnywhere bool) bool {
	line = bytes.TrimSpace(bytes.Trim(line, "\x00"))
	if len(line) >= 2 && line[0] == 0xFF && line[1] == 0xFE {
		line = line[2:]
	}
	compact := make([]byte, 0, len(line))
	for _, value := range line {
		if value != 0 {
			compact = append(compact, value)
		}
	}
	lower := strings.ToLower(string(compact))
	if matchAnywhere {
		return strings.Contains(lower, "wsl:") || strings.Contains(lower, "wsl.exe:")
	}
	return strings.HasPrefix(lower, "wsl:") || strings.HasPrefix(lower, "wsl.exe:")
}

func isInternalToolLogLine(line []byte) bool {
	compact := make([]byte, 0, len(line))
	for _, value := range line {
		if value != 0 {
			compact = append(compact, value)
		}
	}
	text := strings.ToLower(strings.TrimSpace(string(compact)))
	return strings.HasPrefix(text, "time=\"") &&
		strings.Contains(text, " level=") &&
		strings.Contains(text, " msg=")
}

// decodeWSLOutput приводит смешанный UTF-16/UTF-8 вывод WSL к обычной строке.
func decodeWSLOutput(raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	if looksLikeUTF16LE(raw) {
		for i := 0; i+1 < len(raw); i++ {
			if raw[i] != '\n' {
				continue
			}
			if raw[i+1] == 0 {
				tail := raw[i+2:]
				if bytes.IndexByte(tail, 0) < 0 && utf8.Valid(tail) {
					return decodeUTF16LEBestEffort(raw[:i+2]) + string(tail)
				}
			} else if i%2 == 0 {
				tail := raw[i+1:]
				if bytes.IndexByte(tail, 0) < 0 && utf8.Valid(tail) {
					return decodeUTF16LEBestEffort(raw[:i]) + string(raw[i:])
				}
			}
		}
		return decodeUTF16LEBestEffort(raw)
	}
	if utf8.Valid(raw) {
		return strings.TrimPrefix(string(raw), "\ufeff")
	}
	if decoded, err := charmap.CodePage866.NewDecoder().Bytes(raw); err == nil {
		return strings.TrimPrefix(string(decoded), "\ufeff")
	}

	split := len(raw)
	for k := 0; k < len(raw); k++ {
		if utf8.Valid(raw[k:]) {
			split = k
			break
		}
	}

	var b strings.Builder
	if split > 0 {
		b.WriteString(decodeUTF16LEBestEffort(raw[:split]))
	}
	b.Write(raw[split:])
	return strings.TrimPrefix(b.String(), "\ufeff")
}

func DecodeWSLOutput(raw []byte) string { return decodeWSLOutput(raw) }

func looksLikeUTF16LE(raw []byte) bool {
	if len(raw) >= 2 && raw[0] == 0xFF && raw[1] == 0xFE {
		return true
	}
	if len(raw) < 4 {
		return false
	}
	zeroOdd, zeroEven := 0, 0
	for i, value := range raw {
		if value != 0 {
			continue
		}
		if i%2 == 0 {
			zeroEven++
		} else {
			zeroOdd++
		}
	}
	return zeroOdd >= 2 && zeroOdd > zeroEven && zeroOdd*4 >= len(raw)
}

func decodeUTF16LEBestEffort(b []byte) string {
	if len(b) >= 2 && b[0] == 0xFF && b[1] == 0xFE {
		b = b[2:]
	}
	if len(b)%2 != 0 {
		b = b[:len(b)-1]
	}
	u16 := make([]uint16, 0, len(b)/2)
	for i := 0; i+1 < len(b); i += 2 {
		u16 = append(u16, uint16(b[i])|uint16(b[i+1])<<8)
	}
	return strings.TrimPrefix(string(utf16.Decode(u16)), "\ufeff")
}

type Image struct {
	ID         string `json:"ID"`
	Repository string `json:"Repository"`
	Tag        string `json:"Tag"`
	Size       string `json:"Size"`
	CreatedAt  string `json:"CreatedAt"`
}

type Volume struct {
	Name        string `json:"Name"`
	Driver      string `json:"Driver"`
	Type        string `json:"-"`
	IsBindMount bool   `json:"-"`
	Mountpoint  string `json:"Mountpoint"`
	Size        string `json:"-"`
}

type ContainerStat struct {
	ID     string `json:"ID"`
	Name   string `json:"Name"`
	CPU    string `json:"CPUPerc"`
	Memory string `json:"MemUsage"`
	NetIO  string `json:"NetIO"`
	PIDs   string `json:"PIDs"`
}

type BuildPhase struct {
	Icon     string
	Title    string
	Progress float32
}

func detectBuildkitStepProgress(line string) float32 {
	open := strings.LastIndex(line, "[")
	if open < 0 {
		return -1
	}
	seg := line[open+1:]
	closing := strings.Index(seg, "]")
	if closing < 0 {
		return -1
	}
	seg = seg[:closing]
	slash := strings.Index(seg, "/")
	if slash <= 0 || slash == len(seg)-1 {
		return -1
	}
	before := strings.TrimRight(seg[:slash], " ")
	i := len(before)
	for i > 0 && before[i-1] >= '0' && before[i-1] <= '9' {
		i--
	}
	if i == len(before) {
		return -1
	}
	after := strings.TrimLeft(seg[slash+1:], " ")
	j := 0
	for j < len(after) && after[j] >= '0' && after[j] <= '9' {
		j++
	}
	if j == 0 {
		return -1
	}
	var step, total float32
	if _, err := fmt.Sscanf(before[i:], "%f", &step); err != nil {
		return -1
	}
	if _, err := fmt.Sscanf(after[:j], "%f", &total); err != nil {
		return -1
	}
	if total <= 0 || step < 0 || step > total {
		return -1
	}
	return step / total
}

func detectProgressFromBar(line string) float32 {
	if p := detectBuildkitStepProgress(line); p > 0 {
		return p
	}
	idx := strings.LastIndex(line, "%")
	if idx > 0 {
		start := idx - 1
		for start > 0 && ((line[start] >= '0' && line[start] <= '9') || line[start] == '.') {
			start--
		}
		start++
		if start <= idx {
			numStr := line[start:idx]
			var pct float32
			fmt.Sscanf(numStr, "%f", &pct)
			if pct >= 0 && pct <= 100 {
				return pct / 100.0
			}
		}
	}
	if slash := strings.Index(line, " / "); slash > 0 {
		var done, total float32
		n, _ := fmt.Sscanf(line[:slash], "%f", &done)
		if n == 1 {
			rest := line[slash+3:]
			end := strings.IndexAny(rest, " \t\n")
			if end < 0 {
				end = len(rest)
			}
			fmt.Sscanf(rest[:end], "%f", &total)
			if total > 0 {
				p := done / total
				if p >= 0 && p <= 1 {
					return p
				}
			}
		}
	}
	return -1
}

type buildProgressTracker struct {
	mu           sync.Mutex
	lastProgress float32
}

var globalBuildTracker = &buildProgressTracker{}

func ResetBuildProgress() {
	globalBuildTracker.mu.Lock()
	defer globalBuildTracker.mu.Unlock()
	globalBuildTracker.lastProgress = 0
}

func DetermineBuildPhaseWithTime(output string) BuildPhase {
	globalBuildTracker.mu.Lock()
	if pct := detectMostRecentProgress(output); pct > 0 {
		if pct < globalBuildTracker.lastProgress {
			pct = globalBuildTracker.lastProgress
		}
		globalBuildTracker.lastProgress = pct
	}
	progress := globalBuildTracker.lastProgress
	globalBuildTracker.mu.Unlock()

	icon, title := detectBuildPhaseLabel(output)
	return BuildPhase{Icon: icon, Title: i18n.T(title), Progress: progress}
}

func detectBuildPhaseLabel(output string) (string, string) {
	type phaseLabel struct {
		keywords []string
		icon     string
		titleKey string
	}
	phases := []phaseLabel{
		{[]string{"resolving", "resolve", "load metadata", "load build definition"}, "📦", "build_phase.resolving_deps"},
		{[]string{"using cache", "cached"}, "⚡", "build_phase.using_cache"},
		{[]string{"pulling", "downloading", "download"}, "🌐", "build_phase.pulling"},
		{[]string{"verifying", "verify"}, "✅", "build_phase.verifying"},
		{[]string{"expanding", "unpacking", "extracting"}, "📂", "build_phase.unpacking"},
		{[]string{"compiling", "compile", "building"}, "🔨", "build_phase.compiling"},
		{[]string{"linking", "link"}, "🔗", "build_phase.linking"},
		{[]string{"finalizing", "optimizing", "compressing"}, "✨", "build_phase.optimizing"},
		{[]string{"saving", "exporting", "pushing", "uploading"}, "💾", "build_phase.saving"},
		{[]string{"preparing", "initializing", "starting"}, "🔍", "build_phase.preparing"},
	}
	lines := strings.Split(strings.ToLower(output), "\n")
	for lineIndex := len(lines) - 1; lineIndex >= 0; lineIndex-- {
		line := strings.TrimSpace(lines[lineIndex])
		if line == "" {
			continue
		}
		for _, phase := range phases {
			for _, keyword := range phase.keywords {
				if strings.Contains(line, keyword) {
					return phase.icon, phase.titleKey
				}
			}
		}
	}
	return "⏳", "build_phase.building"
}

func detectMostRecentProgress(output string) float32 {
	lines := strings.Split(output, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line == "" {
			continue
		}
		pct := detectProgressFromBar(line)
		if pct > 0 {
			return pct
		}
	}
	return -1
}

// tailLines возвращает последние n строк вывода (для анализа текущей фазы).
func tailLines(output string, n int) string {
	lines := strings.Split(output, "\n")
	if len(lines) <= n {
		return output
	}
	return strings.Join(lines[len(lines)-n:], "\n")
}

func DetectBuildPhase(output string) BuildPhase {
	return DetermineBuildPhaseWithTime(tailLines(output, 15))
}

func FormatBuildStatus(phase BuildPhase) string {
	return fmt.Sprintf("%s %s", phase.Icon, phase.Title)
}

const defaultBuildkitAddr = "unix:///run/buildkit/buildkitd.sock"

const rootContainerdAddr = "unix:///run/containerd/containerd.sock"

func BuildkitHostAddr() string {
	return defaultBuildkitAddr
}

func BuildkitNamespaceHostAddr() string {
	return "unix:///run/buildkit-" + GetCdNamespace() + "/buildkitd.sock"
}

func runWSLWithTimeout(command string, timeout time.Duration) (string, error) {
	distro := strings.TrimSpace(GetWslDistro())
	if distro == "" {
		return "", fmt.Errorf("WSL-дистрибутив не выбран или не найден")
	}
	ctx, cancel := context.WithTimeout(AppContext(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, WslExecutable(), "-d", distro, "--exec", GetShell(), "-c", command)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Run()
	output := strings.TrimSpace(decodeWSLOutput(filterWSLDiagnosticBytes(out.Bytes())))
	if ctx.Err() == context.DeadlineExceeded {
		return output, withCommandOutput(fmt.Errorf("таймаут WSL-команды (%s)", timeout), output)
	}
	return output, withCommandOutput(err, output)
}

// runWSLAsRootWithTimeout выполняет команду от root через `wsl -u root`.
// В стандартном WSL2 root доступен напрямую, без sudo и без пароля.
func rootWSLSetupEnv() string {
	return `unset XDG_RUNTIME_DIR XDG_DATA_HOME XDG_CACHE_HOME XDG_CONFIG_HOME;
export HOME=/root;
export XDG_DATA_HOME=/root/.local/share;
export XDG_CACHE_HOME=/root/.cache;
export XDG_CONFIG_HOME=/root/.config`
}

func rootWSLCommand(command string) string {
	return rootWSLSetupEnv() + "\n" + command
}

func runWSLAsRootWithTimeout(command string, timeout time.Duration) (string, error) {
	distro := strings.TrimSpace(GetWslDistro())
	if distro == "" {
		return "", fmt.Errorf("WSL-дистрибутив не выбран или не найден")
	}
	ctx, cancel := context.WithTimeout(AppContext(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, WslExecutable(), "-d", distro, "-u", "root", "--exec", GetShell(), "-c", rootWSLCommand(command))
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Run()
	if ctx.Err() == context.DeadlineExceeded {
		return strings.TrimSpace(decodeWSLOutput(filterWSLDiagnosticBytes(out.Bytes()))), fmt.Errorf("таймаут WSL-команды (%s)", timeout)
	}
	return strings.TrimSpace(decodeWSLOutput(filterWSLDiagnosticBytes(out.Bytes()))), err
}

// RunWSLAsRootWithTimeout выполняет диагностическую или служебную команду
// в том же root-контексте, что и операции containerd/nerdctl.
func RunWSLAsRootWithTimeout(command string, timeout time.Duration) (string, error) {
	return runWSLAsRootWithTimeout(command, timeout)
}

func CheckBuildkitd() bool {
	script := `
set -e
export PATH="/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin:${PATH}"
if ! command -v buildctl >/dev/null 2>&1; then
    exit 127
fi

if [ ! -S /run/buildkit/buildkitd.sock ]; then
	exit 1
fi

buildctl --addr ` + defaultBuildkitAddr + ` debug workers </dev/null >/dev/null 2>&1`
	_, err := runWSLAsRootWithTimeout(script, 10*time.Second)
	return err == nil
}

const buildkitDiagScript = `(command -v buildkitd >/dev/null 2>&1 || test -x /usr/local/bin/buildkitd) && echo "DIAG:BKBIN:OK" || echo "DIAG:BKBIN:NO"`

const buildkitdRootLaunchScript = `set -e
 
# В WSL-окружении запуск через -c или sudo может терять стандартный PATH.
# Восстанавливаем его явно, чтобы buildkitd всегда находился по известным
# путям, даже если среда пришла из Windows/NAT-режима.
export PATH="/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin:${PATH}"
 
echo "DIAG: root BuildKit launcher v4" >&2
echo "DIAG: uid=0 shell=$0" >&2
echo "DIAG: distro=WSL root environment" >&2
echo "DIAG: PATH=$PATH" >&2
if ! command -v buildkitd >/dev/null 2>&1; then
	echo "DIAG: buildkitd executable not found" >&2
	exit 127
fi
if ! command -v buildctl >/dev/null 2>&1; then
	echo "DIAG: buildctl executable not found" >&2
	exit 127
fi

echo "DIAG: buildkitd found in PATH" >&2
echo "DIAG: buildctl found in PATH" >&2
 
mkdir -p /run/buildkit
chmod 777 /run/buildkit
 
pkill -x buildkitd 2>/dev/null || true
 
rm -f /run/buildkit/buildkitd.sock
 
setsid nohup buildkitd \
	--addr unix:///run/buildkit/buildkitd.sock \
	--root /var/lib/buildkit \
	--oci-worker=false \
	--containerd-worker=true \
	--containerd-worker-addr /run/containerd/containerd.sock \
	--oci-worker-snapshotter=overlayfs \
	</dev/null >/tmp/buildkitd.log 2>&1 &
BK_PID=$!
 
# Ждём появления сокета (до 10с) без command substitution и арифметики.
for _attempt in $(seq 1 120); do
	[ -S /run/buildkit/buildkitd.sock ] && break
	sleep 0.5
done
 
if [ ! -S /run/buildkit/buildkitd.sock ]; then
	echo "DIAG: buildkitd socket not created within 60s" >&2
	if ! kill -0 "$BK_PID" 2>/dev/null; then
		echo "DIAG: buildkitd process exited during startup" >&2
	fi
	echo "DIAG: tail of /tmp/buildkitd.log:" >&2
	tail -n 20 /tmp/buildkitd.log >&2 2>&1 || true
	exit 1
fi
 
# Проверяем не просто наличие сокета, а готовность самого BuildKit —
# если daemon запустился, но ещё не ответил на debug workers, он не готов
# к приёму задач. Это критично для WSL2 и для корректного fallback.
for _i in $(seq 1 120); do
	buildctl --addr unix:///run/buildkit/buildkitd.sock debug workers >/dev/null 2>&1 && break
	sleep 0.5
done
if ! buildctl --addr unix:///run/buildkit/buildkitd.sock debug workers >/dev/null 2>&1; then
	echo "DIAG: buildkitd socket did not become ready within 60s" >&2
	echo "DIAG: tail of /tmp/buildkitd.log:" >&2
	tail -n 20 /tmp/buildkitd.log >&2 2>&1 || true
	exit 1
fi

# Проверяем, что daemon не завершился сразу после первого успешного ответа.
# BK_PID принадлежит промежуточному setsid, поэтому проверяем сам daemon.
sleep 1
if ! pgrep -x buildkitd >/dev/null 2>&1; then
	echo "DIAG: buildkitd exited immediately after becoming ready" >&2
	echo "DIAG: tail of /tmp/buildkitd.log:" >&2
	tail -n 40 /tmp/buildkitd.log >&2 2>&1 || true
	exit 1
fi
 
chmod 666 /run/buildkit/buildkitd.sock 2>/dev/null || true
echo 'launch_ok'
`

func StartBuildkitdAsRoot() error {
	out, err := runWSLAsRootWithTimeout(buildkitdRootLaunchScript, 130*time.Second)
	if err != nil {
		return fmt.Errorf("`wsl -u root` завершился ошибкой: %w\n%s",
			err, strings.TrimSpace(out))
	}
	if !strings.Contains(out, "launch_ok") {
		return fmt.Errorf("`wsl -u root`: скрипт запуска не подтвердил старт\n%s",
			strings.TrimSpace(out))
	}
	// Root-скрипт уже дождался сокета и успешно выполнил
	// `buildctl debug workers`. Повторный вызов CheckBuildkitd здесь запускает
	// отдельную WSL-команду и может ложно сообщить о таймауте после успешного старта.
	return nil
}

func StartBuildkitd() error {
	if CheckBuildkitd() {
		return nil
	}
	return StartBuildkitdAsRoot()
}

func buildkitStopScript() string {
	return `
set -e
for _p in $(ps -eo pid=,comm= 2>/dev/null | awk '$2=="buildkitd" {print $1}'); do
    kill "$_p" 2>/dev/null || true
    kill -9 "$_p" 2>/dev/null || true
done
pkill -x buildkitd 2>/dev/null || true
rm -f \
	/run/buildkit/buildkitd.sock \
    2>/dev/null || true
echo ok
`
}

func StopBuildkitd() {
	_, _ = runWSLAsRootWithTimeout(buildkitStopScript(), 10*time.Second)
}

const maxWSLCacheSize = 10 * 1024 * 1024

var wslCache = struct {
	sync.RWMutex
	m         map[string]wslCacheEntry
	order     *list.List
	totalSize int64
	maxSize   int64
	cleanupAt int
}{m: make(map[string]wslCacheEntry), order: list.New(), maxSize: maxWSLCacheSize, cleanupAt: 25}

type wslCacheEntry struct {
	output    string
	timestamp time.Time
	size      int64
	orderNode *list.Element
}

func runWSLDirect(shell, command string) (string, error) {
	distro := strings.TrimSpace(GetWslDistro())
	if distro == "" {
		return "", fmt.Errorf("WSL-дистрибутив не выбран или не найден")
	}

	ctx, cancel := context.WithTimeout(AppContext(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, WslExecutable(), "-d", distro, "--exec", shell, "-c", command)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	var out bytes.Buffer
	var stderr bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &stderr
	err := cmd.Run()
	output := strings.TrimSpace(decodeWSLOutput(filterWSLDiagnosticBytes(out.Bytes())))
	errOutput := strings.TrimSpace(decodeWSLOutput(filterWSLDiagnosticBytes(stderr.Bytes())))
	if ctx.Err() == context.DeadlineExceeded {
		err = fmt.Errorf("таймаут выполнения WSL-команды (10s)")
	}
	return output, withCommandOutput(err, output+"\n"+errOutput)
}

func RunWSL(command string) (string, error) {
	return RunWSLContext(AppContext(), command)
}

func RunWSLContext(parent context.Context, command string) (string, error) {
	return runWSLContext(parent, command, false)
}

func RunWSLCacheable(command string) (string, error) {
	// Use only for read-only probes whose results are safe to reuse briefly.
	return runWSLContext(AppContext(), command, true)
}

func runWSLContext(parent context.Context, command string, cacheable bool) (string, error) {
	parent, cancelParent := withAppContext(parent)
	defer cancelParent()
	distro := strings.TrimSpace(GetWslDistro())
	if distro == "" {
		return "", fmt.Errorf("WSL-дистрибутив не выбран или не найден")
	}

	if cacheable {
		if output, ok := getCachedWSLResult(distro, command); ok {
			return output, nil
		}
	}

	// Таймаут защищает UI от вечной блокировки при зависшей WSL-VM.
	ctx, cancel := context.WithTimeout(parent, 120*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, WslExecutable(), "-d", distro, "--exec", GetShell(), "-c", command)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	var out bytes.Buffer
	var stderr bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &stderr

	err := cmd.Run()
	if ctx.Err() == context.DeadlineExceeded {
		err = fmt.Errorf("таймаут выполнения WSL-команды (120s)")
	}
	result := strings.TrimSpace(decodeWSLOutput(filterWSLDiagnosticBytes(out.Bytes())))
	if cacheable && err == nil {
		storeWSLResult(distro, command, result)
	}

	return result, withCommandOutput(err, result+"\n"+stderr.String())
}

func getCachedWSLResult(distro, command string) (string, bool) {
	ttl := time.Duration(wslCacheTTL.Load()) * time.Second
	key := distro + "\x00" + command
	wslCache.RLock()
	entry, ok := wslCache.m[key]
	wslCache.RUnlock()
	if !ok || time.Since(entry.timestamp) >= ttl {
		return "", false
	}
	return entry.output, true
}

func storeWSLResult(distro, command, output string) {
	ttl := time.Duration(wslCacheTTL.Load()) * time.Second
	key := distro + "\x00" + command
	size := int64(len(output))
	wslCache.Lock()
	defer wslCache.Unlock()
	if wslCache.maxSize <= 0 || size > wslCache.maxSize {
		return
	}
	for node := wslCache.order.Front(); node != nil; {
		next := node.Next()
		cacheKey := node.Value.(string)
		entry, ok := wslCache.m[cacheKey]
		if !ok {
			wslCache.order.Remove(node)
		} else if time.Since(entry.timestamp) >= ttl {
			wslCache.totalSize -= entry.size
			delete(wslCache.m, cacheKey)
			wslCache.order.Remove(node)
		} else {
			break
		}
		node = next
	}
	for (wslCache.totalSize+size > wslCache.maxSize ||
		(wslCache.cleanupAt > 0 && len(wslCache.m) >= wslCache.cleanupAt)) && len(wslCache.m) > 0 {
		if !evictOldestWSLCacheEntryLocked() {
			break
		}
	}
	if old, ok := wslCache.m[key]; ok {
		wslCache.totalSize -= old.size
		if old.orderNode != nil {
			wslCache.order.Remove(old.orderNode)
		}
	}
	entry := wslCacheEntry{output: output, timestamp: time.Now(), size: size}
	entry.orderNode = wslCache.order.PushBack(key)
	wslCache.m[key] = entry
	wslCache.totalSize += size
}

func evictOldestWSLCacheEntryLocked() bool {
	oldest := wslCache.order.Front()
	if oldest == nil {
		return false
	}
	key := oldest.Value.(string)
	if entry, ok := wslCache.m[key]; ok {
		wslCache.totalSize -= entry.size
		delete(wslCache.m, key)
	}
	wslCache.order.Remove(oldest)
	return true
}

func RunWSLWithCancel(ctx context.Context, command string) (string, error) {
	ctx, cancel := withAppContext(ctx)
	defer cancel()
	return runWSLWithCancel(ctx, command, false)
}

func RunWSLWithCancelCacheable(ctx context.Context, command string) (string, error) {
	// Use only for read-only probes whose results are safe to reuse briefly.
	ctx, cancel := withAppContext(ctx)
	defer cancel()
	return runWSLWithCancel(ctx, command, true)
}

func runWSLWithCancel(ctx context.Context, command string, cacheable bool) (string, error) {
	if isBuildCommand(command) {
		return executeWSLCommand(ctx, command, true)
	}
	distro := strings.TrimSpace(GetWslDistro())
	if distro == "" {
		return "", fmt.Errorf("WSL-дистрибутив не выбран или не найден")
	}

	if cacheable {
		if output, ok := getCachedWSLResult(distro, command); ok {
			return output, nil
		}
	}
	return executeWSLCommand(ctx, command, !cacheable)
}

func executeWSLCommand(ctx context.Context, command string, skipCache bool) (string, error) {
	ctx, cancel := withAppContext(ctx)
	defer cancel()
	distro := strings.TrimSpace(GetWslDistro())
	if distro == "" {
		return "", fmt.Errorf("WSL-дистрибутив не выбран или не найден")
	}

	cmd := exec.CommandContext(ctx, WslExecutable(), "-d", distro, "--exec", GetShell(), "-c", command)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	var out bytes.Buffer
	var stderr bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &stderr

	err := cmd.Run()
	result := strings.TrimSpace(decodeWSLOutput(filterWSLDiagnosticBytes(out.Bytes())))
	errOutput := strings.TrimSpace(decodeWSLOutput(filterWSLDiagnosticBytes(stderr.Bytes())))

	if ctx.Err() == nil && err == nil && !skipCache && len(result) < 1024*1024 {
		storeWSLResult(distro, command, result)
	}

	if err != nil && errOutput != "" {
		fullOutput := result
		if fullOutput != "" && errOutput != "" {
			fullOutput += "\n" + errOutput
		} else if errOutput != "" {
			fullOutput = errOutput
		}
		return fullOutput, withCommandOutput(err, errOutput)
	}
	return result, withCommandOutput(err, result)
}

func RunWSLWithCancelStream(ctx context.Context, command string, onLine func(string)) (string, error) {
	ctx, cancel := withAppContext(ctx)
	defer cancel()
	distro := strings.TrimSpace(GetWslDistro())
	if distro == "" {
		return "", fmt.Errorf("WSL-дистрибутив не выбран или не найден")
	}

	cmd := exec.CommandContext(ctx, WslExecutable(), "-d", distro, "--exec", GetShell(), "-c", command)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}

	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		return "", err
	}
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		return "", err
	}

	if err := cmd.Start(); err != nil {
		return "", err
	}

	var mu sync.Mutex
	var out strings.Builder
	var errOut strings.Builder

	readLines := func(r io.Reader, dest *strings.Builder, stream bool) {
		scanner := bufio.NewScanner(r)
		scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		for scanner.Scan() {
			line := decodeWSLOutput(filterWSLDiagnosticBytes([]byte(scanner.Text())))
			mu.Lock()
			dest.WriteString(line)
			dest.WriteByte('\n')
			mu.Unlock()
			if stream && onLine != nil {
				onLine(line)
			}
		}
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()

		readLines(stdoutPipe, &out, true)
	}()
	go func() {
		defer wg.Done()
		readLines(stderrPipe, &errOut, true)
	}()
	wg.Wait()

	runErr := cmd.Wait()

	mu.Lock()
	result := strings.TrimSpace(out.String())
	stderrText := strings.TrimSpace(errOut.String())
	mu.Unlock()

	if runErr != nil && stderrText != "" {
		if result != "" {
			result += "\n" + stderrText
		} else {
			result = stderrText
		}
	}
	return result, withCommandOutput(runErr, stderrText)
}

func runWSLAsRootWithCancelStream(ctx context.Context, script string, onLine func(string)) (string, error) {
	ctx, cancel := withAppContext(ctx)
	defer cancel()
	distro := strings.TrimSpace(GetWslDistro())
	if distro == "" {
		return "", fmt.Errorf("WSL-дистрибутив не выбран или не найден")
	}

	args := rootWSLScriptArgs(distro, GetShell(), script)
	cmd := exec.CommandContext(ctx, WslExecutable(), args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}

	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		return "", err
	}
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		return "", err
	}
	if err := cmd.Start(); err != nil {
		return "", err
	}

	var mu sync.Mutex
	var out strings.Builder
	readLines := func(r io.Reader) {
		scanner := bufio.NewScanner(r)
		scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		for scanner.Scan() {
			line := decodeWSLOutput(filterWSLDiagnosticBytes([]byte(scanner.Text())))
			mu.Lock()
			out.WriteString(line)
			out.WriteByte('\n')
			mu.Unlock()
			if onLine != nil {
				onLine(line)
			}
		}
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		readLines(stdoutPipe)
	}()
	go func() {
		defer wg.Done()
		readLines(stderrPipe)
	}()
	wg.Wait()
	runErr := cmd.Wait()

	mu.Lock()
	result := strings.TrimSpace(out.String())
	mu.Unlock()
	return result, withCommandOutput(runErr, result)
}

func rootWSLScriptArgs(distro, shell, script string) []string {
	return []string{"-d", distro, "-u", "root", "--exec", shell, "-c", rootWSLCommand(script)}
}

func isBuildCommand(command string) bool {
	lower := strings.ToLower(command)
	return strings.Contains(lower, "compose build") ||
		strings.Contains(lower, "compose up") ||
		strings.Contains(lower, "nerdctl build") ||
		strings.Contains(lower, "nerdctl push") ||
		strings.Contains(lower, "docker_buildkit=0")
}

func InvalidateWSLCache() {
	wslCache.Lock()
	wslCache.m = make(map[string]wslCacheEntry)
	wslCache.order.Init()
	wslCache.totalSize = 0
	wslCache.Unlock()
}

func CheckService() map[string]interface{} {
	status := map[string]interface{}{"wsl": false, "nerdctl": false, "containerd": false, "error": ""}

	// Сначала убеждаемся, что есть реально установленный distro.
	distro := strings.TrimSpace(GetWslDistro())
	if distro == "" {
		status["error"] = "WSL-дистрибутив не найден. Установите хотя бы один дистрибутив через Windows WSL."
		return status
	}

	ctx, cancel := context.WithTimeout(AppContext(), 15*time.Second)
	defer cancel()
	_, err := RunWSLWithCancel(ctx, "echo ok")
	if err != nil || ctx.Err() != nil {
		ctx2, cancel2 := context.WithTimeout(AppContext(), 15*time.Second)
		defer cancel2()
		_, err = RunWSLWithCancel(ctx2, "echo ok")
		if err != nil || ctx2.Err() != nil {
			status["error"] = fmt.Sprintf("WSL '%s' не найден или не отвечает", GetWslDistro())
			return status
		}
	}
	status["wsl"] = true
	if cdAvailable.Load() || CDCheck() == nil {
		status["containerd"] = true
		status["nerdctl"] = true
		return status
	}
	out, _ := RunWSLCacheable("echo '---'; which nerdctl 2>/dev/null")
	parts := strings.Split(out, "---")
	if IsServiceActive(GetContainerdService()) {
		status["containerd"] = true
	}
	if len(parts) > 1 && strings.TrimSpace(parts[1]) != "" {
		status["nerdctl"] = true
	}
	return status
}

func ListContainers(all bool) ([]Container, error) {
	return CDListContainers(all)
}

func ListNetworks(ctx context.Context) ([]Network, error) {
	out, err := runRootNerdctl(ctx, "network ls --format '{{json .}}' 2>/dev/null")
	if err != nil {
		return nil, err
	}
	var networks []Network
	for _, line := range strings.Split(out, "\n") {
		var network Network
		if json.Unmarshal([]byte(strings.TrimSpace(line)), &network) == nil && network.Name != "" {
			networks = append(networks, network)
		}
	}
	return networks, nil
}

func GetNetworkContainers(ctx context.Context, name string) ([]string, error) {
	command := fmt.Sprintf("network inspect %s --format '{{json .Containers}}' 2>/dev/null", shellQuote(name))
	out, err := runRootNerdctl(ctx, command)
	if err != nil {
		return nil, err
	}
	return parseNetworkContainers(out)
}

func parseNetworkContainers(out string) ([]string, error) {
	var entries map[string]struct {
		Name string `json:"Name"`
	}
	if err := json.Unmarshal([]byte(strings.ReplaceAll(out, "\x00", "")), &entries); err != nil {
		return nil, err
	}
	containers := make([]string, 0, len(entries))
	for id, entry := range entries {
		if entry.Name != "" {
			containers = append(containers, entry.Name)
		} else {
			containers = append(containers, id)
		}
	}
	sort.Strings(containers)
	return containers, nil
}

func CreateNetwork(ctx context.Context, name, driver string) error {
	_, err := runRootNerdctl(ctx, fmt.Sprintf("network create --driver %s %s", shellQuote(driver), shellQuote(name)))
	return err
}

func RemoveNetwork(ctx context.Context, name string) error {
	_, err := runRootNerdctl(ctx, fmt.Sprintf("network rm %s", shellQuote(name)))
	return err
}

func rootNerdctlCommand(args string) string {
	return "nerdctl --address " + shellQuote(rootContainerdAddr) +
		" --namespace " + shellQuote(GetCdNamespace()) + " " + args
}

func volumeRemoveCommand(name string) string {
	return "volume rm -f " + shellQuote(name)
}

// IsProtectedVolumeName reports whether automated cleanup must never remove
// the volume. Project stack volumes (database data in particular) survive a
// full "unused volumes" sweep.
func IsProtectedVolumeName(name string) bool {
	return isProtectedVolumeName(name, composeProjectName(GetProjectPath()), GetDBVolumeName())
}

func isProtectedVolumeName(name, projectName, dbVolume string) bool {
	name = strings.TrimSpace(name)
	dbVolume = strings.TrimSpace(dbVolume)
	if dbVolume != "" && name == dbVolume {
		return true
	}
	projectName = strings.TrimSpace(projectName)
	if projectName == "" {
		return false
	}
	for _, prefix := range []string{
		projectName + "-",
		projectName + "_",
		"containerd_" + projectName + "-",
		"containerd_" + projectName + "_",
	} {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	return false
}

// listUnusedVolumes returns volumes that no container references. nerdctl's
// dangling filter is authoritative; if the installed nerdctl does not support
// it, unused volumes are computed from the containerd container specs instead.
func listUnusedVolumes(ctx context.Context) ([]Volume, error) {
	out, err := runRootNerdctl(ctx, "volume ls --filter dangling=true --format '{{json .}}' 2>/dev/null")
	if err == nil {
		return parseVolumeLines(out), nil
	}

	all, listErr := CDListVolumes()
	if listErr != nil {
		return nil, listErr
	}
	used, usedErr := CDGetUsedVolumes(ctx)
	if usedErr != nil {
		// Without reliable usage data an automated sweep is unsafe.
		return nil, usedErr
	}
	var unused []Volume
	for _, volume := range all {
		if !used[volume.Name] {
			unused = append(unused, volume)
		}
	}
	return unused, nil
}

func volumeRemovalTargets(mountpoint string) []string {
	seen := make(map[string]struct{})
	paths := make([]string, 0, 2)
	add := func(value string) {
		value = strings.TrimSpace(value)
		if value == "" {
			return
		}
		if _, ok := seen[value]; ok {
			return
		}
		seen[value] = struct{}{}
		paths = append(paths, value)
	}
	add(mountpoint)
	if mountpoint != "" {
		add(strings.TrimSuffix(mountpoint, "/_data"))
	}
	return paths
}

func staleVolumeSnapshotCandidates(name, snapshotOutput string) []string {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil
	}
	pattern := "volume/" + name
	seen := make(map[string]struct{})
	result := make([]string, 0, 4)
	for _, line := range strings.Split(snapshotOutput, "\n") {
		key := strings.TrimSpace(line)
		if key == "" {
			continue
		}
		if strings.HasPrefix(key, "{") {
			var entry struct {
				Key string `json:"Key"`
			}
			if err := json.Unmarshal([]byte(key), &entry); err != nil {
				continue
			}
			key = strings.TrimSpace(entry.Key)
		}
		if key == pattern {
			if _, exists := seen[key]; !exists {
				seen[key] = struct{}{}
				result = append(result, key)
			}
		}
	}
	return result
}

func cleanupDeadVolumeSnapshot(name string) bool {
	name = strings.TrimSpace(name)
	if name == "" {
		return false
	}
	out, err := runWSLAsRootWithTimeout(
		"ctr --address "+shellQuote(rootContainerdAddr)+" --namespace "+shellQuote(GetCdNamespace())+" snapshots list --quiet 2>/dev/null || true",
		TimeoutMedium,
	)
	if err != nil || strings.TrimSpace(out) == "" {
		return false
	}
	candidates := staleVolumeSnapshotCandidates(name, out)
	if len(candidates) == 0 {
		return false
	}
	for _, snapshot := range candidates {
		_, _ = runWSLAsRootWithTimeout(
			"ctr --address "+shellQuote(rootContainerdAddr)+" --namespace "+shellQuote(GetCdNamespace())+" snapshots rm "+shellQuote(snapshot)+" 2>/dev/null || true",
			TimeoutMedium,
		)
	}
	return true
}

func containsString(values []string, needle string) bool {
	for _, value := range values {
		if value == needle {
			return true
		}
	}
	return false
}

func runRootNerdctl(ctx context.Context, args string) (string, error) {
	ctx, cancel := withAppContext(ctx)
	defer cancel()
	return runWSLAsRootWithCancelStream(ctx, rootNerdctlCommand(args), nil)
}

func removeContainerScript(id, namespace string) string {
	return fmt.Sprintf(`set -u
namespace=%s
target=%s
nerdctl() { command nerdctl --address %s --namespace "$namespace" "$@"; }
full_id=$(nerdctl inspect --format '{{.Id}}' "$target" 2>/dev/null || true)
if [ -z "$full_id" ]; then
	case "$target" in
		*[!0123456789abcdefABCDEF]*|'') ;;
		*) [ "${#target}" -eq 64 ] && full_id=$target ;;
	esac
fi
# Remove anonymous volumes with the container; named volumes remain untouched.
rm_output=$(nerdctl rm -f -v "$target" 2>&1)
rm_status=$?
if [ -z "$full_id" ]; then
	printf '%%s\n' "$rm_output"
	exit "$rm_status"
fi
if ! remaining_ids=$(nerdctl ps -a --no-trunc --format '{{.ID}}' 2>&1); then
	printf '%%s\n' "$remaining_ids" >&2
	exit 1
fi
if printf '%%s\n' "$remaining_ids" | grep -Fxq "$full_id"; then
	printf 'Контейнер %%s всё ещё существует; запись имени не удалена.\n' "$full_id" >&2
	printf '%%s\n' "$rm_output" >&2
	exit 1
fi
cleaned=0
for entry in /var/lib/nerdctl/*/names/"$namespace"/*; do
	[ -f "$entry" ] || continue
	entry_id=$(tr -d '\r\n' < "$entry") || exit 1
	if [ "$entry_id" = "$full_id" ]; then
		rm -- "$entry" || exit 1
		cleaned=1
	fi
done
if [ "$rm_status" -ne 0 ] && [ "$cleaned" -eq 0 ]; then
	printf '%%s\n' "$rm_output" >&2
	exit "$rm_status"
fi
if [ "$cleaned" -eq 1 ]; then
	printf 'Удалена устаревшая запись имени nerdctl для контейнера %%s.\n' "$full_id"
fi`,
		shellQuote(namespace),
		shellQuote(id),
		shellQuote(rootContainerdAddr))
}

func StartContainer(id string) error {
	return StartContainerContext(AppContext(), id)
}

func StartContainerContext(ctx context.Context, id string) error {
	err := CDStartContainerContext(ctx, id)
	if err == nil {
		CDInvalidateContainersCache()
	}
	return err
}

func StopContainer(id string) error {
	return StopContainerContext(AppContext(), id)
}

func StopContainerContext(ctx context.Context, id string) error {
	err := CDStopContainerContext(ctx, id)
	if err == nil {
		CDInvalidateContainersCache()
	}
	return err
}

func RemoveContainerContext(ctx context.Context, id string) error {
	err := CDRemoveContainerContext(ctx, id)
	if err == nil {
		CDInvalidateContainersCache()
	}
	return err
}

func ForceStopContainer(id string) error {
	_, err := runRootNerdctl(AppContext(), "stop -t 2 "+shellQuote(id))
	if err != nil {
		_, err = runRootNerdctl(AppContext(), "kill "+shellQuote(id))
	}
	if err == nil {
		CDInvalidateContainersCache()
	}
	return err
}

func RestartContainer(id string) error {
	err := CDRestartContainer(id)
	if err == nil {
		CDInvalidateContainersCache()
	}
	return err
}

func RemoveContainer(id string) error {
	return RemoveContainerContext(AppContext(), id)
}

func BuildProject(ctx context.Context, tag string) (string, error) {
	return RunWSLWithCancel(ctx, BuildComposeCommand("build"))
}

// RunProject запускает стек. onLine (может быть nil) получает строки вывода
// по мере их появления.
func RunProject(ctx context.Context, onLine func(string)) (string, error) {
	projectPath := GetProjectPathWSL()
	if projectPath == "" {
		return "", fmt.Errorf("⚠️ Путь к проекту не настроен!\n\nПерейдите в Настройки и укажите путь к папке с docker-compose.yml")
	}
	return startProjectStackAsRoot(ctx, projectPath, onLine)
}

func ensureCNIPluginsInstalled() error {
	checkScript := `for _c in /opt/cni/bin/bridge /usr/lib/cni/bridge /usr/libexec/cni/bridge; do [ -x "$_c" ] && { echo OK; exit 0; }; done; echo MISSING`
	out, err := runWSLWithTimeout(checkScript, 10*time.Second)
	if err == nil && strings.TrimSpace(out) == "OK" {
		return nil
	}

	environment := CurrentEnvironment()
	cniPackage := CNIPluginPackage()
	if cniPackage == "" {
		fmt.Printf("⚠️ CNI bridge plugin missing; auto-install skipped for unsupported package manager.\n")
		return nil
	}

	priv := PrivilegePrefixNonInteractive()
	if priv == "" {
		fmt.Printf("⚠️ CNI bridge plugin missing; auto-install skipped because no non-interactive privilege method is available.\n")
		return nil
	}

	installScript, commandErr := cniPluginInstallCommand(environment, cniPackage, priv)
	if commandErr != nil {
		return commandErr
	}
	out, installErr := runWSLWithTimeout(installScript, 180*time.Second)
	if installErr != nil {
		low := strings.ToLower(out)
		if strings.Contains(low, "password") || strings.Contains(low, "sudo") || strings.Contains(low, "authentication failure") || strings.Contains(low, "try again") {
			fmt.Printf("⚠️ CNI bridge plugin missing; sudo auth required but not fatal for build flow.\n")
			return nil
		}
		fmt.Printf("⚠️ CNI bridge plugin missing after install attempt; continuing without hard-fail. Details: %s\n", strings.TrimSpace(out))
		return nil
	}

	checkAgain, err := runWSLWithTimeout(checkScript, 10*time.Second)
	if err != nil || strings.TrimSpace(checkAgain) != "OK" {
		fmt.Printf("⚠️ CNI bridge plugin still missing after install attempt; continuing without hard-fail.\n")
	}
	return nil
}

func BuildAndRunProject(ctx context.Context, onLine func(string)) (string, error) {
	projectPath := GetProjectPathWSL()
	if projectPath == "" {
		return "", fmt.Errorf("⚠️ Путь к проекту не настроен!\n\nПерейдите в Настройки и укажите путь к папке с docker-compose.yml")
	}
	if err := ensureCNIPluginsInstalled(); err != nil {
		return "", err
	}

	notify := func(text string) {
		fmt.Println(text)
		if onLine != nil {
			onLine("#1 [internal] " + text)
		}
	}

	notify("🔨 Сборка и запуск только через root (wsl -u root)...")
	notify("🔍 Запуск root BuildKit...")
	out, err := buildProjectImagesAsRoot(ctx, projectPath, onLine)
	if err != nil {
		if ctx.Err() != nil {
			return out, fmt.Errorf("⛔ Сборка отменена пользователем")
		}
		return out, formatBuildError(out, err)
	}
	notify("✅ Сборка завершена (root one-shot через wsl -u root)")
	notify("🚀 Запускаю стек через root (wsl -u root)...")
	return startProjectStackAsRoot(ctx, projectPath, onLine)
}

type BuildError struct {
	Output string
	Status error
	Hint   string
}

func (e *BuildError) Error() string {
	if e == nil {
		return i18n.T("build_error.title")
	}
	sections := []string{i18n.T("build_error.title")}
	if output := strings.TrimSpace(e.Output); output != "" {
		lines := strings.Split(output, "\n")
		if len(lines) > 30 {
			lines = lines[len(lines)-30:]
		}
		sections = append(sections, i18n.T("build_error.output_header")+"\n"+strings.Join(lines, "\n"))
	} else if e.Hint != "" {
		sections = append(sections, i18n.T("build_error.no_output"), e.Hint)
	}
	if e.Status != nil {
		sections = append(sections, i18n.T("build_error.status", e.Status.Error()))
	}
	return strings.Join(sections, "\n\n")
}

func looksLikeBuildkitDaemonStartup(out string) bool {
	if strings.TrimSpace(out) == "" {
		return false
	}
	startupHints := []string{
		"found worker",
		"running server on",
		"using host network as the default",
		"failed to monitor changes",
		"failed check for fsverity support",
		"using default network",
		"buildkitd.sock",
	}

	hintsFound := 0
	for _, hint := range startupHints {
		if strings.Contains(strings.ToLower(out), hint) {
			hintsFound++
		}
	}
	if hintsFound == 0 {
		return false
	}

	buildErrorHints := []string{
		"error: failed to solve",
		"failed to solve",
		"executor failed running",
		"compose build",
		"=> [internal]",
		"build failed",
		"#1 [internal]",
		"#2 [internal]",
	}
	for _, hint := range buildErrorHints {
		if strings.Contains(strings.ToLower(out), hint) {
			return false
		}
	}

	return true
}

func formatBuildError(out string, err error) error {
	hint := ""
	if strings.TrimSpace(out) == "" {
		hint = i18n.T("build_error.default_hint")
	}
	return &BuildError{
		Output: strings.TrimSpace(CleanWSLUserOutput(out)),
		Status: err,
		Hint:   hint,
	}
}

func formatLaunchError(err error, out string) error {
	base := "❌ Ошибка запуска:\n\n"
	if strings.TrimSpace(out) != "" {
		base += strings.TrimSpace(out) + "\n\n"
	} else {
		base += "Команда завершилась с ошибкой, но не вернула полезного вывода.\n"
		base += "Проверьте, что WSL-дистрибутив запущен, buildkitd/nerdctl доступен и не висит старый процесс.\n\n"
	}
	if err != nil {
		base += "Статус: " + err.Error() + "\n"
	}
	return fmt.Errorf("%s", base)
}

// startProjectStack поднимает стек проекта после сборки образов.
func startProjectStack(ctx context.Context, projectPath string, onLine func(string)) (string, error) {
	fmt.Println("🚀 Запуск стека через nerdctl compose...")
	startCmd := projectStackStartScript(projectPath, GetScriptsPath())
	result, err := func() (string, error) {
		if onLine != nil {
			return RunWSLWithCancelStream(ctx, startCmd, onLine)
		}
		return RunWSLWithCancel(ctx, startCmd)
	}()
	if err != nil {
		if ctx.Err() != nil {
			return result, fmt.Errorf("⛔ Запуск отменён пользователем")
		}
		return result, formatLaunchError(err, result)
	}
	CDInvalidateContainersCache()
	CDInvalidateImagesCache()
	return result, nil
}

func startProjectStackAsRoot(ctx context.Context, projectPath string, onLine func(string)) (string, error) {
	fmt.Println("🚀 Запуск стека через nerdctl compose (root)...")
	startScript := "set -e; " +
		`if [ "$(id -u)" != "0" ]; then echo "FATAL: root shell expected, got uid=$(id -u)" >&2; exit 1; fi; ` +
		projectStackStartScript(projectPath, GetScriptsPath())
	result, err := runWSLAsRootWithCancelStream(ctx, startScript, onLine)
	if err != nil {
		if ctx.Err() != nil {
			return result, fmt.Errorf("⛔ Запуск отменён пользователем")
		}
		return result, formatLaunchError(err, result)
	}
	CDInvalidateContainersCache()
	CDInvalidateImagesCache()
	return result, nil
}

func projectStackStartScript(projectPath, scriptsPath string) string {
	scriptsPath = NormalizeScriptsPath(projectPath, scriptsPath)
	composeFile := findProjectComposeFile(projectPath)
	if composeFile == "" {
		composeFile = path.Join(scriptsPath, "compose.yaml")
	}
	lockName := sanitizeProjectName(GetCdNamespace() + "-" + composeProjectName(projectPath))
	return fmt.Sprintf(`unset XDG_RUNTIME_DIR CONTAINERD_ROOTLESS_ROOTLESSKIT_FLAGS CONTAINERD_ROOTLESS_ROOTLESSKIT_STATE_DIR CONTAINERD_ROOTLESS_ROOTLESSKIT_NET CONTAINERD_ROOTLESS_ROOTLESSKIT_PORT_DRIVER;
export XDG_RUNTIME_DIR=/run/user/0; mkdir -p /run/user/0; chmod 0700 /run/user/0;
export CONTAINERD_ADDRESS=%s CONTAINERD_NAMESPACE=%s;
cd %s;
nerdctl() { command nerdctl --address "$CONTAINERD_ADDRESS" --namespace "$CONTAINERD_NAMESPACE" "$@"; };
compose_file=%s;
if [ ! -f "$compose_file" ]; then echo "Compose-файл не найден: $compose_file" >&2; exit 1; fi;
mkdir -p /run/lock;
exec 9>/run/lock/containerd-ui-compose-%s.lock;
if ! flock -xn 9; then echo "Стек уже запускается другим процессом" >&2; exit 1; fi;
nerdctl compose --project-directory %s -f "$compose_file" up -d --no-build --remove-orphans;
nerdctl ps --format '{{.Names}}\t{{.Status}}'`,
		rootContainerdAddr,
		GetCdNamespace(),
		shellQuote(ToWSLPath(projectPath)),
		shellQuote(ToWSLPath(composeFile)),
		lockName,
		shellQuote(ToWSLPath(projectPath)))
}

// oneShotLaunchFailMarker — маркер в выводе скрипта: сам демон не поднялся
// (в отличие от реальной ошибки сборки, когда демон работал).
const oneShotLaunchFailMarker = "LAUNCH_FAIL:"

func buildProjectImagesOneShotRootScript(projectPath, composeFile string) string {
	environment := CurrentEnvironment()
	return buildProjectImagesOneShotRootScriptWithEnvironmentAndCNIPackage(projectPath, composeFile, environment, CNIPluginPackage())
}

func buildProjectImagesOneShotRootScriptWithEnvironment(projectPath, composeFile string, environment Environment) string {
	return buildProjectImagesOneShotRootScriptWithEnvironmentAndCNIPackage(
		projectPath,
		composeFile,
		environment,
		CNIPluginPackageForManager(environment.PkgManager),
	)
}

func buildProjectImagesOneShotRootScriptWithEnvironmentAndCNIPackage(projectPath, composeFile string, environment Environment, cniPackage string) string {
	return buildProjectImagesOneShotRootScriptForServices(projectPath, composeFile, environment, cniPackage, nil)
}

func buildProjectImagesOneShotRootScriptForServices(projectPath, composeFile string, environment Environment, cniPackage string, services []string) string {
	cniInstallCommand, err := cniPluginInstallCommand(environment, cniPackage, "")
	if err != nil {
		cniInstallCommand = ":"
	}
	serviceArgs := make([]string, 0, len(services))
	for _, service := range services {
		serviceArgs = append(serviceArgs, shellQuote(service))
	}
	cleanupCommand := buildkitCleanupScript()
	if len(services) > 0 {
		cleanupCommand = ":"
	}
	return fmt.Sprintf(`
set -e
export PATH="/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin:${PATH}"

# Сборка выполняется только от root через wsl -u root.
if [ "$(id -u)" != "0" ]; then
    echo "FATAL: build script must run as root (current uid=$(id -u), user=$(id -un))" >&2
    exit 1
fi

# Используем только системный containerd и его namespace.

NAMESPACE=%[5]s
SOCK_DIR="/run/buildkit-$NAMESPACE"
SOCK="$SOCK_DIR/buildkitd.sock"
mkdir -p "$SOCK_DIR"
chmod 777 "$SOCK_DIR"

# BuildKit без CNI-плагинов не может создать default bridge-сеть,
# но отсутствие bridge не должно ломать весь проект у всех пользователей.
if [ ! -x /opt/cni/bin/bridge ] && [ ! -x /usr/lib/cni/bridge ] && [ ! -x /usr/libexec/cni/bridge ]; then
	%[7]s >/dev/null 2>&1 || true
fi
if [ ! -x /opt/cni/bin/bridge ] && [ ! -x /usr/lib/cni/bridge ] && [ ! -x /usr/libexec/cni/bridge ]; then
    echo "WARN_CNI_MISSING: bridge plugin not found, continuing without hard-fail"
fi

# Убиваем "зависшие" с прошлых запусков процессы buildkitd — иначе новый
# демон не сможет захватить flock на /var/lib/buildkit/buildkitd.lock.
for _p in $(ps -eo pid=,comm= 2>/dev/null | awk '$2=="buildkitd" {print $1}'); do
    kill "$_p" 2>/dev/null || true
done
pkill -x buildkitd 2>/dev/null || true
for _i in $(seq 1 10); do
    pgrep -x buildkitd >/dev/null 2>&1 || break
    sleep 0.5
done
pkill -9 -x buildkitd 2>/dev/null || true

rm -f "$SOCK"
BK_BIN=""
if [ -x /usr/local/bin/buildkitd ]; then
	BK_BIN=/usr/local/bin/buildkitd
fi
for _candidate in \
    /usr/local/bin/buildkitd \
    /usr/bin/buildkitd \
    /usr/local/sbin/buildkitd \
    /usr/sbin/buildkitd \
    /usr/lib/buildkit/bin/buildkitd \
    /usr/libexec/buildkit/buildkitd \
    /usr/libexec/buildkit/bin/buildkitd \
    /opt/buildkit/bin/buildkitd \
    /opt/buildkitd/bin/buildkitd; do
	if [ -z "$BK_BIN" ] && [ -f "$_candidate" ] && [ -x "$_candidate" ]; then
		BK_BIN="$_candidate"
        break
    fi
done
if [ -z "$BK_BIN" ]; then
    for _root in /usr /opt /root /home; do
        [ -d "$_root" ] || continue
        _found="$(find "$_root" -type f -name buildkitd 2>/dev/null | head -n 1 || true)"
        if [ -n "$_found" ] && [ -x "$_found" ]; then
            BK_BIN="$(readlink -f "$_found" 2>/dev/null || echo "$_found")"
            break
        fi
    done
fi
if [ -z "$BK_BIN" ] && command -v buildkitd >/dev/null 2>&1; then
	BK_BIN="$(command -v buildkitd 2>/dev/null || true)"
fi
BCTL_BIN=""
for _candidate in \
    /usr/local/bin/buildctl \
    /usr/bin/buildctl \
    /usr/local/sbin/buildctl \
    /usr/sbin/buildctl \
    /usr/lib/buildkit/bin/buildctl \
    /usr/libexec/buildkit/buildctl \
    /usr/libexec/buildkit/bin/buildctl \
    /opt/buildkit/bin/buildctl \
    /opt/buildkitd/bin/buildctl; do
    if [ -e "$_candidate" ] && [ -x "$_candidate" ]; then
		BCTL_BIN="$_candidate"
        break
    fi
done
if [ -z "$BCTL_BIN" ] && command -v buildctl >/dev/null 2>&1; then
    BCTL_BIN="$(readlink -f "$(command -v buildctl 2>/dev/null || true)" 2>/dev/null || command -v buildctl 2>/dev/null || true)"
fi
[ -n "$BK_BIN" ] && [ -x "$BK_BIN" ] || { echo "%[1]s root buildkitd not found in PATH"; exit 127; }
[ -n "$BCTL_BIN" ] && [ -x "$BCTL_BIN" ] || { echo "%[1]s root buildctl not found in PATH"; exit 127; }
"$BK_BIN" \
    --addr "unix://$SOCK" \
	--config /dev/null \
    --root /var/lib/buildkit \
	--oci-worker=false \
	--containerd-worker=true \
	--containerd-worker-addr /run/containerd/containerd.sock \
    --oci-worker-snapshotter=overlayfs \
    >/tmp/buildkitd-root.log 2>&1 &
BK_PID=$!
cleanup() {
    kill "$BK_PID" 2>/dev/null
    wait "$BK_PID" 2>/dev/null || true
}
trap cleanup EXIT INT TERM
for _ in $(seq 1 120); do
    [ -S "$SOCK" ] && break
    kill -0 "$BK_PID" 2>/dev/null || { echo "%[1]s root buildkitd crashed during startup"; tail -n 40 /tmp/buildkitd-root.log; exit 1; }
    sleep 0.5
done
[ -S "$SOCK" ] || { echo "%[1]s root buildkitd socket did not appear within 60s"; tail -n 40 /tmp/buildkitd-root.log; exit 1; }
for _ in $(seq 1 120); do
    "$BCTL_BIN" --addr "unix://$SOCK" debug workers >/dev/null 2>&1 && break
    sleep 0.5
done
"$BCTL_BIN" --addr "unix://$SOCK" debug workers >/dev/null 2>&1 || { echo "%[1]s root buildkitd did not become ready"; tail -n 40 /tmp/buildkitd-root.log; exit 1; }
echo "BUILDKIT_READY"

export BUILDKIT_HOST="unix://$SOCK"
export BUILDKIT_STEP_LOG_MAX_SIZE=10000000 BUILDKIT_STEP_LOG_MAX_SPEED=1000000

cd %[2]s
nerdctl --address %[4]s --namespace %[5]s compose -f %[3]s build --progress=plain %[8]s
%[6]s
`, oneShotLaunchFailMarker, shellQuote(ToWSLPath(projectPath)), shellQuote(ToWSLPath(composeFile)), rootContainerdAddr, shellQuote(GetCdNamespace()), cleanupCommand, cniInstallCommand, strings.Join(serviceArgs, " "))
}

func buildkitCleanupScript() string {
	ttl := GetBuildkitCacheTTL()
	maxSize := GetBuildkitMaxSize()
	var commands []string
	if ttl > 0 {
		commands = append(commands, fmt.Sprintf(`echo "BuildKit: удаление кэша старше %dh"; "$BCTL_BIN" --addr "unix://$SOCK" prune --all --filter "until<%dh" || true`, ttl, ttl))
	}
	if maxSize != "" {
		commands = append(commands, fmt.Sprintf(`echo "BuildKit: ограничение кэша %s"; limit_str=%s; limit_bytes=0; case "$limit_str" in *[0-9]g) limit_bytes=$(( ${limit_str%%g} * 1024 * 1024 * 1024 )) ;; *[0-9]m) limit_bytes=$(( ${limit_str%%m} * 1024 * 1024 )) ;; *[0-9]k) limit_bytes=$(( ${limit_str%%k} * 1024 )) ;; esac; [ "$limit_bytes" -gt 0 ] && "$BCTL_BIN" --addr "unix://$SOCK" prune --all --keep-storage="$limit_bytes" || true`, maxSize, shellQuote(maxSize)))
	}
	if len(commands) == 0 {
		return `echo "BuildKit: автоматическая очистка отключена"`
	}
	return strings.Join(commands, "\n")
}

func buildProjectImagesAsRoot(ctx context.Context, projectPath string, onLine func(string)) (string, error) {
	composeFile := findProjectComposeFile(projectPath)
	if composeFile == "" {
		return "", fmt.Errorf("compose-файл не найден в проекте %s", projectPath)
	}
	script := buildProjectImagesOneShotRootScript(projectPath, composeFile)
	return runWSLAsRootWithCancelStream(ctx, script, onLine)
}

func ListImages() ([]Image, error) {
	return CDListImages()
}

func UpdateImageContext(ctx context.Context, ref string) error {
	ref = strings.TrimSpace(ref)
	if err := ValidateImageRef(ref); err != nil {
		return fmt.Errorf("не удалось обновить образ: %w", err)
	}

	projectPath := GetProjectPath()
	if projectPath != "" {
		composeFile := findProjectComposeFile(projectPath)
		if composeFile != "" {
			service, err := composeBuildServiceForImage(composeFile, ref)
			if err != nil {
				return fmt.Errorf("не удалось определить сервис для образа %s: %w", ref, err)
			}
			if service != "" {
				script := buildProjectImagesOneShotRootScriptForServices(
					projectPath,
					composeFile,
					CurrentEnvironment(),
					CNIPluginPackage(),
					[]string{service},
				)
				output, err := runWSLAsRootWithCancelStream(ctx, script, nil)
				if err != nil {
					if ctx.Err() != nil {
						return fmt.Errorf("сборка образа %s отменена: %w", ref, ctx.Err())
					}
					return fmt.Errorf("не удалось пересобрать образ %s для сервиса %s: %w\n%s", ref, service, err, strings.TrimSpace(CleanWSLUserOutput(output)))
				}
				CDInvalidateImagesCache()
				ClearImageSizeCache()
				return nil
			}
		}
	}

	if _, err := runRootNerdctl(ctx, "pull "+shellQuote(ref)); err != nil {
		return fmt.Errorf("не удалось загрузить образ %s: %w", ref, err)
	}
	CDInvalidateImagesCache()
	ClearImageSizeCache()
	return nil
}

func imageReferencesMatch(composeImage, containerImage string) bool {
	normalize := func(image string) (string, bool) {
		named, err := reference.ParseNormalizedNamed(strings.TrimSpace(image))
		if err != nil {
			return strings.TrimSpace(image), false
		}
		return reference.TagNameOnly(named).String(), true
	}
	normalizedComposeImage, composeOK := normalize(composeImage)
	normalizedContainerImage, containerOK := normalize(containerImage)
	if composeOK && containerOK {
		return normalizedComposeImage == normalizedContainerImage
	}
	return strings.TrimSpace(composeImage) == strings.TrimSpace(containerImage)
}

func composeBuildServiceForImage(composeFile, imageRef string) (string, error) {
	filesystemComposeFile, _ := projectPathForHostFilesystem(composeFile)
	data, err := os.ReadFile(filesystemComposeFile)
	if err != nil {
		return "", err
	}

	var compose struct {
		Services map[string]struct {
			Image string    `yaml:"image"`
			Build yaml.Node `yaml:"build"`
		} `yaml:"services"`
	}
	if err := yaml.Unmarshal(data, &compose); err != nil {
		return "", err
	}
	serviceNames := make([]string, 0, len(compose.Services))
	for serviceName := range compose.Services {
		serviceNames = append(serviceNames, serviceName)
	}
	sort.Strings(serviceNames)
	for _, serviceName := range serviceNames {
		service := compose.Services[serviceName]
		if imageReferencesMatch(service.Image, imageRef) && service.Build.Kind != 0 && service.Build.Tag != "!!null" {
			return serviceName, nil
		}
	}
	return "", nil
}

func RemoveImage(id string) error {
	err := CDRemoveImage(id)
	if err == nil {
		CDInvalidateImagesCache()
		ClearImageSizeCache()
	}
	return err
}

func ListVolumes() ([]Volume, error) {
	return CDListVolumes()
}

func GetVolumeSizes(ctx context.Context, volumes []Volume) (map[string]string, error) {
	return CDGetVolumeSizes(ctx, volumes)
}

func RemoveVolume(name string) error {
	return CDRemoveVolume(name)
}

func GetContainerLogs(id string, tail int) (string, error) {
	return CDGetContainerLogsContext(AppContext(), id, tail)
}

func GetContainerLogsWithTimestamp(id string, tail int) (string, string, error) {
	return CDGetContainerLogsWithTimestampContext(AppContext(), id, tail)
}

func GetContainerLogEntriesSince(ctx context.Context, id, since string) ([]ContainerLogEntry, error) {
	return CDGetContainerLogEntriesSince(ctx, id, since)
}

func GetContainerStartupLogs(id string, tail int) (string, error) {
	return CDGetContainerStartupLogs(id, tail)
}

var statusCache = newBoundedStringCache(1*time.Hour, 500)

func TranslateStatus(status string) string {
	status = strings.ToLower(strings.TrimSpace(status))
	if translated, ok := statusCache.Get(status); ok {
		return translated
	}
	var result string
	switch {
	case strings.Contains(status, "unhealthy"):
		result = i18n.T("container_status.unhealthy")
	case strings.Contains(status, "healthy"):
		result = i18n.T("container_status.healthy")
	case strings.Contains(status, "running") || strings.Contains(status, "up"):
		result = i18n.T("container_status.running")
	case strings.Contains(status, "created"):
		result = i18n.T("container_status.created")
	case strings.Contains(status, "restarting"):
		result = i18n.T("container_status.restarting")
	case strings.Contains(status, "removing"):
		result = i18n.T("container_status.removing")
	case strings.Contains(status, "paused"):
		result = i18n.T("container_status.paused")
	case strings.Contains(status, "exited"):
		result = i18n.T("container_status.exited")
	case strings.Contains(status, "dead"):
		result = i18n.T("container_status.dead")
	default:
		result = status
	}
	statusCache.Set(status, result)
	return result
}

func ClearContainerLogs(id string) error {
	return CDClearContainerLogs(id)
}

func CleanContainerdLogs() (string, error) {
	out, err := runWSLAsRootWithTimeout(containerdLogsCleanupCommand(), TimeoutMedium)
	return out, err
}

func containerdLogsCleanupCommand() string {
	return `
find /var/log -type f -name '*.log' -mtime +7 -delete 2>/dev/null
if command -v logrotate >/dev/null 2>&1 && [ -f /etc/logrotate.conf ]; then
	logrotate -s /run/logrotate.status /etc/logrotate.conf 2>/dev/null || true
	log_status='logrotate applied'
else
	log_status='logrotate unavailable'
fi
find /var/lib/nerdctl -type f -name '*-json.log' -size +50M -print 2>/dev/null | while IFS= read -r log; do
	tail -c 52428800 "$log" > "$log.trim" && mv "$log.trim" "$log"
done
printf 'Logs limited: %s; container logs 50M\n' "$log_status"
`
}

var cleanCache = struct {
	sync.RWMutex
	data      string
	timestamp time.Time
}{
	timestamp: time.Now().Add(-20 * time.Second),
}

func cachedNerdctlCleanResult() (string, bool) {
	cleanCache.RLock()
	defer cleanCache.RUnlock()
	if cleanCache.data == "" || time.Since(cleanCache.timestamp) >= 10*time.Second {
		return "", false
	}
	return cleanCache.data, true
}

func cacheNerdctlCleanResult(result string, err error) {
	cleanCache.Lock()
	defer cleanCache.Unlock()
	if err != nil {
		cleanCache.data = ""
		cleanCache.timestamp = time.Time{}
		return
	}
	cleanCache.data = result
	cleanCache.timestamp = time.Now()
}

func CleanNerdctlCache() (string, error) {
	if result, cached := cachedNerdctlCleanResult(); cached {
		return result, nil
	}

	if !CheckBuildkitd() {
		err := fmt.Errorf("BuildKitd не запущен: запустите BuildKitd и повторите очистку кэша")
		cacheNerdctlCleanResult("", err)
		return "", err
	}

	res, err := runWSLAsRootWithTimeout("nerdctl system prune --force 2>&1", 120*time.Second)
	res = CleanCleanupOutput(res)
	if err == nil && strings.TrimSpace(res) == "" {
		res = "Система чиста — нечего удалять"
	}
	cacheNerdctlCleanResult(res, err)
	return res, err
}

func CleanUnusedVolumes(ctx context.Context) (string, error) {
	unused, err := listUnusedVolumes(ctx)
	if err != nil {
		return "", fmt.Errorf("не удалось получить список томов через wsl.exe: %w", err)
	}

	var lines []string
	removed, skipped := 0, 0
	projectName := composeProjectName(GetProjectPath())
	dbVolume := GetDBVolumeName()
	for _, volume := range unused {
		select {
		case <-ctx.Done():
			return strings.Join(lines, "\n"), ctx.Err()
		default:
		}

		if isProtectedVolumeName(volume.Name, projectName, dbVolume) {
			lines = append(lines, "Пропущен защищённый том: "+volume.Name)
			skipped++
			continue
		}

		// Путь читаем до удаления: после volume rm том исчезает из списка,
		// и остатки на диске чистить будет уже нечем.
		mountpoint := volume.Mountpoint

		// nerdctl volume rm -f отказывается удалять занятый том — это и есть
		// защита от потери данных живого контейнера.
		if _, err := runRootNerdctl(ctx, volumeRemoveCommand(volume.Name)); err != nil {
			if ctx.Err() != nil {
				return strings.Join(lines, "\n"), ctx.Err()
			}
			lines = append(lines, "Пропущен том (используется): "+volume.Name)
			skipped++
			continue
		}

		removed++
		lines = append(lines, "Удалён том: "+volume.Name)
		for _, path := range volumeRemovalTargets(mountpoint) {
			if _, err := runWSLAsRootWithTimeout("if [ -e "+shellQuote(path)+" ]; then rm -rf "+shellQuote(path)+"; fi; true", TimeoutMedium); err != nil {
				lines = append(lines, "Не удалось удалить файлы тома "+volume.Name+": "+err.Error())
			}
		}
	}

	InvalidateWSLCache()
	CDInvalidateVolumesCache()
	CDInvalidateContainersCache()
	GlobalCacheManager.Invalidate(CacheEventVolumes, "clean-unused-volumes")

	if removed == 0 && skipped == 0 {
		return "Неиспользуемые тома не найдены", nil
	}
	return strings.Join(lines, "\n"), nil
}

func CleanUnusedNetworks(ctx context.Context) (string, error) {
	script := unusedNetworkCleanupScript()
	result, err := runWSLAsRootWithCancelStream(ctx, script, nil)
	result = CleanCleanupOutput(result)
	if err != nil {
		return result, err
	}
	CDInvalidateContainersCache()
	return result, nil
}

func unusedNetworkCleanupScript() string {
	projectName := composeProjectName(GetProjectPath())
	protectedCases := []string{
		projectName, projectName + "-*", projectName + "_*",
		"containerd_" + projectName, "containerd_" + projectName + "-*", "containerd_" + projectName + "_*",
	}
	protectedCases = uniqueStrings(protectedCases)
	return fmt.Sprintf(`
all_nets=$(nerdctl network ls --format '{{.Name}}' 2>/dev/null)
if [ -z "$all_nets" ]; then
	echo "Нет сетей для очистки"
	exit 0
fi
used_nets=$(nerdctl ps -a --format '{{json .}}' 2>/dev/null | \
	awk -F'"NetworkMode":' '{if(NF>1){gsub(/[^a-zA-Z0-9_.-]/,"",$2);print $2}}' | \
	awk -F'"Networks":' '{if(NF>1){gsub(/[{}\[\]" ]/,"",$2);print $2}}' | \
	tr ',' '\n' | sort -u)
skip_nets="bridge host none default"
removed=0
for net in $all_nets; do
	net=$(echo "$net" | xargs)
	[ -z "$net" ] && continue
	if [ "$net" = %s ]; then
		echo "Пропущена защищённая сеть: $net"
		continue
	fi
	case "$net" in
		%s)
			echo "Пропущена защищённая сеть: $net"
			continue
			;;
	esac
	skip=0
	for s in $skip_nets; do
		[ "$net" = "$s" ] && skip=1
	done
	[ $skip -eq 1 ] && continue
	if echo "$used_nets" | grep -qx "$net"; then
		continue
	fi
	if nerdctl network rm "$net" >/dev/null 2>&1; then
		echo "Удалена сеть: $net"
		removed=$((removed+1))
	else
		echo "Не удалось удалить сеть: $net"
	fi
done
if [ $removed -eq 0 ]; then
	echo "Неиспользуемые сети не найдены"
else
	echo "Удалено неиспользуемых сетей: $removed"
fi
	`, shellQuote(GetDeployNetwork()), strings.Join(protectedCases, "|"))
}

func uniqueStrings(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	result := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if _, exists := seen[value]; exists {
			continue
		}
		seen[value] = struct{}{}
		result = append(result, value)
	}
	return result
}

func CleanUntaggedImages(ctx context.Context) (string, error) {
	script := `
untagged=$(nerdctl images --format '{{.ID}}\t{{.Repository}}\t{{.Tag}}' 2>&1 | \
	awk -F'\t' '($2 == "<none>" || $3 == "<none>") && $1 != "" {print $1}')
if [ -z "$untagged" ]; then
	echo "Образы без тегов не найдены"
	exit 0
fi
removed=0
for img_id in $untagged; do
	if nerdctl rmi -f "$img_id" >/dev/null 2>&1; then
		echo "Удалён образ: $img_id"
		removed=$((removed+1))
	else
		echo "Не удалось удалить образ: $img_id"
	fi
done
if [ $removed -gt 0 ]; then
	echo "Удалено образов без тегов: $removed"
else
	echo "Не удалось удалить ни одного образа"
fi
`
	result, err := runWSLAsRootWithCancelStream(ctx, script, nil)
	result = CleanCleanupOutput(result)
	if err != nil {
		return result, err
	}
	if strings.Contains(result, "Удалено образов") {
		CDInvalidateImagesCache()
		ClearImageSizeCache()
	}
	return result, nil
}

func GetHostResources() (string, error) {
	return RunWSL("free -h | grep Mem && echo '---' && cat /proc/loadavg")
}

func GetStats() ([]ContainerStat, error) {
	return CDGetStats()
}

type SystemResources struct {
	RAMTotal         string
	RAMUsed          string
	RAMFree          string
	CPUCores         string
	CPULoad          string
	CPUPercent       float64
	CPUPercentValid  bool
	DiskTotal        string
	DiskUsed         string
	DiskFree         string
	cpuCounters      cpuCounters
	cpuCountersValid bool
}

type cpuCounters struct {
	total uint64
	idle  uint64
}

var cpuUsageState struct {
	sync.Mutex
	previous cpuCounters
	valid    bool
}

type ResourceSnapshot struct {
	Stats     []ContainerStat
	System    *SystemResources
	StatsErr  error
	SystemErr error
}

var sysResCache = struct {
	sync.RWMutex
	data      *SystemResources
	timestamp time.Time
}{
	timestamp: time.Now().Add(-10 * time.Second),
}

func GetSystemResources() (*SystemResources, error) {
	sysResCache.RLock()
	if sysResCache.data != nil && time.Since(sysResCache.timestamp) < 5*time.Second {
		result := *sysResCache.data
		sysResCache.RUnlock()
		return &result, nil
	}
	sysResCache.RUnlock()

	out, err := RunWSL(
		"free -h | grep Mem && echo '---CPU---' && awk '/^processor[[:space:]]*:/ { count++ } END { print count+0 }' /proc/cpuinfo && head -n 1 /proc/stat && cat /proc/loadavg && echo '---DISK---' && df -h / | tail -1",
	)
	if err != nil {
		return nil, err
	}
	result, err := parseSystemResources(out)
	if err != nil {
		return nil, err
	}
	updateCPUUsage(result)
	sysResCache.Lock()
	sysResCache.data = result
	sysResCache.timestamp = time.Now()
	sysResCache.Unlock()
	return result, nil
}

func GetResourceSnapshot() ResourceSnapshot {
	snapshot := ResourceSnapshot{}
	cachedStats, statsCached := statsCache.Get()
	if statsCached {
		snapshot.Stats = cachedStats
	}
	sysResCache.RLock()
	if sysResCache.data != nil && time.Since(sysResCache.timestamp) < 5*time.Second {
		cachedResources := *sysResCache.data
		snapshot.System = &cachedResources
	}
	sysResCache.RUnlock()
	if statsCached && snapshot.System != nil {
		statsCacheMetrics.Hits.Add(1)
		return snapshot
	}
	statsCacheMetrics.Misses.Add(1)

	command := "printf '__RESOURCE_STATS_BEGIN__\\n'; " +
		rootNerdctlCommand("stats --no-stream --format '{{json .}}'") +
		" || printf '__RESOURCE_STATS_ERROR__\\n'; " +
		"printf '\\n__RESOURCE_STATS_END__\\n'; " +
		"printf '__SYSTEM_RESOURCES_BEGIN__\\n'; " +
		"free -h | grep Mem; printf '\\n---CPU---\\n'; " +
		"awk '/^processor[[:space:]]*:/ { count++ } END { print count+0 }' /proc/cpuinfo; " +
		"head -n 1 /proc/stat; cat /proc/loadavg; printf '\\n---DISK---\\n'; df -h / | tail -1; " +
		"printf '\\n__SYSTEM_RESOURCES_END__\\n'"
	out, err := RunWSLAsRootWithTimeout(command, 30*time.Second)
	if err != nil {
		if !statsCached {
			snapshot.StatsErr = err
			statsCacheMetrics.Errors.Add(1)
		}
		if snapshot.System == nil {
			snapshot.SystemErr = err
		}
		return snapshot
	}

	if !statsCached {
		statsOutput, ok := extractResourceSection(out, "__RESOURCE_STATS_BEGIN__", "__RESOURCE_STATS_END__")
		if !ok || strings.Contains(statsOutput, "__RESOURCE_STATS_ERROR__") {
			snapshot.StatsErr = fmt.Errorf("не удалось получить статистику контейнеров")
			statsCacheMetrics.Errors.Add(1)
		} else {
			snapshot.Stats = parseContainerStatsOutput(statsOutput)
			statsCache.Set(snapshot.Stats)
		}
	}

	if snapshot.System == nil {
		systemOutput, ok := extractResourceSection(out, "__SYSTEM_RESOURCES_BEGIN__", "__SYSTEM_RESOURCES_END__")
		if !ok {
			snapshot.SystemErr = fmt.Errorf("не удалось прочитать системные ресурсы")
		} else {
			resources, parseErr := parseSystemResources(systemOutput)
			if parseErr != nil {
				snapshot.SystemErr = parseErr
			} else {
				updateCPUUsage(resources)
				snapshot.System = resources
				sysResCache.Lock()
				cachedResources := *resources
				sysResCache.data = &cachedResources
				sysResCache.timestamp = time.Now()
				sysResCache.Unlock()
			}
		}
	}
	return snapshot
}

func extractResourceSection(output, startMarker, endMarker string) (string, bool) {
	start := strings.Index(output, startMarker)
	if start < 0 {
		return "", false
	}
	start += len(startMarker)
	end := strings.Index(output[start:], endMarker)
	if end < 0 {
		return "", false
	}
	return strings.TrimSpace(output[start : start+end]), true
}

func parseSystemResources(out string) (*SystemResources, error) {
	parts := strings.Split(out, "---CPU---")
	if len(parts) < 2 {
		return nil, fmt.Errorf("не удалось распарсить системные ресурсы")
	}
	ramFields := strings.Fields(strings.TrimSpace(parts[0]))
	var ramTotal, ramUsed, ramFree string
	if len(ramFields) >= 4 {
		ramTotal = ramFields[1]
		ramUsed = ramFields[2]
		ramFree = ramFields[3]
	}
	cpuParts := strings.Split(parts[1], "---DISK---")
	var cpuCores, cpuLoad string
	var currentCPUCounters cpuCounters
	var currentCPUCountersValid bool
	if len(cpuParts) >= 1 {
		cpuLines := strings.Split(strings.TrimSpace(cpuParts[0]), "\n")
		if len(cpuLines) >= 3 {
			cpuCores = strings.TrimSpace(cpuLines[0])
			currentCPUCounters, currentCPUCountersValid = parseCPUCounters(cpuLines[1])
			loadFields := strings.Fields(cpuLines[2])
			if len(loadFields) >= 3 {
				cpuLoad = loadFields[0] + " " + loadFields[1] + " " + loadFields[2]
			}
		} else if len(cpuLines) >= 2 {
			// Accept the legacy output while older callers/tests transition.
			cpuCores = strings.TrimSpace(cpuLines[0])
			loadFields := strings.Fields(cpuLines[1])
			if len(loadFields) >= 3 {
				cpuLoad = loadFields[0] + " " + loadFields[1] + " " + loadFields[2]
			}
		}
	}
	var diskTotal, diskUsed, diskFree string
	if len(cpuParts) >= 2 {
		diskFields := strings.Fields(strings.TrimSpace(cpuParts[1]))
		if len(diskFields) >= 5 {
			diskTotal = diskFields[1]
			diskUsed = diskFields[2]
			diskFree = diskFields[3]
		}
	}
	result := &SystemResources{
		RAMTotal:         ramTotal,
		RAMUsed:          ramUsed,
		RAMFree:          ramFree,
		CPUCores:         cpuCores,
		CPULoad:          cpuLoad,
		DiskTotal:        diskTotal,
		DiskUsed:         diskUsed,
		DiskFree:         diskFree,
		cpuCounters:      currentCPUCounters,
		cpuCountersValid: currentCPUCountersValid,
	}
	return result, nil
}

func parseCPUCounters(line string) (cpuCounters, bool) {
	fields := strings.Fields(line)
	if len(fields) < 5 || fields[0] != "cpu" {
		return cpuCounters{}, false
	}

	var counters cpuCounters
	for index, field := range fields[1:] {
		value, err := strconv.ParseUint(field, 10, 64)
		if err != nil {
			return cpuCounters{}, false
		}
		// Guest and guest_nice are already included in user and nice.
		if index < 8 {
			counters.total += value
		}
		if index == 3 || index == 4 {
			counters.idle += value
		}
	}
	return counters, true
}

func cpuUsagePercent(previous, current cpuCounters) (float64, bool) {
	if current.total <= previous.total || current.idle < previous.idle {
		return 0, false
	}
	totalDelta := current.total - previous.total
	idleDelta := current.idle - previous.idle
	if idleDelta > totalDelta {
		return 0, false
	}
	return float64(totalDelta-idleDelta) * 100 / float64(totalDelta), true
}

func updateCPUUsage(resources *SystemResources) {
	if resources == nil || !resources.cpuCountersValid {
		return
	}

	cpuUsageState.Lock()
	defer cpuUsageState.Unlock()
	if cpuUsageState.valid {
		resources.CPUPercent, resources.CPUPercentValid = cpuUsagePercent(cpuUsageState.previous, resources.cpuCounters)
	}
	cpuUsageState.previous = resources.cpuCounters
	cpuUsageState.valid = true
}

var dateCache = newBoundedStringCache(1*time.Hour, 500)

func FormatDateShort(dateStr string) string {
	if formatted, ok := dateCache.Get(dateStr); ok {
		return formatted
	}
	formatted := formatDateShort(dateStr)
	dateCache.Set(dateStr, formatted)
	return formatted
}

func formatDateShort(dateStr string) string {
	t, err := time.Parse("2006-01-02 15:04:05 -0700", dateStr)
	if err == nil {
		return t.Format("2006-01-02 15:04")
	}
	t, err = time.Parse(time.RFC3339, dateStr)
	if err == nil {
		return t.Format("2006-01-02 15:04")
	}
	if len(dateStr) > 16 {
		return dateStr[:16]
	}
	return dateStr
}

func GetContainerConfig(id string) (*ContainerConfig, error) {
	return CDGetContainerConfig(id)
}

func GetContainerConfigContext(ctx context.Context, id string) (*ContainerConfig, error) {
	return CDGetContainerConfigContext(ctx, id)
}

func CleanBuildkitCache(ctx context.Context) (string, error) {
	ttl := GetBuildkitCacheTTL()
	maxSize := GetBuildkitMaxSize()
	if ttl == 0 && maxSize == "" {
		return "Очистка кэша BuildKit отключена в настройках", nil
	}
	startedForCleanup := false
	if !CheckBuildkitd() {
		if err := StartBuildkitdAsRoot(); err != nil {
			return "", fmt.Errorf("не удалось временно запустить BuildKit для очистки: %w", err)
		}
		startedForCleanup = true
	}
	if startedForCleanup {
		defer StopBuildkitd()
	}

	addr := BuildkitHostAddr()
	dataDir := "/var/lib/buildkit"

	if addr != defaultBuildkitAddr && strings.Contains(addr, "/buildkit/buildkitd.sock") {
		dataDir = "$HOME/.local/share/buildkit"
	}
	script := fmt.Sprintf(`
echo "🔨 Очистка кэша BuildKit"
echo "========================"
addr=%s
data_dir=%s
%s
echo ""
echo "🧹 Очистка неиспользуемых ресурсов..."
out=$(buildctl --addr "$addr" prune --all 2>/dev/null)
if [ -n "$out" ]; then
	echo "  $out"
else
	echo "  ✅ Нечего очищать"
fi
echo ""
echo "📊 Размер кэша BuildKit:"
du -sh "$data_dir" 2>/dev/null || echo "  Кэш не найден"
%s
`,
		shellQuote(addr),

		`"`+dataDir+`"`,
		func() string {
			if ttl > 0 {
				return fmt.Sprintf(`
echo ""
echo "🧹 Очистка кэша старше %d часов..."
out=$(buildctl --addr "$addr" prune --filter "until<%dh" --all 2>/dev/null)
if [ -n "$out" ]; then
	echo "  $out"
else
	echo "  ✅ Кэш очищен"
fi`, ttl, ttl)
			}
			return "echo \"Пропуск очистки по времени (отключено)\""
		}(),
		func() string {
			if maxSize == "" {
				return "echo \"Пропуск ограничения размера (не задано)\""
			}
			return fmt.Sprintf(`
echo ""
echo "⚙️ Ограничение кэша: %s"
size_bytes=$(du -sb "$data_dir" 2>/dev/null | awk '{print $1}' || echo 0)
limit_str="%s"
limit_bytes=0
case "$limit_str" in
  *[0-9]g) limit_bytes=$(( ${limit_str%%g} * 1024 * 1024 * 1024 )) ;;
  *[0-9]m) limit_bytes=$(( ${limit_str%%m} * 1024 * 1024 )) ;;
  *[0-9]k) limit_bytes=$(( ${limit_str%%k} * 1024 )) ;;
esac
if [ "$size_bytes" -gt "$limit_bytes" ] && [ "$limit_bytes" -gt 0 ]; then
	echo "  ⚠️ Кэш превышает лимит! Принудительная очистка..."
	buildctl --addr "$addr" prune --all --keep-storage="$limit_bytes" 2>/dev/null
else
	echo "  ✅ Кэш в пределах лимита"
fi`, maxSize, maxSize)
		}(),
	)
	results, err := RunWSLWithCancel(ctx, script)
	if err != nil {
		return results, err
	}
	return results, nil
}

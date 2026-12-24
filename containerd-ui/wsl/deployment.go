package wsl

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"text/template"
	"time"

	"gopkg.in/yaml.v3"
)

var domainPattern = regexp.MustCompile(`^(?i:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)(?:\.(?i:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?))+$`)

const (
	dnsValidationCacheTTL     = 30 * time.Second
	dnsValidationCacheMaxSize = 100
)

var dnsValidationCache = struct {
	sync.RWMutex
	entries map[string]time.Time
}{entries: make(map[string]time.Time)}

func validateRoutePrefix(prefix string) error {
	if prefix == "" || prefix[0] != '/' || strings.ContainsAny(prefix, "`\"* ?#\n\r;&|$()\\") {
		return fmt.Errorf("префикс backend должен начинаться с / и не содержать shell-метасимволы")
	}
	return nil
}

func ValidateACMEEmail(email string) error {
	email = strings.TrimSpace(email)
	if email == "" {
		return fmt.Errorf("email для Let's Encrypt не может быть пустым")
	}
	if strings.ContainsAny(email, "`$&;|()\\\n\r ") {
		return fmt.Errorf("email для Let's Encrypt содержит недопустимые символы")
	}
	if !strings.Contains(email, "@") || strings.Count(email, "@") != 1 {
		return fmt.Errorf("email для Let's Encrypt должен быть в формате user@example.com")
	}
	parts := strings.SplitN(email, "@", 2)
	if parts[0] == "" || parts[1] == "" {
		return fmt.Errorf("email для Let's Encrypt должен содержать имя пользователя и домен")
	}
	return nil
}

func ValidateDomain(domain string) error {
	domain = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(domain)), ".")
	if domain == "" || strings.ContainsAny(domain, "`$&;|()\\\n\r ") {
		return fmt.Errorf("некорректное имя домена")
	}
	if !domainPattern.MatchString(domain) {
		return fmt.Errorf("некорректное имя домена")
	}

	dnsValidationCache.RLock()
	validatedAt, ok := dnsValidationCache.entries[domain]
	dnsValidationCache.RUnlock()
	if ok && time.Since(validatedAt) < dnsValidationCacheTTL {
		return nil
	}

	hosts, err := net.LookupHost(domain)
	if err != nil || len(hosts) == 0 {
		return fmt.Errorf("для %s не найдена DNS-запись A/AAAA", domain)
	}

	dnsValidationCache.Lock()
	now := time.Now()
	for cachedDomain, cachedAt := range dnsValidationCache.entries {
		if now.Sub(cachedAt) >= dnsValidationCacheTTL {
			delete(dnsValidationCache.entries, cachedDomain)
		}
	}
	for len(dnsValidationCache.entries) >= dnsValidationCacheMaxSize {
		oldestDomain := ""
		var oldestAt time.Time
		for cachedDomain, cachedAt := range dnsValidationCache.entries {
			if oldestDomain == "" || cachedAt.Before(oldestAt) {
				oldestDomain = cachedDomain
				oldestAt = cachedAt
			}
		}
		if oldestDomain == "" {
			break
		}
		delete(dnsValidationCache.entries, oldestDomain)
	}
	dnsValidationCache.entries[domain] = now
	dnsValidationCache.Unlock()
	return nil
}

func DeployDomain(ctx context.Context, domain, backendPrefix string, publishBackend, publishFrontend, https bool) (string, error) {
	domain = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(domain)), ".")
	if err := ValidateDomain(domain); err != nil {
		return "", err
	}
	if https {
		cfg := GetConfig()
		acmeEmail := ""
		if cfg != nil {
			acmeEmail = strings.TrimSpace(cfg.DeployEmail)
		}
		if acmeEmail == "" {
			acmeEmail = "admin@" + domain
		}
		if err := ValidateACMEEmail(acmeEmail); err != nil {
			return "", fmt.Errorf("для Let's Encrypt нужен корректный email: %w", err)
		}
	}
	if !publishBackend && !publishFrontend {
		return "", fmt.Errorf("выберите хотя бы один сервис для публикации")
	}
	if publishBackend {
		if err := validateRoutePrefix(backendPrefix); err != nil {
			return "", err
		}
	}

	projectPath := GetProjectPath()
	if projectPath == "" {
		return "", fmt.Errorf("путь к проекту не настроен")
	}

	if err := CheckDeploymentPrerequisites(ctx); err != nil {
		return "", err
	}

	proxy := GetDeploymentProxy()
	if proxy == "traefik" {
		port80, port443, err := CheckPorts(ctx)
		if err != nil {
			return "", fmt.Errorf("не удалось проверить порты: %w", err)
		}
		if !port80 || !port443 {
			var busy []string
			if !port80 {
				busy = append(busy, "80")
			}
			if !port443 {
				busy = append(busy, "443")
			}
			return "", fmt.Errorf("порты %s заняты. Освободите их перед деплоем Traefik. Конфликт может быть в WSL или на Windows (например, IIS).\n\n💡 Проверить: кнопка «Проверить порты 80/443»\n💡 Остановить в WSL: doas rc-service nginx stop или doas rc-service apache2 stop\n💡 Если порт занят Windows-службой, освободите его в Windows или выберите прокси Cloudflare Tunnel", strings.Join(busy, ", "))
		}
	}

	if err := ensureDeploymentNetwork(ctx); err != nil {
		return "", err
	}

	var proxyOutput string

	switch proxy {
	case "cloudflare":
		output, err := deployWithCloudflare(ctx, projectPath)
		if err != nil {
			return "", fmt.Errorf("ошибка запуска Cloudflare Tunnel: %w\nСервисы не запущены. Исправьте ошибку и попробуйте снова", err)
		}
		proxyOutput = output
	default:
		output, err := deployWithTraefik(ctx, projectPath, domain, backendPrefix, publishBackend, publishFrontend, https)
		if err != nil {
			return "", fmt.Errorf("ошибка запуска Traefik: %w\nСервисы не запущены. Исправьте ошибку и попробуйте снова", err)
		}
		proxyOutput = output
	}

	serviceOutput, err := ensureDeploymentServices(ctx, projectPath, publishBackend, publishFrontend)
	if err != nil {
		_, rollbackErr := RollbackDomain(ctx)
		if rollbackErr != nil {
			return "", fmt.Errorf("ошибка запуска сервисов: %w\n(откат прокси также не удался: %v)", err, rollbackErr)
		}
		return "", fmt.Errorf("ошибка запуска сервисов: %w\nПрокси остановлен для предотвращения недоступности", err)
	}

	return strings.TrimSpace(proxyOutput + "\n" + serviceOutput), nil
}

func parseComposeServiceStatuses(output string) map[string]string {
	statuses := make(map[string]string)
	trimmed := strings.TrimSpace(output)
	if trimmed == "" {
		return statuses
	}

	var entries []map[string]any
	if err := json.Unmarshal([]byte(trimmed), &entries); err != nil {
		var single map[string]any
		if err := json.Unmarshal([]byte(trimmed), &single); err != nil {
			return statuses
		}
		entries = []map[string]any{single}
	}

	for _, item := range entries {
		service, _ := item["Service"].(string)
		if service == "" {
			service, _ = item["Name"].(string)
		}
		if service == "" {
			continue
		}

		status, _ := item["State"].(string)
		if status == "" {
			status, _ = item["Status"].(string)
		}
		if status == "" {
			continue
		}
		statuses[service] = status
	}
	return statuses
}

func proxyComposeProjectDir(projectPath string) string {
	return filepath.Join(projectPath, ".containerd-data")
}

func composeProjectDirectory(projectPath, composePath string) string {
	if filepath.Clean(filepath.Dir(composePath)) == filepath.Clean(proxyComposeProjectDir(projectPath)) {
		return proxyComposeProjectDir(projectPath)
	}
	return projectPath
}

func verifyRunningContainers(ctx context.Context, projectPath, composePath string, serviceNames ...string) error {
	if len(serviceNames) == 0 {
		return nil
	}

	command := fmt.Sprintf(
		"nerdctl compose --project-directory %s -f %s ps --format json",
		shellQuote(ToWSLPath(composeProjectDirectory(projectPath, composePath))),
		shellQuote(ToWSLPath(composePath)),
	)
	output, err := RunWSLWithCancel(ctx, command)
	if err != nil {
		return fmt.Errorf("не удалось получить статус сервисов: %w", err)
	}

	statuses := parseComposeServiceStatuses(output)
	var failed []string
	for _, service := range serviceNames {
		if service == "" {
			continue
		}
		status, ok := statuses[service]
		if !ok {
			failed = append(failed, fmt.Sprintf("%s (не найден)", service))
			continue
		}
		lower := strings.ToLower(status)
		if !strings.HasPrefix(lower, "up") && !strings.HasPrefix(lower, "running") {
			failed = append(failed, fmt.Sprintf("%s (%s)", service, status))
		}
	}

	if len(failed) > 0 {
		return fmt.Errorf("сервисы не запустились: %s", strings.Join(failed, ", "))
	}
	return nil
}

func deployWithTraefik(ctx context.Context, projectPath, domain, backendPrefix string, publishBackend, publishFrontend, https bool) (string, error) {
	traefikDir := filepath.Join(projectPath, ".containerd-data", "traefik")
	if err := os.MkdirAll(traefikDir, 0700); err != nil {
		return "", fmt.Errorf("не удалось создать каталог Traefik: %w", err)
	}
	dynamic, err := buildTraefikDynamicConfig(domain, backendPrefix, publishBackend, publishFrontend, https)
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(traefikDir, "dynamic.yml"), []byte(dynamic), 0644); err != nil {
		return "", fmt.Errorf("не удалось создать конфигурацию Traefik: %w", err)
	}
	cfg := GetConfig()
	acmeEmail := ""
	if cfg != nil {
		acmeEmail = strings.TrimSpace(cfg.DeployEmail)
	}
	if acmeEmail == "" {
		acmeEmail = "admin@" + domain
	}
	if err := ValidateACMEEmail(acmeEmail); err != nil {
		return "", fmt.Errorf("некорректный email для Let's Encrypt: %w", err)
	}
	composeConfig, err := renderTraefikCompose(acmeEmail)
	if err != nil {
		return "", fmt.Errorf("не удалось сформировать compose-конфигурацию Traefik: %w", err)
	}
	if err := os.WriteFile(filepath.Join(projectPath, ".containerd-data", "traefik-compose.yaml"), []byte(composeConfig), 0644); err != nil {
		return "", fmt.Errorf("не удалось создать compose-конфигурацию Traefik: %w", err)
	}

	composePath := filepath.Join(projectPath, ".containerd-data", "traefik-compose.yaml")
	wslProjectPath := ToWSLPath(proxyComposeProjectDir(projectPath))
	wslComposePath := ToWSLPath(composePath)
	if output, err := initializeACMEStorage(ctx); err != nil {
		return strings.TrimSpace(output), fmt.Errorf("не удалось подготовить защищённое хранилище сертификатов: %w", err)
	}
	command := fmt.Sprintf(
		"nerdctl compose --project-directory %s -f %s up -d traefik",
		shellQuote(wslProjectPath),
		shellQuote(wslComposePath),
	)
	traefikOutput, err := RunWSLWithCancel(ctx, command)
	if err != nil {
		return "", err
	}
	if err := verifyRunningContainers(ctx, projectPath, filepath.Join(projectPath, ".containerd-data", "traefik-compose.yaml"), "traefik"); err != nil {
		return strings.TrimSpace(traefikOutput), err
	}
	return strings.TrimSpace(traefikOutput), nil
}

func initializeACMEStorage(ctx context.Context) (string, error) {
	volumeName := composeProjectName(GetProjectPath()) + "-traefik-acme"
	volumeOutput, err := RunWSLWithCancel(ctx, "nerdctl volume create "+shellQuote(volumeName))
	if err != nil {
		return volumeOutput, fmt.Errorf("не удалось создать volume %s: %w", volumeName, err)
	}

	initCommand := acmeStorageInitCommand(volumeName)
	initOutput, err := RunWSLWithCancel(ctx, initCommand)
	if err != nil {
		return strings.TrimSpace(volumeOutput + "\n" + initOutput),
			fmt.Errorf("не удалось установить права 600 на %s/acme.json: %w", volumeName, err)
	}
	return strings.TrimSpace(volumeOutput + "\n" + initOutput), nil
}

func acmeStorageInitCommand(volumeName string) string {
	return fmt.Sprintf(
		"nerdctl run --rm --network none --volume %s alpine:3.22 sh -c %s",
		shellQuote(volumeName+":/data"),
		shellQuote("touch /data/acme.json && chmod 600 /data/acme.json"),
	)
}

func deployWithCloudflare(ctx context.Context, projectPath string) (string, error) {
	cfDir := filepath.Join(projectPath, ".containerd-data", "cloudflare")
	if err := os.MkdirAll(cfDir, 0700); err != nil {
		return "", fmt.Errorf("не удалось создать каталог Cloudflare: %w", err)
	}

	if err := ValidateCloudflareToken(projectPath); err != nil {
		return "", err
	}

	composeConfig, err := renderCloudflareCompose()
	if err != nil {
		return "", fmt.Errorf("не удалось сформировать compose-конфигурацию Cloudflare: %w", err)
	}
	if err := os.WriteFile(filepath.Join(projectPath, ".containerd-data", "cloudflare-compose.yaml"), []byte(composeConfig), 0644); err != nil {
		return "", fmt.Errorf("не удалось создать compose-конфигурацию Cloudflare: %w", err)
	}

	composePath := filepath.Join(projectPath, ".containerd-data", "cloudflare-compose.yaml")
	wslProjectPath := ToWSLPath(proxyComposeProjectDir(projectPath))
	wslComposePath := ToWSLPath(composePath)
	command := fmt.Sprintf(
		"nerdctl compose --project-directory %s -f %s up -d cloudflared",
		shellQuote(wslProjectPath),
		shellQuote(wslComposePath),
	)
	composeOutput, err := RunWSLWithCancel(ctx, command)
	if err != nil {
		return "", fmt.Errorf("не удалось запустить контейнер cloudflared: %w\nПроверьте Tunnel token и настройку публичного hostname в Cloudflare Dashboard", err)
	}
	if err := verifyRunningContainers(ctx, projectPath, filepath.Join(projectPath, ".containerd-data", "cloudflare-compose.yaml"), "cloudflared"); err != nil {
		return strings.TrimSpace(composeOutput), err
	}

	return strings.TrimSpace(composeOutput), nil
}

func CheckPorts(ctx context.Context) (port80, port443 bool, err error) {
	command := checkPortsCommand()
	output, err := RunWSLWithCancel(ctx, command)
	if err != nil {
		return false, false, err
	}
	if strings.TrimSpace(output) == "PORT_CHECK_UNAVAILABLE" {
		return false, false, fmt.Errorf("не найдены утилиты проверки портов: ss или netstat")
	}

	port80 = true
	port443 = true
	if strings.TrimSpace(output) != "PORTS_FREE" {
		lines := strings.Split(strings.TrimSpace(output), "\n")
		for _, line := range lines {
			if strings.Contains(line, ":80 ") || strings.HasSuffix(line, ":80") {
				port80 = false
			}
			if strings.Contains(line, ":443 ") || strings.HasSuffix(line, ":443") {
				port443 = false
			}
		}
	}

	if port80 && isLocalPortOccupied("127.0.0.1", 80) {
		port80 = false
	}
	if port443 && isLocalPortOccupied("127.0.0.1", 443) {
		port443 = false
	}
	if port80 && isLocalPortOccupied("::1", 80) {
		port80 = false
	}
	if port443 && isLocalPortOccupied("::1", 443) {
		port443 = false
	}

	return port80, port443, nil
}

func checkPortsCommand() string {
	return `
if command -v ss >/dev/null 2>&1; then
	listeners=$(ss -tlnp 2>/dev/null | grep -E ':(80|443)([[:space:]]|$)' || true)
elif command -v netstat >/dev/null 2>&1; then
	listeners=$(netstat -tln 2>/dev/null | grep -E ':(80|443)([[:space:]]|$)' || true)
else
	echo PORT_CHECK_UNAVAILABLE
	exit 0
fi
if [ -n "$listeners" ]; then
	printf '%s\\n' "$listeners"
else
	echo PORTS_FREE
fi
`
}

func isLocalPortOccupied(host string, port int) bool {
	addr := net.JoinHostPort(host, strconv.Itoa(port))
	conn, err := net.DialTimeout("tcp", addr, 1*time.Second)
	if err != nil {
		return false
	}
	defer conn.Close()
	return true
}

func ValidateCloudflareToken(projectPath string) error {
	tokenPath := filepath.Join(projectPath, ".containerd-data", "cloudflare", "tunnel-token")
	token, err := os.ReadFile(tokenPath)
	if os.IsNotExist(err) {
		return fmt.Errorf("токен Tunnel не найден. Вставьте JWT-токен в поле ниже")
	}
	if err != nil {
		return fmt.Errorf("не удалось прочитать токен Cloudflare Tunnel: %w", err)
	}
	return validateCloudflareToken(string(token))
}

func validateCloudflareToken(token string) error {
	parts := strings.Split(strings.TrimSpace(token), ".")
	if len(parts) != 3 {
		return fmt.Errorf("некорректный JWT-токен Cloudflare Tunnel")
	}
	for index, part := range parts {
		decoded, err := base64.RawURLEncoding.DecodeString(part)
		if err != nil || len(decoded) == 0 {
			return fmt.Errorf("некорректный JWT-токен Cloudflare Tunnel")
		}
		if index < 2 && !json.Valid(decoded) {
			return fmt.Errorf("некорректный JWT-токен Cloudflare Tunnel")
		}
	}
	return nil
}

func SaveCloudflareToken(projectPath, token string) error {
	if err := validateCloudflareToken(token); err != nil {
		return err
	}

	cfDir := filepath.Join(projectPath, ".containerd-data", "cloudflare")
	if err := os.MkdirAll(cfDir, 0700); err != nil {
		return fmt.Errorf("не удалось создать каталог Cloudflare: %w", err)
	}

	tokenPath := filepath.Join(cfDir, "tunnel-token")
	if err := os.WriteFile(tokenPath, []byte(strings.TrimSpace(token)), 0600); err != nil {
		return fmt.Errorf("не удалось сохранить токен: %w", err)
	}
	if err := os.Chmod(tokenPath, 0600); err != nil {
		return fmt.Errorf("не удалось защитить файл токена: %w", err)
	}
	return nil
}

func CheckCloudflareToken(projectPath string) error {
	return ValidateCloudflareToken(projectPath)
}

func CheckDeploymentPrerequisites(ctx context.Context) error {
	var missing []string

	tools := []string{"nerdctl", "containerd", "buildctl"}
	for _, tool := range tools {
		cmd := fmt.Sprintf("which %s >/dev/null 2>&1 && echo OK || echo MISSING", tool)
		output, err := RunWSLWithCancel(ctx, cmd)
		if err != nil || strings.TrimSpace(output) != "OK" {
			missing = append(missing, tool)
		}
	}

	if len(missing) > 0 {
		msg := "В WSL не найдены необходимые инструменты:\n\n"
		for _, m := range missing {
			msg += fmt.Sprintf("  ❌ %s\n", m)
		}
		msg += "\n📦 Установите через:\n"
		msg += "  " + PkgInstallCommand("nerdctl", "containerd", "build-essential") + "\n"
		return fmt.Errorf("%s", msg)
	}

	return nil
}

func getDeploymentNetworkOrError() (string, error) {
	networkName := strings.TrimSpace(GetDeployNetwork())
	if networkName == "" {
		return "", fmt.Errorf("сеть развертывания не настроена")
	}
	return networkName, nil
}

func ensureDeploymentNetwork(ctx context.Context) error {
	networkName, err := getDeploymentNetworkOrError()
	if err != nil {
		return err
	}
	command := fmt.Sprintf(
		"nerdctl network inspect %s >/dev/null 2>&1 || nerdctl network create --driver bridge %s",
		shellQuote(networkName),
		shellQuote(networkName),
	)
	if _, err := RunWSLWithCancel(ctx, command); err != nil {
		return fmt.Errorf("не удалось подготовить сеть %s: %w", networkName, err)
	}
	return nil
}

func validateProjectComposeNetworkFromText(text string, serviceNames ...string) error {
	networkName, err := getDeploymentNetworkOrError()
	if err != nil {
		return err
	}
	var compose struct {
		Services map[string]struct {
			Networks yaml.Node `yaml:"networks"`
		} `yaml:"services"`
		Networks map[string]struct {
			External *bool  `yaml:"external"`
			Name     string `yaml:"name"`
		} `yaml:"networks"`
	}
	if err := yaml.Unmarshal([]byte(text), &compose); err != nil {
		return fmt.Errorf("не удалось разобрать Compose YAML: %w", err)
	}

	matchingNetworks := make(map[string]bool)
	for key, definition := range compose.Networks {
		actualName := strings.TrimSpace(definition.Name)
		if actualName == "" {
			actualName = key
		}
		if definition.External != nil && *definition.External && actualName == networkName {
			matchingNetworks[key] = true
		}
	}
	if len(matchingNetworks) == 0 {
		return fmt.Errorf("Compose-файл должен объявлять сеть %q как external: true (имя сети может задаваться через name)", networkName)
	}

	if len(serviceNames) == 0 {
		for name := range compose.Services {
			serviceNames = append(serviceNames, name)
		}
	}
	if len(serviceNames) == 0 {
		return fmt.Errorf("Compose-файл не содержит сервисов, подключённых к внешней сети %q", networkName)
	}
	for _, serviceName := range serviceNames {
		service, ok := compose.Services[serviceName]
		if !ok {
			return fmt.Errorf("Compose-сервис %q не найден", serviceName)
		}
		if !serviceUsesComposeNetwork(&service.Networks, matchingNetworks) {
			return fmt.Errorf("Compose-сервис %q не подключён к внешней сети %q", serviceName, networkName)
		}
	}
	return nil
}

func serviceUsesComposeNetwork(node *yaml.Node, networkNames map[string]bool) bool {
	if node == nil {
		return false
	}
	if node.Kind == yaml.DocumentNode {
		if len(node.Content) == 0 {
			return false
		}
		node = node.Content[0]
	}
	switch node.Kind {
	case yaml.SequenceNode:
		for _, item := range node.Content {
			if item.Kind == yaml.ScalarNode && networkNames[item.Value] {
				return true
			}
		}
	case yaml.MappingNode:
		for index := 0; index+1 < len(node.Content); index += 2 {
			key := node.Content[index]
			if key.Kind == yaml.ScalarNode && networkNames[key.Value] {
				return true
			}
		}
	}
	return false
}

func validateProjectComposeNetwork(composePath string, serviceNames ...string) error {
	content, err := os.ReadFile(composePath)
	if err != nil {
		return fmt.Errorf("не удалось прочитать Compose-файл проекта: %w", err)
	}
	return validateProjectComposeNetworkFromText(string(content), serviceNames...)
}

func ensureDeploymentServices(ctx context.Context, projectPath string, backend, frontend bool) (string, error) {
	services := make([]string, 0, 2)
	if backend {
		services = append(services, GetDeployServiceBackend())
	}
	if frontend {
		services = append(services, GetDeployServiceFrontend())
	}

	composePath, err := findDeploymentComposeFile(projectPath)
	if err != nil {
		return "", err
	}
	if err := validateProjectComposeNetwork(composePath, services...); err != nil {
		return "", err
	}
	command := fmt.Sprintf(
		"nerdctl compose --project-directory %s -f %s up -d %s",
		shellQuote(ToWSLPath(projectPath)),
		shellQuote(ToWSLPath(composePath)),
		strings.Join(services, " "),
	)
	output, err := RunWSLWithCancel(ctx, command)
	if err != nil {
		return output, fmt.Errorf("не удалось запустить выбранные сервисы (%s): %w\nВывод nerdctl compose:\n%s", strings.Join(services, ", "), err, strings.TrimSpace(output))
	}
	if err := verifyRunningContainers(ctx, projectPath, composePath, services...); err != nil {
		return output, fmt.Errorf("сервисы запущены не в стабильном состоянии (%s): %w\nВывод nerdctl compose:\n%s", strings.Join(services, ", "), err, strings.TrimSpace(output))
	}
	return output, nil
}

func findProjectComposeFile(projectPath string) string {
	projectPath = strings.TrimSpace(projectPath)
	if projectPath == "" {
		return ""
	}

	filesystemProjectPath, isWSLPath := projectPathForHostFilesystem(projectPath)
	resultPath := func(filePath string) string {
		if isWSLPath {
			return ToWSLPath(filePath)
		}
		return filePath
	}

	checked := make(map[string]struct{})
	for cur := filesystemProjectPath; cur != "" && cur != "."; {
		if _, seen := checked[cur]; seen {
			break
		}
		checked[cur] = struct{}{}

		for _, name := range []string{"compose.yaml", "docker-compose.yml"} {
			candidate := path.Join(cur, name)
			if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
				return resultPath(candidate)
			}
		}

		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}

	scriptsPath := NormalizeScriptsPath(filesystemProjectPath, GetScriptsPath())
	scriptsPath, _ = projectPathForHostFilesystem(scriptsPath)
	for _, candidate := range []string{
		path.Join(scriptsPath, "compose.yaml"),
		path.Join(scriptsPath, "docker-compose.yml"),
	} {
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return resultPath(candidate)
		}
	}
	return ""
}

func projectPathForHostFilesystem(projectPath string) (string, bool) {
	if runtime.GOOS != "windows" {
		return projectPath, false
	}

	normalized := strings.ReplaceAll(projectPath, "\\", "/")
	if len(normalized) < 6 || !strings.EqualFold(normalized[:5], "/mnt/") ||
		!((normalized[5] >= 'a' && normalized[5] <= 'z') || (normalized[5] >= 'A' && normalized[5] <= 'Z')) ||
		(len(normalized) > 6 && normalized[6] != '/') {
		return projectPath, false
	}

	windowsPath := strings.ToUpper(normalized[5:6]) + ":" + normalized[6:]
	return filepath.FromSlash(windowsPath), true
}

func findDeploymentComposeFile(projectPath string) (string, error) {
	if composeFile := findProjectComposeFile(projectPath); composeFile != "" {
		return composeFile, nil
	}
	return "", fmt.Errorf("compose-файл не найден в корне проекта или в %s", GetScriptsPath())
}

func composeProjectName(projectPath string) string {
	fallback := projectNameFromPath(projectPath)
	composeFile := findProjectComposeFile(projectPath)
	if composeFile == "" {
		return fallback
	}
	info, err := os.Stat(composeFile)
	if err != nil {
		return fallback
	}
	if cached, ok := getCachedComposeProjectName(projectPath, composeFile, info); ok {
		return cached
	}
	data, err := os.ReadFile(composeFile)
	if err != nil {
		return fallback
	}
	var compose struct {
		Name string `yaml:"name"`
	}
	projectName := fallback
	if err := yaml.Unmarshal(data, &compose); err == nil {
		if name := strings.TrimSpace(compose.Name); name != "" && !strings.Contains(name, "$") {
			projectName = sanitizeProjectName(name)
		}
	}
	cacheComposeProjectName(projectPath, composeFile, info, projectName)
	return projectName
}

type composeProjectNameCacheEntry struct {
	composeFile string
	modTime     time.Time
	size        int64
	name        string
}

var composeProjectNames = struct {
	sync.RWMutex
	entries map[string]composeProjectNameCacheEntry
}{entries: make(map[string]composeProjectNameCacheEntry)}

func getCachedComposeProjectName(projectPath, composeFile string, info os.FileInfo) (string, bool) {
	composeProjectNames.RLock()
	entry, ok := composeProjectNames.entries[projectPath]
	composeProjectNames.RUnlock()
	if !ok || entry.composeFile != composeFile ||
		!entry.modTime.Equal(info.ModTime()) || entry.size != info.Size() {
		return "", false
	}
	return entry.name, true
}

func cacheComposeProjectName(projectPath, composeFile string, info os.FileInfo, name string) {
	composeProjectNames.Lock()
	if len(composeProjectNames.entries) >= 64 {
		clear(composeProjectNames.entries)
	}
	composeProjectNames.entries[projectPath] = composeProjectNameCacheEntry{
		composeFile: composeFile,
		modTime:     info.ModTime(),
		size:        info.Size(),
		name:        name,
	}
	composeProjectNames.Unlock()
}

func renderTraefikCompose(acmeEmail string) (string, error) {
	composeTemplate, err := template.New("traefik-compose").Parse(traefikCompose)
	if err != nil {
		return "", err
	}
	network, err := getDeploymentNetworkOrError()
	if err != nil {
		return "", err
	}

	var rendered bytes.Buffer
	if err := composeTemplate.Execute(&rendered, struct {
		ACMEEmail   string
		Network     string
		ProjectName string
	}{
		ACMEEmail:   acmeEmail,
		Network:     network,
		ProjectName: composeProjectName(GetProjectPath()),
	}); err != nil {
		return "", err
	}
	return rendered.String(), nil
}

func buildTraefikDynamicConfig(domain, backendPrefix string, backend, frontend, https bool) (string, error) {
	serviceBackend := GetDeployServiceBackend()
	serviceFrontend := GetDeployServiceFrontend()

	entryPoint := "web"
	type tlsConfig struct {
		CertResolver string `yaml:"certResolver"`
	}
	var tls *tlsConfig
	if https {
		entryPoint = "websecure"
		tls = &tlsConfig{CertResolver: "letsencrypt"}
	}

	type routerConfig struct {
		Rule        string     `yaml:"rule"`
		Service     string     `yaml:"service"`
		EntryPoints []string   `yaml:"entryPoints"`
		Priority    int        `yaml:"priority,omitempty"`
		TLS         *tlsConfig `yaml:"tls,omitempty"`
	}
	type serverConfig struct {
		URL string `yaml:"url"`
	}
	type loadBalancerConfig struct {
		Servers []serverConfig `yaml:"servers"`
	}
	type serviceConfig struct {
		LoadBalancer loadBalancerConfig `yaml:"loadBalancer"`
	}
	dynamicConfig := struct {
		HTTP struct {
			Routers  map[string]routerConfig  `yaml:"routers"`
			Services map[string]serviceConfig `yaml:"services"`
		} `yaml:"http"`
	}{}
	dynamicConfig.HTTP.Routers = make(map[string]routerConfig)
	dynamicConfig.HTTP.Services = make(map[string]serviceConfig)

	if backend {
		router := routerConfig{
			Rule:        fmt.Sprintf("Host(`%s`) && PathPrefix(`%s`)", domain, backendPrefix),
			Service:     serviceBackend,
			EntryPoints: []string{entryPoint},
			Priority:    100,
		}
		if tls != nil {
			router.TLS = tls
		}
		dynamicConfig.HTTP.Routers["backend"] = router
		dynamicConfig.HTTP.Services[serviceBackend] = serviceConfig{
			LoadBalancer: loadBalancerConfig{
				Servers: []serverConfig{{URL: fmt.Sprintf("http://%s:%d", serviceBackend, GetDeployServiceBackendPort())}},
			},
		}
	}
	if frontend {
		router := routerConfig{
			Rule:        fmt.Sprintf("Host(`%s`)", domain),
			Service:     serviceFrontend,
			EntryPoints: []string{entryPoint},
		}
		if tls != nil {
			router.TLS = tls
		}
		dynamicConfig.HTTP.Routers["frontend"] = router
		dynamicConfig.HTTP.Services[serviceFrontend] = serviceConfig{
			LoadBalancer: loadBalancerConfig{
				Servers: []serverConfig{{URL: fmt.Sprintf("http://%s:%d", serviceFrontend, GetDeployServiceFrontendPort())}},
			},
		}
	}

	config, err := yaml.Marshal(dynamicConfig)
	if err != nil {
		return "", fmt.Errorf("не удалось сериализовать конфигурацию Traefik: %w", err)
	}
	return string(config), nil
}

const traefikCompose = `services:
  traefik:
    image: traefik:v3.0
    container_name: {{ .ProjectName }}-traefik
    user: "0:0"
    restart: unless-stopped
    command:
      - --providers.file.filename=/etc/traefik/dynamic.yml
      - --providers.file.watch=true
      - --entrypoints.web.address=:80
      - --entrypoints.websecure.address=:443
      - --api.dashboard=false
      - --log.level=INFO
      - --accesslog=true
      - --certificatesresolvers.letsencrypt.acme.email={{ .ACMEEmail }}
      - --certificatesresolvers.letsencrypt.acme.storage=/var/lib/traefik/acme/acme.json
      - --certificatesresolvers.letsencrypt.acme.httpchallenge.entrypoint=web
    ports:
      - "80:80"
      - "443:443"
    volumes:
      - ./traefik/dynamic.yml:/etc/traefik/dynamic.yml:ro
      - acme-storage:/var/lib/traefik/acme
    networks:
      - {{ .Network }}
networks:
  {{ .Network }}:
    external: true
    name: {{ .Network }}
volumes:
  acme-storage:
    name: {{ .ProjectName }}-traefik-acme
`

func renderCloudflareCompose() (string, error) {
	composeTemplate, err := template.New("cloudflare-compose").Parse(cloudflareComposeTemplate)
	if err != nil {
		return "", err
	}
	network, err := getDeploymentNetworkOrError()
	if err != nil {
		return "", err
	}

	var rendered bytes.Buffer
	if err := composeTemplate.Execute(&rendered, struct {
		Network     string
		ProjectName string
	}{
		Network:     network,
		ProjectName: composeProjectName(GetProjectPath()),
	}); err != nil {
		return "", err
	}
	return rendered.String(), nil
}

func DomainProxyLogs(ctx context.Context) (string, error) {
	proxy := GetDeploymentProxy()
	switch proxy {
	case "cloudflare":
		return RunWSLWithCancel(ctx, "nerdctl logs --tail 200 "+shellQuote(deploymentProxyContainerName("cloudflared")))
	default:
		return RunWSLWithCancel(ctx, "nerdctl logs --tail 200 "+shellQuote(deploymentProxyContainerName("traefik")))
	}
}

func deploymentProxyContainerName(proxy string) string {
	return composeProjectName(GetProjectPath()) + "-" + proxy
}

func RollbackDomain(ctx context.Context) (string, error) {
	projectPath := GetProjectPath()
	if projectPath == "" {
		return "", fmt.Errorf("путь к проекту не настроен")
	}

	proxy := GetDeploymentProxy()
	switch proxy {
	case "cloudflare":
		composePath := filepath.Join(projectPath, ".containerd-data", "cloudflare-compose.yaml")
		return RunWSLWithCancel(ctx, fmt.Sprintf(
			"nerdctl compose --project-directory %s -f %s down",
			shellQuote(ToWSLPath(proxyComposeProjectDir(projectPath))),
			shellQuote(ToWSLPath(composePath)),
		))
	default:
		composePath := filepath.Join(projectPath, ".containerd-data", "traefik-compose.yaml")
		return RunWSLWithCancel(ctx, fmt.Sprintf(
			"nerdctl compose --project-directory %s -f %s down",
			shellQuote(ToWSLPath(proxyComposeProjectDir(projectPath))),
			shellQuote(ToWSLPath(composePath)),
		))
	}
}

const cloudflareComposeTemplate = `services:
  cloudflared:
    image: cloudflare/cloudflared:latest
    container_name: {{ .ProjectName }}-cloudflared
    restart: unless-stopped
    command:
      - tunnel
      - --no-autoupdate
      - run
      - --token-file
      - /etc/cloudflared/tunnel-token
    volumes:
      - ./cloudflare/tunnel-token:/etc/cloudflared/tunnel-token:ro
    networks:
      - {{ .Network }}
networks:
  {{ .Network }}:
    external: true
    name: {{ .Network }}
`

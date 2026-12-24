package wsl

import (
	"containerd-ui/i18n"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/text/encoding/charmap"
	"gopkg.in/yaml.v3"
)

func TestCacheManagerInvalidateDoesNotRecurse(t *testing.T) {
	events := []CacheEventType{
		CacheEventContainers,
		CacheEventImages,
		CacheEventVolumes,
		CacheEventStats,
	}
	for _, eventType := range events {
		GlobalCacheManager.Invalidate(eventType, "test")
	}
}

func TestCacheManagerRecentEventsHandlesNegativeLimit(t *testing.T) {
	manager := &CacheManager{maxEvents: 10}
	manager.Publish(CacheEvent{Type: CacheEventAll, Reason: "test"})

	if got := manager.GetRecentEvents(-1); len(got) != 0 {
		t.Fatalf("GetRecentEvents(-1) returned %d events, want 0", len(got))
	}

	if got := manager.GetSummary()["recentEvents"].([]CacheEvent); len(got) != 1 {
		t.Fatalf("GetSummary() returned %d recent events, want 1", len(got))
	}
}

func TestRetryContainerdSocketStartupRetriesOnlyMissingSocket(t *testing.T) {
	transientErr := errors.New(`exit status 1: level=fatal msg="stat /run/containerd/containerd.sock: no such file or directory"`)
	attempts := 0
	output, err := retryContainerdSocketStartup(context.Background(), func() (string, error) {
		attempts++
		if attempts < 3 {
			return "", transientErr
		}
		return "ready", nil
	})
	if err != nil || output != "ready" || attempts != 3 {
		t.Fatalf("retryContainerdSocketStartup() = (%q, %v) after %d attempts, want (ready, nil) after 3 attempts", output, err, attempts)
	}

	permanentErr := errors.New("nerdctl: invalid argument")
	attempts = 0
	_, err = retryContainerdSocketStartup(context.Background(), func() (string, error) {
		attempts++
		return "", permanentErr
	})
	if !errors.Is(err, permanentErr) || attempts != 1 {
		t.Fatalf("retryContainerdSocketStartup() retried a permanent error %d times, want once", attempts)
	}
}

func TestRetryContainerdSocketStartupStopsOnContextCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	attempts := 0
	_, err := retryContainerdSocketStartup(ctx, func() (string, error) {
		attempts++
		cancel()
		return "", errors.New("stat /run/containerd/containerd.sock: no such file or directory")
	})
	if !errors.Is(err, context.Canceled) || attempts != 1 {
		t.Fatalf("retryContainerdSocketStartup() = (%v) after %d attempts, want context cancellation after one attempt", err, attempts)
	}
}

func TestCDListContainersUsesFullCacheForBothViews(t *testing.T) {
	previous, wasCached := containersCache.Get()
	containersCache.Set([]Container{
		{ID: "running", Status: "running"},
		{ID: "stopped", Status: "exited"},
	})
	t.Cleanup(func() {
		if wasCached {
			containersCache.Set(previous)
		} else {
			containersCache.Invalidate()
		}
	})

	running, err := CDListContainers(false)
	if err != nil || len(running) != 1 || running[0].ID != "running" {
		t.Fatalf("CDListContainers(false) = (%v, %v), want only the running container", running, err)
	}

	all, err := CDListContainers(true)
	if err != nil || len(all) != 2 {
		t.Fatalf("CDListContainers(true) returned %d containers, %v; want running and stopped", len(all), err)
	}
}

func TestContainerdHealthProbeResetsAfterConsecutiveFailures(t *testing.T) {
	previous := cdHealthFailures.Swap(0)
	t.Cleanup(func() {
		cdHealthFailures.Store(previous)
	})

	for attempt := 1; attempt < containerdHealthFailureLimit; attempt++ {
		if shouldResetCDClientAfterPing(errors.New("containerd unavailable")) {
			t.Fatalf("health probe reset on failure %d, want %d failures", attempt, containerdHealthFailureLimit)
		}
	}
	if !shouldResetCDClientAfterPing(errors.New("containerd unavailable")) {
		t.Fatalf("health probe did not reset after %d failures", containerdHealthFailureLimit)
	}
	if shouldResetCDClientAfterPing(errors.New("containerd unavailable")) {
		t.Fatal("health failure counter was not reset after reaching the threshold")
	}
	if shouldResetCDClientAfterPing(nil) {
		t.Fatal("successful health probe requested a client reset")
	}
	if shouldResetCDClientAfterPing(errors.New("containerd unavailable")) {
		t.Fatal("successful health probe did not clear the failure counter")
	}
}

func TestParseContainerStatsOutput(t *testing.T) {
	output := `{"ID":"123456789abcdef","Name":"containerd-api","CPUPerc":"1.2%","MemUsage":"2MiB / 4MiB","NetIO":"0B / 0B","PIDs":"0"}`
	stats := parseContainerStatsOutput(output)
	if len(stats) != 1 {
		t.Fatalf("parseContainerStatsOutput() returned %d rows, want 1", len(stats))
	}
	got := stats[0]
	if got.ID != "123456789abc" || got.Name != "api" || got.CPU != "1.2%" || got.PIDs != "—" {
		t.Fatalf("parseContainerStatsOutput() = %+v", got)
	}
}

func TestParseSystemResources(t *testing.T) {
	output := "Mem: 8G 2G 6G 0B 0B 0B\n---CPU---\n4\ncpu 100 0 50 800 0 0 0 0 0 0\n0.10 0.15 0.20 1/100 123\n---DISK---\n/dev/sda 100G 20G 80G 20% /"
	resources, err := parseSystemResources(output)
	if err != nil {
		t.Fatalf("parseSystemResources() error = %v", err)
	}
	if resources.RAMTotal != "8G" || resources.RAMUsed != "2G" || resources.CPUCores != "4" || resources.DiskFree != "80G" {
		t.Fatalf("parseSystemResources() = %+v", resources)
	}
	if !resources.cpuCountersValid || resources.CPUPercentValid {
		t.Fatalf("parseSystemResources() CPU sampling state = (%t, %t), want valid counters and no initial percentage", resources.cpuCountersValid, resources.CPUPercentValid)
	}
}

func TestParseCPUCountersAndCalculateUsage(t *testing.T) {
	previous, ok := parseCPUCounters("cpu 100 0 50 800 0 0 0 0 10 2")
	if !ok {
		t.Fatal("parseCPUCounters() rejected valid /proc/stat data")
	}
	current, ok := parseCPUCounters("cpu 110 0 55 830 5 0 0 0 12 3")
	if !ok {
		t.Fatal("parseCPUCounters() rejected valid /proc/stat data")
	}

	got, ok := cpuUsagePercent(previous, current)
	if !ok {
		t.Fatal("cpuUsagePercent() rejected increasing counters")
	}
	if got != 30 {
		t.Fatalf("cpuUsagePercent() = %v, want 30", got)
	}

	if _, ok := cpuUsagePercent(current, current); ok {
		t.Fatal("cpuUsagePercent() accepted counters without a time delta")
	}
	if _, ok := parseCPUCounters("cpu invalid 0 0 0"); ok {
		t.Fatal("parseCPUCounters() accepted invalid counter data")
	}
}

func TestSplitContainerLogTimestamp(t *testing.T) {
	timestamp := "2026-10-01T18:24:17.123456789Z"
	gotTimestamp, message, ok := splitContainerLogTimestamp(timestamp + " application started")
	if !ok || gotTimestamp != timestamp || message != "application started" {
		t.Fatalf("splitContainerLogTimestamp() = (%q, %q, %t)", gotTimestamp, message, ok)
	}
	if _, message, ok := splitContainerLogTimestamp("plain log line"); ok || message != "plain log line" {
		t.Fatalf("plain log line should be preserved without a timestamp, got (%q, %t)", message, ok)
	}
	if timestamp, message, ok := stripContainerLogTimestamp("invalid-time application started"); !ok || timestamp != "invalid-time" || message != "application started" {
		t.Fatalf("stripContainerLogTimestamp() = (%q, %q, %t)", timestamp, message, ok)
	}
}

func TestParseContainerLogEntries(t *testing.T) {
	output := "2026-10-01T18:24:17.123456789Z first event\n2026-10-01T18:24:18.123456789Z second event"
	entries := parseContainerLogEntries(output)
	if len(entries) != 2 {
		t.Fatalf("parseContainerLogEntries() returned %d entries, want 2", len(entries))
	}
	if entries[0].Timestamp != "2026-10-01T18:24:17.123456789Z" || entries[0].Message != "first event" {
		t.Fatalf("first entry = %+v", entries[0])
	}
	if entries[1].Timestamp != "2026-10-01T18:24:18.123456789Z" || entries[1].Message != "second event" {
		t.Fatalf("second entry = %+v", entries[1])
	}
}

func TestCacheManagerConcurrentSubscribeAndPublish(t *testing.T) {
	manager := &CacheManager{maxEvents: 100}
	var callbackCount atomic.Int64
	manager.Subscribe(func(CacheEvent) {
		callbackCount.Add(1)
	})

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for range 100 {
			manager.Subscribe(func(CacheEvent) {
				callbackCount.Add(1)
			})
		}
	}()
	go func() {
		defer wg.Done()
		for range 100 {
			manager.Publish(CacheEvent{Type: CacheEventAll})
		}
	}()
	wg.Wait()

	if got := callbackCount.Load(); got < 100 {
		t.Fatalf("callbacks invoked = %d, want at least one per publish", got)
	}
}

func TestCacheManagerSubscribeReturnsUnsubscribe(t *testing.T) {
	manager := &CacheManager{maxEvents: 10}
	var calls atomic.Int64
	unsubscribe := manager.Subscribe(func(CacheEvent) {
		calls.Add(1)
	})

	manager.Publish(CacheEvent{Type: CacheEventAll})
	unsubscribe()
	unsubscribe()
	manager.Publish(CacheEvent{Type: CacheEventAll})

	if got := calls.Load(); got != 1 {
		t.Fatalf("subscriber called %d times, want 1", got)
	}
}

func TestContainerStatusStoreEvictsOldestByTimestamp(t *testing.T) {
	store := newContainerStatusCache(time.Hour)
	store.maxLen = 3
	store.set("oldest", "old")
	store.set("middle", "middle")
	store.set("newest", "new")

	store.mu.Lock()
	now := time.Now()
	for id, age := range map[string]time.Duration{
		"oldest": 3 * time.Minute,
		"middle": 2 * time.Minute,
		"newest": time.Minute,
	} {
		entry := store.data[id]
		entry.timestamp = now.Add(-age)
		store.data[id] = entry
	}
	store.mu.Unlock()

	store.set("middle", "updated")
	store.set("latest", "latest")

	if _, ok := store.get("oldest"); ok {
		t.Fatal("oldest status entry was not evicted")
	}
	if got, ok := store.get("middle"); !ok || got != "updated" {
		t.Fatalf("updated entry = (%q, %t), want (updated, true)", got, ok)
	}
	if _, ok := store.get("newest"); !ok {
		t.Fatal("newest existing entry was evicted")
	}
	if _, ok := store.get("latest"); !ok {
		t.Fatal("new entry was not stored")
	}
}

func TestGetConfigReturnsIndependentSnapshot(t *testing.T) {
	configCache.Lock()
	previous := configCache.config
	configCache.config = &AppConfig{
		DeployNetwork: "original-network",
		Projects:      []ProjectInfo{{Path: `C:\projects\app`, Name: "original"}},
	}
	configCache.Unlock()
	defer func() {
		configCache.Lock()
		configCache.config = previous
		configCache.Unlock()
	}()

	snapshot := GetConfig()
	snapshot.DeployNetwork = "mutated-network"
	snapshot.Projects[0].Name = "mutated"

	got := GetConfig()
	if got.DeployNetwork != "original-network" || got.Projects[0].Name != "original" {
		t.Fatalf("GetConfig() snapshot mutation leaked into cache: %+v", got)
	}
}

func TestDefaultConfigDoesNotAssumeAProjectLayout(t *testing.T) {
	config := DefaultConfig()
	if config.ScriptsPath != "" || config.DBVolumeName != "" || config.DeployNetwork != "" {
		t.Fatalf("DefaultConfig() should derive project resources instead of pinning project names: scripts=%q db-volume=%q network=%q",
			config.ScriptsPath, config.DBVolumeName, config.DeployNetwork)
	}
}

func TestDefaultDeployNetworkRequiresProjectPath(t *testing.T) {
	if got := defaultDeployNetworkForProject(""); got != "" {
		t.Fatalf("defaultDeployNetworkForProject(empty) = %q, want empty network", got)
	}
	if got := defaultDeployNetworkForProject("  "); got != "" {
		t.Fatalf("defaultDeployNetworkForProject(whitespace) = %q, want empty network", got)
	}
	if got := defaultDeployNetworkForProject("C:\\projects\\demo-app"); got != "demo-app_default" {
		t.Fatalf("defaultDeployNetworkForProject(project) = %q, want demo-app_default", got)
	}
}

func TestApplyConfigToCachesAppliesZeroLimits(t *testing.T) {
	previousTTL := wslCacheTTL.Load()
	wslCache.Lock()
	previousMaxSize := wslCache.maxSize
	previousCleanupAt := wslCache.cleanupAt
	previousEntries := wslCache.m
	previousOrder := wslCache.order
	previousTotalSize := wslCache.totalSize
	wslCache.m = make(map[string]wslCacheEntry)
	wslCache.order.Init()
	wslCache.totalSize = 0
	wslCache.Unlock()
	t.Cleanup(func() {
		wslCache.Lock()
		wslCache.maxSize = previousMaxSize
		wslCache.cleanupAt = previousCleanupAt
		wslCache.m = previousEntries
		wslCache.order = previousOrder
		wslCache.totalSize = previousTotalSize
		wslCache.Unlock()
		wslCacheTTL.Store(previousTTL)
	})

	config := DefaultConfig()
	config.MaxWSLCacheSize = 1024
	config.WSLCacheCleanupAt = 0
	ApplyConfigToCaches(config)
	storeWSLResult("Alpine", "probe-1", "one")
	storeWSLResult("Alpine", "probe-2", "two")
	wslCache.RLock()
	countWithoutLimit := len(wslCache.m)
	wslCache.RUnlock()
	if countWithoutLimit != 2 {
		t.Fatalf("entries with cleanup limit 0 = %d, want 2", countWithoutLimit)
	}

	config.MaxWSLCacheSize = 0
	ApplyConfigToCaches(config)
	storeWSLResult("Alpine", "probe-3", "three")
	wslCache.RLock()
	maxSize := wslCache.maxSize
	entryCount := len(wslCache.m)
	wslCache.RUnlock()
	if maxSize != 0 || entryCount != 0 {
		t.Fatalf("cache with max size 0 = (size %d, entries %d), want disabled and empty", maxSize, entryCount)
	}
}

func TestWSLCacheEvictsOldestEntryInInsertionOrder(t *testing.T) {
	wslCache.Lock()
	previousMaxSize := wslCache.maxSize
	previousCleanupAt := wslCache.cleanupAt
	previousEntries := wslCache.m
	previousOrder := wslCache.order
	previousTotalSize := wslCache.totalSize
	wslCache.maxSize = 1024
	wslCache.cleanupAt = 2
	wslCache.m = make(map[string]wslCacheEntry)
	wslCache.order.Init()
	wslCache.totalSize = 0
	wslCache.Unlock()
	t.Cleanup(func() {
		wslCache.Lock()
		wslCache.maxSize = previousMaxSize
		wslCache.cleanupAt = previousCleanupAt
		wslCache.m = previousEntries
		wslCache.order = previousOrder
		wslCache.totalSize = previousTotalSize
		wslCache.Unlock()
	})

	storeWSLResult("Alpine", "first", "1")
	storeWSLResult("Alpine", "second", "2")
	storeWSLResult("Alpine", "third", "3")

	wslCache.RLock()
	_, firstExists := wslCache.m["Alpine\x00first"]
	_, secondExists := wslCache.m["Alpine\x00second"]
	_, thirdExists := wslCache.m["Alpine\x00third"]
	wslCache.RUnlock()
	if firstExists || !secondExists || !thirdExists {
		t.Fatalf("unexpected WSL cache entries after FIFO eviction: first=%t second=%t third=%t", firstExists, secondExists, thirdExists)
	}
}

func TestBoundedStringCacheExpiresFromQueueHeadAndEvictsOldest(t *testing.T) {
	cache := newBoundedStringCache(time.Hour, 2)
	cache.Set("expired", "old")
	cache.mu.Lock()
	expired := cache.data["expired"]
	expired.timestamp = time.Now().Add(-2 * cache.defaultTTL)
	cache.data["expired"] = expired
	cache.mu.Unlock()

	cache.Set("first", "1")
	cache.Set("second", "2")
	cache.Set("third", "3")

	cache.mu.RLock()
	_, expiredExists := cache.data["expired"]
	_, firstExists := cache.data["first"]
	_, secondExists := cache.data["second"]
	_, thirdExists := cache.data["third"]
	orderLength := cache.order.Len()
	cache.mu.RUnlock()
	if expiredExists || firstExists || !secondExists || !thirdExists || orderLength != 2 {
		t.Fatalf("unexpected bounded string cache state: expired=%t first=%t second=%t third=%t order=%d", expiredExists, firstExists, secondExists, thirdExists, orderLength)
	}
}

func TestParseDetectedEnvironmentOpenRC(t *testing.T) {
	got := parseDetectedEnvironment("SHELL:sh\nINIT:openrc\nPKG:apk\nPRIV:doas\n", Environment{})
	if got.Shell != ShellSh || got.InitSystem != InitOpenRC || got.PkgManager != PkgApk || got.PrivilegeCmd != PrivDoas {
		t.Fatalf("parseDetectedEnvironment() = %+v", got)
	}
}

func TestGetDefaultWslDistroName(t *testing.T) {
	if got := GetDefaultWslDistroName(); got != "Alpine-ContainerdUI" {
		t.Fatalf("GetDefaultWslDistroName() = %q, want Alpine-ContainerdUI", got)
	}
	if got := GetBundledWslDistroName(); got != "Alpine-ContainerdUI" {
		t.Fatalf("GetBundledWslDistroName() = %q, want Alpine-ContainerdUI", got)
	}
	if !IsSupportedWslDistro("Alpine-ContainerdUI") || !IsSupportedWslDistro("alpine-containerdui") {
		t.Fatal("the bundled distro should be accepted case-insensitively")
	}
	if IsSupportedWslDistro("Alpine") || IsSupportedWslDistro("Ubuntu") {
		t.Fatal("only Alpine-ContainerdUI should be an accepted runtime distro")
	}
}

func TestDetectWslDistroFromList(t *testing.T) {
	for _, tc := range []struct {
		name    string
		distros []string
		want    string
	}{
		{name: "select bundled distro", distros: []string{"Ubuntu", "Alpine-ContainerdUI"}, want: "Alpine-ContainerdUI"},
		{name: "ignore legacy Alpine", distros: []string{"Alpine"}, want: ""},
		{name: "prefer bundled distro when legacy Alpine exists", distros: []string{"Alpine", "Alpine-ContainerdUI"}, want: "Alpine-ContainerdUI"},
		{name: "do not fall back to unsupported distros", distros: []string{"Ubuntu", "Fedora"}, want: ""},
		{name: "ignore unsupported distros", distros: []string{"docker-desktop", "rancher-desktop-data", "Ubuntu"}, want: ""},
		{name: "ignore infrastructure only", distros: []string{"docker-desktop", "rancher-desktop"}, want: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := detectWslDistroFromList(tc.distros); got != tc.want {
				t.Fatalf("detectWslDistroFromList(%v) = %q, want %q", tc.distros, got, tc.want)
			}
		})
	}
}

func TestBuildRuntimeInstallCommandForAlpineOpenRC(t *testing.T) {
	tests := []struct {
		name string
		env  Environment
		want []string
	}{{
		name: "alpine openrc",
		env:  Environment{PkgManager: PkgApk, InitSystem: InitOpenRC, PrivilegeCmd: PrivDoas},
		want: []string{"doas -n sh -c", "apk update", "containerd-openrc", "cni-plugins", "rc-update add containerd default", "rc-service containerd start"},
	}}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			command, err := BuildRuntimeInstallCommand(test.env)
			if err != nil {
				t.Fatalf("BuildRuntimeInstallCommand() error = %v", err)
			}
			for _, want := range test.want {
				if !strings.Contains(command, want) {
					t.Errorf("command %q does not contain %q", command, want)
				}
			}
		})
	}
}

func TestAlpineInstallCommandAddsCompatibilityPackagesAndDoasRules(t *testing.T) {
	command, err := BuildRuntimeInstallCommand(Environment{PkgManager: PkgApk, InitSystem: InitOpenRC})
	if err != nil {
		t.Fatalf("BuildRuntimeInstallCommand() error = %v", err)
	}
	for _, want := range []string{
		"bash", "ca-certificates", "findutils", "logrotate", "procps-ng", "socat", "tzdata", "doas",
		"/etc/doas.conf", "permit nopass :wheel", "permit nopass root",
		"curl -fsSL", "sha256sum -c -", "nerdctl-", "buildkit-",
		"containerd-ui-grpc-proxy", "[boot]", "touch /run/openrc/softlevel",
		"rc-service containerd start", "rc-service containerd-ui-grpc-proxy start",
		MinimumAlpineNerdctlVersion, MinimumAlpineBuildkitVersion,
	} {
		if !strings.Contains(command, want) {
			t.Errorf("Alpine install command does not contain %q", want)
		}
	}
}

func TestAlpineWSLBootCommandPreservesExistingConfig(t *testing.T) {
	command := AlpineWSLBootCommand()
	for _, want := range []string{
		"/etc/wsl.conf",
		"in_boot",
		"-v proxy_command=\"$proxy_command\"",
		"existing \"; \" proxy_command",
		"mkdir -p /run/openrc; touch /run/openrc/softlevel; rc-service containerd start; rc-service containerd-ui-grpc-proxy start",
	} {
		if !strings.Contains(command, want) {
			t.Errorf("AlpineWSLBootCommand() does not contain %q", want)
		}
	}
}

func TestAlpineContainerdUIProxyUsesSocketRelay(t *testing.T) {
	command := AlpineContainerdUIProxySetupCommand()
	for _, want := range []string{
		"/etc/init.d/containerd-ui-grpc-proxy",
		"command=\"/usr/bin/socat\"",
		"TCP-LISTEN:50051,bind=0.0.0.0,reuseaddr,fork",
		"UNIX-CONNECT:/run/containerd/containerd.sock",
		"need containerd",
	} {
		if !strings.Contains(command, want) {
			t.Errorf("AlpineContainerdUIProxySetupCommand() does not contain %q", want)
		}
	}
}

func TestAlpineContainerdConfigExposesApplicationGRPCPort(t *testing.T) {
	command := AlpineContainerdConfigCommand()
	for _, want := range []string{
		"containerd config default",
		"io.containerd.server.v1.grpc-tcp",
		"/run/containerd/containerd.sock",
	} {
		if !strings.Contains(command, want) {
			t.Errorf("Alpine containerd config should contain %q; got:\n%s", want, command)
		}
	}
	if !strings.Contains(command, "awk") || !strings.Contains(command, "tmp=\"$(mktemp)\"") {
		t.Fatalf("Alpine containerd config should update existing configuration without overwriting other settings; got:\n%s", command)
	}
}

func TestAlpineToolchainVersionsSupported(t *testing.T) {
	if !AlpineToolchainVersionsSupported("nerdctl version v2.4.0", "buildctl github.com/moby/buildkit v0.33.0") {
		t.Fatal("minimum supported Alpine versions should pass")
	}
	if AlpineToolchainVersionsSupported("nerdctl version 2.3.9", "buildctl github.com/moby/buildkit v0.33.0") {
		t.Fatal("old nerdctl version should fail the minimum check")
	}
	if AlpineToolchainVersionsSupported("nerdctl version 2.4.0", "buildctl github.com/moby/buildkit v0.32.9") {
		t.Fatal("old BuildKit version should fail the minimum check")
	}
}

func TestCNIPluginPackageForAlpine(t *testing.T) {
	if got := CNIPluginPackageForManager(PkgApk); got != "cni-plugins" {
		t.Errorf("CNIPluginPackageForManager(%q) = %q, want cni-plugins", PkgApk, got)
	}
	if got := CNIPluginPackageForManager("unknown"); got != "" {
		t.Errorf("CNIPluginPackageForManager(unknown) = %q, want empty", got)
	}
}

func TestCNIPluginInstallCommandByManager(t *testing.T) {
	alpineCommand, err := CNIPluginInstallCommand(Environment{PkgManager: PkgApk}, "doas -n ")
	if err != nil || alpineCommand != "doas -n apk add --no-cache cni-plugins" {
		t.Fatalf("Alpine CNI install command = %q, error = %v", alpineCommand, err)
	}
}

func TestServiceActiveCommandForOpenRC(t *testing.T) {
	got := serviceActiveCommand("containerd", InitOpenRC)
	want := "rc-service containerd status >/dev/null 2>&1"
	if got != want {
		t.Fatalf("serviceActiveCommand() = %q, want %q", got, want)
	}
}

func TestContainerdLogsCleanupReportsOpenRCFallback(t *testing.T) {
	script := containerdLogsCleanupCommand()
	for _, want := range []string{"command -v logrotate", "logrotate applied", "logrotate unavailable"} {
		if !strings.Contains(script, want) {
			t.Errorf("containerdLogsCleanupCommand() does not contain %q", want)
		}
	}
	if strings.Contains(script, "journalctl") || strings.Contains(script, "/etc/systemd") {
		t.Fatal("Alpine log cleanup should not depend on systemd or journald")
	}
}

func TestCheckPortsCommandHasFallback(t *testing.T) {
	command := checkPortsCommand()
	for _, want := range []string{"command -v ss", "ss -tlnp", "command -v netstat", "netstat -tln", "PORT_CHECK_UNAVAILABLE"} {
		if !strings.Contains(command, want) {
			t.Errorf("checkPortsCommand() does not contain %q", want)
		}
	}
}

func TestDetectProjectPathContextStopsWhenCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if path := DetectProjectPathContext(ctx); path != "" {
		t.Fatalf("DetectProjectPathContext() = %q after cancellation, want empty path", path)
	}
}

func TestValidateDomainRejectsShellMetacharacters(t *testing.T) {
	bad := []string{
		"example.com;id",
		"example.com$(whoami)",
		"example.com|cat /etc/passwd",
		"example.com`uname -a`",
	}
	for _, d := range bad {
		if err := ValidateDomain(d); err == nil {
			t.Fatalf("ValidateDomain(%q) should reject dangerous input", d)
		}
	}

	if err := ValidateDomain("example.com"); err != nil {
		t.Fatalf("ValidateDomain(example.com) should pass: %v", err)
	}
}

func TestValidateRoutePrefixRejectsShellMetacharacters(t *testing.T) {
	bad := []string{
		"/api;rm -rf /",
		"/api$(whoami)",
		"/api|nc 127.0.0.1 4444",
		"/api`id`",
		"/api&&echo pwned",
		`/api"quoted`,
	}
	for _, p := range bad {
		if err := validateRoutePrefix(p); err == nil {
			t.Fatalf("validateRoutePrefix(%q) should reject dangerous input", p)
		}
	}

	if err := validateRoutePrefix("/api/v1"); err != nil {
		t.Fatalf("validateRoutePrefix(/api/v1) should pass: %v", err)
	}
}

func TestValidateACMEEmail(t *testing.T) {
	if err := ValidateACMEEmail("admin@example.com"); err != nil {
		t.Fatalf("ValidateACMEEmail(admin@example.com) should pass: %v", err)
	}
	if err := ValidateACMEEmail("not-an-email"); err == nil {
		t.Fatal("ValidateACMEEmail(not-an-email) should reject invalid email")
	}
	if err := ValidateACMEEmail("  admin@example.com  "); err != nil {
		t.Fatalf("ValidateACMEEmail should trim whitespace: %v", err)
	}
}

func TestTraefikDynamicConfigPreservesBackendPrefixAndValidYAML(t *testing.T) {
	setTestConfig(t, &AppConfig{
		DeployServiceBackend:      "backend",
		DeployServiceFrontend:     "frontend",
		DeployServiceBackendPort:  8000,
		DeployServiceFrontendPort: 80,
	})

	config, err := buildTraefikDynamicConfig("souldialogue.ru", "/api", true, true, true)
	if err != nil {
		t.Fatalf("buildTraefikDynamicConfig() unexpected error: %v", err)
	}
	var parsed struct {
		HTTP struct {
			Routers map[string]struct {
				Rule        string   `yaml:"rule"`
				Service     string   `yaml:"service"`
				EntryPoints []string `yaml:"entryPoints"`
				TLS         struct {
					CertResolver string `yaml:"certResolver"`
				} `yaml:"tls"`
			} `yaml:"routers"`
			Services map[string]struct {
				LoadBalancer struct {
					Servers []struct {
						URL string `yaml:"url"`
					} `yaml:"servers"`
				} `yaml:"loadBalancer"`
			} `yaml:"services"`
		} `yaml:"http"`
	}
	if err := yaml.Unmarshal([]byte(config), &parsed); err != nil {
		t.Fatalf("Traefik config is invalid YAML: %v\n%s", err, config)
	}
	backendRouter := parsed.HTTP.Routers["backend"]
	if backendRouter.Rule != "Host(`souldialogue.ru`) && PathPrefix(`/api`)" ||
		backendRouter.Service != "backend" ||
		!reflect.DeepEqual(backendRouter.EntryPoints, []string{"websecure"}) ||
		backendRouter.TLS.CertResolver != "letsencrypt" {
		t.Fatalf("unexpected backend router config: %+v", backendRouter)
	}
	if got := parsed.HTTP.Services["backend"].LoadBalancer.Servers[0].URL; got != "http://backend:8000" {
		t.Fatalf("backend URL = %q, want http://backend:8000", got)
	}
	if got := parsed.HTTP.Services["frontend"].LoadBalancer.Servers[0].URL; got != "http://frontend:80" {
		t.Fatalf("frontend URL = %q, want http://frontend:80", got)
	}
}

func TestParseComposeServiceStatuses(t *testing.T) {
	statusJSON := `[
		{"Service":"backend","State":"running"},
		{"Service":"frontend","State":"exited (0)"},
		{"Service":"traefik","State":"up 3 minutes"}
	]`

	statuses := parseComposeServiceStatuses(statusJSON)
	if got := statuses["backend"]; !strings.HasPrefix(strings.ToLower(got), "running") {
		t.Fatalf("backend should be running, got %q", got)
	}
	if got := statuses["frontend"]; strings.HasPrefix(strings.ToLower(got), "running") {
		t.Fatalf("frontend should not look running, got %q", got)
	}
	if got := statuses["traefik"]; !strings.HasPrefix(strings.ToLower(got), "up") {
		t.Fatalf("traefik should be up, got %q", got)
	}
}

func TestValidateProjectComposeNetwork(t *testing.T) {
	setTestConfig(t, &AppConfig{DeployNetwork: "soul-dialogue"})
	valid := `services:
  backend:
    image: test
    networks:
      - soul-dialogue
networks:
  soul-dialogue:
    external: true
    name: soul-dialogue
`
	if err := validateProjectComposeNetworkFromText(valid); err != nil {
		t.Fatalf("valid compose should pass: %v", err)
	}

	invalid := `services:
  backend:
    image: test
`
	if err := validateProjectComposeNetworkFromText(invalid); err == nil {
		t.Fatal("compose without soul-dialogue network should fail validation")
	}
}

func TestValidateProjectComposeNetworkAcceptsEquivalentYAMLForms(t *testing.T) {
	setTestConfig(t, &AppConfig{DeployNetwork: "soul-dialogue"})
	tests := map[string]string{
		"default external name and flow sequence": `services:
  backend:
    image: test
    networks: [soul-dialogue]
networks:
  soul-dialogue:
    external: true
`,
		"external network alias and mapping attachment": `services:
  backend:
    image: test
    networks:
      public: {}
networks:
  public:
    external: true
    name: soul-dialogue
`,
	}
	for name, compose := range tests {
		t.Run(name, func(t *testing.T) {
			if err := validateProjectComposeNetworkFromText(compose, "backend"); err != nil {
				t.Fatalf("valid Compose network form rejected: %v", err)
			}
		})
	}
}

func TestValidateProjectComposeNetworkRejectsCommentsAndMissingServiceAttachment(t *testing.T) {
	setTestConfig(t, &AppConfig{DeployNetwork: "soul-dialogue"})
	commentOnly := `services:
  backend:
    image: test
# networks:
#   soul-dialogue:
#     external: true
#     name: soul-dialogue
#     - soul-dialogue
`
	if err := validateProjectComposeNetworkFromText(commentOnly, "backend"); err == nil {
		t.Fatal("network references in comments must not satisfy Compose validation")
	}

	missingServiceAttachment := `services:
  backend:
    image: test
    networks: [soul-dialogue]
  frontend:
    image: test
networks:
  soul-dialogue:
    external: true
`
	if err := validateProjectComposeNetworkFromText(missingServiceAttachment, "backend", "frontend"); err == nil {
		t.Fatal("every selected service must attach to the required external network")
	}
}

func TestRenderedComposeUsesRelativePathsFromComposeDirectory(t *testing.T) {
	setTestConfig(t, &AppConfig{
		ActiveProjectPath: "C:\\projects\\demo-app",
		Projects:          []ProjectInfo{{Path: "C:\\projects\\demo-app"}},
		DeployNetwork:     "demo-network",
	})
	traefik, err := renderTraefikCompose("admin@example.com")
	if err != nil {
		t.Fatalf("renderTraefikCompose() unexpected error: %v", err)
	}
	if !strings.Contains(traefik, "./traefik/dynamic.yml") ||
		!strings.Contains(traefik, "acme-storage:/var/lib/traefik/acme") ||
		!strings.Contains(traefik, "name: demo-app-traefik-acme") ||
		strings.Contains(traefik, "acme-init:") {
		t.Fatalf("Traefik compose should mount dynamic config from its directory and use a protected named ACME volume, got:\n%s", traefik)
	}

	cloudflare, err := renderCloudflareCompose()
	if err != nil {
		t.Fatalf("renderCloudflareCompose() unexpected error: %v", err)
	}
	if strings.Contains(cloudflare, "./.containerd-data/cloudflare/") {
		t.Fatalf("cloudflare compose should not use nested .containerd-data path, got:\n%s", cloudflare)
	}
	if !strings.Contains(cloudflare, "./cloudflare/tunnel-token:/etc/cloudflared/tunnel-token:ro") ||
		!strings.Contains(cloudflare, "--token-file") ||
		strings.Contains(cloudflare, "credentials.json") ||
		strings.Contains(cloudflare, "config.json") {
		t.Fatalf("cloudflare compose should mount and use the remote tunnel token file, got:\n%s", cloudflare)
	}
}

func TestACMEStorageInitCommandRunsWithoutComposeTTY(t *testing.T) {
	command := acmeStorageInitCommand("demo-app-traefik-acme")
	for _, want := range []string{
		"nerdctl run --rm --network none",
		"--volume 'demo-app-traefik-acme:/data'",
		"alpine:3.22",
		"touch /data/acme.json && chmod 600 /data/acme.json",
	} {
		if !strings.Contains(command, want) {
			t.Errorf("ACME init command does not contain %q: %s", want, command)
		}
	}
	if strings.Contains(command, "compose run") {
		t.Fatalf("ACME initialization must not use interactive Compose run: %s", command)
	}
}

func TestDeploymentProxyNamesUseComposeProjectName(t *testing.T) {
	setTestConfig(t, &AppConfig{
		ActiveProjectPath: "C:\\projects\\demo-app",
		Projects:          []ProjectInfo{{Path: "C:\\projects\\demo-app"}},
		DeployNetwork:     "shared-network",
	})
	traefik, err := renderTraefikCompose("admin@example.com")
	if err != nil {
		t.Fatalf("renderTraefikCompose() unexpected error: %v", err)
	}
	cloudflare, err := renderCloudflareCompose()
	if err != nil {
		t.Fatalf("renderCloudflareCompose() unexpected error: %v", err)
	}
	for _, test := range []struct {
		content string
		name    string
	}{
		{content: traefik, name: "demo-app-traefik"},
		{content: cloudflare, name: "demo-app-cloudflared"},
	} {
		if !strings.Contains(test.content, "container_name: "+test.name) ||
			!strings.Contains(test.content, "name: shared-network") {
			t.Errorf("generated proxy compose does not use the active project/network name %q:\n%s", test.name, test.content)
		}
	}
	if got := deploymentProxyContainerName("traefik"); got != "demo-app-traefik" {
		t.Fatalf("deploymentProxyContainerName() = %q, want demo-app-traefik", got)
	}
}

func TestComposeProjectNameOverridesDirectoryName(t *testing.T) {
	projectPath := t.TempDir()
	if err := os.WriteFile(filepath.Join(projectPath, "compose.yaml"), []byte("name: Custom_Stack\nservices: {}\n"), 0o644); err != nil {
		t.Fatalf("write compose.yaml: %v", err)
	}
	setTestConfig(t, &AppConfig{
		ActiveProjectPath: projectPath,
		Projects:          []ProjectInfo{{Path: projectPath}},
	})
	if got := composeProjectName(projectPath); got != "custom_stack" {
		t.Fatalf("composeProjectName() = %q, want custom_stack", got)
	}
	if got := GetDeployNetwork(); got != "custom_stack_default" {
		t.Fatalf("GetDeployNetwork() = %q, want custom_stack_default", got)
	}
}

func TestComposeProjectNameCacheInvalidatesWhenComposeFileChanges(t *testing.T) {
	projectPath := t.TempDir()
	composePath := filepath.Join(projectPath, "compose.yaml")
	if err := os.WriteFile(composePath, []byte("name: first-stack\nservices: {}\n"), 0o644); err != nil {
		t.Fatalf("write compose.yaml: %v", err)
	}
	t.Cleanup(func() {
		composeProjectNames.Lock()
		delete(composeProjectNames.entries, projectPath)
		composeProjectNames.Unlock()
	})

	if got := composeProjectName(projectPath); got != "first-stack" {
		t.Fatalf("initial composeProjectName() = %q, want first-stack", got)
	}
	foundComposePath := findProjectComposeFile(projectPath)
	oldInfo, err := os.Stat(foundComposePath)
	if err != nil {
		t.Fatalf("stat initial compose.yaml: %v", err)
	}
	if cached, ok := getCachedComposeProjectName(projectPath, foundComposePath, oldInfo); !ok || cached != "first-stack" {
		t.Fatalf("compose project name was not cached: (%q, %t)", cached, ok)
	}

	if err := os.WriteFile(composePath, []byte("name: second-stack\nservices: {}\n"), 0o644); err != nil {
		t.Fatalf("rewrite compose.yaml: %v", err)
	}
	newTime := oldInfo.ModTime().Add(2 * time.Second)
	if err := os.Chtimes(composePath, newTime, newTime); err != nil {
		t.Fatalf("update compose.yaml mtime: %v", err)
	}
	newInfo, err := os.Stat(composePath)
	if err != nil {
		t.Fatalf("stat updated compose.yaml: %v", err)
	}
	if cached, ok := getCachedComposeProjectName(projectPath, foundComposePath, newInfo); ok {
		t.Fatalf("cache returned stale compose project name %q after mtime change", cached)
	}
	if got := composeProjectName(projectPath); got != "second-stack" {
		t.Fatalf("composeProjectName() after file change = %q, want second-stack", got)
	}
}

func TestStatsCacheUsesCachedMetricsPointer(t *testing.T) {
	if statsCacheMetrics != GlobalCacheManager.GetMetrics("stats") {
		t.Fatal("stats cache should retain the shared metrics pointer")
	}
}

func TestRenderedDeploymentComposeTrimsNetworkName(t *testing.T) {
	setTestConfig(t, &AppConfig{
		DeployNetwork: "  ai-chatbot_default  ",
	})

	traefik, err := renderTraefikCompose("admin@example.com")
	if err != nil {
		t.Fatalf("renderTraefikCompose() unexpected error: %v", err)
	}
	cloudflare, err := renderCloudflareCompose()
	if err != nil {
		t.Fatalf("renderCloudflareCompose() unexpected error: %v", err)
	}
	if strings.Contains(traefik, "  ai-chatbot_default  ") ||
		!strings.Contains(traefik, "ai-chatbot_default") {
		t.Fatalf("Traefik Compose should use a trimmed network name: %s", traefik)
	}
	if strings.Contains(cloudflare, "  ai-chatbot_default  ") ||
		!strings.Contains(cloudflare, "ai-chatbot_default") {
		t.Fatalf("Cloudflare Compose should use a trimmed network name: %s", cloudflare)
	}
}

func TestRenderedDeploymentComposeUsesSpacesForYAMLIndentation(t *testing.T) {
	setTestConfig(t, &AppConfig{
		DeployNetwork: "ai-chatbot_default",
	})

	traefik, err := renderTraefikCompose("admin@example.com")
	if err != nil {
		t.Fatalf("renderTraefikCompose() unexpected error: %v", err)
	}
	cloudflare, err := renderCloudflareCompose()
	if err != nil {
		t.Fatalf("renderCloudflareCompose() unexpected error: %v", err)
	}
	if strings.Contains(traefik, "\t") {
		t.Fatal("Traefik Compose must not contain tabs, which YAML forbids for indentation")
	}
	if strings.Contains(cloudflare, "\t") {
		t.Fatal("Cloudflare Compose must not contain tabs, which YAML forbids for indentation")
	}
	for name, rendered := range map[string]string{"Traefik": traefik, "Cloudflare": cloudflare} {
		var compose map[string]any
		if err := yaml.Unmarshal([]byte(rendered), &compose); err != nil {
			t.Errorf("%s Compose is invalid YAML: %v", name, err)
		}
	}
}

func TestValidateCloudflareTokenAcceptsJWTAndRejectsMalformedInput(t *testing.T) {
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"HS256","typ":"JWT"}`))
	payload := base64.RawURLEncoding.EncodeToString([]byte(`{"aud":"test"}`))
	signature := base64.RawURLEncoding.EncodeToString([]byte("signature"))
	token := header + "." + payload + "." + signature
	if err := validateCloudflareToken(token); err != nil {
		t.Fatalf("validateCloudflareToken() rejected valid JWT structure: %v", err)
	}

	projectPath := t.TempDir()
	if err := SaveCloudflareToken(projectPath, " "+token+" "); err != nil {
		t.Fatalf("SaveCloudflareToken() unexpected error: %v", err)
	}
	if err := ValidateCloudflareToken(projectPath); err != nil {
		t.Fatalf("ValidateCloudflareToken() rejected saved token: %v", err)
	}
	savedToken, err := os.ReadFile(filepath.Join(projectPath, ".containerd-data", "cloudflare", "tunnel-token"))
	if err != nil {
		t.Fatalf("saved token could not be read: %v", err)
	}
	if strings.TrimSpace(string(savedToken)) != token {
		t.Fatal("saved token content does not match the validated JWT")
	}

	for _, token := range []string{"", "not-a-jwt", "abc.def.ghi", header + "." + payload} {
		if err := validateCloudflareToken(token); err == nil {
			t.Errorf("validateCloudflareToken(%q) should reject malformed token", token)
		}
	}
}

func TestProjectComposeDeclaresServicesOnDefaultDeploymentNetwork(t *testing.T) {
	setTestConfig(t, &AppConfig{DeployNetwork: "ai-chatbot_default"})
	composePath := filepath.Join(t.TempDir(), "compose.yaml")
	compose := `services:
  backend:
    image: ai-chatbot-backend:local
    networks:
      - deployment
  frontend:
    image: ai-chatbot-frontend:local
    networks:
      - deployment
networks:
  deployment:
    external: true
    name: ai-chatbot_default
`
	if err := os.WriteFile(composePath, []byte(compose), 0o600); err != nil {
		t.Fatalf("could not create temporary project compose file: %v", err)
	}
	content, err := os.ReadFile(composePath)
	if err != nil {
		t.Fatalf("could not read temporary project compose file: %v", err)
	}
	if err := validateProjectComposeNetworkFromText(string(content), "backend", "frontend"); err != nil {
		t.Fatalf("project services do not meet deployment network requirements: %v", err)
	}
}

func TestComposeProjectDirectoryUsesProjectRootForApplicationCompose(t *testing.T) {
	projectPath := filepath.Join("C:", "projects", "demo-app")
	projectCompose := filepath.Join(projectPath, "compose.yaml")
	proxyCompose := filepath.Join(proxyComposeProjectDir(projectPath), "traefik-compose.yaml")

	tests := []struct {
		name        string
		composePath string
		want        string
	}{
		{name: "application compose", composePath: projectCompose, want: projectPath},
		{name: "generated proxy compose", composePath: proxyCompose, want: proxyComposeProjectDir(projectPath)},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := composeProjectDirectory(projectPath, test.composePath)
			if got != test.want {
				t.Fatalf("composeProjectDirectory() = %q, want %q", got, test.want)
			}
		})
	}
}

func TestFormatBuildErrorPreservesStructureAndRendersLastOutputLines(t *testing.T) {
	previousLocale := i18n.GetCurrentLocale()
	i18n.SetLocale(i18n.LocaleRU)
	defer i18n.SetLocale(previousLocale)

	lines := make([]string, 31)
	for index := range lines {
		lines[index] = fmt.Sprintf("step-%02d", index+1)
	}
	status := errors.New("build exited with code 1")
	formatted := formatBuildError(strings.Join(lines, "\n"), status)

	var buildErr *BuildError
	if !errors.As(formatted, &buildErr) {
		t.Fatalf("formatBuildError() type = %T, want *BuildError", formatted)
	}
	if buildErr.Status != status || len(strings.Split(buildErr.Output, "\n")) != 31 || buildErr.Hint != "" {
		t.Fatalf("BuildError fields were not preserved: %+v", buildErr)
	}
	rendered := buildErr.Error()
	if strings.Contains(rendered, "step-01") || !strings.Contains(rendered, "step-02") || !strings.Contains(rendered, "step-31") {
		t.Fatalf("BuildError should render only the last 30 output lines:\n%s", rendered)
	}
	if !strings.Contains(rendered, i18n.T("build_error.status", status.Error())) {
		t.Fatalf("BuildError should render localized status:\n%s", rendered)
	}
}

func TestFormatBuildErrorAddsHintWhenOutputIsEmpty(t *testing.T) {
	previousLocale := i18n.GetCurrentLocale()
	i18n.SetLocale(i18n.LocaleEN)
	defer i18n.SetLocale(previousLocale)

	formatted := formatBuildError("", errors.New("exit status 1"))
	var buildErr *BuildError
	if !errors.As(formatted, &buildErr) {
		t.Fatalf("formatBuildError() type = %T, want *BuildError", formatted)
	}
	if buildErr.Output != "" || buildErr.Hint == "" || !strings.Contains(formatted.Error(), i18n.T("build_error.default_hint")) {
		t.Fatalf("BuildError did not render its empty-output hint: %+v\n%s", buildErr, formatted)
	}
}

func TestLooksLikeBuildkitDaemonStartup(t *testing.T) {
	startupLog := `time="2026-09-14T19:52:57+00:00" level=info msg="found worker \"/var/lib...\""
level=info msg="running server on /run/buildkit/buildkitd.sock"
level=warning msg="failed to monitor changes: no such file or directory"`
	if !looksLikeBuildkitDaemonStartup(startupLog) {
		t.Fatalf("startup log should be recognized as BuildKit daemon startup")
	}

	buildErrorLog := `#1 [internal] load metadata for docker.io/library/python:3.11
#2 ERROR: failed to solve: python:3.11: pull access denied`
	if looksLikeBuildkitDaemonStartup(buildErrorLog) {
		t.Fatalf("real build error should not look like daemon startup")
	}

}

func TestBuildkitStopScriptKillsProcessesAndSockets(t *testing.T) {
	script := buildkitStopScript()
	for _, want := range []string{"pkill -x buildkitd", "ps -eo pid=,comm=", "/run/buildkit/buildkitd.sock"} {
		if !strings.Contains(script, want) {
			t.Fatalf("stop script should contain %q, got:\n%s", want, script)
		}
	}
}

func TestShutdownCancelsAppContextAndIsIdempotent(t *testing.T) {
	ctx := AppContext()
	select {
	case <-ctx.Done():
		t.Fatal("app context should still be active before shutdown")
	default:
	}

	Shutdown()

	select {
	case <-ctx.Done():
	default:
		t.Fatal("app context should be canceled after shutdown")
	}

	Shutdown()
}

func TestBuildkitStartScriptWaitsForReadiness(t *testing.T) {
	rootScript := buildkitdRootLaunchScript
	if !strings.Contains(rootScript, `buildctl --addr unix:///run/buildkit/buildkitd.sock debug workers`) {
		t.Fatalf("root launch script should wait for BuildKit readiness via the resolved binary")
	}
	if !strings.Contains(rootScript, "socket did not become ready within 60s") ||
		!strings.Contains(rootScript, "for _i in $(seq 1 120)") {
		t.Fatalf("root launch script should allow a longer readiness window and report it")
	}
}

func TestBuildPhaseUsesOnlyReportedProgress(t *testing.T) {
	ResetBuildProgress()
	for _, output := range []string{
		"Building an image",
		"Downloading packages",
		strings.Repeat("verbose output ", 1000),
	} {
		phase := DetermineBuildPhaseWithTime(output)
		if phase.Progress != 0 {
			t.Errorf("unstructured build output %q inferred unsupported progress: %+v", output[:min(len(output), 40)], phase)
		}
	}

	phase := DetermineBuildPhaseWithTime("#1 [2/4] RUN compile")
	if phase.Progress != 0.5 {
		t.Fatalf("reported BuildKit step progress = %v, want 0.5", phase.Progress)
	}
}

func TestBuildPhaseShowsResolvingStatusWithoutInventingProgress(t *testing.T) {
	ResetBuildProgress()

	phase := DetermineBuildPhaseWithTime("resolve image config for docker.io/library/alpine")
	if phase.Icon != "📦" || phase.Title != i18n.T("build_phase.resolving_deps") {
		t.Fatalf("resolving status = %+v, want localized resolving phase", phase)
	}
	if phase.Progress != 0 {
		t.Fatalf("resolving without a counter changed progress to %v, want 0", phase.Progress)
	}

	phase = DetermineBuildPhaseWithTime("#1 [2/4] RUN compile\nresolve image config")
	if phase.Progress != 0.5 || phase.Title != i18n.T("build_phase.resolving_deps") {
		t.Fatalf("phase label should update without discarding reported progress: %+v", phase)
	}
}

func TestRootWSLScriptPassesWholeScriptAsSingleShellArgument(t *testing.T) {
	const script = "echo 'literal ; and spaces'\nexit 7"
	args := rootWSLScriptArgs("Alpine", "sh", script)
	if len(args) != 8 || args[0] != "-d" || args[1] != "Alpine" ||
		args[2] != "-u" || args[3] != "root" || args[4] != "--exec" ||
		args[5] != "sh" || args[6] != "-c" || args[7] != rootWSLSetupEnv()+"\n"+script {
		t.Fatalf("rootWSLScriptArgs() did not preserve the shell script as one argument: %#v", args)
	}
}

func TestBuildkitStartScriptSearchesCommonInstallLocations(t *testing.T) {
	script := buildkitdRootLaunchScript
	for _, want := range []string{
		"if ! command -v buildkitd",
		"if ! command -v buildctl",
		"setsid nohup buildkitd",
		"buildctl --addr unix:///run/buildkit/buildkitd.sock debug workers",
	} {
		if !strings.Contains(script, want) {
			t.Fatalf("root launch script should resolve administrator binaries, missing %q; got:\n%s", want, script)
		}
	}
}

func TestBuildProjectImagesOneShotUsesRootShell(t *testing.T) {
	script := buildProjectImagesOneShotRootScriptWithEnvironment("/tmp/project", "/tmp/project/compose.yaml", Environment{PkgManager: PkgApk})
	if strings.Contains(script, "--oci-worker-no-process-sandbox") || strings.Contains(script, "--oci-worker-snapshotter=native") {
		t.Fatalf("root build script should not use user-worker flags; got:\n%s", script)
	}
	if !strings.Contains(script, "--root /var/lib/buildkit") {
		t.Fatalf("one-shot root build script should use root buildkit root directory; got:\n%s", script)
	}
	if !strings.Contains(script, "--oci-worker=false") || !strings.Contains(script, "--containerd-worker=true") {
		t.Fatalf("one-shot root build script should use the containerd worker; got:\n%s", script)
	}
	if !strings.Contains(script, "--oci-worker-snapshotter=overlayfs") {
		t.Fatalf("one-shot root build script should use the containerd overlayfs snapshotter; got:\n%s", script)
	}
	if !strings.Contains(script, "--config /dev/null") || !strings.Contains(script, "--containerd-worker-addr /run/containerd/containerd.sock") {
		t.Fatalf("one-shot root build script should use explicit BuildKit configuration; got:\n%s", script)
	}
	if !strings.Contains(script, "\"$BCTL_BIN\" --addr \"unix://$SOCK\" debug workers") {
		t.Fatalf("one-shot root build script should wait for daemon readiness via resolved buildctl; got:\n%s", script)
	}
	if !strings.Contains(script, `SOCK_DIR="/run/buildkit-$NAMESPACE"`) ||
		!strings.Contains(script, `NAMESPACE='default'`) {
		t.Fatalf("one-shot root BuildKit socket should match nerdctl's namespace-specific default; got:\n%s", script)
	}
	if !strings.Contains(script, "apk add --no-cache cni-plugins") {
		t.Fatalf("one-shot root build script should install missing Alpine CNI plugins before build; got:\n%s", script)
	}
	if !strings.Contains(script, "/usr/lib/cni/bridge") || !strings.Contains(script, "/usr/libexec/cni/bridge") {
		t.Fatalf("one-shot root build script should accept Alpine CNI plugin locations; got:\n%s", script)
	}
	if !strings.Contains(script, "nerdctl --address unix:///run/containerd/containerd.sock --namespace 'default' compose -f") {
		t.Fatalf("root one-shot build script should include compose build; got:\n%s", script)
	}
}

func TestBuildProjectImagesOneShotUsesAlpineCNIPackage(t *testing.T) {
	script := buildProjectImagesOneShotRootScriptWithEnvironment("/tmp/project", "/tmp/project/compose.yaml", Environment{PkgManager: PkgApk})
	if !strings.Contains(script, "apk add --no-cache cni-plugins") {
		t.Fatalf("Alpine one-shot root build script should install cni-plugins; got:\n%s", script)
	}
	if strings.Contains(script, "apt-get") {
		t.Fatalf("Alpine one-shot root build script should not contain non-Alpine CNI commands; got:\n%s", script)
	}
}

func TestBuildProjectImagesOneShotCanTargetSingleService(t *testing.T) {
	script := buildProjectImagesOneShotRootScriptForServices(
		"/tmp/project",
		"/tmp/project/compose.yaml",
		Environment{PkgManager: PkgApk},
		"cni-plugins",
		[]string{"frontend"},
	)
	if !strings.Contains(script, "compose -f '/tmp/project/compose.yaml' build --progress=plain 'frontend'") {
		t.Fatalf("single-service build script should target frontend only; got:\n%s", script)
	}
	if strings.Contains(script, "prune --all") {
		t.Fatalf("single-image rebuild should not prune the global BuildKit cache; got:\n%s", script)
	}
}

func TestComposeBuildServiceForImage(t *testing.T) {
	composePath := filepath.Join(t.TempDir(), "compose.yaml")
	compose := `services:
  backend:
    image: example/backend:local
    build:
      context: ./backend
  worker:
    image: example/backend:local
    build:
      context: ./backend
  redis:
    image: redis:7
`
	if err := os.WriteFile(composePath, []byte(compose), 0o600); err != nil {
		t.Fatalf("write compose file: %v", err)
	}

	service, err := composeBuildServiceForImage(composePath, "example/backend:local")
	if err != nil {
		t.Fatalf("composeBuildServiceForImage() error = %v", err)
	}
	if service != "backend" {
		t.Fatalf("composeBuildServiceForImage() = %q, want backend", service)
	}

	service, err = composeBuildServiceForImage(composePath, "redis:7")
	if err != nil {
		t.Fatalf("composeBuildServiceForImage() error for pull-only image = %v", err)
	}
	if service != "" {
		t.Fatalf("composeBuildServiceForImage() for pull-only image = %q, want no build service", service)
	}
}

func TestRootWSLSetupResetsUserRuntimeEnvironment(t *testing.T) {
	envSetup := rootWSLSetupEnv()
	if strings.Contains(envSetup, ";;") {
		t.Fatalf("root WSL env setup must not create an invalid double command separator: %q", envSetup)
	}
	for _, want := range []string{
		"unset XDG_RUNTIME_DIR XDG_DATA_HOME XDG_CACHE_HOME XDG_CONFIG_HOME",
		"export HOME=/root",
		"export XDG_DATA_HOME=/root/.local/share",
		"export XDG_CACHE_HOME=/root/.cache",
		"export XDG_CONFIG_HOME=/root/.config",
	} {
		if !strings.Contains(envSetup, want) {
			t.Fatalf("root WSL env setup should contain %q, got:\n%s", want, envSetup)
		}
	}
}

func TestShellQuoteEscapesPOSIXSingleQuotes(t *testing.T) {
	const input = "/tmp/project's compose.yaml"
	const want = `'/tmp/project'"'"'s compose.yaml'`
	if got := shellQuote(input); got != want {
		t.Fatalf("shellQuote(%q) = %q, want %q", input, got, want)
	}
}

func TestWithAppContextPropagatesParentCancellation(t *testing.T) {
	parent, cancelParent := context.WithCancel(context.Background())
	ctx, cancel := withAppContext(parent)
	defer cancel()

	cancelParent()
	select {
	case <-ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("derived context did not receive parent cancellation")
	}
}

func TestCleanWSLUserOutputRemovesHostWarnings(t *testing.T) {
	input := "wsl: proxy warning\nУдалено образов без тегов: 2\nwsl.exe: another warning"
	if got := cleanWSLUserOutput(input); got != "Удалено образов без тегов: 2" {
		t.Fatalf("cleanWSLUserOutput() = %q", got)
	}
}

func TestCleanWSLUserOutputRemovesInternalToolLogs(t *testing.T) {
	input := "time=\"2026-09-16T21:43:30+05:00\" level=warning msg=\"BuildKit is not running\"\nОбразы без тегов не найдены"
	if got := CleanCleanupOutput(input); got != "Образы без тегов не найдены" {
		t.Fatalf("CleanCleanupOutput() = %q", got)
	}
}

func TestDecodeWSLOutputDecodesUTF16LEWithoutBOM(t *testing.T) {
	raw := []byte{'w', 0, 's', 0, 'l', 0, ':', 0, ' ', 0, 'o', 0, 'k', 0}
	if got := decodeWSLOutput(raw); got != "wsl: ok" {
		t.Fatalf("decodeWSLOutput() = %q", got)
	}
}

func TestDecodeWSLOutputHandlesBOMAndMixedEncodingTail(t *testing.T) {
	raw := []byte{0xff, 0xfe, 'W', 0, 'S', 0, 'L', 0, '\n', 0, 'v', 0, '2', 0}
	if got := DecodeWSLOutput(raw); got != "WSL\nv2" {
		t.Fatalf("DecodeWSLOutput(UTF-16LE BOM) = %q", got)
	}

	raw = []byte{'w', 0, 's', 0, 'l', 0, ':', 0, ' ', 0, 'o', 0, 'k', 0, '\n', 'O', 'K'}
	if got := DecodeWSLOutput(raw); got != "wsl: ok\nOK" {
		t.Fatalf("DecodeWSLOutput(mixed encoding) = %q", got)
	}
}

func TestDecodeWSLOutputDecodesCP866(t *testing.T) {
	raw, err := charmap.CodePage866.NewEncoder().Bytes([]byte("проблема"))
	if err != nil {
		t.Fatalf("encode CP866: %v", err)
	}
	if got := decodeWSLOutput(raw); got != "проблема" {
		t.Fatalf("decodeWSLOutput() = %q", got)
	}
}

func TestFilterWSLDiagnosticBytesRemovesUTF16LEWarning(t *testing.T) {
	raw := []byte{'w', 0, 's', 0, 'l', 0, ':', 0, ' ', 0, 'o', 0, 'k', 0, '\n', 'O', 'K'}
	got := filterWSLDiagnosticBytes(raw)
	if string(got) != "OK" {
		t.Fatalf("filterWSLDiagnosticBytes() = %q", got)
	}
}

func TestWSLNoiseFiltersShareLineProcessingAndKeepMatchingModes(t *testing.T) {
	input := []byte("prefix wsl: warning\n" +
		"time=\"2026-09-16T21:43:30+05:00\" level=warning msg=\"internal\"\n" +
		"visible output")

	if got := cleanWSLUserOutput(string(input)); got != "time=\"2026-09-16T21:43:30+05:00\" level=warning msg=\"internal\"\nvisible output" {
		t.Fatalf("cleanWSLUserOutput() = %q", got)
	}
	if got := string(filterWSLDiagnosticBytes(input)); got != string(input) {
		t.Fatalf("filterWSLDiagnosticBytes() = %q, want unprefixed line retained", got)
	}
	if got := CleanCleanupOutput(string(input)); got != "visible output" {
		t.Fatalf("CleanCleanupOutput() = %q", got)
	}
}

func TestParseNetworkContainersRemovesNULBytes(t *testing.T) {
	containers, err := parseNetworkContainers("{\x00\"id\": {\x00\"Name\": \"web\"\x00}\x00}\x00")
	if err != nil {
		t.Fatalf("parseNetworkContainers() unexpected error: %v", err)
	}
	if len(containers) != 1 || containers[0] != "web" {
		t.Fatalf("parseNetworkContainers() = %#v, want [web]", containers)
	}
}

func TestParseImageLineNormalizesCreatedAtAndSize(t *testing.T) {
	image, err := parseImageLine(`{"ID":"7378c","Repository":"backend","Tag":"latest","Size":"1.454G","CreatedAt":"2026-09-20 12:34:56 +0000 UTC"}`)
	if err != nil {
		t.Fatalf("parseImageLine() unexpected error: %v", err)
	}
	if image.CreatedAt != "2026-09-20T12:34:56Z" {
		t.Fatalf("parseImageLine() CreatedAt = %q, want full RFC3339 timestamp", image.CreatedAt)
	}
	if image.Size != "1.45 GB" {
		t.Fatalf("parseImageLine() Size = %q, want normalized human-readable size", image.Size)
	}

	bytesImage, err := parseImageLine(`{"Size":"1536","CreatedAt":"bad-date"}`)
	if err != nil {
		t.Fatalf("parseImageLine() unexpected error for byte size: %v", err)
	}
	if bytesImage.Size != "1.5 KB" {
		t.Fatalf("parseImageLine() raw byte Size = %q, want 1.5 KB", bytesImage.Size)
	}
	if bytesImage.CreatedAt != "bad-date" {
		t.Fatalf("parseImageLine() should preserve unrecognized CreatedAt, got %q", bytesImage.CreatedAt)
	}
}

func TestFormatDateShortRemovesSecondsAndTimezone(t *testing.T) {
	got := FormatDateShort("2026-09-30T15:25:56+00:00")
	if got != "2026-09-30 15:25" {
		t.Fatalf("FormatDateShort() = %q, want compact timestamp", got)
	}
}

func TestSplitContainerStatusExtractsUptimeAndHealth(t *testing.T) {
	status, uptime, health := splitContainerStatus("Up 2 minutes (unhealthy)")
	if status != "Up 2 minutes" || uptime != "2 minutes" || health != "unhealthy" {
		t.Fatalf("splitContainerStatus() = (%q, %q, %q)", status, uptime, health)
	}

	status, uptime, health = splitContainerStatus("Up 5 seconds (healthy)")
	if status != "Up 5 seconds" || uptime != "5 seconds" || health != "healthy" {
		t.Fatalf("splitContainerStatus() = (%q, %q, %q)", status, uptime, health)
	}

	status, uptime, health = splitContainerStatus("Exited (1) 2 minutes ago")
	if status != "Exited (1) 2 minutes ago" || uptime != "" || health != "" {
		t.Fatalf("stopped status should not produce uptime/health: (%q, %q, %q)", status, uptime, health)
	}

	if got := TranslateStatus("unhealthy"); got != i18n.T("container_status.unhealthy") {
		t.Fatalf("TranslateStatus(unhealthy) = %q, want unhealthy translation", got)
	}
}

func TestParseVolumeLinePreservesMountpoint(t *testing.T) {
	volume, err := parseVolumeLine(`{"Name":"containerd_data","Driver":"local","Mountpoint":"/var/lib/containerd/volumes/containerd_data"}`)
	if err != nil {
		t.Fatalf("parseVolumeLine() unexpected error: %v", err)
	}
	if volume.Mountpoint != "/var/lib/containerd/volumes/containerd_data" || volume.Type != "local" || volume.IsBindMount {
		t.Fatalf("parseVolumeLine() = %#v", volume)
	}
}

func TestParseVolumeLineUsesDirectoryFallback(t *testing.T) {
	volume, err := parseVolumeLine(`{"Name":"containerd_data","Directory":"/var/lib/containerd/volumes/containerd_data"}`)
	if err != nil {
		t.Fatalf("parseVolumeLine() unexpected error: %v", err)
	}
	if volume.Mountpoint != "/var/lib/containerd/volumes/containerd_data" || volume.Driver != "local" {
		t.Fatalf("parseVolumeLine() = %#v", volume)
	}
}

func TestParseBindMountLinesListsUniqueBindSources(t *testing.T) {
	output := "/redis|[{\"Type\":\"bind\",\"Source\":\"/project/data/redis\",\"Destination\":\"/data\"},{\"Type\":\"volume\",\"Source\":\"named-volume\",\"Destination\":\"/cache\"}]\n" +
		"/worker|[{\"Type\":\"bind\",\"Source\":\"/project/data/redis\",\"Destination\":\"/data\"},{\"Type\":\"bind\",\"Source\":\"/project/backend/temp_uploads\",\"Destination\":\"/app/temp_uploads\"}]\n"

	volumes := parseBindMountLines(output)
	if len(volumes) != 2 {
		t.Fatalf("parseBindMountLines() = %#v, want 2 unique bind sources", volumes)
	}
	if volumes[0].Name != "redis:/data" || volumes[0].Type != "bind" || !volumes[0].IsBindMount ||
		volumes[0].Driver != "bind" || volumes[0].Mountpoint != "/project/data/redis" {
		t.Errorf("first bind mount = %#v", volumes[0])
	}
	if volumes[1].Name != "worker:/app/temp_uploads" ||
		volumes[1].Mountpoint != "/project/backend/temp_uploads" {
		t.Errorf("second bind mount = %#v", volumes[1])
	}
}

func TestVolumeListCommandCollectsNamedAndBindVolumesInOneWSLCall(t *testing.T) {
	command := volumeListCommand()
	for _, expected := range []string{
		"set -e",
		rootNerdctlCommand("volume ls --format '{{json .}}'"),
		"ids=$(" + rootNerdctlCommand("ps -a --format '{{.ID}}'") + ")",
		"for id in $ids; do",
		rootNerdctlCommand(`inspect --format '{{.Name}}|{{json .Mounts}}' "$id"`),
	} {
		if !strings.Contains(command, expected) {
			t.Errorf("volumeListCommand() is missing %q", expected)
		}
	}
}

func TestVolumeSizesScriptSkipsBindMountsAndPairsOutputAfterDu(t *testing.T) {
	script := volumeSizesScript([]Volume{
		{Name: "named-data", Mountpoint: "/var/lib/volumes/named-data"},
		{Name: "project:/data", Mountpoint: "/mnt/c/project/data", Type: "bind", IsBindMount: true},
	})
	if strings.Contains(script, "/mnt/c/project/data") || strings.Contains(script, "project:/data") {
		t.Fatalf("volumeSizesScript() includes bind mount: %s", script)
	}
	if !strings.Contains(script, `size=$(du -sh -- '/var/lib/volumes/named-data' 2>/dev/null | awk '{print $1}'); printf '%s\t%s\n' 'named-data' "$size"`) {
		t.Fatalf("volumeSizesScript() should print each name and size together after du completes: %s", script)
	}
}

func TestParseVolumeSizesOutputRejectsPathsAndUnknownVolumes(t *testing.T) {
	expected := map[string]Volume{
		"named-data": {Name: "named-data", Mountpoint: "/var/lib/volumes/named-data"},
	}
	output := "named-data\t64.1M\n" +
		"named-data\tai-chatbot-worker:/app/static\n" +
		"other-volume\t2K\n" +
		"wsl: diagnostic\t16K\n"
	got := parseVolumeSizesOutput(output, expected)
	if len(got) != 1 || got["named-data"] != "64.1M" {
		t.Fatalf("parseVolumeSizesOutput() = %#v, want only the valid named volume size", got)
	}
}

func TestParseVolumeSizeOutputAcceptsHumanReadableSizesOnly(t *testing.T) {
	for _, size := range []string{"0", "16.0K", "64.1M", "1.2GiB"} {
		if got, ok := parseVolumeSizeOutput(size); !ok || got != size {
			t.Errorf("parseVolumeSizeOutput(%q) = (%q, %t), want accepted", size, got, ok)
		}
	}
	for _, value := range []string{"", "ai-chatbot-worker:/app/static", "64.1M /var/lib/volume"} {
		if got, ok := parseVolumeSizeOutput(value); ok {
			t.Errorf("parseVolumeSizeOutput(%q) = (%q, %t), want rejected", value, got, ok)
		}
	}
}

func TestGetVolumeSizesSkipsBindMounts(t *testing.T) {
	got, err := CDGetVolumeSizes(context.Background(), []Volume{
		{Name: "project:/data", Mountpoint: "/mnt/c/project/data", Type: "bind", IsBindMount: true},
	})
	if err != nil {
		t.Fatalf("CDGetVolumeSizes() unexpected error: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("CDGetVolumeSizes() returned sizes for bind mounts: %#v", got)
	}
}

func TestGetVolumeSizesUsesRecentCache(t *testing.T) {
	volume := Volume{Name: "volume-size-cache-test", Mountpoint: "/unused/cache-test"}
	const want = "42M"
	volumeSizeCache.SetWithKey(volumeSizeCacheKey(volume), want)

	got, err := CDGetVolumeSizes(context.Background(), []Volume{volume})
	if err != nil {
		t.Fatalf("CDGetVolumeSizes() unexpected error: %v", err)
	}
	if got[volume.Name] != want {
		t.Fatalf("CDGetVolumeSizes() size = %q, want cached size %q", got[volume.Name], want)
	}
}

func TestParseVolumeLinesSkipsWslNoise(t *testing.T) {
	out := "wsl: Starting the distribution...\r\n" +
		`{"Name":"app-data","Mountpoint":"/var/lib/nerdctl/1935db59/volumes/default/app-data/_data"}` + "\r\n" +
		"\r\n" +
		`{"Name":"","Mountpoint":"/tmp/not-a-volume"}` + "\r\n" +
		"time=\"level=fatal\" msg=\"some volumes could not be removed\"\r\n"

	volumes := parseVolumeLines(out)
	if len(volumes) != 1 {
		t.Fatalf("parseVolumeLines() = %#v, want single volume", volumes)
	}
	if volumes[0].Name != "app-data" || volumes[0].Mountpoint != "/var/lib/nerdctl/1935db59/volumes/default/app-data/_data" {
		t.Fatalf("parseVolumeLines()[0] = %#v", volumes[0])
	}
}

func TestIsProtectedVolumeNameGuardsProjectVolumes(t *testing.T) {
	setTestConfig(t, &AppConfig{
		ActiveProjectPath: "C:\\projects\\demo-app",
		Projects:          []ProjectInfo{{Path: "C:\\projects\\demo-app"}},
		DBVolumeName:      "manual-volume",
	})
	for _, name := range []string{"demo-app-db-data", "demo-app_cache", "containerd_demo-app-db-data", "manual-volume"} {
		if !IsProtectedVolumeName(name) {
			t.Fatalf("IsProtectedVolumeName(%q) = false, want true", name)
		}
	}
	for _, name := range []string{"soul-dialogue-postgres-data", "other-app-db-data", "app-cache", "ef52253603f82cdb3cc4f39e8ad0889797cd56077f7860b05f877e991114ab07"} {
		if IsProtectedVolumeName(name) {
			t.Fatalf("IsProtectedVolumeName(%q) = true, want false", name)
		}
	}
}

func TestBuildkitNamespaceHostAddrUsesConfiguredNamespace(t *testing.T) {
	setTestConfig(t, &AppConfig{CdNamespace: "tenant"})
	if got, want := BuildkitNamespaceHostAddr(), "unix:///run/buildkit-tenant/buildkitd.sock"; got != want {
		t.Fatalf("BuildkitNamespaceHostAddr() = %q, want %q", got, want)
	}
}

func TestVolumeNamesAreNormalizedBeforeProtectionAndRemoval(t *testing.T) {
	setTestConfig(t, &AppConfig{
		ActiveProjectPath: "C:\\projects\\demo-app",
		Projects:          []ProjectInfo{{Path: "C:\\projects\\demo-app"}},
	})
	volume, err := parseVolumeLine(`{"Name":"  demo-app-postgres-data  ","Driver":"local","Mountpoint":" /var/lib/containerd/volumes/demo-app-postgres-data "}`)
	if err != nil {
		t.Fatalf("parseVolumeLine() unexpected error: %v", err)
	}
	if volume.Name != "demo-app-postgres-data" {
		t.Fatalf("parseVolumeLine() name = %q, want trimmed name", volume.Name)
	}
	if volume.Mountpoint != "/var/lib/containerd/volumes/demo-app-postgres-data" {
		t.Fatalf("parseVolumeLine() mountpoint = %q, want trimmed mountpoint", volume.Mountpoint)
	}
	if !IsProtectedVolumeName("  demo-app-postgres-data  ") {
		t.Fatalf("IsProtectedVolumeName() should trim whitespace before matching protected volume names")
	}
}

func TestCleanContainerLogPathRemovesNULBytes(t *testing.T) {
	got := cleanContainerLogPath("\x00/var/lib/nerdctl/container-json.log\x00")
	if got != "/var/lib/nerdctl/container-json.log" {
		t.Fatalf("cleanContainerLogPath() = %q", got)
	}
}

func TestCleanContainerLogPathRejectsInvalidOutput(t *testing.T) {
	for _, raw := range []string{"", "wsl: warning", "/tmp/log\nextra"} {
		if got := cleanContainerLogPath(raw); got != "" {
			t.Fatalf("cleanContainerLogPath(%q) = %q, want empty", raw, got)
		}
	}
}

func TestRootFallbackStartsStackWithRootComposeCommand(t *testing.T) {
	script := projectStackStartScript("/tmp/project", "/tmp/scripts")
	wantParts := []string{
		"unset XDG_RUNTIME_DIR CONTAINERD_ROOTLESS_ROOTLESSKIT_FLAGS",
		"export XDG_RUNTIME_DIR=/run/user/0",
		"chmod 0700 /run/user/0",
		"export CONTAINERD_ADDRESS=unix:///run/containerd/containerd.sock",
		"cd '/tmp/project'",
		"nerdctl() { command nerdctl --address \"$CONTAINERD_ADDRESS\" --namespace \"$CONTAINERD_NAMESPACE\" \"$@\"; }",
		"if [ ! -f \"$compose_file\" ]; then echo \"Compose-файл не найден: $compose_file\"",
		"exec 9>/run/lock/containerd-ui-compose-default-project.lock",
		"flock -xn 9",
		"nerdctl compose --project-directory '/tmp/project' -f \"$compose_file\" up -d --no-build --remove-orphans",
		"nerdctl ps --format '{{.Names}}\\t{{.Status}}'",
	}
	for _, want := range wantParts {
		if !strings.Contains(script, want) {
			t.Fatalf("root fallback stack command should contain %q, got:\n%s", want, script)
		}
	}
	if strings.Index(script, "flock -xn 9") > strings.Index(script, "nerdctl compose --project-directory") {
		t.Fatalf("stack lock should be acquired before compose up:\n%s", script)
	}
	for _, unwanted := range []string{"soul-dialogue", "backend/config/.env", " compose -f \"$compose_file\" down"} {
		if strings.Contains(script, unwanted) {
			t.Fatalf("generic stack command unexpectedly contains project-specific behavior %q:\n%s", unwanted, script)
		}
	}
}

func TestNormalizeScriptsPathAvoidsDuplicateSegments(t *testing.T) {
	projectPath := filepath.Join("C:", "work", "containerd-ui")
	for _, tc := range []struct {
		name  string
		given string
		want  string
	}{
		{name: "empty uses project root", given: "", want: filepath.ToSlash(projectPath)},
		{name: "relative", given: "scripts/containerd", want: filepath.ToSlash(filepath.Join(projectPath, "scripts", "containerd"))},
		{name: "already absolute", given: filepath.ToSlash(filepath.Join("C:", "work", "containerd-ui", "scripts", "containerd")), want: filepath.ToSlash(filepath.Join("C:", "work", "containerd-ui", "scripts", "containerd"))},
		{name: "duplicate prefix", given: filepath.ToSlash(filepath.Join(projectPath, "scripts", "containerd")), want: filepath.ToSlash(filepath.Join(projectPath, "scripts", "containerd"))},
	} {
		if got := NormalizeScriptsPath(projectPath, tc.given); got != tc.want {
			t.Fatalf("NormalizeScriptsPath(%q, %q) = %q, want %q", projectPath, tc.given, got, tc.want)
		}
	}
}

func TestFindProjectComposeFilePrefersProjectRoot(t *testing.T) {
	tmpDir := t.TempDir()
	composePath := filepath.Join(tmpDir, "compose.yaml")
	if err := os.WriteFile(composePath, []byte("services: {}\n"), 0o644); err != nil {
		t.Fatalf("write compose.yaml: %v", err)
	}
	if got := findProjectComposeFile(tmpDir); filepath.ToSlash(got) != filepath.ToSlash(composePath) {
		t.Fatalf("findProjectComposeFile(%q) = %q, want %q", tmpDir, got, composePath)
	}
}

func TestFindProjectComposeFileResolvesParentFolder(t *testing.T) {
	tmpDir := t.TempDir()
	composePath := filepath.Join(tmpDir, "compose.yaml")
	if err := os.WriteFile(composePath, []byte("services: {}\n"), 0o644); err != nil {
		t.Fatalf("write compose.yaml: %v", err)
	}
	nestedPath := filepath.Join(tmpDir, "scripts", "containerd")
	if err := os.MkdirAll(nestedPath, 0o755); err != nil {
		t.Fatalf("mkdir nested: %v", err)
	}
	if got := findProjectComposeFile(nestedPath); filepath.ToSlash(got) != filepath.ToSlash(composePath) {
		t.Fatalf("findProjectComposeFile(%q) = %q, want %q", nestedPath, got, composePath)
	}
}

func TestFindProjectComposeFileResolvesWSLPathOnWindows(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("WSL path conversion is only required on Windows")
	}

	projectPath := t.TempDir()
	composePath := filepath.Join(projectPath, "compose.yaml")
	if err := os.WriteFile(composePath, []byte("services: {}\n"), 0o644); err != nil {
		t.Fatalf("write compose.yaml: %v", err)
	}

	wslProjectPath := ToWSLPath(projectPath)
	want := ToWSLPath(composePath)
	if got := findProjectComposeFile(wslProjectPath); got != want {
		t.Fatalf("findProjectComposeFile(%q) = %q, want %q", wslProjectPath, got, want)
	}
}

func TestRootNerdctlCommandUsesSystemContainerd(t *testing.T) {
	command := rootNerdctlCommand("volume ls --format '{{json .}}'")
	for _, want := range []string{
		"nerdctl --address 'unix:///run/containerd/containerd.sock'",
		"--namespace 'default'",
		"volume ls",
	} {
		if !strings.Contains(command, want) {
			t.Fatalf("root nerdctl command should contain %q, got: %s", want, command)
		}
	}
}

func TestRemoveContainerScriptCleansOnlyStaleNameEntries(t *testing.T) {
	script := removeContainerScript("container-id", "default")
	for _, want := range []string{
		"nerdctl inspect --format '{{.Id}}' \"$target\"",
		"nerdctl rm -f -v \"$target\"",
		"nerdctl ps -a --no-trunc --format '{{.ID}}'",
		"for entry in /var/lib/nerdctl/*/names/\"$namespace\"/*",
		"if [ \"$entry_id\" = \"$full_id\" ]; then",
		"rm -- \"$entry\"",
	} {
		if !strings.Contains(script, want) {
			t.Errorf("container removal script should contain %q:\n%s", want, script)
		}
	}
	if strings.Index(script, "nerdctl ps -a --no-trunc") > strings.Index(script, "rm -- \"$entry\"") {
		t.Fatalf("container absence must be verified before removing name entries:\n%s", script)
	}
	for _, unwanted := range []string{"rm -rf", "names/*"} {
		if strings.Contains(script, unwanted) {
			t.Fatalf("container removal script must not broadly delete metadata (%q):\n%s", unwanted, script)
		}
	}
}

func TestVolumeRemoveCommandUsesRootNerdctlAndPreservesNames(t *testing.T) {
	for _, tc := range []struct {
		name string
		want string
	}{
		{name: "postgres-data", want: "volume rm -f 'postgres-data'"},
		{name: "db volume", want: "volume rm -f 'db volume'"},
	} {
		cmd := volumeRemoveCommand(tc.name)
		if !strings.Contains(cmd, tc.want) {
			t.Fatalf("volumeRemoveCommand(%q) = %q, want %q", tc.name, cmd, tc.want)
		}
		if strings.Contains(cmd, "rm -rf /var/lib/nerdctl/") {
			t.Fatalf("volumeRemoveCommand(%q) should not bypass nerdctl with raw filesystem deletion: %q", tc.name, cmd)
		}
	}
}

func TestVolumeRemovalTargetsIncludeActualMountpoint(t *testing.T) {
	targets := volumeRemovalTargets("/custom/data-root/volumes/containerd_data/_data")
	if !containsString(targets, "/custom/data-root/volumes/containerd_data/_data") {
		t.Fatalf("expected real containerd mountpoint in deletion targets: %#v", targets)
	}
	if !containsString(targets, "/custom/data-root/volumes/containerd_data") {
		t.Fatalf("expected volume directory derived from the reported mountpoint: %#v", targets)
	}
	for _, path := range targets {
		if strings.Contains(path, "/var/lib/nerdctl/") || strings.Contains(path, "/var/lib/containerd/") {
			t.Fatalf("volume cleanup guessed a hardcoded data root: %#v", targets)
		}
	}
}

func TestUnusedNetworkCleanupProtectsProjectNetworks(t *testing.T) {
	setTestConfig(t, &AppConfig{
		ActiveProjectPath: "C:\\projects\\demo-app",
		Projects:          []ProjectInfo{{Path: "C:\\projects\\demo-app"}},
	})
	script := unusedNetworkCleanupScript()
	for _, want := range []string{
		"demo-app|demo-app-*|demo-app_*",
		"containerd_demo-app|containerd_demo-app-*|containerd_demo-app_*",
		"demo-app_default",
		"Пропущена защищённая сеть: $net",
	} {
		if !strings.Contains(script, want) {
			t.Errorf("network cleanup script should contain %q", want)
		}
	}

}

func setTestConfig(t *testing.T, config *AppConfig) {
	t.Helper()
	configCache.Lock()
	previous := configCache.config
	configCache.config = config
	configCache.Unlock()
	t.Cleanup(func() {
		configCache.Lock()
		configCache.config = previous
		configCache.Unlock()
	})
}

func TestInvalidateWSLCacheClearsVolumeListingEntries(t *testing.T) {
	wslCache.Lock()
	wslCache.m["Alpine\x00nerdctl volume ls --format '{{json .}}'"] = wslCacheEntry{output: "old", timestamp: time.Now()}
	wslCache.totalSize = 3
	wslCache.Unlock()

	InvalidateWSLCache()

	wslCache.RLock()
	_, ok := wslCache.m["Alpine\x00nerdctl volume ls --format '{{json .}}'"]
	wslCache.RUnlock()
	if ok {
		t.Fatal("InvalidateWSLCache() should clear cached volume listings")
	}
}

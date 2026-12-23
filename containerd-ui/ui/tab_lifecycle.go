package ui

import (
	"containerd-ui/i18n"
	"containerd-ui/wsl"
	"sync"
	"sync/atomic"
	"time"

	"fyne.io/fyne/v2/widget"
)

func setRefreshButtonLoading(button *widget.Button, label string, loading bool) {
	if button == nil {
		return
	}
	if loading {
		button.SetText(i18n.T("common.loading"))
		button.Disable()
		return
	}
	button.SetText(label)
	button.Enable()
}

var economyMode atomic.Bool
var economyModeListenersMu sync.Mutex
var economyModeListeners []economyModeListener

type economyModeListener struct {
	id uint64
	fn func(bool)
}

var nextEconomyModeListenerID uint64

type tabActive struct {
	mu                 sync.Mutex
	active             bool
	autoRefreshEnabled bool
	period             time.Duration
	ticker             *time.Ticker
	done               chan struct{}
	onTick             func()
	onActivate         func()
	onDeactivate       func()
}

func newTabActive(initialActive bool, period time.Duration, onTick func()) *tabActive {
	t := &tabActive{
		active:             initialActive,
		autoRefreshEnabled: true,
		period:             period,
		onTick:             onTick,
		done:               make(chan struct{}),
	}
	if initialActive && !economyMode.Load() {
		t.startTicker(period)
	}
	return t
}

func (ta *tabActive) startTicker(period time.Duration) {
	if ta.ticker != nil || ta.onTick == nil || period <= 0 || !ta.active || !ta.autoRefreshEnabled || economyMode.Load() {
		return
	}
	if ta.done == nil {
		ta.done = make(chan struct{})
	}
	ticker := time.NewTicker(period)
	ta.ticker = ticker
	done := ta.done
	go func() {
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				ta.mu.Lock()
				shouldTick := ta.active
				ta.mu.Unlock()
				if shouldTick && !economyMode.Load() && ta.onTick != nil {
					ta.onTick()
				}
			case <-done:
				return
			case <-wsl.AppContext().Done():
				return
			}
		}
	}()
}

func SetEconomyMode(enabled bool) {
	if economyMode.Swap(enabled) == enabled {
		return
	}

	allTabsMu.Lock()
	for _, tab := range allTabs {
		tab.mu.Lock()
		if enabled {
			tab.stopTicker()
		} else {
			tab.startTicker(tab.period)
		}
		tab.mu.Unlock()
	}
	allTabsMu.Unlock()

	economyModeListenersMu.Lock()
	listeners := append([]economyModeListener(nil), economyModeListeners...)
	economyModeListenersMu.Unlock()
	for _, listener := range listeners {
		listener.fn(enabled)
	}
}

func RegisterEconomyModeListener(listener func(bool)) func() {
	if listener == nil {
		return func() {}
	}
	economyModeListenersMu.Lock()
	nextEconomyModeListenerID++
	id := nextEconomyModeListenerID
	economyModeListeners = append(economyModeListeners, economyModeListener{id: id, fn: listener})
	enabled := economyMode.Load()
	economyModeListenersMu.Unlock()
	listener(enabled)

	var once sync.Once
	return func() {
		once.Do(func() {
			economyModeListenersMu.Lock()
			economyModeListeners = removeEconomyModeListener(economyModeListeners, id)
			economyModeListenersMu.Unlock()
		})
	}
}

func removeEconomyModeListener(listeners []economyModeListener, id uint64) []economyModeListener {
	for index, registered := range listeners {
		if registered.id != id {
			continue
		}
		copy(listeners[index:], listeners[index+1:])
		listeners[len(listeners)-1] = economyModeListener{}
		listeners = listeners[:len(listeners)-1]
		if len(listeners) == 0 {
			return nil
		}
		if cap(listeners) > max(16, len(listeners)*2) {
			compacted := make([]economyModeListener, len(listeners))
			copy(compacted, listeners)
			return compacted
		}
		return listeners
	}
	return listeners
}

func (ta *tabActive) stopTicker() {
	if ta.ticker != nil {
		ta.ticker.Stop()
		ta.ticker = nil
	}
	if ta.done != nil {
		close(ta.done)
		ta.done = nil
	}
}

func (ta *tabActive) SetActive(active bool) {
	ta.mu.Lock()
	if active == ta.active {
		ta.mu.Unlock()
		return
	}
	if active {
		ta.active = true
		ta.startTicker(ta.period)
	} else {
		ta.active = false
		ta.stopTicker()
	}
	callback := ta.onDeactivate
	if active {
		callback = ta.onActivate
	}
	ta.mu.Unlock()
	if callback != nil {
		callback()
	}
}

func (ta *tabActive) SetAutoRefreshEnabled(enabled bool) {
	ta.mu.Lock()
	defer ta.mu.Unlock()
	if enabled == ta.autoRefreshEnabled {
		return
	}
	ta.autoRefreshEnabled = enabled
	if enabled {
		ta.startTicker(ta.period)
	} else {
		ta.stopTicker()
	}
}

func (ta *tabActive) IsActive() bool {
	ta.mu.Lock()
	defer ta.mu.Unlock()
	return ta.active
}

func (ta *tabActive) Stop() {
	ta.mu.Lock()
	wasActive := ta.active
	ta.active = false
	ta.stopTicker()
	onDeactivate := ta.onDeactivate
	ta.mu.Unlock()
	if wasActive && onDeactivate != nil {
		onDeactivate()
	}
}

var (
	allTabsMu     sync.Mutex
	allTabs       []*tabActive
	tabsByName    map[string]*tabActive
	activeTabName string
)

func init() {
	tabsByName = make(map[string]*tabActive)
}

func registerTab(ta *tabActive) {
	allTabsMu.Lock()
	defer allTabsMu.Unlock()
	allTabs = append(allTabs, ta)
}

func registerTabNamed(name string, ta *tabActive) {
	allTabsMu.Lock()
	oldTab := tabsByName[name]
	replaced := false
	for index, registered := range allTabs {
		if registered == oldTab && oldTab != nil {
			allTabs[index] = ta
			replaced = true
			break
		}
	}
	if !replaced {
		allTabs = append(allTabs, ta)
	}
	tabsByName[name] = ta
	activate := activeTabName == name
	allTabsMu.Unlock()
	if oldTab != nil {
		oldTab.SetActive(false)
	}
	if activate {
		ta.SetActive(true)
	}
}

func registerPassiveTabNamed(name string, onActivate, onDeactivate func()) *tabActive {
	tab := newTabActive(false, 0, nil)
	tab.onActivate = onActivate
	tab.onDeactivate = onDeactivate
	registerTabNamed(name, tab)
	return tab
}

func getTabByName(name string) *tabActive {
	allTabsMu.Lock()
	defer allTabsMu.Unlock()
	return tabsByName[name]
}

func DeactivateAllTabs() {
	allTabsMu.Lock()
	activeTabName = ""
	defer allTabsMu.Unlock()
	for _, ta := range allTabs {
		ta.SetActive(false)
	}
}

func ActivateTabByIndex(idx int) {
	allTabsMu.Lock()
	defer allTabsMu.Unlock()
	if idx >= 0 && idx < len(allTabs) {
		allTabs[idx].SetActive(true)
	}
}

func ActivateTabByName(name string) {
	allTabsMu.Lock()
	activeTabName = name
	defer allTabsMu.Unlock()
	for _, ta := range allTabs {
		ta.SetActive(false)
	}
	if ta, ok := tabsByName[name]; ok {
		ta.SetActive(true)
	}
}

func StopAllTabs() {
	allTabsMu.Lock()
	defer allTabsMu.Unlock()
	for _, ta := range allTabs {
		ta.Stop()
	}
	allTabs = nil
	tabsByName = make(map[string]*tabActive)
	activeTabName = ""
}

func Shutdown(shutdownWSL bool) error {
	StopAllTabs()
	wsl.Shutdown()
	if shutdownWSL {
		return wsl.ShutdownWSL()
	}
	return nil
}

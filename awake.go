package main

import (
	"fmt"
	"time"
)

var keepAwake = func() {}

// stayAwake resets the system idle timer only while data is moving.
func stayAwake() {
	last := int64(-1)
	for {
		now := sent.Load() + received.Load()
		busy := downloading()
		if (busy || last >= 0 && now != last) && !currentSettings().AllowSleep {
			keepAwake()
		}
		last = now
		time.Sleep(30 * time.Second)
	}
}

// changeSettings edits and saves network settings outside the main window.
func changeSettings(f func(*netSettings)) {
	settingsMu.Lock()
	defer settingsMu.Unlock()
	c := currentSettings()
	f(&c)
	if validSettings(c) && storeSettings(c) == nil {
		applySettings(c)
		go refreshSeeds()
		go startHelper()
	}
}

// trayItem is one entry of the tray menu. A nil Run shows plain text.
type trayItem struct {
	Label   string
	Checked bool
	Run     func()
}

var trayRates struct {
	at       time.Time
	up, down int64
	text     string
}

func trayItems() []trayItem {
	c := currentSettings()
	now, up, down := time.Now(), sent.Load(), received.Load()
	if d := now.Sub(trayRates.at).Seconds(); d > 1 {
		if d < 120 {
			trayRates.text = fmt.Sprintf("Average since last look: up %s, down %s", mbps(max(0, float64(up-trayRates.up)/d)), mbps(max(0, float64(down-trayRates.down)/d)))
		} else {
			trayRates.text = "Open again for current speeds"
		}
		trayRates.at, trayRates.up, trayRates.down = now, up, down
	}
	items := []trayItem{{Label: trayRates.text}, {Label: "Gaming mode", Checked: c.Gaming, Run: func() { changeSettings(func(c *netSettings) { c.Gaming = !c.Gaming }) }}}
	for _, v := range []float64{0, 10, 25, 50} {
		label := "Upload limit: none"
		if v > 0 {
			label = fmt.Sprintf("Upload limit: %.0f Mbps", v)
		}
		items = append(items, trayItem{label, c.UploadMbps == v, func() { changeSettings(func(c *netSettings) { c.UploadMbps = v }) }})
	}
	busy := downloading()
	if busy {
		items = append(items, trayItem{Label: "Pause downloads", Run: pauseDownloads})
	} else {
		queue.Lock()
		waiting := queue.Paused && len(queue.Items) > 0
		queue.Unlock()
		if waiting {
			items = append(items, trayItem{Label: "Resume download queue", Run: func() {
				queue.Lock()
				queue.Paused = false
				saveQueue()
				queue.Unlock()
				runQueue()
			}})
		}
	}
	if c.Swarm {
		items = append(items, trayItem{"Keep seeding", c.KeepSeeding, func() { changeSettings(func(c *netSettings) { c.KeepSeeding = !c.KeepSeeding }) }})
	}
	return items
}

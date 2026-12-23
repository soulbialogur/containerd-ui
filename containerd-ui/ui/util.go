package ui

import "fyne.io/fyne/v2"

func safeUI(f func()) {
	fyne.Do(f)
}

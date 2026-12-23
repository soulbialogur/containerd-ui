package ui

import (
	"context"
	"errors"
	"image/color"
	"reflect"
	"testing"

	"containerd-ui/wsl"
	"fyne.io/fyne/v2/test"
)

func TestContainerRowCheckboxSelectionHasDistinctTint(t *testing.T) {
	app := test.NewApp()
	defer app.Quit()
	unselected := color.NRGBAModel.Convert(containerRowSelectionColor(false)).(color.NRGBA)
	selected := color.NRGBAModel.Convert(containerRowSelectionColor(true)).(color.NRGBA)
	if unselected.A != 0 {
		t.Fatalf("unselected row alpha = %d, want transparent", unselected.A)
	}
	if selected.A == 0 {
		t.Fatal("checkbox-selected row should have a visible tint")
	}
}

func TestRunContainerOperationsDoesNotStartWorkAfterCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	calls := 0

	err := runContainerOperations(ctx, []wsl.Container{{ID: "one"}}, func(context.Context, string) error {
		calls++
		return nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("runContainerOperations error = %v, want context.Canceled", err)
	}
	if calls != 0 {
		t.Fatalf("operation called %d times after cancellation, want 0", calls)
	}
}

func TestRunContainerOperationsPropagatesInFlightCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	calls := 0
	err := runContainerOperations(ctx, []wsl.Container{{ID: "one"}}, func(ctx context.Context, _ string) error {
		calls++
		cancel()
		return ctx.Err()
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("runContainerOperations error = %v, want context.Canceled", err)
	}
	if calls != 1 {
		t.Fatalf("operation called %d times, want 1", calls)
	}
}

func TestTableDataSortsByIDNameImageStatusAndPorts(t *testing.T) {
	tests := []struct {
		name    string
		field   containerSortField
		rows    []wsl.Container
		wantIDs []string
	}{
		{
			name:  "id",
			field: sortByID,
			rows: []wsl.Container{
				{ID: "z", Name: "Zulu"},
				{ID: "a", Name: "Alpha"},
			},
			wantIDs: []string{"a", "z"},
		},
		{
			name:  "name",
			field: sortByName,
			rows: []wsl.Container{
				{ID: "a", Name: "Zulu"},
				{ID: "z", Name: "Alpha"},
			},
			wantIDs: []string{"z", "a"},
		},
		{
			name:  "image",
			field: sortByImage,
			rows: []wsl.Container{
				{ID: "z", Image: "z-image"},
				{ID: "a", Image: "a-image"},
			},
			wantIDs: []string{"a", "z"},
		},
		{
			name:  "status",
			field: sortByStatus,
			rows: []wsl.Container{
				{ID: "running", Status: "running"},
				{ID: "stopped", Status: "exited"},
			},
			wantIDs: []string{"stopped", "running"},
		},
		{
			name:  "ports",
			field: sortByPorts,
			rows: []wsl.Container{
				{ID: "z", Ports: "8080:80"},
				{ID: "a", Ports: "3000:3000"},
			},
			wantIDs: []string{"a", "z"},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			data := newDataTable()
			data.setRows(test.rows)
			if ascending := data.toggleSort(test.field); !ascending {
				t.Fatal("first sort should be ascending")
			}
			assertContainerIDs(t, data.getRows(), test.wantIDs)
		})
	}
}

func TestContainerColumnsLayoutKeepsSelectionNarrowAndUsesAvailableWidth(t *testing.T) {
	const availableWidth = float32(640)
	widths := (containerColumnsLayout{}).columnWidths(availableWidth)
	if len(widths) != 6 {
		t.Fatalf("column count = %d, want 6", len(widths))
	}
	if widths[0] != containerSelectionColumnWidth {
		t.Fatalf("selection column width = %v, want %v", widths[0], containerSelectionColumnWidth)
	}

	totalWidth := float32(containerColumnsGap * 5)
	for _, width := range widths {
		totalWidth += width
	}
	if totalWidth < availableWidth-0.01 || totalWidth > availableWidth+0.01 {
		t.Fatalf("columns and gaps occupy %v, want available width %v", totalWidth, availableWidth)
	}
	if widths[3] <= widths[4] {
		t.Fatalf("image column width = %v, status column width = %v; want image wider", widths[3], widths[4])
	}
}

func TestTableDataTogglesSortAndPreservesItOnRefresh(t *testing.T) {
	data := newDataTable()
	data.setRows([]wsl.Container{
		{ID: "c", Name: "Charlie"},
		{ID: "a", Name: "Alpha"},
		{ID: "b", Name: "Bravo"},
	})
	data.toggleSort(sortByName)

	data.setRows([]wsl.Container{
		{ID: "b", Name: "Bravo"},
		{ID: "c", Name: "Charlie"},
		{ID: "a", Name: "Alpha"},
	})
	assertContainerIDs(t, data.getRows(), []string{"a", "b", "c"})

	if ascending := data.toggleSort(sortByName); ascending {
		t.Fatal("second click on the same column should sort descending")
	}
	rows := data.getRows()
	assertContainerIDs(t, rows, []string{"c", "b", "a"})
	for index, row := range rows {
		if got, ok := data.getIndex(row.ID); !ok || got != index {
			t.Fatalf("getIndex(%q) = (%d, %t), want (%d, true)", row.ID, got, ok, index)
		}
	}
}

func TestRunningContainersExcludesStoppedRows(t *testing.T) {
	rows := runningContainers([]wsl.Container{
		{ID: "running", Status: "running"},
		{ID: "up", Status: "Up 5 minutes"},
		{ID: "stopped", Status: "exited"},
	})
	assertContainerIDs(t, rows, []string{"running", "up"})
}

func TestSelectedContainersUsesCheckedIDsAndFallsBackToSingleSelection(t *testing.T) {
	rows := []wsl.Container{
		{ID: "one"},
		{ID: "two"},
		{ID: "three"},
	}

	selected := selectedContainersFromRows(rows, map[string]struct{}{"three": {}, "one": {}}, "two")
	assertContainerIDs(t, selected, []string{"one", "three"})

	selected = selectedContainersFromRows(rows, nil, "two")
	assertContainerIDs(t, selected, []string{"two"})

	if selected := selectedContainersFromRows(rows, nil, "missing"); len(selected) != 0 {
		t.Fatalf("selection for missing ID = %v, want no selected containers", selected)
	}
}

func TestStoppedContainersExcludesRunningRows(t *testing.T) {
	rows := stoppedContainers([]wsl.Container{
		{ID: "running", Status: "running"},
		{ID: "up", Status: "Up 5 minutes"},
		{ID: "stopped", Status: "exited"},
	})
	assertContainerIDs(t, rows, []string{"stopped"})
}

func TestSizeSortValueComparesHumanReadableUnits(t *testing.T) {
	tests := []struct {
		value string
		want  float64
		ok    bool
	}{
		{value: "1 KB", want: 1024, ok: true},
		{value: "1.5 MiB", want: 1.5 * 1024 * 1024, ok: true},
		{value: "2.25 GB", want: 2.25 * 1024 * 1024 * 1024, ok: true},
		{value: "...", ok: false},
	}
	for _, test := range tests {
		got, ok := sizeSortValue(test.value)
		if ok != test.ok || (ok && got != test.want) {
			t.Errorf("sizeSortValue(%q) = (%v, %t), want (%v, %t)", test.value, got, ok, test.want, test.ok)
		}
	}
}

func assertContainerIDs(t *testing.T, rows []wsl.Container, want []string) {
	t.Helper()
	got := make([]string, len(rows))
	for index, row := range rows {
		got[index] = row.ID
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("container IDs = %v, want %v", got, want)
	}
}

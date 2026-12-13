package ui

import (
	"embed"
	"sync"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/sfsymbols"
	mui "github.com/egoist/mygo/ui"
)

//go:embed assets/icons/*.svg
var embeddedIconFS embed.FS

// IconID identifies a unified icon backed by a native Apple SF Symbol and a
// pre-parsed embedded Lucide-style monochrome SVG fallback.
type IconID string

const (
	// Theme Sliding Capsule (12-13px)
	IconThemeAuto  IconID = "theme_auto"
	IconThemeLight IconID = "theme_light"
	IconThemeDark  IconID = "theme_dark"

	// Flyout Header & Search (13-14px)
	IconRefresh     IconID = "refresh"
	IconSearch      IconID = "search"
	IconClearCircle IconID = "clear_circle"
	IconWarning     IconID = "warning"

	// Watchlist Row Actions, Search Actions & Status (12-13px)
	IconPin          IconID = "pin"
	IconPinFill      IconID = "pin_fill"
	IconChevronUp    IconID = "chevron_up"
	IconChevronDown  IconID = "chevron_down"
	IconChevronRight IconID = "chevron_right"
	IconBell         IconID = "bell"
	IconBellFill     IconID = "bell_fill"
	IconClose        IconID = "close"
	IconPlus         IconID = "plus"
	IconCheck        IconID = "check"

	// Converter (13-14px)
	IconSwap IconID = "swap"

	// Settings Floating Sidebar & Controls (14-15px)
	IconGeneral   IconID = "general"
	IconMenuBar   IconID = "menu_bar"
	IconNetwork   IconID = "network"
	IconData      IconID = "data"
	IconBolt      IconID = "bolt"
	IconExport    IconID = "export"
	IconImport    IconID = "import"
	IconTrash     IconID = "trash"
	IconKeyboard  IconID = "keyboard"
	IconPower     IconID = "power"
	IconTrayChart IconID = "tray_chart"
)

type iconSpec struct {
	sfName string
	file   string
	svg    *mui.SVG
}

var iconRegistry = map[IconID]*iconSpec{
	IconThemeAuto:    {sfName: "circle.lefthalf.filled", file: "theme-auto.svg"},
	IconThemeLight:   {sfName: "sun.max", file: "sun.svg"},
	IconThemeDark:    {sfName: "moon.stars", file: "moon.svg"},
	IconRefresh:      {sfName: "arrow.clockwise", file: "refresh.svg"},
	IconSearch:       {sfName: "magnifyingglass", file: "search.svg"},
	IconClearCircle:  {sfName: "xmark.circle.fill", file: "x-circle.svg"},
	IconWarning:      {sfName: "exclamationmark.triangle.fill", file: "alert-triangle.svg"},
	IconPin:          {sfName: "pin", file: "pin.svg"},
	IconPinFill:      {sfName: "pin.fill", file: "pin-fill.svg"},
	IconChevronUp:    {sfName: "chevron.up", file: "chevron-up.svg"},
	IconChevronDown:  {sfName: "chevron.down", file: "chevron-down.svg"},
	IconChevronRight: {sfName: "chevron.right", file: "chevron-right.svg"},
	IconBell:         {sfName: "bell", file: "bell.svg"},
	IconBellFill:     {sfName: "bell.fill", file: "bell-fill.svg"},
	IconClose:        {sfName: "xmark", file: "x.svg"},
	IconPlus:         {sfName: "plus", file: "plus.svg"},
	IconCheck:        {sfName: "checkmark", file: "check.svg"},
	IconSwap:         {sfName: "arrow.left.arrow.right", file: "arrow-left-right.svg"},
	IconGeneral:      {sfName: "gearshape", file: "settings.svg"},
	IconMenuBar:      {sfName: "menubar.rectangle", file: "menubar.svg"},
	IconNetwork:      {sfName: "network", file: "globe.svg"},
	IconData:         {sfName: "externaldrive", file: "database.svg"},
	IconBolt:         {sfName: "bolt", file: "zap.svg"},
	IconExport:       {sfName: "square.and.arrow.up", file: "upload.svg"},
	IconImport:       {sfName: "square.and.arrow.down", file: "download.svg"},
	IconTrash:        {sfName: "trash", file: "trash.svg"},
	IconKeyboard:     {sfName: "keyboard", file: "keyboard.svg"},
	IconPower:        {sfName: "power", file: "power.svg"},
	IconTrayChart:    {sfName: "chart.line.uptrend.xyaxis", file: "tray-chart.svg"},
}

func init() {
	for id, spec := range iconRegistry {
		data, err := embeddedIconFS.ReadFile("assets/icons/" + spec.file)
		if err != nil {
			panic("stocksF: missing embedded icon " + string(id) + ": " + err.Error())
		}
		spec.svg = mui.MustParseSVG(data)
	}
}

// RenderIcon draws an Apple SF Symbol on macOS (Medium weight, natural optical
// proportions) with a pre-parsed monochrome SVG fallback everywhere else.
func RenderIcon(c *mui.Context, id IconID, size float32, color mui.Color) sfsymbols.SymbolElement {
	spec := iconRegistry[id]
	return sfsymbols.Symbol(c, spec.sfName).
		Size(size).
		Weight(sfsymbols.Medium).
		Color(color).
		Natural().
		Fallback(spec.svg)
}

// PaintIcon draws the pre-parsed monochrome SVG onto p fitted inside r.
func PaintIcon(p *mui.Painter, id IconID, r mui.Rect, color mui.Color) {
	if spec := iconRegistry[id]; spec != nil && spec.svg != nil {
		p.Icon(spec.svg, r, color)
	}
}

// iconSVG returns the pre-parsed *mui.SVG for id.
func iconSVG(id IconID) *mui.SVG {
	if spec := iconRegistry[id]; spec != nil {
		return spec.svg
	}
	return nil
}

var (
	menuIconMu    sync.Mutex
	menuIconCache = map[IconID]*mygo.MenuIcon{}
)

// menuIconFor lazily builds and caches a macOS template *mygo.MenuIcon from
// the embedded monochrome SVG so native right-click menus tint cleanly.
func menuIconFor(id IconID) *mygo.MenuIcon {
	menuIconMu.Lock()
	defer menuIconMu.Unlock()
	if icon, ok := menuIconCache[id]; ok {
		return icon
	}
	svg := iconSVG(id)
	if svg == nil {
		return nil
	}
	icon, err := mygo.NewMenuIconSVG(svg, true)
	if err != nil {
		return nil
	}
	menuIconCache[id] = icon
	return icon
}

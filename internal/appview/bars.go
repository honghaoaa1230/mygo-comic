package appview

import (
	"fmt"

	"github.com/egoist/mygo/plugins/glass"
	"github.com/egoist/mygo/plugins/sfsymbols"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"mygo-comic/internal/model"
)

func svgIcon(body string) *ui.SVG {
	return ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.45" stroke-linecap="round" stroke-linejoin="round">` + body + `</svg>`))
}

var (
	iconSidebar     = svgIcon(`<rect x="2" y="2.5" width="12" height="11" rx="2"/><path d="M6 2.5v11"/>`)
	iconClose       = svgIcon(`<path d="M4 4l8 8M12 4l-8 8"/>`)
	iconPlus        = svgIcon(`<path d="M8 3v10M3 8h10"/>`)
	iconMinus       = svgIcon(`<path d="M3.5 8h9"/>`)
	iconNewWindow   = svgIcon(`<rect x="2" y="3" width="10" height="9" rx="1.8"/><path d="M11 10.5h3.5M12.75 8.75v3.5"/>`)
	iconSettings    = svgIcon(`<circle cx="8" cy="8" r="2.2"/><path d="M8 2.2v1.3M8 12.5v1.3M3.9 3.9l.9.9M11.2 11.2l.9.9M2.2 8h1.3M12.5 8h1.3M3.9 12.1l.9-.9M11.2 4.8l.9-.9"/>`)

	// Reading mode icons (single / double / vertical scroll)
	iconModeSingle = svgIcon(`<rect x="3.5" y="2" width="9" height="12" rx="1.8"/>`)
	iconModeDouble = svgIcon(`<rect x="1.5" y="2.5" width="5.8" height="11" rx="1.4"/><rect x="8.7" y="2.5" width="5.8" height="11" rx="1.4"/>`)
	iconModeScroll = svgIcon(`<rect x="3.5" y="1.7" width="9" height="5.2" rx="1.3"/><rect x="3.5" y="9.1" width="9" height="5.2" rx="1.3"/>`)

	// Reading direction icons (LTR / RTL)
	iconDirLTR = svgIcon(`<path d="M2.5 8h10.5M9.5 4.5L13 8l-3.5 3.5"/><path d="M2.5 4.5v7"/>`)
	iconDirRTL = svgIcon(`<path d="M13.5 8H3M6.5 4.5L3 8l3.5 3.5"/><path d="M13.5 4.5v7"/>`)

	// Fit mode icons (contain / width / height / original 1:1)
	iconFitContain  = svgIcon(`<path d="M2.5 5.5V3.5a1 1 0 0 1 1-1h2M10.5 2.5h2a1 1 0 0 1 1 1v2M13.5 10.5v2a1 1 0 0 1-1 1h-2M5.5 13.5h-2a1 1 0 0 1-1-1v-2"/>`)
	iconFitWidth    = svgIcon(`<path d="M2 3v10M14 3v10M4.5 8h7M6.5 6L4.5 8l2 2M9.5 6l2 2-2 2"/>`)
	iconFitHeight   = svgIcon(`<path d="M3 2h10M3 14h10M8 4.5v7M6 6.5L8 4.5l2 2M6 9.5l2 2 2-2"/>`)
	iconFitOriginal = svgIcon(`<path d="M3.5 5.2L5 4v8M10.5 5.2L12 4v8"/><circle cx="8" cy="6.4" r="0.65" fill="currentColor" stroke="none"/><circle cx="8" cy="9.8" r="0.65" fill="currentColor" stroke="none"/>`)

	// Rotate 90° clockwise
	iconRotateCW = svgIcon(`<path d="M13 8a5 5 0 1 1-1.45-3.55L13 6"/><path d="M13 2.8V6H9.8"/>`)
)

var (
	topBarStyle = s.Of(
		s.Width(s.Fill),
		s.Height(46),
		s.NoShrink(true),
		s.Direction(s.Horizontal),
		s.Align(s.Center),
		s.Gap(8),
		s.Background(s.Palette.Surface),
		s.BorderWidth(0, 0, 1, 0),
		s.BorderColor(s.Palette.Border),
	)

	glassIconBtnStyle = s.Of(
		s.Width(32),
		s.Height(30),
		s.Radius(15),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.NoShrink(true),
		s.Cursor(s.CursorPointer),
	)

	toolbarToolBtnStyle = s.Of(
		s.Width(28),
		s.Height(28),
		s.Radius(8),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.NoShrink(true),
		s.Cursor(s.CursorPointer),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
		s.Pressed(s.Background(s.Palette.SurfacePressed)),
	)

	toolbarToolActiveStyle = s.Of(
		s.Background(s.Palette.Accent.Alpha(0.14)),
		s.Hover(s.Background(s.Palette.Accent.Alpha(0.20))),
	)

	toolbarZoomClusterStyle = s.Of(
		s.Direction(s.Horizontal),
		s.Align(s.Center),
		s.Height(28),
		s.Radius(8),
		s.Padding(0, 2),
		s.Gap(1),
		s.NoShrink(true),
		s.Background(s.LightDark(s.RGBA(0, 0, 0, 0.04), s.RGBA(255, 255, 255, 0.06))),
	)

	toolbarZoomStepBtnStyle = s.Of(
		s.Width(22),
		s.Height(24),
		s.Radius(6),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.NoShrink(true),
		s.Cursor(s.CursorPointer),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
		s.Pressed(s.Background(s.Palette.SurfacePressed)),
	)

	toolbarZoomResetBtnStyle = s.Of(
		s.Height(24),
		s.Padding(0, 5),
		s.Radius(6),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.NoShrink(true),
		s.Cursor(s.CursorPointer),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
		s.Pressed(s.Background(s.Palette.SurfacePressed)),
	)

	toolbarDividerStyle = s.Of(
		s.Width(1),
		s.Height(16),
		s.NoShrink(true),
		s.Background(s.Palette.Border),
		s.Margin(0, 2),
	)

	tabStripStyle = s.Of(
		s.Direction(s.Horizontal),
		s.Align(s.Center),
		s.Gap(4),
		s.Height(34),
		s.Shrink(1),
		s.MinWidth(0),
		s.Overflow(s.ScrollX),
	)

	tabPillBaseStyle = s.Of(
		s.Direction(s.Horizontal),
		s.Align(s.Center),
		s.Height(30),
		s.Radius(16),
		s.Padding(0, 10),
		s.Gap(6),
		s.NoShrink(true),
		s.Cursor(s.CursorPointer),
	)

	tabPillInactiveStyle = s.Of(
		s.Background(s.LightDark(s.RGBA(0, 0, 0, 0.045), s.RGBA(255, 255, 255, 0.07))),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
	)

	tabTitleBaseStyle = s.Of(
		s.FontSize(12.5),
		s.SingleLine(true),
		s.MaxWidth(170),
		s.TextColor(s.Palette.TextMuted),
	)

	tabTitleActiveStyle = s.Of(
		s.FontWeight(s.Bold),
		s.TextColor(s.Palette.Text),
	)

	tabCloseBtnStyle = s.Of(
		s.Width(18),
		s.Height(18),
		s.Radius(9),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.NoShrink(true),
		s.Cursor(s.CursorPointer),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
	)

	bottomBarWrapStyle = s.Of(
		s.Width(s.Fill),
		s.Height(22),
		s.NoShrink(true),
		s.Padding(0, 14),
		s.Direction(s.Horizontal),
		s.Align(s.Center),
		s.Gap(8),
	)

	pageCounterStyle = s.Of(
		s.FontSize(10.5),
		s.FontFeatures("tnum"),
		s.TextColor(s.Palette.TextMuted),
		s.SingleLine(true),
		s.NoShrink(true),
		s.TextAlign(s.End),
	)

	slimTrackIdleStyle = s.Of(
		s.Grow(1),
		s.Height(2),
		s.Radius(1),
		s.Background(s.Palette.Text.Alpha(0.22)),
	)
)

func glassIconButton(symbolName string, size float32, fallback *ui.SVG, label, tooltip string, onClick func()) ui.Element {
	return ui.Box().
		Style(glassIconBtnStyle).
		Role(ui.RoleButton).
		Focusable().
		Label(label).
		Tooltip(tooltip).
		Material(glass.Glass{Interactive: true}).
		OnClick(onClick).
		Children(func() {
			sfsymbols.Symbol(symbolName).
				Size(size).
				Color(s.Palette.Text).
				Weight(sfsymbols.Medium).
				Fallback(fallback)
		})
}

func (ws *WindowState) renderTopBar() {
	c := ui.Current()
	titleBar := c.TitleBar()

	ui.Row().
		DragWindow().
		Style(topBarStyle, s.Dynamic(func() s.Attr {
			b := titleBar.Get()
			leftPad := float32(12)
			if b.Left > 0 {
				leftPad = b.Left + 10
			}
			rightPad := max(b.Right+12, 12)
			return s.Padding(0, rightPad, 0, leftPad)
		})).
		Children(func() {
			// Left group: sidebar toggle glass pill button.
			glassIconButton("sidebar.left", 15, iconSidebar, "切换侧栏", "切换侧栏 (B)", ws.ToggleSidebar)

			// Center scrollable tab strip + new tab button.
			ui.Row().
				Style(tabStripStyle).
				Scrollbars(false).
				Children(func() {
					ui.For(ws.Tabs, func(t *TabState) int { return t.ID }, func(t *TabState) {
						isActive := func() bool { return ws.ActiveTabID.Get() == t.ID }

						ui.Row().
							Style(
								tabPillBaseStyle,
								s.When(func() bool { return !isActive() }, tabPillInactiveStyle),
							).
							Role(ui.RoleTab).
							Selected(isActive).
							Focusable().
							Label(t.Title).
							Tooltip(t.Title).
							MaterialFunc(func() ui.Material {
								if isActive() {
									return glass.Glass{Interactive: true}
								}
								return nil
							}).
							OnClick(func() { ws.SelectTab(t.ID) }).
							Children(func() {
								ui.Text(t.Title).Style(
									tabTitleBaseStyle,
									s.When(isActive, tabTitleActiveStyle),
								)
								ui.Box().
									Style(tabCloseBtnStyle).
									Role(ui.RoleButton).
									Focusable().
									Label("关闭标签页").
									Tooltip("关闭标签页 (⌘W)").
									OnClick(func() { ws.CloseTab(t.ID) }).
									Children(func() {
										sfsymbols.Symbol("xmark").
											Size(10).
											Color(s.Palette.TextMuted).
											Weight(sfsymbols.Semibold).
											Fallback(iconClose)
									})
							})
					})
				})

			glassIconButton("plus", 13, iconPlus, "新建标签页", "新建标签页 (⌘T)", func() {
				ws.NewTab("", "", "")
			})

			// Draggable spacer so the window moves smoothly from empty titlebar space.
			ui.Box().Style(s.Grow(1), s.MinWidth(16), s.Height(46)).DragWindow()

			// Right group: quick reading controls + window/settings buttons.
			ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(4), s.NoShrink(true)).Children(func() {
				ws.renderTopReadingControls()

				ui.Box().Style(toolbarDividerStyle)

				glassIconButton("macwindow.badge.plus", 14, iconNewWindow, "新建窗口", "新建窗口 (⌘N)", func() {
					if ws.App == nil || ws.App.OpenWindowFn == nil {
						return
					}
					var serverID, dirPath string
					if tab := ws.PeekActiveTab(); tab != nil {
						serverID = tab.ServerID.Peek()
						dirPath = tab.DirPath.Peek()
					}
					ws.App.OpenWindowFn(serverID, dirPath, "")
				})

				glassIconButton("gearshape", 14, iconSettings, "设置", "设置 (⌘,)", func() {
					ws.SettingsOpen.Set(true)
				})
			})
		})
}

func (ws *WindowState) setViewMode(mode string) {
	if mode == ws.App.Prefs.Peek().ViewMode {
		return
	}
	ws.App.UpdatePrefs(func(p *model.UserPrefs) {
		p.ViewMode = mode
	})
	if tab := ws.PeekActiveTab(); tab != nil && tab.Book.Peek() != nil {
		cur := tab.CurrentPage.Peek()
		total := tab.TotalPages.Peek()
		if mode == "double" && total >= 2 && cur >= total-1 {
			cur = total - 2
		}
		if mode != "double" {
			tab.SecondaryMedia.Set(nil)
		}
		tab.GoToPage(cur)
	}
}

func (ws *WindowState) cycleViewMode() {
	switch ws.App.Prefs.Peek().ViewMode {
	case "double":
		ws.setViewMode("scroll")
	case "scroll":
		ws.setViewMode("single")
	default:
		ws.setViewMode("double")
	}
}

func (ws *WindowState) toggleMangaRTL() {
	ws.App.UpdatePrefs(func(p *model.UserPrefs) {
		p.MangaRTL = !p.MangaRTL
	})
	if tab := ws.PeekActiveTab(); tab != nil {
		ws.SyncSliderFromTab(tab)
	}
}

func (ws *WindowState) setFitMode(mode string) {
	mode = fitModeOrDefault(mode)
	if mode == fitModeOrDefault(ws.App.Prefs.Peek().FitMode) {
		return
	}
	ws.App.UpdatePrefs(func(p *model.UserPrefs) {
		p.FitMode = mode
	})
}

func (ws *WindowState) cycleFitMode() {
	switch fitModeOrDefault(ws.App.Prefs.Peek().FitMode) {
	case "contain":
		ws.setFitMode("width")
	case "width":
		ws.setFitMode("height")
	case "height":
		ws.setFitMode("original")
	default:
		ws.setFitMode("contain")
	}
}

func (ws *WindowState) renderTopReadingControls() {
	// 1. Reading mode toggle (single / double / scroll)
	ui.ButtonBase().
		Label("切换阅读模式").
		Tooltip(func() string {
			switch ws.App.Prefs.Get().ViewMode {
			case "double":
				return "阅读模式：双页（点击切换条漫，右键选择）"
			case "scroll":
				return "阅读模式：条漫（点击切换单页，右键选择）"
			default:
				return "阅读模式：单页（点击切换双页，右键选择）"
			}
		}).
		Style(toolbarToolBtnStyle).
		OnClick(ws.cycleViewMode).
		ContextMenu(func(m *ui.Menu) {
			m.Item("单页").OnClick(func() { ws.setViewMode("single") })
			m.Item("双页").OnClick(func() { ws.setViewMode("double") })
			m.Item("条漫").OnClick(func() { ws.setViewMode("scroll") })
		}).
		Children(func() {
			ui.Dynamic(func() {
				ic := iconModeSingle
				switch ws.App.Prefs.Get().ViewMode {
				case "double":
					ic = iconModeDouble
				case "scroll":
					ic = iconModeScroll
				}
				ui.Icon(ic).Style(s.Width(15), s.Height(15), s.TextColor(s.Palette.Text))
			})
		})

	// 2. Manga RTL direction toggle
	isRTL := func() bool { return ws.App.Prefs.Get().MangaRTL }
	ui.ButtonBase().
		Label("切换日漫方向").
		Tooltip(func() string {
			if ws.App.Prefs.Get().MangaRTL {
				return "日漫方向：从右到左（点击切换从左到右）"
			}
			return "阅读方向：从左到右（点击切换日漫方向）"
		}).
		Style(toolbarToolBtnStyle, s.When(isRTL, toolbarToolActiveStyle)).
		OnClick(ws.toggleMangaRTL).
		Children(func() {
			ui.Dynamic(func() {
				if ws.App.Prefs.Get().MangaRTL {
					ui.Icon(iconDirRTL).Style(s.Width(15), s.Height(15), s.TextColor(s.Palette.Accent))
					return
				}
				ui.Icon(iconDirLTR).Style(s.Width(15), s.Height(15), s.TextColor(s.Palette.Text))
			})
		})

	// 3. Fit mode toggle (contain / width / height / original)
	ui.ButtonBase().
		Label("切换画面适应").
		Tooltip(func() string {
			cur := fitModeOrDefault(ws.App.Prefs.Get().FitMode)
			return fmt.Sprintf("画面适应：%s（点击切换，右键选择）", fitModeLabel(cur))
		}).
		Style(toolbarToolBtnStyle).
		OnClick(ws.cycleFitMode).
		ContextMenu(func(m *ui.Menu) {
			m.Item("适应窗口").OnClick(func() { ws.setFitMode("contain") })
			m.Item("适应宽度").OnClick(func() { ws.setFitMode("width") })
			m.Item("适应高度").OnClick(func() { ws.setFitMode("height") })
			m.Item("原始尺寸").OnClick(func() { ws.setFitMode("original") })
		}).
		Children(func() {
			ui.Dynamic(func() {
				ic := iconFitContain
				switch fitModeOrDefault(ws.App.Prefs.Get().FitMode) {
				case "width":
					ic = iconFitWidth
				case "height":
					ic = iconFitHeight
				case "original":
					ic = iconFitOriginal
				}
				ui.Icon(ic).Style(s.Width(15), s.Height(15), s.TextColor(s.Palette.Text))
			})
		})

	// 4. Compact zoom cluster (- / 100% reset / +)
	isZoomOrRotModified := func() bool {
		tab := ws.ActiveTab()
		if tab == nil {
			return false
		}
		z := tab.Zoom.Get()
		return z < 0.99 || z > 1.01 || tab.Rotation.Get() != 0
	}
	ui.Row().Style(toolbarZoomClusterStyle).Children(func() {
		ui.ButtonBase().
			Label("缩小").
			Tooltip("缩小").
			Style(toolbarZoomStepBtnStyle).
			OnClick(func() {
				tab := ws.PeekActiveTab()
				if tab == nil {
					return
				}
				next := clampZoom(tab.Zoom.Peek() - 0.15)
				tab.Zoom.Set(next)
				if next <= 1.01 {
					tab.PanOffset.Set(ui.Point{})
				}
			}).
			Children(func() {
				ui.Icon(iconMinus).Style(s.Width(12), s.Height(12), s.TextColor(s.Palette.Text))
			})

		ui.ButtonBase().
			Label("重置缩放与旋转").
			Tooltip("点击重置缩放与旋转").
			Style(toolbarZoomResetBtnStyle).
			OnClick(func() {
				tab := ws.PeekActiveTab()
				if tab == nil {
					return
				}
				tab.Zoom.Set(1.0)
				tab.Rotation.Set(0)
				tab.PanOffset.Set(ui.Point{})
			}).
			Children(func() {
				ui.Text(func() string {
					tab := ws.ActiveTab()
					if tab == nil {
						return "100%"
					}
					return fmt.Sprintf("%.0f%%", tab.Zoom.Get()*100)
				}).Style(
					s.FontSize(11),
					s.FontFeatures("tnum"),
					s.FontWeight(s.Medium),
					s.SingleLine(true),
					s.TextColor(s.Palette.TextMuted),
					s.When(isZoomOrRotModified, s.TextColor(s.Palette.Accent)),
				)
			})

		ui.ButtonBase().
			Label("放大").
			Tooltip("放大").
			Style(toolbarZoomStepBtnStyle).
			OnClick(func() {
				tab := ws.PeekActiveTab()
				if tab == nil {
					return
				}
				tab.Zoom.Set(clampZoom(tab.Zoom.Peek() + 0.15))
			}).
			Children(func() {
				ui.Icon(iconPlus).Style(s.Width(12), s.Height(12), s.TextColor(s.Palette.Text))
			})
	})

	// 5. Rotate 90° clockwise
	isRotated := func() bool {
		tab := ws.ActiveTab()
		return tab != nil && tab.Rotation.Get() != 0
	}
	ui.ButtonBase().
		Label("旋转 90°").
		Tooltip(func() string {
			tab := ws.ActiveTab()
			if tab != nil && tab.Rotation.Get() != 0 {
				return fmt.Sprintf("旋转 90°（当前 %d°）", tab.Rotation.Get())
			}
			return "顺时针旋转 90°"
		}).
		Style(toolbarToolBtnStyle, s.When(isRotated, toolbarToolActiveStyle)).
		OnClick(func() {
			tab := ws.PeekActiveTab()
			if tab == nil {
				return
			}
			tab.Rotation.Set((tab.Rotation.Peek() + 90) % 360)
		}).
		Children(func() {
			ui.Dynamic(func() {
				col := s.Palette.Text
				if isRotated() {
					col = s.Palette.Accent
				}
				ui.Icon(iconRotateCW).Style(s.Width(14), s.Height(14), s.TextColor(col))
			})
		})
}

type bottomBarState struct {
	tab        *TabState
	tabID      int
	hasBook    bool
	totalPages int
}

func (ws *WindowState) renderBottomBar() {
	ui.DynamicOn(func() bottomBarState {
		t := ws.ActiveTab()
		if t == nil {
			return bottomBarState{}
		}
		b := t.Book.Get()
		total := t.TotalPages.Get()
		return bottomBarState{
			tab:        t,
			tabID:      t.ID,
			hasBook:    b != nil,
			totalPages: total,
		}
	}, func(st bottomBarState) {
		if st.tab == nil || !st.hasBook || st.totalPages <= 0 {
			return
		}

		hovered := ui.NewSignal(false)
		dragging := ui.NewSignal(false)
		isActive := func() bool { return hovered.Get() || dragging.Get() }

		ui.Row().
			Style(bottomBarWrapStyle).
			OnHover(func(in bool) { hovered.Set(in) }).
			Children(func() {
				if st.totalPages > 1 {
					maxVal := float64(st.totalPages - 1)
					sl := ui.SliderBase(ws.SliderValue, 0, maxVal, ui.SliderOptions{Step: 1}).
						Label("阅读进度").
						OnChange(ws.OnSliderChanged).
						Style(s.Grow(1), s.Height(20), s.Padding(0, 6), s.Cursor(s.CursorPointer))

					sl.OnKey(func(ev ui.KeyEvent) bool {
						if ev.Mods != 0 || ws.SettingsOpen.Peek() {
							return false
						}
						return ws.handleReaderNavKey(ev.Key)
					})

					sl.OnPointer(func(ev ui.PointerEvent) {
						switch ev.Kind {
						case ui.PointerPress:
							if ev.Button == 0 {
								dragging.Set(true)
							}
						case ui.PointerRelease, ui.PointerCancel:
							dragging.Set(false)
							ws.ClearNonTextFocus()
						}
					})

					sl.Draw(func(p *ui.Painter, r ui.Rect) {
						const pad = float32(6)
						trackL := r.X + pad
						trackW := max(r.W-pad*2, 1)
						cy := r.Y + r.H/2

						active := hovered.Peek() || dragging.Peek()
						th := float32(2)
						trackColor := s.Palette.Text.Alpha(0.09)
						fillColor := s.Palette.Text.Alpha(0.28)
						if active {
							th = 4
							trackColor = s.Palette.Text.Alpha(0.16)
							fillColor = s.Palette.Accent
						}

						f := float32(max(0, min(ws.SliderValue.Peek()/maxVal, 1)))
						x := trackL + trackW*f

						p.Fill(ui.Rect{X: trackL, Y: cy - th/2, W: trackW, H: th}, trackColor, th/2)

						rtl := ws.App.Prefs.Peek().MangaRTL
						if rtl {
							fw := trackL + trackW - x
							if fw > 0 {
								p.Fill(ui.Rect{X: x, Y: cy - th/2, W: fw, H: th}, fillColor, th/2)
							}
						} else {
							fw := x - trackL
							if fw > 0 {
								p.Fill(ui.Rect{X: trackL, Y: cy - th/2, W: fw, H: th}, fillColor, th/2)
							}
						}

						if active {
							knobD := float32(10)
							if dragging.Peek() {
								knobD = 12
							}
							p.Fill(ui.Rect{X: x - knobD/2, Y: cy - knobD/2, W: knobD, H: knobD}, s.Palette.Accent, knobD/2)
						}
					})

					ui.Effect(func() {
						ws.SliderValue.Get()
						hovered.Get()
						dragging.Get()
						_ = ws.App.Prefs.Get().MangaRTL
						sl.Repaint()
					})
				} else {
					ui.Box().Style(slimTrackIdleStyle)
				}

				ui.Text(func() string {
					cur := st.tab.CurrentPage.Get() + 1
					if cur < 1 {
						cur = 1
					}
					if cur > st.totalPages {
						cur = st.totalPages
					}
					if ws.App.Prefs.Get().ViewMode == "double" && st.tab.SecondaryMedia.Get() != nil && cur < st.totalPages {
						return fmt.Sprintf("%d-%d/%d", cur, cur+1, st.totalPages)
					}
					return fmt.Sprintf("%d/%d", cur, st.totalPages)
				}).Style(
					pageCounterStyle,
					s.Opacity(0.55),
					s.When(isActive, s.Opacity(1), s.TextColor(s.Palette.Text)),
				)
			})
	})
}

package appview

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/egoist/mygo/plugins/glass"
	"github.com/egoist/mygo/plugins/sfsymbols"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"mygo-comic/internal/decode"
	"mygo-comic/internal/model"
)

const (
	minZoom        = 0.5
	maxZoom        = 4.0
	wheelDebounce  = 110 * time.Millisecond
	scrollMaxWidth = 980
	defaultPageAR  = float32(0.72)
)

func clampZoom(z float64) float64 {
	if z < minZoom {
		return minZoom
	}
	if z > maxZoom {
		return maxZoom
	}
	return z
}

func mediaAspect(m *decode.PageMedia) float32 {
	if m == nil {
		return defaultPageAR
	}
	w, h := m.Size()
	if w <= 0 || h <= 0 {
		return defaultPageAR
	}
	return float32(w) / float32(h)
}

func (ws *WindowState) renderCanvas() {
	c := ui.Current()
	winSize := c.Size()
	viewportMemo := ui.NewMemo(func() ui.Size {
		sz := winSize.Get()
		vw := sz.Width
		if ws.SidebarOpen.Get() {
			vw -= ws.SidebarWidth.Get() + 1
		}
		vw -= 32
		vh := sz.Height - 46 - 22 - 16
		if vw < 100 {
			vw = 100
		}
		if vh < 100 {
			vh = 100
		}
		return ui.Size{Width: vw, Height: vh}
	})

	viewModeMemo := ui.NewMemo(func() string {
		m := ws.App.Prefs.Get().ViewMode
		if m == "" {
			return "single"
		}
		return m
	})
	fitModeMemo := ui.NewMemo(func() string {
		f := ws.App.Prefs.Get().FitMode
		if f == "" {
			return "contain"
		}
		return f
	})
	rtlMemo := ui.NewMemo(func() bool {
		return ws.App.Prefs.Get().MangaRTL
	})

	var (
		lastWheelTurn time.Time
		dragging      bool
		moved         bool
		pressWin      ui.Point
		lastWin       ui.Point
		canvas        ui.Element
	)

	canvas = ui.Column().Style(
		s.Width(s.Fill),
		s.Grow(1),
		s.MinHeight(0),
		s.Background(s.Palette.Background),
		s.Overflow(s.Clip),
		s.Align(s.Center),
		s.Justify(s.Center),
	).OnScroll(func(ev ui.ScrollEvent) bool {
		tab := ws.PeekActiveTab()
		if tab == nil || tab.Book.Peek() == nil {
			return false
		}
		ws.ClearNonTextFocus()

		// Cmd / Ctrl + Scroll zooms smoothly in all view modes.
		if ev.Mods&(ui.Cmd|ui.Ctrl) != 0 {
			next := clampZoom(tab.Zoom.Peek() * math.Exp(-float64(ev.DY)*0.004))
			tab.Zoom.Set(next)
			if next <= 1.01 {
				tab.PanOffset.Set(ui.Point{})
			}
			return true
		}

		// Webtoon scroll mode and non-contain fit modes let native ScrollView handle scrolling smoothly.
		prefs := ws.App.Prefs.Peek()
		if prefs.ViewMode == "scroll" || fitModeOrDefault(prefs.FitMode) != "contain" {
			return false
		}

		// Single / double mode: debounced wheel/trackpad page turning.
		if ev.Momentum {
			return true
		}
		if math.Abs(float64(ev.DY)) < 1.0 {
			return true
		}
		now := time.Now()
		if now.Sub(lastWheelTurn) < wheelDebounce {
			return true
		}
		lastWheelTurn = now
		if ev.DY > 0 {
			tab.NextPage()
		} else {
			tab.PrevPage()
		}
		return true
	}).OnPinch(func(p ui.Pinch) {
		tab := ws.PeekActiveTab()
		if tab == nil || tab.Book.Peek() == nil {
			return
		}
		next := clampZoom(tab.Zoom.Peek() * float64(p.Scale))
		tab.Zoom.Set(next)
		if next <= 1.01 {
			tab.PanOffset.Set(ui.Point{})
		}
	}).OnPointer(func(ev ui.PointerEvent) {
		tab := ws.PeekActiveTab()
		switch ev.Kind {
		case ui.PointerPress:
			if ev.Button != 0 {
				return
			}
			pressWin = ev.Window
			lastWin = ev.Window
			moved = false
			dragging = tab != nil && tab.Book.Peek() != nil && tab.Zoom.Peek() > 1.01
		case ui.PointerMove:
			if !moved {
				dx := ev.Window.X - pressWin.X
				dy := ev.Window.Y - pressWin.Y
				if dx*dx+dy*dy > 16 {
					moved = true
				}
			}
			if !dragging || tab == nil || tab.Zoom.Peek() <= 1.01 {
				return
			}
			dx := ev.Window.X - lastWin.X
			dy := ev.Window.Y - lastWin.Y
			lastWin = ev.Window
			cur := tab.PanOffset.Peek()
			tab.PanOffset.Set(ui.Point{X: cur.X + dx, Y: cur.Y + dy})
		case ui.PointerRelease, ui.PointerCancel:
			wasDragging := dragging
			dragging = false
			if ev.Kind != ui.PointerRelease || ev.Button != 0 || wasDragging || moved {
				return
			}
			if tab == nil || tab.Book.Peek() == nil || tab.Zoom.Peek() > 1.01 {
				return
			}
			if ws.App.Prefs.Peek().ViewMode == "scroll" {
				return
			}
			b := canvas.Bounds()
			if b.W <= 0 {
				return
			}
			rtl := ws.App.Prefs.Peek().MangaRTL
			if ev.X < b.W*0.22 {
				if rtl {
					tab.NextPage()
				} else {
					tab.PrevPage()
				}
			} else if ev.X > b.W*0.78 {
				if rtl {
					tab.PrevPage()
				} else {
					tab.NextPage()
				}
			}
		}
	})

	canvas.Children(func() {
		ui.Dynamic(func() {
			tab := ws.ActiveTab()
			if tab == nil {
				ws.renderEmptyCanvasState()
				return
			}

			if tab.BookLoading.Get() {
				ui.Column().Style(s.Align(s.Center), s.Justify(s.Center), s.Gap(10)).Children(func() {
					ui.Spinner().Label("正在加载")
					ui.Text("正在加载…").Style(s.FontSize(14), s.TextColor(s.Palette.TextMuted))
				})
				return
			}

			book := tab.Book.Get()
			bookErr := tab.BookError.Get()

			if book == nil {
				if bookErr != "" {
					renderCanvasError(bookErr, func() {
						tab.BookError.Set("")
						tab.LoadDir(tab.DirPath.Peek(), true)
					})
					return
				}
				ws.renderEmptyCanvasState()
				return
			}

			if bookErr != "" {
				renderCanvasError(bookErr, func() {
					tab.BookError.Set("")
					tab.GoToPage(tab.CurrentPage.Peek())
				})
				return
			}

			viewMode := viewModeMemo.Get()
			fitMode := fitModeMemo.Get()
			if viewMode == "scroll" {
				total := tab.TotalPages.Get()
				if total <= 0 {
					ws.renderEmptyCanvasState()
					return
				}
				overflow := s.Scroll
				if fitMode == "original" || fitMode == "height" {
					overflow = s.ScrollBoth
				}
				ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Overflow(overflow)).Children(func() {
					ui.Column().Style(
						s.MinWidth(s.Fill),
						s.Padding(12, 16, 16, 16),
						s.Gap(6),
						s.Align(s.Center),
					).Children(func() {
						for i := 0; i < total; i++ {
							pageSig := tab.GetScrollPageSignal(i)
							ui.Dynamic(func() {
								media := pageSig.Get()
								if media == nil {
									ui.Box().Style(
										s.Width(s.Fill),
										s.MaxWidth(scrollMaxWidth),
										s.Height(s.Auto),
										s.AspectRatio(defaultPageAR),
									)
									return
								}
								bw, bh := mediaDims(media)
								ar := bw / bh
								switch fitMode {
								case "width":
									renderMediaElement(media, mediaFitContain, 0.5, "",
										s.Dynamic(func() s.Attr {
											vp := viewportMemo.Get()
											return s.Of(s.Width(vp.Width), s.Height(vp.Width/ar), s.NoShrink(true))
										}),
									)
								case "height":
									renderMediaElement(media, mediaFitContain, 0.5, "",
										s.Dynamic(func() s.Attr {
											vp := viewportMemo.Get()
											return s.Of(s.Width(vp.Height*ar), s.Height(vp.Height), s.NoShrink(true))
										}),
									)
								case "original":
									renderMediaElement(media, mediaFitContain, 0.5, "",
										s.Width(bw), s.Height(bh), s.NoShrink(true),
									)
								default:
									ui.Box().Style(
										s.Width(s.Fill),
										s.MaxWidth(scrollMaxWidth),
										s.Align(s.Center),
										s.Justify(s.Center),
									).Children(func() {
										renderMediaElement(media, mediaFitContain, 0.5, "",
											s.Width(s.Fill),
											s.Height(s.Auto),
											s.AspectRatio(ar),
										)
									})
								}
							})
						}
					})
				})
				return
			}

			// Single or double page mode.
			rtl := rtlMemo.Get()

			ui.Column().Style(
				s.Width(s.Fill),
				s.Height(s.Fill),
				s.Padding(10, 16, 6, 16),
				s.Align(s.Center),
				s.Justify(s.Center),
				s.Overflow(s.Clip),
			).Children(func() {
				ui.Column().Style(
					s.Width(s.Fill),
					s.Height(s.Fill),
					s.Align(s.Center),
					s.Justify(s.Center),
					s.Dynamic(func() s.Attr {
						z := float32(tab.Zoom.Get())
						rot := float32(tab.Rotation.Get())
						pan := tab.PanOffset.Get()
						if z == 1 && rot == 0 && pan == (ui.Point{}) {
							return s.Pose(s.Transform{})
						}
						return s.Of(s.Translate(pan.X, pan.Y), s.Scale(z), s.Rotate(rot))
					}),
				).Children(func() {
					ui.Dynamic(func() {
						m1 := tab.PrimaryMedia.Get()
						m2 := tab.SecondaryMedia.Get()
						if m1 == nil {
							if tab.PageLoading.Get() {
								ui.Column().Style(s.Align(s.Center), s.Justify(s.Center), s.Gap(8)).Children(func() {
									ui.Spinner().Label("正在加载页面")
									ui.Text("正在加载…").Style(s.FontSize(13), s.TextColor(s.Palette.TextMuted))
								})
							}
							return
						}

						if viewMode == "double" && m2 != nil {
							left, right := m1, m2
							if rtl {
								left, right = m2, m1
							}
							renderDoubleSpread(left, right, fitMode, viewportMemo)
							return
						}

						renderSinglePage(m1, fitMode, viewportMemo)
					})
				})
			})
		})
	})
}

func (ws *WindowState) renderEmptyCanvasState() {
	ui.Column().Style(
		s.Align(s.Center),
		s.Justify(s.Center),
		s.Gap(12),
		s.Padding(24),
	).Children(func() {
		sfsymbols.Symbol("book.pages").Size(42).Color(s.Palette.TextMuted)
		ui.Text("从左侧选择漫画开始阅读").Style(
			s.FontSize(16),
			s.FontWeight(s.Medium),
			s.TextColor(s.Palette.Text),
		)
		ui.Text("支持本地目录 / WebDAV · ZIP / RAR / 7z / PDF · WebP / GIF 动图").Style(
			s.FontSize(12),
			s.TextColor(s.Palette.TextMuted),
		)
		ui.Row().Style(s.Gap(8), s.Padding(4, 0, 0, 0)).Children(func() {
			ui.Button("打开本地文件夹…").OnClick(ws.OpenLocalFolderDialog)
			ui.Button("打开本地漫画…").OnClick(ws.OpenLocalFileDialog)
		})
		ui.Text("按 B 开关侧栏 · ⌘O 打开本地目录 · ↑ / ↓ 切换章节 · ⌘, 打开设置").Style(
			s.FontSize(11.5),
			s.TextColor(s.Palette.TextMuted),
		)
	})
}

func renderCanvasError(msg string, onRetry func()) {
	ui.Column().Style(
		s.Align(s.Center),
		s.Justify(s.Center),
		s.Gap(12),
		s.Padding(24),
		s.MaxWidth(420),
	).Children(func() {
		sfsymbols.Symbol("exclamationmark.triangle").Size(34).Color(s.Palette.Warning)
		ui.Text(msg).Style(
			s.FontSize(13),
			s.TextColor(s.Palette.TextMuted),
			s.TextAlign(s.Center),
		)
		ui.PrimaryButton("重试").OnClick(onRetry)
	})
}

type mediaFitKind uint8

const (
	mediaFitContain mediaFitKind = iota
	mediaFitHeight
	mediaFitOriginal
)

func paintMediaFrame(p *ui.Painter, bm *ui.Bitmap, r ui.Rect, fit mediaFitKind, objX float32) {
	if bm == nil || r.W <= 0 || r.H <= 0 {
		return
	}
	w, h := bm.Size()
	if w <= 0 || h <= 0 {
		return
	}
	bw, bh := float32(w), float32(h)
	var dw, dh float32
	switch fit {
	case mediaFitOriginal:
		dw, dh = bw, bh
	case mediaFitHeight:
		scale := r.H / bh
		dw, dh = bw*scale, r.H
	default:
		scale := min(r.W/bw, r.H/bh)
		dw, dh = bw*scale, bh*scale
	}
	dst := ui.Rect{
		X: r.X + (r.W-dw)*objX,
		Y: r.Y + (r.H-dh)*0.5,
		W: dw,
		H: dh,
	}
	if dw > r.W+0.5 || dh > r.H+0.5 {
		p.Clip(r, 0, func() {
			p.Image(bm, dst, ui.FillBox)
		})
		return
	}
	p.Image(bm, dst, ui.FillBox)
}

func renderMediaElement(media *decode.PageMedia, fit mediaFitKind, objX float32, label string, attrs ...s.Attr) {
	if media == nil {
		return
	}
	if !media.IsAnimated() && fit != mediaFitHeight {
		uiFit := ui.Contain
		if fit == mediaFitOriginal {
			uiFit = ui.NaturalSize
		}
		el := ui.Image(media.Primary()).Fit(uiFit).ObjectPosition(objX, 0.5).Style(attrs...)
		if label != "" {
			el.Label(label)
		}
		return
	}

	if label == "" && media.IsAnimated() {
		label = "动图页面"
	}
	var started time.Time
	el := ui.Box().
		Role(ui.RoleImage).
		Style(attrs...)
	if label != "" {
		el.Label(label)
	}
	el.Draw(func(p *ui.Painter, r ui.Rect) {
		if !media.IsAnimated() {
			paintMediaFrame(p, media.Primary(), r, fit, objX)
			return
		}
		now := p.Now()
		if started.IsZero() {
			started = now
		}
		bm, nextIn := media.FrameAt(now.Sub(started))
		paintMediaFrame(p, bm, r, fit, objX)
		if nextIn > 0 {
			p.RepaintAfter(nextIn)
		}
	})
}

func mediaDims(m *decode.PageMedia) (float32, float32) {
	if m == nil {
		return 800, 1100
	}
	w, h := m.Size()
	if w <= 0 || h <= 0 {
		return 800, 1100
	}
	return float32(w), float32(h)
}

func renderSinglePage(media *decode.PageMedia, fitMode string, viewport *ui.Memo[ui.Size]) {
	bw, bh := mediaDims(media)
	ar := bw / bh
	label := "单页页面"
	if media.IsAnimated() {
		label = "动图页面"
	}

	switch fitMode {
	case "width":
		// Fill viewport width, scroll vertically if taller than viewport; center vertically when shorter.
		ui.Box().Label("画面滚动区").Style(s.Width(s.Fill), s.Height(s.Fill), s.Overflow(s.Scroll)).Children(func() {
			ui.Column().Style(
				s.Width(s.Fill),
				s.Align(s.Center),
				s.Dynamic(func() s.Attr {
					vp := viewport.Get()
					h := vp.Width / ar
					if h <= vp.Height {
						return s.Of(s.MinHeight(vp.Height), s.Justify(s.Center))
					}
					return s.Justify(s.Start)
				}),
			).Children(func() {
				renderMediaElement(media, mediaFitContain, 0.5, label,
					s.Dynamic(func() s.Attr {
						vp := viewport.Get()
						return s.Of(s.Width(vp.Width), s.Height(vp.Width/ar), s.NoShrink(true))
					}),
				)
			})
		})

	case "height":
		// Fill viewport height, scroll horizontally if wider than viewport; center horizontally when narrower.
		ui.Box().Label("画面滚动区").Style(s.Width(s.Fill), s.Height(s.Fill), s.Overflow(s.ScrollX)).Children(func() {
			ui.Row().Style(
				s.Height(s.Fill),
				s.Align(s.Center),
				s.Dynamic(func() s.Attr {
					vp := viewport.Get()
					w := vp.Height * ar
					if w <= vp.Width {
						return s.Of(s.MinWidth(vp.Width), s.Justify(s.Center))
					}
					return s.Justify(s.Start)
				}),
			).Children(func() {
				renderMediaElement(media, mediaFitContain, 0.5, label,
					s.Dynamic(func() s.Attr {
						vp := viewport.Get()
						return s.Of(s.Width(vp.Height*ar), s.Height(vp.Height), s.NoShrink(true))
					}),
				)
			})
		})

	case "original":
		// Render at exact 1:1 pixel dimensions with 2D scrolling when overflowing, centered when fitting.
		ui.Box().Label("画面滚动区").Style(s.Width(s.Fill), s.Height(s.Fill), s.Overflow(s.ScrollBoth)).Children(func() {
			ui.Column().Style(
				s.Dynamic(func() s.Attr {
					vp := viewport.Get()
					alignH := s.Align(s.Start)
					minW := s.MinWidth(bw)
					if bw <= vp.Width {
						alignH = s.Align(s.Center)
						minW = s.MinWidth(vp.Width)
					}
					alignV := s.Justify(s.Start)
					minH := s.MinHeight(bh)
					if bh <= vp.Height {
						alignV = s.Justify(s.Center)
						minH = s.MinHeight(vp.Height)
					}
					return s.Of(minW, minH, alignH, alignV)
				}),
			).Children(func() {
				renderMediaElement(media, mediaFitContain, 0.5, label,
					s.Width(bw), s.Height(bh), s.NoShrink(true),
				)
			})
		})

	default:
		// Contain: fit completely inside viewport.
		renderMediaElement(media, mediaFitContain, 0.5, label, s.Width(s.Fill), s.Height(s.Fill))
	}
}

func renderDoubleSpread(left, right *decode.PageMedia, fitMode string, viewport *ui.Memo[ui.Size]) {
	wL, hL := mediaDims(left)
	wR, hR := mediaDims(right)
	arL, arR := wL/hL, wR/hR
	const gap = float32(4)

	switch fitMode {
	case "width":
		// Two pages fill full viewport width side by side, scrolling vertically if taller than viewport.
		ui.Box().Label("画面滚动区").Style(s.Width(s.Fill), s.Height(s.Fill), s.Overflow(s.Scroll)).Children(func() {
			ui.Row().Style(
				s.Width(s.Fill),
				s.Gap(gap),
				s.Justify(s.Center),
				s.Dynamic(func() s.Attr {
					vp := viewport.Get()
					halfW := max((vp.Width-gap)/2, 1)
					maxH := max(halfW/arL, halfW/arR)
					if maxH <= vp.Height {
						return s.Of(s.MinHeight(vp.Height), s.Align(s.Center))
					}
					return s.Align(s.Start)
				}),
			).Children(func() {
				renderMediaElement(left, mediaFitContain, 1, "双页左页",
					s.Dynamic(func() s.Attr {
						vp := viewport.Get()
						halfW := max((vp.Width-gap)/2, 1)
						return s.Of(s.Width(halfW), s.Height(halfW/arL), s.NoShrink(true))
					}),
				)
				renderMediaElement(right, mediaFitContain, 0, "双页右页",
					s.Dynamic(func() s.Attr {
						vp := viewport.Get()
						halfW := max((vp.Width-gap)/2, 1)
						return s.Of(s.Width(halfW), s.Height(halfW/arR), s.NoShrink(true))
					}),
				)
			})
		})

	case "height":
		// Both pages fill full viewport height, scrolling horizontally if combined width exceeds viewport.
		ui.Box().Label("画面滚动区").Style(s.Width(s.Fill), s.Height(s.Fill), s.Overflow(s.ScrollX)).Children(func() {
			ui.Row().Style(
				s.Height(s.Fill),
				s.Gap(gap),
				s.Align(s.Center),
				s.Dynamic(func() s.Attr {
					vp := viewport.Get()
					totW := vp.Height*arL + gap + vp.Height*arR
					if totW <= vp.Width {
						return s.Of(s.MinWidth(vp.Width), s.Justify(s.Center))
					}
					return s.Justify(s.Start)
				}),
			).Children(func() {
				renderMediaElement(left, mediaFitContain, 1, "双页左页",
					s.Dynamic(func() s.Attr {
						vp := viewport.Get()
						return s.Of(s.Width(vp.Height*arL), s.Height(vp.Height), s.NoShrink(true))
					}),
				)
				renderMediaElement(right, mediaFitContain, 0, "双页右页",
					s.Dynamic(func() s.Attr {
						vp := viewport.Get()
						return s.Of(s.Width(vp.Height*arR), s.Height(vp.Height), s.NoShrink(true))
					}),
				)
			})
		})

	case "original":
		// Both pages at exact 1:1 native pixel size with 2D scrolling.
		totW := wL + gap + wR
		maxH := max(hL, hR)
		ui.Box().Label("画面滚动区").Style(s.Width(s.Fill), s.Height(s.Fill), s.Overflow(s.ScrollBoth)).Children(func() {
			ui.Column().Style(
				s.Dynamic(func() s.Attr {
					vp := viewport.Get()
					alignH := s.Align(s.Start)
					minW := s.MinWidth(totW)
					if totW <= vp.Width {
						alignH = s.Align(s.Center)
						minW = s.MinWidth(vp.Width)
					}
					alignV := s.Justify(s.Start)
					minH := s.MinHeight(maxH)
					if maxH <= vp.Height {
						alignV = s.Justify(s.Center)
						minH = s.MinHeight(vp.Height)
					}
					return s.Of(minW, minH, alignH, alignV)
				}),
			).Children(func() {
				ui.Row().Style(s.Gap(gap), s.Align(s.Center), s.NoShrink(true)).Children(func() {
					renderMediaElement(left, mediaFitContain, 1, "双页左页",
						s.Width(wL), s.Height(hL), s.NoShrink(true),
					)
					renderMediaElement(right, mediaFitContain, 0, "双页右页",
						s.Width(wR), s.Height(hR), s.NoShrink(true),
					)
				})
			})
		})

	default:
		// Contain: both pages fit inside equal half slots hugging the center spine.
		ui.Row().Style(
			s.Width(s.Fill),
			s.Height(s.Fill),
			s.Gap(gap),
			s.Align(s.Center),
			s.Justify(s.Center),
		).Children(func() {
			ui.Box().Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Height(s.Fill), s.Overflow(s.Clip)).Children(func() {
				renderMediaElement(left, mediaFitContain, 1, "双页左页", s.Width(s.Fill), s.Height(s.Fill))
			})
			ui.Box().Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Height(s.Fill), s.Overflow(s.Clip)).Children(func() {
				renderMediaElement(right, mediaFitContain, 0, "双页右页", s.Width(s.Fill), s.Height(s.Fill))
			})
		})
	}
}

func themeModeToIndex(mode string) int {
	switch mode {
	case "light":
		return 1
	case "dark":
		return 2
	default:
		return 0
	}
}

func indexToThemeMode(idx int) string {
	switch idx {
	case 1:
		return "light"
	case 2:
		return "dark"
	default:
		return "system"
	}
}

func viewModeToIndex(mode string) int {
	switch mode {
	case "double":
		return 1
	case "scroll":
		return 2
	default:
		return 0
	}
}

func indexToViewMode(idx int) string {
	switch idx {
	case 1:
		return "double"
	case 2:
		return "scroll"
	default:
		return "single"
	}
}

func fitModeOrDefault(mode string) string {
	switch mode {
	case "contain", "width", "height", "original":
		return mode
	default:
		return "contain"
	}
}

func fitModeLabel(mode string) string {
	switch mode {
	case "width":
		return "适应宽度"
	case "height":
		return "适应高度"
	case "original":
		return "原始尺寸"
	default:
		return "适应窗口"
	}
}

func (ws *WindowState) renderSettingsDialog() {
	ui.Dialog(ws.SettingsOpen, func(panel ui.Element) {
		panel.Style(
			s.Width(540),
			s.MaxHeight(680),
			s.Radius(22),
			s.Padding(20),
			s.Gap(16),
		).Material(glass.Glass{Clarity: 0.2})

		// Dialog header
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center)).Children(func() {
			ui.Text("设置").Style(
				s.FontSize(18),
				s.FontWeight(s.Bold),
				s.TextColor(s.Palette.Text),
			)
			ui.Spacer()
			ui.ButtonBase().Label("关闭设置").OnClick(func() {
				ws.SettingsOpen.Set(false)
			}).Style(
				s.Width(28),
				s.Height(28),
				s.Radius(14),
				s.Background(s.Palette.Surface),
				s.Hover(s.Background(s.Palette.SurfaceHover)),
				s.Pressed(s.Background(s.Palette.SurfacePressed)),
			).Children(func() {
				sfsymbols.Symbol("xmark").Size(12).Weight(sfsymbols.Semibold).Color(s.Palette.TextMuted)
			})
		})

		// Appearance & reading local signals synced with App.Prefs
		prefs := ws.App.Prefs.Peek()
		themeIdx := ui.NewSignal(themeModeToIndex(prefs.ThemeMode))
		viewIdx := ui.NewSignal(viewModeToIndex(prefs.ViewMode))
		rtlSig := ui.NewSignal(prefs.MangaRTL)
		fitSig := ui.NewSignal(fitModeOrDefault(prefs.FitMode))

		ui.Watch(themeIdx.Get, func(idx, _ int) {
			mode := indexToThemeMode(idx)
			if mode != ws.App.Prefs.Peek().ThemeMode {
				ws.App.UpdatePrefs(func(p *model.UserPrefs) {
					p.ThemeMode = mode
				})
			}
		})
		ui.Watch(func() string { return ws.App.Prefs.Get().ThemeMode }, func(mode, _ string) {
			themeIdx.Set(themeModeToIndex(mode))
		})

		ui.Watch(viewIdx.Get, func(idx, _ int) {
			mode := indexToViewMode(idx)
			if mode != ws.App.Prefs.Peek().ViewMode {
				ws.setViewMode(mode)
			}
		})
		ui.Watch(func() string { return ws.App.Prefs.Get().ViewMode }, func(mode, _ string) {
			viewIdx.Set(viewModeToIndex(mode))
		})

		ui.Watch(rtlSig.Get, func(on, _ bool) {
			if on != ws.App.Prefs.Peek().MangaRTL {
				ws.App.UpdatePrefs(func(p *model.UserPrefs) {
					p.MangaRTL = on
				})
				if tab := ws.PeekActiveTab(); tab != nil {
					ws.SyncSliderFromTab(tab)
				}
			}
		})
		ui.Watch(func() bool { return ws.App.Prefs.Get().MangaRTL }, func(on, _ bool) {
			rtlSig.Set(on)
		})

		ui.Watch(fitSig.Get, func(mode, _ string) {
			mode = fitModeOrDefault(mode)
			if mode != fitModeOrDefault(ws.App.Prefs.Peek().FitMode) {
				ws.App.UpdatePrefs(func(p *model.UserPrefs) {
					p.FitMode = mode
				})
			}
		})
		ui.Watch(func() string { return fitModeOrDefault(ws.App.Prefs.Get().FitMode) }, func(mode, _ string) {
			fitSig.Set(mode)
		})

		// WebDAV server form signals
		selectedServerID := ui.NewSignal("")
		formID := ui.NewSignal("")
		formName := ui.NewSignal("")
		formURL := ui.NewSignal("")
		formRoot := ui.NewSignal("/dav")
		formUser := ui.NewSignal("")
		formPass := ui.NewSignal("")
		testStatus := ui.NewSignal("")
		testOK := ui.NewSignal(false)
		testing := ui.NewSignal(false)
		saving := ui.NewSignal(false)

		loadServerIntoForm := func(srv model.ServerConfig) {
			selectedServerID.Set(srv.ID)
			formID.Set(srv.ID)
			formName.Set(srv.Name)
			formURL.Set(srv.BaseURL)
			root := srv.RootPath
			if root == "" {
				root = "/"
			}
			formRoot.Set(root)
			formUser.Set(srv.Username)
			formPass.Set(srv.Password)
			testStatus.Set("")
		}

		resetNewServerForm := func() {
			selectedServerID.Set("")
			formID.Set("")
			formName.Set("")
			formURL.Set("")
			formRoot.Set("/dav")
			formUser.Set("")
			formPass.Set("")
			testStatus.Set("")
		}

		if srvs := ws.App.Servers.Peek(); len(srvs) > 0 {
			pick := srvs[0]
			if tab := ws.PeekActiveTab(); tab != nil && tab.ServerID.Peek() != "" {
				for _, srv := range srvs {
					if srv.ID == tab.ServerID.Peek() {
						pick = srv
						break
					}
				}
			}
			loadServerIntoForm(pick)
		}

		ui.Watch(selectedServerID.Get, func(id, _ string) {
			if id == "" || id == formID.Peek() {
				return
			}
			for _, srv := range ws.App.Servers.Peek() {
				if srv.ID == id {
					loadServerIntoForm(srv)
					return
				}
			}
		})

		buildServerConfig := func() model.ServerConfig {
			return model.ServerConfig{
				ID:       formID.Peek(),
				Name:     strings.TrimSpace(formName.Peek()),
				BaseURL:  strings.TrimSpace(formURL.Peek()),
				RootPath: strings.TrimSpace(formRoot.Peek()),
				Username: strings.TrimSpace(formUser.Peek()),
				Password: formPass.Peek(),
			}
		}

		// Scrollable settings body
		ui.ScrollView().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(14), s.Padding(0, 4, 4, 0)).Children(func() {
				// 1. 外观主题
				settingsSection("外观主题", func() {
					ui.Segmented(themeIdx, "跟随系统", "浅色", "深色").FillEqually().Label("外观主题")
				})

				// 2. 阅读设置
				settingsSection("阅读设置", func() {
					ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
						ui.Text("阅读模式").Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
						ui.Segmented(viewIdx, "单页", "双页", "条漫").FillEqually().Label("阅读模式")
					})

					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center)).Children(func() {
						ui.Text("日漫方向 (从右到左)").Style(s.FontSize(13), s.TextColor(s.Palette.Text))
						ui.Spacer()
						ui.Switch(rtlSig, "").Label("日漫方向 (从右到左)")
					})

					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center)).Children(func() {
						ui.Text("画面适应").Style(s.FontSize(13), s.TextColor(s.Palette.Text))
						ui.Spacer()
						ui.SelectNamed(fitSig, []string{"contain", "width", "height", "original"}, fitModeLabel).
							Label("画面适应").Style(s.Width(160))
					})

					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
						ui.Text("缩放与旋转").Style(s.FontSize(13), s.TextColor(s.Palette.Text))
						ui.Spacer()
						ui.Button("−").Label("缩小").OnClick(func() {
							tab := ws.PeekActiveTab()
							if tab == nil {
								return
							}
							next := clampZoom(tab.Zoom.Peek() - 0.15)
							tab.Zoom.Set(next)
							if next <= 1.01 {
								tab.PanOffset.Set(ui.Point{})
							}
						})
						ui.Text(func() string {
							tab := ws.ActiveTab()
							if tab == nil {
								return "100%"
							}
							return fmt.Sprintf("%.0f%%", tab.Zoom.Get()*100)
						}).Style(s.Width(46), s.TextAlign(s.Center), s.FontSize(13), s.TextColor(s.Palette.Text))
						ui.Button("+").Label("放大").OnClick(func() {
							tab := ws.PeekActiveTab()
							if tab == nil {
								return
							}
							tab.Zoom.Set(clampZoom(tab.Zoom.Peek() + 0.15))
						})
						ui.Button("重置").OnClick(func() {
							tab := ws.PeekActiveTab()
							if tab == nil {
								return
							}
							tab.Zoom.Set(1.0)
							tab.Rotation.Set(0)
							tab.PanOffset.Set(ui.Point{})
						})
						ui.Button("旋转 90°").OnClick(func() {
							tab := ws.PeekActiveTab()
							if tab == nil {
								return
							}
							tab.Rotation.Set((tab.Rotation.Peek() + 90) % 360)
						})
					})
				})

				// 3. WebDAV 服务器管理
				settingsSection("WebDAV 服务器管理", func() {
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
						ui.SelectNamed(selectedServerID, func() []string {
							srvs := ws.App.Servers.Get()
							ids := make([]string, 0, len(srvs))
							for _, srv := range srvs {
								ids = append(ids, srv.ID)
							}
							return ids
						}, func(id string) string {
							if id == "" {
								return "新建服务器…"
							}
							for _, srv := range ws.App.Servers.Peek() {
								if srv.ID == id {
									if srv.Name != "" {
										return srv.Name
									}
									return srv.BaseURL
								}
							}
							return "选择服务器"
						}).Label("选择服务器").Style(s.Grow(1), s.MinWidth(0))

						ui.Button("新建").OnClick(resetNewServerForm)
					})

					formFieldRow("名称", func() {
						ui.TextInput(formName).Placeholder("例如：家里 NAS").Label("服务器名称").Style(s.Width(s.Fill))
					})
					formFieldRow("地址", func() {
						ui.TextInput(formURL).Placeholder("http://192.168.1.100:5244").Label("服务器地址").Style(s.Width(s.Fill))
					})
					formFieldRow("路径", func() {
						ui.TextInput(formRoot).Placeholder("/dav").Label("WebDAV 路径").Style(s.Width(s.Fill))
					})
					formFieldRow("用户名", func() {
						ui.TextInput(formUser).Placeholder("可选").Label("用户名").Style(s.Width(s.Fill))
					})
					formFieldRow("密码", func() {
						ui.TextInput(formPass).Password(true).Placeholder("可选").Label("密码").Style(s.Width(s.Fill))
					})

					ui.Show(func() bool { return testStatus.Get() != "" }, func() {
						ui.Text(testStatus).Style(
							s.FontSize(12),
							s.Dynamic(func() s.Attr {
								if testOK.Get() {
									return s.TextColor(s.Palette.Success)
								}
								return s.TextColor(s.Palette.Danger)
							}),
						)
					})

					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
						ui.Button(func() string {
							if testing.Get() {
								return "测试中…"
							}
							return "测试连接"
						}).Disabled(testing).OnClick(func() {
							cfg := buildServerConfig()
							if cfg.BaseURL == "" {
								testOK.Set(false)
								testStatus.Set("请先填写服务器地址")
								return
							}
							testing.Set(true)
							testStatus.Set("")
							go func() {
								ms, err := ws.App.Svc.TestServer(cfg)
								ws.Post(func() {
									testing.Set(false)
									if err != nil {
										testOK.Set(false)
										testStatus.Set("连接失败: " + err.Error())
										return
									}
									testOK.Set(true)
									testStatus.Set(fmt.Sprintf("连接成功 (%d ms)", ms))
								})
							}()
						})

						ui.Spacer()

						ui.Button("删除").Disabled(func() bool {
							return formID.Get() == "" || saving.Get()
						}).OnClick(func() {
							id := formID.Peek()
							if id == "" {
								return
							}
							saving.Set(true)
							go func() {
								err := ws.App.Svc.DeleteServer(id)
								ws.Post(func() {
									saving.Set(false)
									if err != nil {
										testOK.Set(false)
										testStatus.Set("删除失败: " + err.Error())
										return
									}
									ws.App.RefreshServers()
									srvs := ws.App.Servers.Peek()
									if len(srvs) > 0 {
										loadServerIntoForm(srvs[0])
										for _, t := range ws.Tabs.Peek() {
											if t.ServerID.Peek() == id {
												t.ServerID.Set(srvs[0].ID)
												t.LoadDir("/", true)
											}
										}
									} else {
										resetNewServerForm()
										for _, t := range ws.Tabs.Peek() {
											if t.ServerID.Peek() == id {
												t.ServerID.Set("")
											}
										}
									}
									testOK.Set(true)
									testStatus.Set("已删除服务器")
								})
							}()
						})

						ui.PrimaryButton("保存").Disabled(saving).OnClick(func() {
							cfg := buildServerConfig()
							if cfg.BaseURL == "" {
								testOK.Set(false)
								testStatus.Set("请填写服务器地址")
								return
							}
							saving.Set(true)
							go func() {
								saved, err := ws.App.Svc.SaveServer(cfg)
								ws.Post(func() {
									saving.Set(false)
									if err != nil {
										testOK.Set(false)
										testStatus.Set("保存失败: " + err.Error())
										return
									}
									ws.App.RefreshServers()
									loadServerIntoForm(saved)
									testOK.Set(true)
									testStatus.Set("已保存服务器")

									if ws.App.Prefs.Peek().ActiveServerID == "" {
										ws.App.UpdatePrefs(func(p *model.UserPrefs) {
											p.ActiveServerID = saved.ID
										})
									}
									if tab := ws.PeekActiveTab(); tab != nil {
										if tab.ServerID.Peek() == saved.ID || tab.ServerID.Peek() == "" {
											tab.ServerID.Set(saved.ID)
											tab.LoadDir(tab.DirPath.Peek(), true)
											if b := tab.Book.Peek(); b != nil && b.ServerID == saved.ID {
												tab.OpenBook(b.BookPath)
											}
										}
									}
								})
							}()
						})
					})
				})

				// 4. 快捷键一览
				settingsSection("快捷键一览", func() {
					shortcuts := [][2]string{
						{"B", "显示 / 隐藏侧边栏"},
						{"↑ / ↓", "切换上一章 / 下一章目录（自动记忆进度）"},
						{"← / → / Space", "上一页 / 下一页"},
						{"Home / End", "首页 / 尾页"},
						{"⌘T / ⌘W / ⌘1~9", "新建 / 关闭 / 切换标签页"},
						{"⌘N", "新建独立窗口"},
						{"⌘,", "打开设置"},
					}
					ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
						for _, sc := range shortcuts {
							ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(12)).Children(func() {
								ui.Text(sc[0]).Style(
									s.Width(136),
									s.FontSize(12),
									s.FontWeight(s.Semibold),
									s.TextColor(s.Palette.Text),
								)
								ui.Text(sc[1]).Style(
									s.Grow(1),
									s.FontSize(12),
									s.TextColor(s.Palette.TextMuted),
								)
							})
						}
					})
				})
			})
		})
	})
}

func settingsSection(title string, fn func()) {
	ui.Column().Style(
		s.Width(s.Fill),
		s.Padding(14),
		s.Radius(14),
		s.Background(s.Palette.Surface),
		s.BorderWidth(1),
		s.BorderColor(s.Palette.Border),
		s.Gap(10),
	).Children(func() {
		ui.Text(title).Style(
			s.FontSize(13),
			s.FontWeight(s.Semibold),
			s.TextColor(s.Palette.Text),
		)
		fn()
	})
}

func formFieldRow(label string, fn func()) {
	ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(10)).Children(func() {
		ui.Text(label).Style(s.Width(54), s.FontSize(13), s.TextColor(s.Palette.TextMuted))
		ui.Box().Style(s.Grow(1), s.MinWidth(0)).Children(fn)
	})
}

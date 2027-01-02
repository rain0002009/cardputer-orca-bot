package ui

import (
	"fmt"
	"image"
	"image/color"
	"strings"
	"time"

	"github.com/wuji/cardputer-orca-bot/internal/input"
	"github.com/wuji/cardputer-orca-bot/internal/orca"
	"github.com/wuji/cardputer-orca-bot/internal/render"
)

var helpLines = []string{
	"【首页 / Bot 列表】",
	"  方向键 或 F/X: 上下选择会话",
	"  Z/C / Tab / 4: 切换 Orca 节点",
	"  D / Delete: 删除远程节点（Enter 确认，ESC 取消）",
	"  5 / P: 配对远程主机 (支持 F2 局域网接收)",
	"  6 / Ctrl+R / F5: 刷新 Bot 列表",
	"  Enter: 进入选中会话",
	"  7 / F1 / fn+H: 设置与快捷键帮助",
	"  ESC (连按两次): 退出应用",
	"【聊天界面】",
	"  直接键入文字 + Enter: 发送并等待回复",
	"  上/下 / PageUp/PageDown: 滚动历史消息",
	"  左/右 / Home/End: 移动输入光标",
	"  Backspace / fn+Backspace(Del): 删除",
	"  Ctrl+U: 清空光标前文本  Ctrl+R/F5: 刷新",
	"  ESC: 返回会话列表  Ctrl+Q: 立即退出",
}

// Render draws the current UI view onto the strict 320x170 canvas.
func (a *App) Render(c *render.Canvas) {
	c.Clear(ColBg)
	switch a.view {
	case ViewHome:
		a.renderHome(c)
	case ViewChat:
		a.renderChat(c)
	case ViewPair:
		a.renderPair(c)
	case ViewReceivePair:
		a.renderReceivePair(c)
	case ViewSettings:
		a.renderSettings(c)
	case ViewInstall:
		a.renderInstall(c)
	}
}

func (a *App) renderHeader(c *render.Canvas, title, rightBadge string) {
	c.FillRect(0, 0, render.ScreenWidth, 19, ColHeaderBg)
	c.HLine(0, 18, render.ScreenWidth, ColBorder)

	// Status indicator dot
	dotCol := ColAccent
	if a.statusError {
		dotCol = ColError
	} else if a.busy || a.sending {
		dotCol = ColWarn
	}
	c.FillRoundedRect(6, 6, 7, 7, 2, dotCol)

	rightW := 0
	if rightBadge != "" {
		badgeText := a.font.Truncate(rightBadge, 128)
		bw := a.font.MeasureWidth(badgeText) + 10
		bx := render.ScreenWidth - bw - 4
		badgeCol := ColPillBg
		textCol := ColAccent
		if a.statusError {
			badgeCol = color.RGBA{R: 72, G: 24, B: 30, A: 255}
			textCol = ColError
		} else if a.busy || a.sending {
			badgeCol = color.RGBA{R: 66, G: 46, B: 16, A: 255}
			textCol = ColWarn
		}
		c.FillRoundedRect(bx, 2, bw, 14, 2, badgeCol)
		a.font.DrawText(c, image.Rect(bx+4, 1, bx+bw-4, 17), bx+5, 2, badgeText, textCol)
		rightW = bw + 8
	}

	titleClip := image.Rect(16, 0, render.ScreenWidth-rightW-4, 18)
	t := a.font.Truncate(title, titleClip.Dx())
	a.font.DrawText(c, titleClip, 17, 3, t, ColText)
}

func (a *App) renderFooter(c *render.Canvas, text string) {
	c.FillRect(0, 151, render.ScreenWidth, 19, ColFooterBg)
	c.HLine(0, 151, render.ScreenWidth, ColBorder)
	clip := image.Rect(4, 152, render.ScreenWidth-4, 170)
	col := ColTextMuted
	if a.statusError {
		col = ColError
		text = a.statusText
	}
	a.font.DrawText(c, clip, 6, 154, a.font.Truncate(text, clip.Dx()), col)
}

func (a *App) renderHome(c *render.Canvas) {
	unpaired := a.isUnpairedHome()
	badge := a.CurrentEnv()
	if a.busy {
		badge = "同步中..."
	} else if a.statusError {
		badge = "连接异常"
	} else if unpaired {
		badge = "待配对"
	}
	a.renderHeader(c, "Orca Bots", badge)

	// Environment switcher sub-bar (y=19..36)
	c.FillRect(0, 19, render.ScreenWidth, 17, ColSubBarBg)
	c.HLine(0, 35, render.ScreenWidth, ColBorder)

	envLabel := "节点: 未配对 (0/0)"
	if len(a.envs) > 0 {
		envLabel = fmt.Sprintf("节点: %s (%d/%d)", a.CurrentEnv(), a.envIdx+1, len(a.envs))
	}
	a.font.DrawText(c, image.Rect(6, 20, 210, 35), 6, 21, a.font.Truncate(envLabel, 202), ColTeal)

	// Quick action pills on right side of sub-bar
	c.FillRoundedRect(216, 21, 46, 13, 2, ColPillBg)
	a.font.DrawText(c, image.Rect(216, 20, 262, 35), 220, 21, "4切换", ColText)
	c.FillRoundedRect(266, 21, 48, 13, 2, ColButtonBg)
	a.font.DrawText(c, image.Rect(266, 20, 314, 35), 270, 21, "5+配对", ColText)

	// Bot & Chat cards list (y=38..148, 3 visible cards * 36px)
	listTop := 38
	rowH := 35
	rowGap := 2
	visibleRows := 3

	if len(a.items) == 0 {
		if unpaired {
			c.FillRoundedRect(10, 46, 300, 92, 2, ColCardBg)
			c.DrawRect(10, 46, 300, 92, ColBorder)
			c.FillRect(10, 48, 3, 88, ColTeal)

			a.font.DrawText(c, image.Rect(20, 52, 304, 70), 20, 54, "Orca CLI 已就绪，尚未配对远程主机", ColTeal)
			a.font.DrawText(c, image.Rect(20, 72, 304, 90), 20, 74, "按 5 或 P 配对远程主机", ColText)
			a.font.DrawText(c, image.Rect(20, 92, 304, 110), 20, 94, "在电脑运行 orca pair 获取配对码", ColTextMuted)
			a.font.DrawText(c, image.Rect(20, 112, 304, 132), 20, 114, "按 7/S 进入设置  按 6 刷新", ColTextDim)
		} else {
			msg := "当前节点暂无 Bot 会话，按 5 配对或按 6 刷新"
			if a.busy {
				msg = "正在读取 Orca Bots 与会话列表..."
			}
			a.font.DrawText(c, image.Rect(10, 74, 310, 108), 10, 78, a.font.Truncate(msg, 296), ColTextMuted)
		}
	} else {
		if a.itemIdx < a.itemScroll {
			a.itemScroll = a.itemIdx
		}
		if a.itemIdx >= a.itemScroll+visibleRows {
			a.itemScroll = a.itemIdx - visibleRows + 1
		}

		for slot := 0; slot < visibleRows; slot++ {
			idx := a.itemScroll + slot
			if idx >= len(a.items) {
				break
			}
			it := a.items[idx]
			y := listTop + slot*(rowH+rowGap)
			selected := idx == a.itemIdx

			bg := ColCardBg
			border := ColBorder
			if selected {
				bg = ColCardSelected
				border = ColFocusBorder
			}
			cardW := 306
			c.FillRoundedRect(5, y, cardW, rowH, 2, bg)
			c.DrawRect(5, y, cardW, rowH, border)
			if selected {
				c.FillRect(5, y+2, 3, rowH-4, ColAccent)
			}

			// Line 1: BotName · ChatTitle  + right-aligned agent/host + relative time
			metaRight := it.BotAgent
			if it.RemoteHost != "" {
				metaRight = "@" + it.RemoteHost
			}
			rel := formatRelTime(it.UpdatedAt)
			if rel != "" {
				if metaRight != "" {
					metaRight += " " + rel
				} else {
					metaRight = rel
				}
			}
			metaW := 0
			if metaRight != "" {
				metaText := a.font.Truncate(metaRight, 110)
				metaW = a.font.MeasureWidth(metaText) + 6
				a.font.DrawText(c, image.Rect(5+cardW-metaW, y+1, 5+cardW-4, y+19), 5+cardW-metaW+2, y+2, metaText, ColTextMuted)
			}

			head := it.BotName + " · " + it.ChatTitle
			headMaxW := cardW - metaW - 14
			a.font.DrawText(c, image.Rect(11, y+1, 11+headMaxW, y+19), 11, y+2, a.font.Truncate(head, headMaxW), ColText)

			// Line 2: Last message preview
			prev := a.font.Truncate(it.Preview, cardW-14)
			a.font.DrawText(c, image.Rect(11, y+17, 5+cardW-5, y+rowH), 11, y+18, prev, ColTextMuted)
		}

		c.DrawScrollbar(314, listTop, visibleRows*(rowH+rowGap)-rowGap, len(a.items), visibleRows, a.itemScroll, ColScrollTrack, ColScrollThumb)
	}

	footer := "4切节点 D删 5配对 6刷新 Enter进入 7设置"
	if unpaired {
		footer = "5/P配对远程主机  6刷新  7设置  F1帮助"
	}
	if a.statusText != "" && !a.busy && strings.Contains(a.statusText, "ESC") {
		footer = a.statusText
	}
	a.renderFooter(c, footer)

	if a.deleteConfirm {
		a.renderDeleteConfirm(c)
	}
}

func (a *App) renderDeleteConfirm(c *render.Canvas) {
	c.FillRoundedRect(22, 44, 276, 82, 3, ColCardBg)
	c.DrawRect(22, 44, 276, 82, ColFocusBorder)
	c.FillRect(22, 46, 3, 78, ColError)
	a.font.DrawText(c, image.Rect(34, 52, 292, 70), 35, 54, "删除远程节点？", ColText)
	target := a.font.Truncate("目标: "+a.deleteTarget, 248)
	a.font.DrawText(c, image.Rect(34, 72, 292, 91), 35, 74, target, ColTextMuted)
	a.font.DrawText(c, image.Rect(34, 96, 292, 116), 35, 98, "Enter 确认删除  /  ESC 取消", ColTeal)
}

type renderedBlock struct {
	role  string
	label string
	lines []string
	h     int
}

func (a *App) renderChat(c *render.Canvas) {
	title := "聊天"
	badge := a.CurrentEnv()
	if a.activeItem != nil {
		title = a.activeItem.BotName + " · " + a.activeItem.ChatTitle
		badge = a.activeItem.Env
	}
	if a.sending {
		badge = "等待回复..."
	} else if a.busy {
		badge = "同步中..."
	} else if a.statusError {
		badge = "错误"
	}
	a.renderHeader(c, title, badge)

	// Message viewport: y=20..146 (height 126)
	viewX := 4
	viewY := 20
	viewW := 308
	viewH := 126
	viewClip := image.Rect(viewX, viewY, viewX+viewW, viewY+viewH)

	lineH := a.font.LineHeight()
	innerMaxW := viewW - 16

	blocks := make([]renderedBlock, 0, len(a.messages))
	totalH := 4
	for _, m := range a.messages {
		label := "Bot"
		if m.Role == "user" {
			label = "我"
		} else if a.activeItem != nil && a.activeItem.BotName != "" {
			label = a.activeItem.BotName
		}
		wrapped := a.font.WrapText(m.Text, innerMaxW)
		// Header line inside bubble + wrapped content lines + vertical padding
		bh := lineH + len(wrapped)*lineH + 6
		blocks = append(blocks, renderedBlock{
			role:  m.Role,
			label: label,
			lines: wrapped,
			h:     bh,
		})
		totalH += bh + 4
	}

	if len(blocks) == 0 {
		msg := "暂无历史消息，直接输入文字并按 Enter 发送"
		if a.busy {
			msg = "正在拉取聊天记录..."
		}
		a.font.DrawText(c, viewClip, 10, 68, a.font.Truncate(msg, viewW-14), ColTextMuted)
		a.chatMaxScr = 0
		a.chatScroll = 0
	} else {
		a.chatMaxScr = maxInt(0, totalH-viewH)
		if a.chatAtBottom {
			a.chatScroll = a.chatMaxScr
		} else if a.chatScroll > a.chatMaxScr {
			a.chatScroll = a.chatMaxScr
		}

		curY := viewY + 2 - a.chatScroll
		for _, b := range blocks {
			if curY+b.h > viewY && curY < viewY+viewH {
				bg := ColBotBubble
				accent := ColBotAccent
				labelCol := ColTeal
				bx := viewX
				bw := viewW - 4
				if b.role == "user" {
					bg = ColUserBubble
					accent = ColUserAccent
					labelCol = ColFocusBorder
					bx = viewX + 10
					bw = viewW - 14
				}

				drawClip := image.Rect(bx, curY, bx+bw, curY+b.h).Intersect(viewClip)
				if !drawClip.Empty() {
					// Draw bubble background strictly within the visible viewport clip.
					c.FillRoundedRect(drawClip.Min.X, drawClip.Min.Y, drawClip.Dx(), drawClip.Dy(), 2, bg)
					accTop := maxInt(curY+2, viewY)
					accBot := minInt(curY+b.h-2, viewY+viewH)
					if accBot > accTop {
						c.FillRect(bx, accTop, 2, accBot-accTop, accent)
					}

					// Label line
					if curY+2+lineH > viewY && curY+2 < viewY+viewH {
						a.font.DrawText(c, drawClip, bx+6, curY+2, b.label, labelCol)
					}

					// Message text lines
					ty := curY + 2 + lineH
					for _, ln := range b.lines {
						if ty+lineH > viewY && ty < viewY+viewH {
							a.font.DrawText(c, drawClip, bx+6, ty, ln, ColText)
						}
						ty += lineH
					}
				}
			}
			curY += b.h + 4
		}

		c.DrawScrollbar(315, viewY+2, viewH-4, totalH, viewH, a.chatScroll, ColScrollTrack, ColScrollThumb)
	}

	// Re-assert crisp header and footer boundaries above scrolled content.
	a.renderHeader(c, title, badge)

	// Bottom input bar (y=147..169)
	c.FillRect(0, 147, render.ScreenWidth, 23, ColFooterBg)
	c.HLine(0, 147, render.ScreenWidth, ColBorder)

	boxX, boxY, boxW, boxH := 4, 149, 274, 18
	a.renderTextInputBox(c, boxX, boxY, boxW, boxH, a.chatInput, "输入消息，Enter发送 (ESC返回)", !a.sending)

	btnCol := ColButtonBg
	btnLabel := "发送"
	if a.sending {
		btnCol = ColButtonDim
		btnLabel = "..."
	}
	c.FillRoundedRect(281, 149, 35, 18, 2, btnCol)
	lw := a.font.MeasureWidth(btnLabel)
	a.font.DrawText(c, image.Rect(281, 149, 316, 167), 281+(35-lw)/2, 151, btnLabel, ColText)
}

func (a *App) renderPair(c *render.Canvas) {
	badge := "配对"
	if a.pairing {
		badge = "配对中..."
	}
	a.renderHeader(c, "新增远程 Orca 节点", badge)

	c.FillRoundedRect(8, 24, 304, 122, 2, ColCardBg)
	c.DrawRect(8, 24, 304, 122, ColBorder)

	a.font.DrawText(c, image.Rect(14, 27, 306, 42), 14, 28, "节点名称 (如 my-server):", ColTextMuted)
	a.renderTextInputBox(c, 14, 43, 292, 19, a.pairName, "输入本地保存名称", a.pairFocus == pairFocusName && !a.pairing)

	a.font.DrawText(c, image.Rect(14, 64, 306, 79), 14, 65, "配对码 (orca://pair?code=...):", ColTextMuted)
	a.renderTextInputBox(c, 14, 80, 292, 19, a.pairCode, "局域网接收或输入 orca://pair 配对码", a.pairFocus == pairFocusCode && !a.pairing)

	// Button row: [局域网接收] (pairFocusReceive) and [确认配对] (pairFocusSubmit)
	receiveBtnCol := ColButtonDim
	receiveBtnBorder := ColBorder
	receiveTxtCol := ColText
	if a.pairFocus == pairFocusReceive {
		receiveBtnCol = ColButtonBg
		receiveBtnBorder = ColFocusBorder
	} else if !a.receiverConfigured() {
		receiveTxtCol = ColTextMuted
	}
	c.FillRoundedRect(14, 105, 140, 21, 2, receiveBtnCol)
	c.DrawRect(14, 105, 140, 21, receiveBtnBorder)
	receiveTxt := "局域网接收 (F2)"
	rtw := a.font.MeasureWidth(receiveTxt)
	a.font.DrawText(c, image.Rect(14, 105, 154, 126), 14+(140-rtw)/2, 108, receiveTxt, receiveTxtCol)

	subBtnCol := ColButtonDim
	subBtnBorder := ColBorder
	if a.pairFocus == pairFocusSubmit {
		subBtnCol = ColButtonBg
		subBtnBorder = ColFocusBorder
	}
	c.FillRoundedRect(162, 105, 144, 21, 2, subBtnCol)
	c.DrawRect(162, 105, 144, 21, subBtnBorder)
	subTxt := "确认配对"
	if a.pairing {
		subTxt = "连接中..."
	}
	tw := a.font.MeasureWidth(subTxt)
	a.font.DrawText(c, image.Rect(162, 105, 306, 126), 162+(144-tw)/2, 108, subTxt, ColText)

	if !a.statusError && a.statusText != "" {
		a.font.DrawText(c, image.Rect(14, 129, 306, 144), 14, 130, a.font.Truncate(a.statusText, 290), ColTeal)
	} else {
		a.font.DrawText(c, image.Rect(14, 129, 306, 144), 14, 130, "调用 orca environment add 保存", ColTextDim)
	}

	a.renderFooter(c, "Tab切换  F2局域网接收  Enter确认  ESC取消")
}

func (a *App) renderReceivePair(c *render.Canvas) {
	const bodyTop = 19
	c.FillRect(0, bodyTop, render.ScreenWidth, 132, color.RGBA{R: 8, G: 12, B: 20, A: 255})
	a.renderHeader(c, "局域网接收配对码", "等待提交")

	a.font.DrawText(c, image.Rect(12, 25, 308, 41), 12, 26, "电脑与 CardputerZero 连接同一局域网", ColTextMuted)

	a.font.DrawText(c, image.Rect(12, 44, 308, 58), 12, 45, "接收网址", ColTextDim)
	urlText := a.receiveSnapshot.URL
	if urlText == "" {
		urlText = "正在启动局域网接收..."
	}
	urlLines := a.font.WrapText(urlText, 292)
	for i := 0; i < len(urlLines) && i < 2; i++ {
		y := 59 + i*a.font.LineHeight()
		a.font.DrawText(c, image.Rect(12, y, 308, y+a.font.LineHeight()), 12, y, a.font.Truncate(urlLines[i], 292), ColAccent)
	}

	source := string(a.receiveSnapshot.Source)
	if source == "" {
		source = "未知"
	}
	meta := fmt.Sprintf("来源 %s   Token %s   剩余 %s", source, a.receiveSnapshot.Token, formatReceiveLifetime(a.receiveRemaining))
	a.font.DrawText(c, image.Rect(12, 88, 308, 104), 12, 89, a.font.Truncate(meta, 292), ColTeal)

	a.font.DrawText(c, image.Rect(12, 107, 308, 122), 12, 108, "1. 电脑打开网址，粘贴 Runtime Pairing Code", ColText)
	guide := "2. 或 curl '" + urlText + "?code=<pairing-code>'"
	a.font.DrawText(c, image.Rect(12, 124, 308, 139), 12, 125, a.font.Truncate(guide, 292), ColTextMuted)
	a.font.DrawText(c, image.Rect(12, 140, 308, 151), 12, 141, "有效提交后返回本机按 Enter 确认", ColTextDim)

	a.renderFooter(c, "等待电脑提交  ESC取消")
}

func formatReceiveLifetime(d time.Duration) string {
	if d <= 0 {
		return "00:00"
	}
	seconds := int((d + time.Second - 1) / time.Second)
	return fmt.Sprintf("%02d:%02d", seconds/60, seconds%60)
}

func (a *App) renderSettings(c *render.Canvas) {
	badge := "配置"
	if a.settingsTab == 1 {
		badge = "快捷键"
	}
	a.renderHeader(c, "设置与帮助", badge)

	// Tab strip (y=19..36)
	c.FillRect(0, 19, render.ScreenWidth, 17, ColSubBarBg)
	c.HLine(0, 35, render.ScreenWidth, ColBorder)

	tab0Bg, tab1Bg := ColPillBg, ColSubBarBg
	tab0Col, tab1Col := ColAccent, ColTextMuted
	if a.settingsTab == 1 {
		tab0Bg, tab1Bg = ColSubBarBg, ColPillBg
		tab0Col, tab1Col = ColTextMuted, ColAccent
	}
	c.FillRoundedRect(6, 21, 78, 13, 2, tab0Bg)
	a.font.DrawText(c, image.Rect(6, 20, 84, 35), 14, 21, "系统配置", tab0Col)
	c.FillRoundedRect(88, 21, 86, 13, 2, tab1Bg)
	a.font.DrawText(c, image.Rect(88, 20, 174, 35), 96, 21, "快捷键说明", tab1Col)

	cfgLabel := a.font.Truncate("~/.config/cardputer-orca-bot", 136)
	a.font.DrawText(c, image.Rect(178, 19, 316, 36), 180, 20, cfgLabel, ColTextDim)

	if a.settingsTab == 0 {
		a.renderSettingsConfigTab(c)
	} else {
		a.renderSettingsHelpTab(c)
	}
}

func (a *App) renderSettingsConfigTab(c *render.Canvas) {
	top := 38
	rowH := 18
	visibleRows := settingsVisibleRows

	if a.settingsIdx < a.settingsScroll {
		a.settingsScroll = a.settingsIdx
	}
	if a.settingsIdx >= a.settingsScroll+visibleRows {
		a.settingsScroll = a.settingsIdx - visibleRows + 1
	}
	maxScroll := maxInt(0, len(settingsSchema)-visibleRows)
	if a.settingsScroll > maxScroll {
		a.settingsScroll = maxScroll
	}
	if a.settingsScroll < 0 {
		a.settingsScroll = 0
	}

	for slot := 0; slot < visibleRows; slot++ {
		i := a.settingsScroll + slot
		if i >= len(settingsSchema) {
			break
		}
		item := settingsSchema[i]
		y := top + slot*rowH
		sel := i == a.settingsIdx
		if sel {
			c.FillRoundedRect(5, y, 306, rowH-1, 2, ColCardSelected)
			c.FillRect(5, y+1, 2, rowH-3, ColAccent)
		}
		a.font.DrawText(c, image.Rect(10, y, 102, y+rowH), 10, y+2, a.font.Truncate(item.label, 90), ColTextMuted)

		if sel && a.settingsEditing {
			a.renderTextInputBox(c, 104, y, 204, rowH-1, a.settingsInput, "", true)
		} else {
			val := item.display(a)
			valCol := ColText
			if sel && (item.step != nil || item.toggle != nil) {
				val = "< " + val + " >"
				valCol = ColAccent
			} else if item.action != "" {
				if sel {
					valCol = ColAccent
				} else {
					valCol = ColTeal
				}
			}
			a.font.DrawText(c, image.Rect(104, y, 308, y+rowH), 106, y+2, a.font.Truncate(val, 200), valCol)
		}
	}

	c.DrawScrollbar(314, top, visibleRows*rowH-2, len(settingsSchema), visibleRows, a.settingsScroll, ColScrollTrack, ColScrollThumb)

	if a.uninstallConfirm {
		a.renderUninstallConfirmOverlay(c)
		a.renderFooter(c, "确认卸载托管 Orca CLI？Enter 确认 / ESC 取消")
		return
	}

	footer := "上下选择  Enter编辑/执行  左右调数值  Tab帮助  ESC返回"
	if a.settingsEditing {
		if a.statusText != "" && !a.statusError {
			footer = a.statusText + " · Enter保存 ESC取消"
		} else {
			footer = "输入新值后按 Enter 保存，ESC 取消编辑"
		}
	} else if a.statusText != "" {
		footer = a.statusText + " · Tab切页 ESC返回"
	}
	a.renderFooter(c, footer)

}

func (a *App) renderUninstallConfirmOverlay(c *render.Canvas) {
	boxX, boxY, boxW, boxH := 16, 46, 288, 86
	c.FillRoundedRect(boxX, boxY, boxW, boxH, 3, ColHeaderBg)
	c.DrawRect(boxX, boxY, boxW, boxH, ColWarn)
	c.FillRect(boxX, boxY+2, 3, boxH-4, ColWarn)

	a.font.DrawText(c, image.Rect(boxX+10, boxY+6, boxX+boxW-8, boxY+24), boxX+10, boxY+8, "确认卸载托管 Orca CLI？", ColWarn)
	a.font.DrawText(c, image.Rect(boxX+10, boxY+26, boxX+boxW-8, boxY+44), boxX+10, boxY+28, "仅删除应用私有目录，保留远程主机配对", ColText)
	a.font.DrawText(c, image.Rect(boxX+10, boxY+44, boxX+boxW-8, boxY+60), boxX+10, boxY+45, "卸载后将自动重新探测全局 orca-ide", ColTextMuted)

	c.FillRoundedRect(boxX+10, boxY+62, 118, 18, 2, ColButtonBg)
	c.DrawRect(boxX+10, boxY+62, 118, 18, ColFocusBorder)
	a.font.DrawText(c, image.Rect(boxX+10, boxY+62, boxX+128, boxY+80), boxX+22, boxY+64, "Enter 确认卸载", ColText)

	c.FillRoundedRect(boxX+138, boxY+62, 92, 18, 2, ColButtonDim)
	c.DrawRect(boxX+138, boxY+62, 92, 18, ColBorder)
	a.font.DrawText(c, image.Rect(boxX+138, boxY+62, boxX+230, boxY+80), boxX+150, boxY+64, "ESC 取消", ColTextMuted)
}

func (a *App) renderInstall(c *render.Canvas) {
	title := "安装托管 Orca CLI"
	if a.installFromSettings {
		title = "更新托管 Orca CLI"
	}

	badge := "待安装"
	if a.installMode {
		badge = "安装中..."
	} else if !a.resolution.CanAutoInstall {
		badge = "需手动配置"
	} else if a.installCancelled {
		badge = "已取消"
	} else if a.installErr != "" {
		badge = "安装失败"
	}
	a.renderHeader(c, title, badge)

	// Main card (y=24..146)
	cardX, cardY, cardW, cardH := 6, 24, 308, 122
	c.FillRoundedRect(cardX, cardY, cardW, cardH, 2, ColCardBg)
	c.DrawRect(cardX, cardY, cardW, cardH, ColBorder)

	proxyLine := a.installProxySummary()
	proxyCol := ColTextMuted
	if a.cfg.HTTPProxyEnabled {
		proxyCol = ColTeal
	}

	// 1. Installing in progress
	if a.installMode {
		stageText := formatInstallStage(a.installProgress.Stage)
		a.font.DrawText(c, image.Rect(14, 28, 306, 44), 14, 29, a.font.Truncate(stageText, 290), ColAccent)

		srcLine := "源: " + a.cfg.OrcaReleaseBaseURL
		a.font.DrawText(c, image.Rect(14, 45, 306, 60), 14, 46, a.font.Truncate(srcLine, 290), ColTextDim)
		a.font.DrawText(c, image.Rect(14, 61, 306, 76), 14, 62, a.font.Truncate(proxyLine, 290), proxyCol)

		// Progress bar
		barX, barY, barW, barH := 14, 80, 292, 14
		c.FillRoundedRect(barX, barY, barW, barH, 2, ColInputBg)
		c.DrawRect(barX, barY, barW, barH, ColBorder)

		pct := -1
		fillW := 0
		if a.installProgress.Total > 0 {
			dl := a.installProgress.Downloaded
			if dl < 0 {
				dl = 0
			}
			if dl > a.installProgress.Total {
				dl = a.installProgress.Total
			}
			pct = int(dl * 100 / a.installProgress.Total)
			fillW = int(int64(barW-4) * dl / a.installProgress.Total)
		} else if a.installProgress.Stage == orca.StageVerify ||
			a.installProgress.Stage == orca.StageExtract ||
			a.installProgress.Stage == orca.StageSmokeTest ||
			a.installProgress.Stage == orca.StageActivate {
			pct = 100
			fillW = barW - 4
		}
		if fillW > 0 {
			c.FillRoundedRect(barX+2, barY+2, fillW, barH-4, 1, ColAccent)
		}

		detail := a.installProgress.Message
		if a.installProgress.Total > 0 {
			detail = fmt.Sprintf("%.1f / %.1f MB (%d%%)",
				float64(a.installProgress.Downloaded)/(1024*1024),
				float64(a.installProgress.Total)/(1024*1024),
				pct,
			)
		} else if a.installProgress.Downloaded > 0 {
			detail = fmt.Sprintf("已下载 %.1f MB", float64(a.installProgress.Downloaded)/(1024*1024))
		}
		a.font.DrawText(c, image.Rect(14, 99, 306, 116), 14, 100, a.font.Truncate(detail, 290), ColText)
		a.font.DrawText(c, image.Rect(14, 121, 306, 139), 14, 122, "按 ESC 可随时取消并清理临时文件", ColTextMuted)

		a.renderFooter(c, "安装进行中  ESC取消并清理")
		return
	}

	// 2. Unsupported platform notice (e.g. Windows preview without orca)
	if !a.resolution.CanAutoInstall {
		a.font.DrawText(c, image.Rect(14, 30, 306, 48), 14, 31, "当前平台不支持自动安装托管 Orca CLI", ColWarn)
		reason := a.resolution.UnsupportedReason
		if reason == "" {
			reason = "仅支持 Linux arm64 / amd64 自动安装"
		}
		wrapped := a.font.WrapText(reason, 290)
		lineH := a.font.LineHeight()
		for i := 0; i < len(wrapped) && i < 2; i++ {
			a.font.DrawText(c, image.Rect(14, 50+i*lineH, 306, 50+(i+1)*lineH), 14, 50+i*lineH, wrapped[i], ColText)
		}
		a.font.DrawText(c, image.Rect(14, 92, 306, 110), 14, 93, "请安装 Orca Desktop / --orca-bin 指定路径", ColTextMuted)
		a.font.DrawText(c, image.Rect(14, 112, 306, 132), 14, 113, "或运行 --demo 体验离线演示，按 7/S 进入设置", ColTextDim)

		if a.installFromSettings {
			a.renderFooter(c, "7/S进入设置  ESC返回设置")
		} else {
			footer := "7/S配置路径  ESC(连按两次)退出"
			if a.statusText != "" && strings.Contains(a.statusText, "ESC") {
				footer = a.statusText
			}
			a.renderFooter(c, footer)
		}
		return
	}

	// 3. Error or Cancelled retryable state
	if a.installCancelled || a.installErr != "" {
		if a.installCancelled {
			a.font.DrawText(c, image.Rect(14, 28, 306, 44), 14, 29, "安装已取消，临时文件已清理", ColWarn)
			a.font.DrawText(c, image.Rect(14, 48, 306, 65), 14, 49, "按 Enter 重新安装，或按 7/S 设置代理/镜像源", ColText)
			srcLine := "当前源: " + a.cfg.OrcaReleaseBaseURL
			a.font.DrawText(c, image.Rect(14, 68, 306, 85), 14, 69, a.font.Truncate(srcLine, 290), ColTextMuted)
			a.font.DrawText(c, image.Rect(14, 88, 306, 106), 14, 89, a.font.Truncate(proxyLine, 290), proxyCol)
		} else {
			a.font.DrawText(c, image.Rect(14, 28, 306, 44), 14, 29, "托管 Orca CLI 安装失败", ColError)
			wrapped := a.font.WrapText(a.installErr, 290)
			lineH := a.font.LineHeight()
			errY := 45
			for i := 0; i < len(wrapped) && i < 3; i++ {
				if i > 0 && errY+lineH > 93 {
					break
				}
				a.font.DrawText(c, image.Rect(14, errY, 306, minInt(93, errY+lineH)), 14, errY, wrapped[i], ColText)
				errY += lineH
			}
			a.font.DrawText(c, image.Rect(14, 94, 306, 110), 14, 95, a.font.Truncate(proxyLine, 290), proxyCol)
		}

		c.FillRoundedRect(14, 114, 108, 22, 2, ColButtonBg)
		c.DrawRect(14, 114, 108, 22, ColFocusBorder)
		btnTxt := "重试安装"
		tw := a.font.MeasureWidth(btnTxt)
		a.font.DrawText(c, image.Rect(14, 114, 122, 136), 14+(108-tw)/2, 118, btnTxt, ColText)
		a.font.DrawText(c, image.Rect(130, 116, 306, 136), 130, 118, "按 7/S 设置代理/镜像源", ColTextMuted)

		if a.installFromSettings {
			a.renderFooter(c, "Enter重试 7/S设置代理/镜像源 ESC返回设置")
		} else {
			footer := "Enter重试 7/S设置代理/镜像源 ESC(连按两次)退出"
			if a.statusText != "" && strings.Contains(a.statusText, "ESC") {
				footer = a.statusText
			}
			a.renderFooter(c, footer)
		}
		return
	}

	// 4. Idle / Ready-to-install prompt
	headline := "未检测到可用的 Orca CLI"
	if a.installFromSettings {
		headline = "准备更新 / 重装托管 Orca CLI"
	}
	a.font.DrawText(c, image.Rect(14, 28, 306, 44), 14, 29, headline, ColText)
	a.font.DrawText(c, image.Rect(14, 45, 306, 61), 14, 46, "将下载官方压缩包 (约 75 MB) 并校验 SHA-256", ColTextMuted)
	srcLine := "下载源: " + a.cfg.OrcaReleaseBaseURL
	a.font.DrawText(c, image.Rect(14, 62, 306, 78), 14, 63, a.font.Truncate(srcLine, 290), ColTeal)
	a.font.DrawText(c, image.Rect(14, 79, 306, 95), 14, 80, a.font.Truncate(proxyLine, 290), proxyCol)
	a.font.DrawText(c, image.Rect(14, 96, 306, 111), 14, 97, "安装至 ~/.local/share/cardputer-orca-bot/orca", ColTextDim)

	c.FillRoundedRect(14, 114, 108, 22, 2, ColButtonBg)
	c.DrawRect(14, 114, 108, 22, ColFocusBorder)
	btnTxt := "开始安装"
	tw := a.font.MeasureWidth(btnTxt)
	a.font.DrawText(c, image.Rect(14, 114, 122, 136), 14+(108-tw)/2, 118, btnTxt, ColText)
	a.font.DrawText(c, image.Rect(130, 116, 306, 136), 130, 118, "按 7/S 设置代理/镜像源", ColTextMuted)

	if a.installFromSettings {
		a.renderFooter(c, "Enter开始更新 7/S设置代理/镜像源 ESC返回设置")
	} else {
		footer := "Enter开始安装 7/S设置代理/镜像源 ESC(连按两次)退出"
		if a.statusText != "" && strings.Contains(a.statusText, "ESC") {
			footer = a.statusText
		}
		a.renderFooter(c, footer)
	}
}

func formatInstallStage(stage orca.InstallStage) string {
	switch stage {
	case orca.StageChecksums:
		return "1/6 校验清单: 获取 SHA-256..."
	case orca.StageDownload:
		return "2/6 下载中: 获取 Orca CLI 压缩包..."
	case orca.StageVerify:
		return "3/6 校验 SHA-256: 验证压缩包完整性..."
	case orca.StageExtract:
		return "4/6 解压中: 写入应用私有目录..."
	case orca.StageSmokeTest:
		return "5/6 验证中: 检查 --version 输出..."
	case orca.StageActivate:
		return "6/6 激活中: 原子切换托管版本..."
	default:
		return "正在准备安装托管 Orca CLI..."
	}
}

func (a *App) renderSettingsHelpTab(c *render.Canvas) {
	top := 39
	lineH := a.font.LineHeight()
	visible := (150 - top) / lineH
	if visible < 1 {
		visible = 1
	}
	maxOff := maxInt(0, len(helpLines)-visible)
	if a.helpScroll > maxOff {
		a.helpScroll = maxOff
	}

	for i := 0; i < visible && a.helpScroll+i < len(helpLines); i++ {
		ln := helpLines[a.helpScroll+i]
		y := top + i*lineH
		col := ColText
		if strings.HasPrefix(ln, "【") {
			col = ColAccent
		}
		a.font.DrawText(c, image.Rect(6, y, 312, y+lineH), 6, y, a.font.Truncate(ln, 304), col)
	}
	c.DrawScrollbar(315, top, 148-top, len(helpLines), visible, a.helpScroll, ColScrollTrack, ColScrollThumb)
	a.renderFooter(c, "上下(F/X)滚动  Tab切配置  F1/ESC返回")
}

func (a *App) renderTextInputBox(c *render.Canvas, x, y, w, h int, ti *input.TextInput, placeholder string, focused bool) {
	c.FillRoundedRect(x, y, w, h, 2, ColInputBg)
	border := ColBorder
	if focused {
		border = ColFocusBorder
	}
	c.DrawRect(x, y, w, h, border)

	innerX := x + 4
	innerW := w - 8
	clip := image.Rect(innerX, y+1, innerX+innerW, y+h-1)
	textY := y + maxInt(1, (h-a.font.LineHeight())/2)

	val := ti.Value()
	if val == "" {
		if placeholder != "" {
			a.font.DrawText(c, clip, innerX, textY, a.font.Truncate(placeholder, innerW), ColTextDim)
		}
		if focused {
			c.FillRect(innerX, y+3, 2, h-6, ColAccent)
		}
		return
	}

	before := ti.BeforeCursor()
	cursorX := a.font.MeasureWidth(before)
	scrollX := 0
	if cursorX > innerW-4 {
		scrollX = cursorX - (innerW - 4)
	}

	a.font.DrawText(c, clip, innerX-scrollX, textY, val, ColText)
	if focused {
		cx := innerX + cursorX - scrollX
		if cx >= innerX && cx < innerX+innerW {
			c.FillRect(cx, y+3, 2, h-6, ColAccent)
		}
	}
}
